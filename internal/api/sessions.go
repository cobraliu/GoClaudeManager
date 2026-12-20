package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/loki/goclaudemanager/internal/auth"
	"github.com/loki/goclaudemanager/internal/jsonl"
	"github.com/loki/goclaudemanager/internal/model"
)

// streamingThresholdSecs mirrors sessions._STREAMING_THRESHOLD_SECS.
const streamingThresholdSecs = 8

// sessionsRouter mirrors the read endpoints of app/api/sessions.py
// (mounted at /api/sessions). Write/lifecycle endpoints land in Phase 2.
func sessionsRouter(d Deps) http.Handler {
	r := chi.NewRouter()

	// Served outside the RequireUser group: <img> tags cannot send an
	// Authorization header, so the handler authenticates the query `token`
	// param itself (VerifyToken + session-ownership check inside).
	r.Get("/{id}/uploaded-image/{filename}", func(w http.ResponseWriter, req *http.Request) { fsServeUploadedImage(d, w, req) })
	// Likewise for inline audio/video playback: <video>/<audio> tags can't send
	// an Authorization header, so fsServeMedia authenticates the query token.
	r.Get("/{id}/fs/media", func(w http.ResponseWriter, req *http.Request) { fsServeMedia(d, w, req) })
	r.Get("/{id}/media-view/raw", func(w http.ResponseWriter, req *http.Request) { mediaViewRawHandler(d, w, req) })

	r.Group(func(r chi.Router) {
		r.Use(d.Auth.RequireUser)

		r.Get("/", func(w http.ResponseWriter, r *http.Request) { listSessions(d, w, r) })
		r.With(d.Auth.RequireAdmin).Get("/all", func(w http.ResponseWriter, r *http.Request) { listAllSessions(d, w, r) })
		r.With(d.Auth.RequireAdmin).Patch("/{id}/identity", func(w http.ResponseWriter, r *http.Request) { adminUpdateIdentity(d, w, r) })
		r.With(d.Auth.RequireAdmin).Get("/{id}/identity/candidates", func(w http.ResponseWriter, r *http.Request) { adminIdentityCandidates(d, w, r) })
		r.Get("/status", func(w http.ResponseWriter, r *http.Request) { listSessionsStatus(d, w, r) })

		r.Get("/{id}", func(w http.ResponseWriter, r *http.Request) { getSession(d, w, r) })
		r.Get("/{id}/prompt-history", func(w http.ResponseWriter, r *http.Request) { getPromptHistory(d, w, r) })
		r.Delete("/{id}/prompt-history/{entryID}", func(w http.ResponseWriter, r *http.Request) { deletePromptHistoryEntry(d, w, r) })
		r.Get("/{id}/goals", func(w http.ResponseWriter, r *http.Request) { listGoals(d, w, r) })
		r.Get("/{id}/todos", func(w http.ResponseWriter, r *http.Request) { listTodos(d, w, r) })
		r.Get("/{id}/status-bar", func(w http.ResponseWriter, r *http.Request) { statusBar(d, w, r) })
		r.Get("/{id}/processes", func(w http.ResponseWriter, r *http.Request) { listProcesses(d, w, r) })
		r.Get("/{id}/auqs", func(w http.ResponseWriter, r *http.Request) { listAUQs(d, w, r) })
		r.Get("/{id}/tasks", func(w http.ResponseWriter, r *http.Request) { listTasks(d, w, r) })
		r.Get("/{id}/conversation", func(w http.ResponseWriter, r *http.Request) { getConversation(d, w, r) })
		r.Get("/{id}/token-usage", func(w http.ResponseWriter, r *http.Request) { sessionTokenUsage(d, w, r) })
		r.Get("/{id}/media-view/info", func(w http.ResponseWriter, r *http.Request) { mediaViewInfoHandler(d, w, r) })
		r.Get("/{id}/media-view/file", func(w http.ResponseWriter, r *http.Request) { mediaViewFileHandler(d, w, r) })

		// Session-scoped code, git, and filesystem routes (ported in parallel).
		registerCodeRoutes(r, d)
		registerGitRoutes(r, d)
		registerFilesRoutes(r, d)
		// Lifecycle write routes (create/attach/detach/terminate/resume/...).
		registerSessionWriteRoutes(r, d)
		// Conversation shares + bash terminals.
		registerShareRoutes(r, d)
		registerLostMessageRoutes(r, d)
		registerTerminalRoutes(r, d, d.Term)
		// Interactive TUI actions, per-project memory, extra read endpoints, and
		// external session browsing (ported in parallel).
		registerTUIActionRoutes(r, d)
		registerMemoryRoutes(r, d)
		registerReadExtraRoutes(r, d)
		registerExternalRoutes(r, d)
	})

	return r
}

// adminReadOnlyPosts are POST endpoints that only read (a batch stat, a zip
// download); an admin may call them on any session like a GET.
var adminReadOnlyPosts = []string{"/fs/dirstat", "/fs/download-zip"}

// isAdminReadRequest reports whether r is a read-only request made by an admin
// — the admin console's read-only session viewer may read any user's session
// (transcript, files, git), but never change it: every write route still
// requires ownership.
func isAdminReadRequest(who *auth.Identity, r *http.Request) bool {
	if who == nil || (!who.IsAdmin && who.Role != model.RoleAdmin) {
		return false
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		return true
	case http.MethodPost:
		for _, p := range adminReadOnlyPosts {
			if strings.HasSuffix(r.URL.Path, p) {
				return true
			}
		}
	}
	return false
}

// resolveOwned returns the session if it exists and is owned by the caller
// (or the request is an admin's read, see isAdminReadRequest), else writes a
// 404 and returns nil.
func resolveOwned(d Deps, w http.ResponseWriter, r *http.Request) *model.Session {
	id := chi.URLParam(r, "id")
	s, err := d.Store.GetSession(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal error")
		return nil
	}
	who := auth.FromContext(r.Context())
	if s == nil || who == nil || (s.OwnerID != who.Username && !isAdminReadRequest(who, r)) {
		writeErr(w, http.StatusNotFound, "session not found")
		return nil
	}
	return s
}

// adminUpdateIdentity (admin-only) overrides a session's transcript-resolution
// keys: resume_session_id and/or agent_session_id. Only fields present in the
// body are written; an empty string clears the field (NULL). These ids drive
// chat-history resolution (resolveChatSID), so this is a manual override for
// when the stored id has gone stale. No uniqueness is enforced (mirrors the
// rest of the codebase), but every change is logged by the store.
// adminIdentityCandidates lists every transcript in the session's project dir
// (re-read on each call) so the admin IDs editor can offer a picker. used_by
// names other managed sessions already pointing at a transcript.
func adminIdentityCandidates(d Deps, w http.ResponseWriter, r *http.Request) {
	s, err := d.Store.GetSession(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	if s == nil {
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	var list []jsonl.LocalSession
	if s.Tool == "cursor" {
		list = jsonl.ListCursorLocalSessions(s.Cwd)
	} else {
		list = d.JSONL.ListProjectSessionIDs(s.Cwd)
	}
	owners, _ := d.Store.AgentSessionOwners(s.ID)
	type cand struct {
		jsonl.LocalSession
		UsedBy []string `json:"used_by"`
	}
	out := make([]cand, 0, len(list))
	for _, ls := range list {
		out = append(out, cand{ls, owners[ls.AgentSessionID]})
	}
	writeJSON(w, http.StatusOK, map[string]any{"cwd": s.Cwd, "items": out})
}

func adminUpdateIdentity(d Deps, w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	s, err := d.Store.GetSession(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	if s == nil {
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	var body struct {
		ResumeSessionID *string `json:"resume_session_id"`
		AgentSessionID  *string `json:"agent_session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	// Trim; an empty (or whitespace-only) value means "clear to NULL".
	norm := func(p *string) *string {
		if p == nil {
			return nil
		}
		if v := strings.TrimSpace(*p); v != "" {
			return &v
		}
		return nil
	}
	if body.ResumeSessionID != nil {
		if err := d.Store.SetResumeSessionID(id, norm(body.ResumeSessionID)); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if body.AgentSessionID != nil {
		if err := d.Store.SetAgentSessionID(id, norm(body.AgentSessionID)); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	updated, err := d.Store.GetSession(id)
	if err != nil || updated == nil {
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func listSessions(d Deps, w http.ResponseWriter, r *http.Request) {
	who := auth.FromContext(r.Context())
	items, err := d.Store.ListForOwner(who.Username)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	items = filterSessions(d, items, r.URL.Query().Get("q"))
	ids := sessionIDs(items)
	newOut, _ := d.Store.GetHasNewOutputBulk(ids, who.Username)
	taskMap, _ := d.Store.ListPendingTasksForSessions(ids)
	views := make([]model.SessionView, 0, len(items))
	for _, s := range items {
		views = append(views, d.enrich(s, newOut[s.ID], taskViews(taskMap[s.ID])))
	}
	writeJSON(w, http.StatusOK, model.SessionListResponse{Items: views, Total: len(views)})
}

func listAllSessions(d Deps, w http.ResponseWriter, r *http.Request) {
	items, err := d.Store.All()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	items = filterSessions(d, items, r.URL.Query().Get("q"))
	views := make([]model.SessionView, 0, len(items))
	for _, s := range items {
		views = append(views, d.enrich(s, false, nil))
	}
	writeJSON(w, http.StatusOK, model.SessionListResponse{Items: views, Total: len(views)})
}

func listSessionsStatus(d Deps, w http.ResponseWriter, r *http.Request) {
	who := auth.FromContext(r.Context())
	items, err := d.Store.ListForOwner(who.Username)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	if r.URL.Query().Get("scope") == "active" {
		var active []*model.Session
		for _, s := range items {
			if s.Status == model.StatusRunning || s.Status == model.StatusDetached {
				active = append(active, s)
			}
		}
		items = active
	}
	ids := sessionIDs(items)
	newOut, _ := d.Store.GetHasNewOutputBulk(ids, who.Username)
	taskMap, _ := d.Store.ListPendingTasksForSessions(ids)
	views := make([]model.SessionStatusView, 0, len(items))
	for _, s := range items {
		comp, ok := d.Snapshot.Get(s.ID)
		if !ok && s.Status != model.StatusRunning && s.Status != model.StatusDetached {
			comp = d.Snapshot.Compute(s)
		}
		// An active session missing from the snapshot (server just started, or
		// it just became active) is left blank rather than computed inline:
		// Compute may cold-parse a 200MB transcript, and the status loop fills
		// it in within a refresh or two anyway.
		views = append(views, model.SessionStatusView{
			ID:                 s.ID,
			Status:             s.Status,
			AttachedClients:    s.AttachedClients,
			HasNewOutput:       newOut[s.ID],
			IsStreaming:        false, // streaming detected via WS, not REST
			ScheduledTasks:     taskViews(taskMap[s.ID]),
			IsCompacting:       comp.IsCompacting,
			CompactingProgress: comp.CompactingProgress,
			TuiHint:            comp.TuiHint,
			TuiAuqData:         comp.TuiAuqData,
			TuiApproveData:     comp.TuiApproveData,
			TuiPlanPending:     comp.TuiPlanPending,
			TuiPlanData:        comp.TuiPlanData,
			LostMessages:       d.Store.ListLostMessages(s.ID),
		})
	}
	writeJSON(w, http.StatusOK, model.SessionStatusListResponse{Items: views, Total: len(views)})
}

func getSession(d Deps, w http.ResponseWriter, r *http.Request) {
	s := resolveOwned(d, w, r)
	if s == nil {
		return
	}
	writeJSON(w, http.StatusOK, d.enrich(s, false, nil))
}

func getPromptHistory(d Deps, w http.ResponseWriter, r *http.Request) {
	s := resolveOwned(d, w, r)
	if s == nil {
		return
	}
	limit := queryInt(r, "limit", 20)
	offset := queryInt(r, "offset", 0)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	entries, _ := d.Store.ListPromptHistory(s.ID, limit, offset, q)
	total, _ := d.Store.CountPromptHistory(s.ID, q)
	writeJSON(w, http.StatusOK, map[string]any{"entries": nonNilEntries(entries), "total": total})
}

func deletePromptHistoryEntry(d Deps, w http.ResponseWriter, r *http.Request) {
	s := resolveOwned(d, w, r)
	if s == nil {
		return
	}
	entryID, _ := strconv.ParseInt(chi.URLParam(r, "entryID"), 10, 64)
	_, _ = d.Store.DeletePromptHistoryEntry(s.ID, entryID)
	w.WriteHeader(http.StatusNoContent)
}

func listGoals(d Deps, w http.ResponseWriter, r *http.Request) {
	s := resolveOwned(d, w, r)
	if s == nil {
		return
	}
	chatSID := resolveChatSID(d, s)
	if chatSID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"active": nil, "history": []any{}})
		return
	}
	path := jsonl.FindSessionJSONL(chatSID, s.Cwd)
	if !d.JSONL.Ready(path) {
		writeWarming(w)
		return
	}
	writeJSON(w, http.StatusOK, d.JSONL.Goals(path))
}

func listTodos(d Deps, w http.ResponseWriter, r *http.Request) {
	s := resolveOwned(d, w, r)
	if s == nil {
		return
	}
	chatSID := resolveChatSID(d, s)
	if chatSID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"active": []any{}, "history": []any{}})
		return
	}
	path := jsonl.FindSessionJSONL(chatSID, s.Cwd)
	if !d.JSONL.Ready(path) {
		writeWarming(w)
		return
	}
	writeJSON(w, http.StatusOK, d.JSONL.TodoPlans(path))
}

func statusBar(d Deps, w http.ResponseWriter, r *http.Request) {
	s := resolveOwned(d, w, r)
	if s == nil {
		return
	}
	chatSID := resolveChatSID(d, s)
	if chatSID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"todos_active": []any{}, "goal_active": nil})
		return
	}
	path := jsonl.FindSessionJSONL(chatSID, s.Cwd)
	if !d.JSONL.Ready(path) {
		writeWarming(w)
		return
	}
	plans := d.JSONL.TodoPlans(path)
	goals := d.JSONL.Goals(path)
	writeJSON(w, http.StatusOK, map[string]any{"todos_active": plans.Active, "goal_active": goals.Active})
}

func listAUQs(d Deps, w http.ResponseWriter, r *http.Request) {
	s := resolveOwned(d, w, r)
	if s == nil {
		return
	}
	chatSID := resolveChatSID(d, s)
	if chatSID == "" {
		writeJSON(w, http.StatusOK, []any{})
		return
	}
	path := jsonl.FindSessionJSONL(chatSID, s.Cwd)
	if !d.JSONL.Ready(path) {
		writeWarming(w)
		return
	}
	writeJSON(w, http.StatusOK, d.JSONL.AUQs(path))
}

func listTasks(d Deps, w http.ResponseWriter, r *http.Request) {
	s := resolveOwned(d, w, r)
	if s == nil {
		return
	}
	tasks, _ := d.Store.ListTasksForSession(s.ID)
	writeJSON(w, http.StatusOK, taskViews(tasks))
}

func getConversation(d Deps, w http.ResponseWriter, r *http.Request) {
	s := resolveOwned(d, w, r)
	if s == nil {
		return
	}
	fromTs := queryFloat(r, "from_ts", 0)
	chatSID := resolveChatSID(d, s)
	if chatSID == "" {
		writeJSON(w, http.StatusOK, []any{})
		return
	}
	var turns []jsonl.ConversationTurn
	if s.Tool == "cursor" {
		turns, _ = jsonl.GetCursorConversation(chatSID, s.Cwd, fromTs)
	} else {
		path := jsonl.FindSessionJSONL(chatSID, s.Cwd)
		if !d.JSONL.Ready(path) {
			writeWarming(w)
			return
		}
		turns = d.JSONL.Conversation(path, fromTs)
	}
	if turns == nil {
		turns = []jsonl.ConversationTurn{}
	}
	// tail=N (with from_ts=0): keep last N confirmed + any streaming.
	if tail := queryInt(r, "tail", 0); tail > 0 && fromTs == 0 {
		var confirmed, rest []jsonl.ConversationTurn
		for _, t := range turns {
			if t.Streaming {
				rest = append(rest, t)
			} else {
				confirmed = append(confirmed, t)
			}
		}
		if len(confirmed) > tail {
			confirmed = confirmed[len(confirmed)-tail:]
		}
		turns = append(confirmed, rest...)
	}
	writeJSON(w, http.StatusOK, turns)
}

// ---- enrich + helpers -----------------------------------------------------

func (d Deps) enrich(s *model.Session, hasNew bool, tasks []model.TaskView) model.SessionView {
	v := model.SessionView{Session: *s, Prompts: []string{}, ScheduledTasks: tasks, HasNewOutput: hasNew}
	if tasks == nil {
		v.ScheduledTasks = []model.TaskView{}
	}
	if s.AgentSessionID != nil && *s.AgentSessionID != "" {
		switch s.Tool {
		case "cursor":
			if res, err := jsonl.EnrichCursorSession(*s.AgentSessionID, s.Cwd); err == nil {
				v.ClaudeTitle = res.Title
				if res.Prompts != nil {
					v.Prompts = res.Prompts
				}
			}
		default:
			if path := jsonl.FindSessionJSONL(*s.AgentSessionID, s.Cwd); path != "" {
				res := d.JSONL.EnrichFast(path)
				v.ClaudeTitle = res.Title
				if res.Prompts != nil {
					v.Prompts = res.Prompts
				}
				v.LastUserInputAt = res.LastUserInputAt
			}
		}
	}
	v.IsStreaming = computeStreaming(s)
	return v
}

// computeStreaming mirrors the is_streaming logic in _enrich.
func computeStreaming(s *model.Session) bool {
	if s.Status == model.StatusTerminated || s.Status == model.StatusArchived || s.LastActivityAt == nil {
		return false
	}
	elapsed := time.Since(s.LastActivityAt.Time).Seconds()
	if elapsed >= streamingThresholdSecs {
		return false
	}
	if s.LastTurnAt == nil {
		return true
	}
	return s.LastActivityAt.Time.After(s.LastTurnAt.Time)
}

func taskViews(tasks []*model.ScheduledTask) []model.TaskView {
	out := make([]model.TaskView, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, model.TaskView{
			ID:          t.ID,
			Command:     t.Command,
			RunAt:       t.RunAt.String(),
			Status:      t.Status,
			CreatedAt:   t.CreatedAt.String(),
			LoopSeconds: t.LoopSeconds,
		})
	}
	return out
}

func sessionIDs(items []*model.Session) []string {
	ids := make([]string, len(items))
	for i, s := range items {
		ids[i] = s.ID
	}
	return ids
}

// filterSessions keeps the sessions matching the search query q. q is split
// into whitespace-separated terms; every term must match (case-insensitive
// substring) a session field — project, tmux name, id, cwd, agent session id,
// model — or the Claude/Cursor title shown on the card. Conversation text is
// not searched (too many incidental hits), nor are status and owner ("run" or
// the username would match nearly every session).
func filterSessions(d Deps, items []*model.Session, q string) []*model.Session {
	terms := strings.Fields(strings.ToLower(q))
	if len(terms) == 0 {
		return items
	}
	var out []*model.Session
	for _, s := range items {
		model_, agent := "", ""
		if s.Model != nil {
			model_ = *s.Model
		}
		if s.AgentSessionID != nil {
			agent = *s.AgentSessionID
		}
		meta := strings.ToLower(strings.Join([]string{s.Project, s.Name, s.ID, s.Cwd, agent, model_}, "\n"))

		// The title needs the (cached) transcript; load it only when some term
		// is not already in the plain fields.
		title, loaded := "", false
		ok := true
		for _, t := range terms {
			if strings.Contains(meta, t) {
				continue
			}
			if !loaded {
				loaded = true
				title = sessionTitle(d, s.Tool, agent, s.Cwd)
			}
			if !strings.Contains(title, t) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, s)
		}
	}
	return out
}

// sessionTitle is the lower-cased title shown on the card (first user prompt),
// or "" when the transcript is not found.
func sessionTitle(d Deps, tool, agent, cwd string) string {
	if agent == "" {
		return ""
	}
	if tool == "cursor" {
		if res, err := jsonl.EnrichCursorSession(agent, cwd); err == nil && res.Title != nil {
			return strings.ToLower(*res.Title)
		}
		return ""
	}
	if path := jsonl.FindSessionJSONL(agent, cwd); path != "" {
		if res := d.JSONL.EnrichFast(path); res.Title != nil {
			return strings.ToLower(*res.Title)
		}
	}
	return ""
}

func queryInt(r *http.Request, key string, def int) int {
	if v := r.URL.Query().Get(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func queryFloat(r *http.Request, key string, def float64) float64 {
	if v := r.URL.Query().Get(key); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return def
}

// nonNilEntries guarantees a JSON array (not null) for prompt-history entries.
func nonNilEntries[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}
