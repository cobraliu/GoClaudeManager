package api

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"
)

// GET /{id}/token-usage?tz_offset=<minutes east of UTC>
//
// Token totals for a session's transcript plus its subagent transcripts:
// all-time, the last 7 calendar days (today included, in the caller's zone)
// and a per-day breakdown of those days.
//
// Cost control — transcripts reach 100MB+, so the handler never parses them:
//   - Aggregates are kept per session (memory + <data>/token-usage/<id>.json)
//     together with a byte offset per file; a refresh parses only the bytes
//     appended since (JSONL is append-only). A shrunk file → full recompute.
//   - Parsing runs in a background goroutine. The handler answers at once with
//     what is stored (status "ready" / "refreshing") or "computing" when
//     nothing is stored yet; a refresh already running for the session is not
//     started twice, and at most tokenWorkers sessions parse concurrently.
//   - Daily numbers come from 15-minute UTC buckets (last tokenBucketKeep), so
//     any client time zone — including :30/:45 offsets — is answered without a
//     re-parse.
//
// Claude Code writes one JSONL line per content block of an assistant message,
// each repeating the message's usage, so lines are de-duplicated by
// message.id + requestId with the last line winning. Repeats are adjacent, so
// each file remembers only its tokenRecentKeys most recent keys.

const (
	tokenStateVersion = 1
	tokenBucketSec    = 15 * 60
	tokenBucketKeep   = 8 * 24 * time.Hour
	tokenRecentKeys   = 64
	tokenWorkers      = 2
)

type tokenTotals struct {
	Input         int64 `json:"input"`
	Output        int64 `json:"output"`
	CacheCreation int64 `json:"cache_creation"`
	CacheRead     int64 `json:"cache_read"`
	Total         int64 `json:"total"`
	Messages      int   `json:"messages"`
}

func (t *tokenTotals) apply(u tokenLineUsage, sign int64) {
	t.Input += sign * u.InputTokens
	t.Output += sign * u.OutputTokens
	t.CacheCreation += sign * u.CacheCreationInputTokens
	t.CacheRead += sign * u.CacheReadInputTokens
	t.Total += sign * (u.InputTokens + u.OutputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens)
	t.Messages += int(sign)
}

func (t *tokenTotals) merge(o *tokenTotals) {
	t.Input += o.Input
	t.Output += o.Output
	t.CacheCreation += o.CacheCreation
	t.CacheRead += o.CacheRead
	t.Total += o.Total
	t.Messages += o.Messages
}

type tokenLineUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
}

type tokenLine struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	RequestID string `json:"requestId"`
	UUID      string `json:"uuid"`
	Message   *struct {
		ID    string          `json:"id"`
		Model string          `json:"model"`
		Usage *tokenLineUsage `json:"usage"`
	} `json:"message"`
}

type tokenRecord struct {
	Key   string         `json:"k"`
	At    time.Time      `json:"t"`
	Model string         `json:"m"`
	Usage tokenLineUsage `json:"u"`
}

type tokenFileState struct {
	Offset int64         `json:"offset"` // bytes consumed (always at a line boundary)
	Recent []tokenRecord `json:"recent"` // last keys counted, for de-duplication
}

// tokenState is the persisted per-session aggregate.
type tokenState struct {
	Version    int                               `json:"version"`
	ComputedAt time.Time                         `json:"computed_at"`
	Files      map[string]*tokenFileState        `json:"files"`
	Total      tokenTotals                       `json:"total"`
	Models     map[string]*tokenTotals           `json:"models"`
	Buckets    map[int64]map[string]*tokenTotals `json:"buckets"` // unix/tokenBucketSec → model → totals
	FirstAt    *time.Time                        `json:"first_at"`
	LastAt     *time.Time                        `json:"last_at"`
}

func newTokenState() *tokenState {
	return &tokenState{
		Version: tokenStateVersion,
		Files:   map[string]*tokenFileState{},
		Models:  map[string]*tokenTotals{},
		Buckets: map[int64]map[string]*tokenTotals{},
	}
}

func (st *tokenState) apply(r tokenRecord, sign int64) {
	st.Total.apply(r.Usage, sign)
	m := r.Model
	if m == "" {
		m = "unknown"
	}
	if st.Models[m] == nil {
		st.Models[m] = &tokenTotals{}
	}
	st.Models[m].apply(r.Usage, sign)
	b := r.At.Unix() / tokenBucketSec
	if st.Buckets[b] == nil {
		st.Buckets[b] = map[string]*tokenTotals{}
	}
	if st.Buckets[b][m] == nil {
		st.Buckets[b][m] = &tokenTotals{}
	}
	st.Buckets[b][m].apply(r.Usage, sign)
	if sign > 0 {
		at := r.At
		if st.FirstAt == nil || at.Before(*st.FirstAt) {
			st.FirstAt = &at
		}
		if st.LastAt == nil || at.After(*st.LastAt) {
			st.LastAt = &at
		}
	}
}

var errTokenFileShrunk = errors.New("transcript shrank")

// ingest parses path from its stored offset to the last complete line.
func (st *tokenState) ingest(path string) error {
	fs := st.Files[path]
	if fs == nil {
		fs = &tokenFileState{}
		st.Files[path] = fs
	}
	f, err := os.Open(path)
	if err != nil {
		return nil // gone: keep what it contributed
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil
	}
	if info.Size() < fs.Offset {
		return errTokenFileShrunk
	}
	if info.Size() == fs.Offset {
		return nil
	}
	if _, err := f.Seek(fs.Offset, io.SeekStart); err != nil {
		return err
	}
	br := bufio.NewReaderSize(f, 1<<20)
	usageTag := []byte(`"usage"`)
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			break // EOF mid-line: leave the partial line for the next pass
		}
		fs.Offset += int64(len(line))
		if !bytes.Contains(line, usageTag) {
			continue // most lines (user, tool results, progress) carry no usage
		}
		var e tokenLine
		if json.Unmarshal(line, &e) != nil || e.Type != "assistant" || e.Message == nil || e.Message.Usage == nil {
			continue
		}
		if e.Message.Model == "<synthetic>" {
			continue // generated locally (errors, interrupts) — no API call
		}
		at, perr := time.Parse(time.RFC3339Nano, e.Timestamp)
		if perr != nil {
			continue
		}
		rec := tokenRecord{Key: e.Message.ID + ":" + e.RequestID, At: at, Model: e.Message.Model, Usage: *e.Message.Usage}
		if e.Message.ID == "" {
			rec.Key = "uuid:" + e.UUID
		}
		replaced := false
		for i := len(fs.Recent) - 1; i >= 0; i-- {
			if fs.Recent[i].Key == rec.Key {
				st.apply(fs.Recent[i], -1)
				fs.Recent[i] = rec
				replaced = true
				break
			}
		}
		if !replaced {
			fs.Recent = append(fs.Recent, rec)
			if len(fs.Recent) > tokenRecentKeys {
				fs.Recent = append(fs.Recent[:0:0], fs.Recent[len(fs.Recent)-tokenRecentKeys:]...)
			}
		}
		st.apply(rec, +1)
	}
	return nil
}

// refresh brings st up to date with files; on a shrunk file it starts over.
func (st *tokenState) refresh(files []string, now time.Time) *tokenState {
	for _, p := range files {
		if err := st.ingest(p); errors.Is(err, errTokenFileShrunk) {
			fresh := newTokenState()
			for _, q := range files {
				_ = fresh.ingest(q)
			}
			st = fresh
			break
		}
	}
	cut := now.Add(-tokenBucketKeep).Unix() / tokenBucketSec // older buckets only feed all-time totals
	for b := range st.Buckets {
		if b < cut {
			delete(st.Buckets, b)
		}
	}
	st.ComputedAt = now
	return st
}

// stale reports whether any file has bytes not yet ingested (or is new).
func (st *tokenState) stale(files []string) bool {
	for _, p := range files {
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		fs := st.Files[p]
		if fs == nil || info.Size() != fs.Offset {
			return true
		}
	}
	return false
}

func (st *tokenState) clone() *tokenState {
	raw, _ := json.Marshal(st)
	c := newTokenState()
	_ = json.Unmarshal(raw, c)
	return c
}

// ── manager: storage + background refresh ───────────────────────────────────

type tokenManager struct {
	dir     string
	sem     chan struct{}
	mu      sync.Mutex
	states  map[string]*tokenState
	running map[string]bool
	errs    map[string]string
}

var (
	tokenMgrOnce sync.Once
	tokenMgr     *tokenManager
)

func getTokenManager(d Deps) *tokenManager {
	tokenMgrOnce.Do(func() {
		dataDir := d.Env.DataDir
		if dataDir == "" {
			dataDir = "data"
		}
		tokenMgr = &tokenManager{
			dir:     filepath.Join(dataDir, "token-usage"),
			sem:     make(chan struct{}, tokenWorkers),
			states:  map[string]*tokenState{},
			running: map[string]bool{},
			errs:    map[string]string{},
		}
	})
	return tokenMgr
}

func (m *tokenManager) path(sid string) string { return filepath.Join(m.dir, sid+".json") }

// get returns the stored state (memory, else disk) or nil. Caller holds m.mu.
func (m *tokenManager) getLocked(sid string) *tokenState {
	if st := m.states[sid]; st != nil {
		return st
	}
	raw, err := os.ReadFile(m.path(sid))
	if err != nil {
		return nil
	}
	st := newTokenState()
	if json.Unmarshal(raw, st) != nil || st.Version != tokenStateVersion {
		return nil
	}
	m.states[sid] = st
	return st
}

// trigger starts a background refresh unless one is already running for sid.
// Caller holds m.mu.
func (m *tokenManager) triggerLocked(sid string, base *tokenState, files []string) {
	if m.running[sid] {
		return
	}
	m.running[sid] = true
	delete(m.errs, sid)
	var work *tokenState
	if base != nil {
		work = base.clone() // readers keep using base until the swap below
	} else {
		work = newTokenState()
	}
	go func() {
		m.sem <- struct{}{}
		start := time.Now()
		next := work.refresh(files, time.Now())
		<-m.sem
		err := m.save(sid, next)
		m.mu.Lock()
		m.states[sid] = next
		delete(m.running, sid)
		if err != nil {
			m.errs[sid] = err.Error()
		}
		m.mu.Unlock()
		slog.Debug("token usage refreshed", "session", sid, "files", len(files), "took", time.Since(start))
	}()
}

func (m *tokenManager) save(sid string, st *tokenState) error {
	if err := os.MkdirAll(m.dir, 0o755); err != nil {
		return err
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := m.path(sid) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, m.path(sid))
}

// ── HTTP ─────────────────────────────────────────────────────────────────────

type tokenDay struct {
	Date string `json:"date"` // YYYY-MM-DD in the caller's zone
	tokenTotals
	Models []tokenModel `json:"models"`
}

type tokenModel struct {
	Model string `json:"model"`
	tokenTotals
}

type tokenUsageResp struct {
	// "computing": nothing stored yet, first pass running in the background.
	// "refreshing": stored numbers shown; new transcript bytes being ingested.
	// "ready": stored numbers are current.
	Status     string       `json:"status"`
	ComputedAt *time.Time   `json:"computed_at"`
	Error      string       `json:"error,omitempty"`
	Total      tokenTotals  `json:"total"`
	Week       tokenTotals  `json:"week"`
	WeekModels []tokenModel `json:"week_models"`
	Days       []tokenDay   `json:"days"` // 7 entries, oldest → today
	Models     []tokenModel `json:"models"`
	FirstAt    *time.Time   `json:"first_at"`
	LastAt     *time.Time   `json:"last_at"`
	Files      int          `json:"files"`     // transcripts covered
	Subagents  int          `json:"subagents"` // of which subagent transcripts
}

// tokenFiles lists the session's main transcript and its subagent transcripts.
func tokenFiles(d Deps, w http.ResponseWriter, r *http.Request) (sid string, files []string, subagents int, ok bool) {
	s := resolveOwned(d, w, r)
	if s == nil {
		return "", nil, 0, false
	}
	jsonlPath, siblingDir, _, _, found := resolveTranscriptRoots(d, s)
	if found {
		files = append(files, jsonlPath)
		if siblingDir != "" {
			m, _ := filepath.Glob(filepath.Join(siblingDir, "subagents", "*.jsonl"))
			sort.Strings(m)
			files = append(files, m...)
			subagents = len(m)
		}
	}
	return s.ID, files, subagents, true
}

func sessionTokenUsage(d Deps, w http.ResponseWriter, r *http.Request) {
	sid, files, subagents, ok := tokenFiles(d, w, r)
	if !ok {
		return
	}
	offsetMin, _ := strconv.Atoi(r.URL.Query().Get("tz_offset"))
	if offsetMin < -14*60 || offsetMin > 14*60 {
		offsetMin = 0
	}
	loc := time.FixedZone("client", offsetMin*60)

	m := getTokenManager(d)
	m.mu.Lock()
	st := m.getLocked(sid)
	status := "ready"
	switch {
	case st == nil && len(files) == 0:
		// no transcript yet: nothing to compute
	case st == nil:
		status = "computing"
		m.triggerLocked(sid, nil, files)
	case m.running[sid]:
		status = "refreshing"
	case st.stale(files):
		status = "refreshing"
		m.triggerLocked(sid, st, files)
	}
	errMsg := m.errs[sid]
	var resp tokenUsageResp
	if st != nil {
		resp = summarizeTokenState(st, time.Now(), loc)
		ca := st.ComputedAt
		resp.ComputedAt = &ca
	} else {
		resp = summarizeTokenState(newTokenState(), time.Now(), loc)
	}
	m.mu.Unlock()

	resp.Status = status
	resp.Error = errMsg
	resp.Files = len(files)
	resp.Subagents = subagents
	writeJSON(w, http.StatusOK, resp)
}

// summarizeTokenState renders st for a client in loc. Caller must keep st
// unmodified for the duration (it is swapped, never mutated, once stored).
func summarizeTokenState(st *tokenState, now time.Time, loc *time.Location) tokenUsageResp {
	resp := tokenUsageResp{Total: st.Total, Days: make([]tokenDay, 7), FirstAt: st.FirstAt, LastAt: st.LastAt}
	today := now.In(loc)
	todayStart := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, loc)
	dates := map[string]int{}
	for i := range resp.Days {
		resp.Days[i].Date = todayStart.AddDate(0, 0, i-6).Format("2006-01-02")
		dates[resp.Days[i].Date] = i
	}
	dayModels := make([]map[string]*tokenTotals, 7)
	weekModels := map[string]*tokenTotals{}
	for b, byModel := range st.Buckets {
		i, ok := dates[time.Unix(b*tokenBucketSec, 0).In(loc).Format("2006-01-02")]
		if !ok {
			continue
		}
		if dayModels[i] == nil {
			dayModels[i] = map[string]*tokenTotals{}
		}
		for name, t := range byModel {
			resp.Days[i].merge(t)
			resp.Week.merge(t)
			for _, acc := range []map[string]*tokenTotals{dayModels[i], weekModels} {
				if acc[name] == nil {
					acc[name] = &tokenTotals{}
				}
				acc[name].merge(t)
			}
		}
	}
	for i := range resp.Days {
		resp.Days[i].Models = sortedTokenModels(dayModels[i])
	}
	resp.WeekModels = sortedTokenModels(weekModels)
	resp.Models = sortedTokenModels(st.Models)
	return resp
}

// sortedTokenModels flattens a model → totals map, largest first, dropping
// models whose counts netted to zero.
func sortedTokenModels(m map[string]*tokenTotals) []tokenModel {
	out := []tokenModel{}
	for name, t := range m {
		if t.Messages > 0 {
			out = append(out, tokenModel{Model: name, tokenTotals: *t})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Total > out[j].Total })
	return out
}
