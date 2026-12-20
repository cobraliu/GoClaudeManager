package api

// Media viewer: show an image/video by path — typically a file a session
// wrote to /tmp, outside its cwd (which the FILES tree can't reach).
//
//   GET /{id}/media-view/info?path=   JSON: a media file, or a directory's
//                                     media files + subdirs (RequireUser)
//   GET /{id}/media-view/raw?path=&token=   streams the file (<img>/<video>
//                                     can't send Authorization → query token)
//
// Paths: absolute, or relative to the session cwd. Allowed roots are the
// session cwd and the system temp dirs (/tmp, /var/tmp, $TMPDIR); admins may
// read anywhere. Served: common image/video types, and text files (known
// text extensions, or an unknown extension whose first bytes have no NUL) —
// text always as text/plain so HTML/SVG-as-text never renders.

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/loki/goclaudemanager/internal/auth"
	"github.com/loki/goclaudemanager/internal/fsutil"
	"github.com/loki/goclaudemanager/internal/model"
)

// Extension → Content-Type (explicit: minimal containers lack mime.types).
var mediaViewTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".webp": "image/webp", ".bmp": "image/bmp", ".avif": "image/avif", ".svg": "image/svg+xml",
	".ico": "image/x-icon",
	".mp4": "video/mp4", ".m4v": "video/mp4", ".webm": "video/webm", ".mov": "video/quicktime",
	".ogv": "video/ogg",
}

const (
	mediaViewMaxEntries = 1000
	mediaViewMaxSniffs  = 300 // per directory listing: unknown-extension files content-checked
	mediaViewTextCT     = "text/plain; charset=utf-8"
)

var mediaViewTextExts = map[string]bool{}

func init() {
	for _, e := range strings.Fields(`txt text md markdown rst log out err json jsonl ndjson yaml yml toml ini cfg conf
		properties env csv tsv xml html htm css scss less js mjs cjs ts tsx jsx vue svelte py rb go rs java kt kts
		scala swift c h cc cpp cxx hpp m mm cs php pl lua r sh bash zsh fish ps1 bat sql graphql proto diff patch
		tex bib srt vtt lock mod sum gradle cmake mk dockerfile gitignore editorconfig`) {
		mediaViewTextExts["."+e] = true
	}
}

// mediaViewKind classifies by name only: "image" | "video" | "text" | "".
func mediaViewKind(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if ct, ok := mediaViewTypes[ext]; ok {
		return strings.SplitN(ct, "/", 2)[0]
	}
	if mediaViewTextExts[ext] {
		return "text"
	}
	return ""
}

// mediaViewSniffText reports whether a file with an unrecognised extension
// looks like text: not a known binary type, and no NUL in its first 4KB.
func mediaViewSniffText(p string) bool {
	if _, bin := shareBinaryExts[strings.ToLower(filepath.Ext(p))]; bin {
		return false
	}
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 4096)
	n, _ := io.ReadFull(f, buf)
	return looksTextual(buf[:n])
}

// mediaViewFileKind: name first, content sniff as fallback (regular files only).
func mediaViewFileKind(p string, info os.FileInfo) string {
	if k := mediaViewKind(p); k != "" {
		return k
	}
	if info.Mode().IsRegular() && mediaViewSniffText(p) {
		return "text"
	}
	return ""
}

func mediaViewRoots(cwd string) []string {
	roots := []string{cwd, "/tmp", "/var/tmp", os.TempDir()}
	if runtime.GOOS == "darwin" {
		roots = append(roots, "/private/tmp", "/private/var/folders")
	}
	out := make([]string, 0, len(roots)*2)
	for _, r := range roots {
		if r == "" {
			continue
		}
		out = append(out, filepath.Clean(r))
		if real, err := filepath.EvalSymlinks(r); err == nil {
			out = append(out, real)
		}
	}
	return out
}

func underRoot(p string, roots []string) bool {
	for _, r := range roots {
		if p == r || strings.HasPrefix(p, r+string(os.PathSeparator)) || r == "/" {
			return true
		}
	}
	return false
}

func isAdminIdentity(who *auth.Identity) bool {
	return who != nil && (who.IsAdmin || who.Role == model.RoleAdmin)
}

// mediaViewResolve turns the ?path= into an allowed absolute path (symlinks
// resolved, so a link in /tmp can't point elsewhere). Writes the error itself.
func mediaViewResolve(w http.ResponseWriter, sess *model.Session, who *auth.Identity, raw string) (string, os.FileInfo, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		writeErr(w, http.StatusUnprocessableEntity, "path required")
		return "", nil, false
	}
	if strings.HasPrefix(raw, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			raw = filepath.Join(home, raw[2:])
		}
	}
	p := raw
	if !filepath.IsAbs(p) {
		p = filepath.Join(sess.Cwd, p)
	}
	p = filepath.Clean(p)
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not found: "+p)
		return "", nil, false
	}
	if !isAdminIdentity(who) {
		roots := mediaViewRoots(sess.Cwd)
		if !underRoot(p, roots) || !underRoot(real, roots) {
			writeErr(w, http.StatusForbidden, "only the session directory and temp directories (/tmp, /var/tmp) can be viewed")
			return "", nil, false
		}
	}
	info, err := os.Stat(real)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not found: "+p)
		return "", nil, false
	}
	return p, info, true
}

type mediaViewEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Kind  string `json:"kind"` // dir | image | video | text
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"`
}

type mediaViewInfo struct {
	Path      string           `json:"path"` // absolute, cleaned
	Kind      string           `json:"kind"` // dir | image | video | text
	Size      int64            `json:"size,omitempty"`
	Mtime     int64            `json:"mtime"`
	Entries   []mediaViewEntry `json:"entries,omitempty"`   // dir only: subdirs + media, newest first
	Truncated bool             `json:"truncated,omitempty"` // dir had more than mediaViewMaxEntries
	Skipped   int              `json:"skipped,omitempty"`   // non-media files not listed
}

func mediaViewInfoHandler(d Deps, w http.ResponseWriter, r *http.Request) {
	s := resolveOwned(d, w, r)
	if s == nil {
		return
	}
	p, info, ok := mediaViewResolve(w, s, auth.FromContext(r.Context()), r.URL.Query().Get("path"))
	if !ok {
		return
	}
	if !info.IsDir() {
		kind := mediaViewFileKind(p, info)
		if kind == "" {
			writeErr(w, http.StatusUnsupportedMediaType, "not a supported image/video/text file")
			return
		}
		writeJSON(w, http.StatusOK, mediaViewInfo{Path: p, Kind: kind, Size: info.Size(), Mtime: info.ModTime().Unix()})
		return
	}
	des, err := os.ReadDir(p)
	if err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	out := mediaViewInfo{Path: p, Kind: "dir", Mtime: info.ModTime().Unix(), Entries: []mediaViewEntry{}}
	sniffs := 0
	for _, de := range des {
		kind := "dir"
		if !de.IsDir() {
			if kind = mediaViewKind(de.Name()); kind == "" {
				full := filepath.Join(p, de.Name())
				st, err := os.Stat(full) // follows symlinks: a link to a dir is a dir
				switch {
				case err != nil:
				case st.IsDir():
					kind = "dir"
				case st.Mode().IsRegular() && sniffs < mediaViewMaxSniffs:
					sniffs++
					if mediaViewSniffText(full) {
						kind = "text"
					}
				}
				if kind == "" {
					out.Skipped++
					continue
				}
			}
		}
		fi, err := de.Info()
		if err != nil {
			continue
		}
		out.Entries = append(out.Entries, mediaViewEntry{
			Name: de.Name(), Path: filepath.Join(p, de.Name()), Kind: kind,
			Size: fi.Size(), Mtime: fi.ModTime().Unix(),
		})
	}
	// Media newest first (what a session just wrote), then dirs newest first.
	sort.SliceStable(out.Entries, func(i, j int) bool {
		a, b := out.Entries[i], out.Entries[j]
		if (a.Kind == "dir") != (b.Kind == "dir") {
			return b.Kind == "dir"
		}
		return a.Mtime > b.Mtime
	})
	if len(out.Entries) > mediaViewMaxEntries {
		out.Entries, out.Truncated = out.Entries[:mediaViewMaxEntries], true
	}
	writeJSON(w, http.StatusOK, out)
}

func mediaViewRawHandler(d Deps, w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	who, err := d.Auth.VerifyToken(token)
	if token == "" || err != nil || who == nil || who.Username == "" {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	sess, serr := d.Store.GetSession(chi.URLParam(r, "id"))
	if serr != nil {
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	if sess == nil || (sess.OwnerID != who.Username && !isAdminReadRequest(who, r)) {
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	p, info, ok := mediaViewResolve(w, sess, who, r.URL.Query().Get("path"))
	if !ok {
		return
	}
	if info.IsDir() {
		writeErr(w, http.StatusUnsupportedMediaType, "is a directory")
		return
	}
	ct := mediaViewTextCT
	switch mediaViewFileKind(p, info) {
	case "image", "video":
		ct = mediaViewTypes[strings.ToLower(filepath.Ext(p))]
	case "text":
	default:
		writeErr(w, http.StatusUnsupportedMediaType, "not a supported image/video/text file")
		return
	}
	if info.Size() > filesMediaMaxSize {
		writeErr(w, http.StatusRequestEntityTooLarge, "file too large")
		return
	}
	f, err := os.Open(p)
	if err != nil {
		writeErr(w, http.StatusNotFound, "file not found")
		return
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("X-Content-Type-Options", "nosniff")
	// SVG opened directly in a tab must not run script on our origin.
	h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'; media-src 'self'; sandbox")
	h.Set("Cache-Control", "private, no-cache")
	if r.URL.Query().Get("download") == "1" {
		h.Set("Content-Disposition", attachmentDisposition(filepath.Base(p)))
	}
	http.ServeContent(w, r, filepath.Base(p), info.ModTime(), f)
}

// mediaViewFileHandler: GET /{id}/media-view/file?path= — a text file as the
// FileData JSON the FILES pane's viewers render (syntax highlight, markdown…).
// Read cap: the admin's byte limit in bytes mode, else 16MB like remote files.
func mediaViewFileHandler(d Deps, w http.ResponseWriter, r *http.Request) {
	s := resolveOwned(d, w, r)
	if s == nil {
		return
	}
	p, info, ok := mediaViewResolve(w, s, auth.FromContext(r.Context()), r.URL.Query().Get("path"))
	if !ok {
		return
	}
	if info.IsDir() || mediaViewFileKind(p, info) != "text" {
		writeErr(w, http.StatusUnsupportedMediaType, "not a text file")
		return
	}
	readCap := int64(remoteReadCap)
	if d.Cfg.FileViewerMode() == fsutil.FileViewerModeBytes {
		if mb := int64(d.Cfg.FileViewerMaxBytes()); mb > 0 && mb < readCap {
			readCap = mb
		}
	}
	f, err := os.Open(p)
	if err != nil {
		writeErr(w, http.StatusNotFound, "file not found")
		return
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, readCap))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, fileViewResponse(d, p, raw, info.Size(), info.ModTime().Unix(), info.Size() > int64(len(raw))))
}
