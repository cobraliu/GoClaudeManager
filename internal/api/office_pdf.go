package api

// Presentation preview: .ppt/.pptx/.odp/... have no usable in-browser
// renderer, so the server converts them to PDF with LibreOffice (soffice
// --headless) and the frontend shows the result in its PDF viewer. Converted
// files are cached on disk keyed by (source identity, size, mtime), so a file
// is converted once and re-opening it is instant; an edited file gets a new key.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/loki/goclaudemanager/internal/httpgz"
	"github.com/loki/goclaudemanager/internal/remotefs"
)

const (
	officePdfMaxSize   = 200 << 20 // source size bound
	officePdfTimeout   = 3 * time.Minute
	officePdfCacheKeep = 7 * 24 * time.Hour // drop conversions not viewed for this long
	officePdfCacheMax  = 1 << 30            // and keep the whole cache under this size
	officePdfPruneTick = 6 * time.Hour
)

// officePdfExts are the formats converted for preview (presentations).
var officePdfExts = map[string]bool{
	".ppt": true, ".pptx": true, ".pptm": true, ".pps": true, ".ppsx": true, ".odp": true,
}

func isOfficePdfName(name string) bool { return officePdfExts[strings.ToLower(filepath.Ext(name))] }

var (
	officePdfGroup   singleflight.Group
	officePdfSem     = make(chan struct{}, 2) // soffice is heavy: at most 2 at once
	officePdfJanitor sync.Once
)

func officePdfCacheDir() string {
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "goclaudemanager", "office-pdf")
}

func shortHash(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:8])
}

// officePdfKey = "<source id>-<version id>": the source id names the file
// (local path, or host+path), the version id its size+mtime. Sharing the
// prefix lets a new conversion delete the superseded versions of that file.
func officePdfKey(src []string, size int64, mtime time.Time) string {
	return shortHash(src...) + "-" + shortHash(fmt.Sprint(size), fmt.Sprint(mtime.UnixNano()))
}

// officeToPDF returns the cached PDF for key, converting on a miss. fetch
// writes the source document into the given file (local copy or SFTP stream).
// Concurrent requests for the same key share one conversion.
func officeToPDF(key, srcName string, fetch func(dst *os.File) error) (string, error) {
	dir := officePdfCacheDir()
	out := filepath.Join(dir, key+".pdf")
	if _, err := os.Stat(out); err == nil {
		now := time.Now()
		_ = os.Chtimes(out, now, now) // keep recently viewed files out of pruning
		return out, nil
	}
	_, err, _ := officePdfGroup.Do(key, func() (any, error) {
		if _, err := os.Stat(out); err == nil {
			return nil, nil
		}
		soffice, err := exec.LookPath("soffice")
		if err != nil {
			return nil, errors.New("LibreOffice (soffice) is not installed on the server")
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		officePdfSem <- struct{}{}
		defer func() { <-officePdfSem }()

		work, err := os.MkdirTemp("", "gocm-office-*")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(work)
		// Keep the original extension: soffice picks the import filter from it.
		src, err := os.Create(filepath.Join(work, "src"+strings.ToLower(filepath.Ext(srcName))))
		if err != nil {
			return nil, err
		}
		if err := fetch(src); err != nil {
			src.Close()
			return nil, err
		}
		src.Close()

		ctx, cancel := context.WithTimeout(context.Background(), officePdfTimeout)
		defer cancel()
		// A private profile dir per run: soffice refuses to start a second
		// instance against a profile that is already in use.
		cmd := exec.CommandContext(ctx, soffice,
			"-env:UserInstallation=file://"+filepath.Join(work, "profile"),
			"--headless", "--norestore", "--nologo", "--nolockcheck",
			"--convert-to", "pdf", "--outdir", work, src.Name())
		cmd.Env = append(os.Environ(), "HOME="+work)
		outb, err := cmd.CombinedOutput()
		produced := strings.TrimSuffix(src.Name(), filepath.Ext(src.Name())) + ".pdf"
		if _, serr := os.Stat(produced); serr != nil {
			if ctx.Err() != nil {
				return nil, errors.New("conversion timed out")
			}
			msg := strings.TrimSpace(string(outb))
			if len(msg) > 300 {
				msg = msg[:300]
			}
			if err == nil {
				err = errors.New("no output")
			}
			return nil, fmt.Errorf("conversion failed: %v %s", err, msg)
		}
		tmp := out + ".tmp"
		if err := copyFile(produced, tmp); err != nil {
			return nil, err
		}
		if err := os.Rename(tmp, out); err != nil {
			return nil, err
		}
		// The file was edited: older versions of it will never be asked for again.
		if i := strings.IndexByte(key, '-'); i > 0 {
			olds, _ := filepath.Glob(filepath.Join(dir, key[:i]+"-*.pdf"))
			for _, o := range olds {
				if o != out {
					_ = os.Remove(o)
				}
			}
		}
		return nil, nil
	})
	if err != nil {
		return "", err
	}
	return out, nil
}

// startOfficePdfJanitor prunes the conversion cache at startup and then every
// officePdfPruneTick, for the life of the process.
func startOfficePdfJanitor() {
	officePdfJanitor.Do(func() {
		go func() {
			for {
				pruneOfficePdfCache(officePdfCacheDir())
				time.Sleep(officePdfPruneTick)
			}
		}()
	})
}

// pruneOfficePdfCache removes conversions not viewed for officePdfCacheKeep
// (a view touches the file's mtime), then the least recently viewed ones
// while the cache exceeds officePdfCacheMax. It also sweeps leftovers of
// conversions interrupted by a crash (*.tmp, gocm-office-* work dirs).
func pruneOfficePdfCache(dir string) {
	now := time.Now()
	if work, _ := filepath.Glob(filepath.Join(os.TempDir(), "gocm-office-*")); len(work) > 0 {
		for _, w := range work {
			if fi, err := os.Stat(w); err == nil && now.Sub(fi.ModTime()) > officePdfTimeout+time.Hour {
				_ = os.RemoveAll(w)
			}
		}
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type f struct {
		path string
		size int64
		mt   time.Time
	}
	var keep []f
	var total int64
	for _, e := range ents {
		fi, err := e.Info()
		if err != nil || fi.IsDir() {
			continue
		}
		p := filepath.Join(dir, e.Name())
		stale := now.Sub(fi.ModTime()) > officePdfCacheKeep
		if strings.HasSuffix(e.Name(), ".tmp") {
			stale = now.Sub(fi.ModTime()) > time.Hour
		}
		if stale {
			_ = os.Remove(p)
			continue
		}
		keep = append(keep, f{p, fi.Size(), fi.ModTime()})
		total += fi.Size()
	}
	if total <= officePdfCacheMax {
		return
	}
	sort.Slice(keep, func(a, b int) bool { return keep[a].mt.Before(keep[b].mt) })
	for _, k := range keep {
		if total <= officePdfCacheMax {
			break
		}
		if os.Remove(k.path) == nil {
			total -= k.size
		}
	}
}

// The URL doesn't change when the source is edited, so the browser must
// revalidate every time (no-cache); the ETag is the cache key, which already
// encodes the source's size+mtime, so an unchanged file gets a cheap 304.
func serveOfficePdf(w http.ResponseWriter, r *http.Request, pdf, srcName, key string) {
	f, err := os.Open(pdf)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "converted file missing")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", `"`+key+`"`)
	name := strings.TrimSuffix(srcName, filepath.Ext(srcName)) + ".pdf"
	if st, err := f.Stat(); err == nil && httpgz.Serve(w, r, f, st.Size(), time.Time{}, w.Header().Get("ETag")) {
		return
	}
	http.ServeContent(w, r, name, time.Time{}, f)
}

// GET /api/sessions/{id}/fs/office-pdf?path= — a presentation in the session
// cwd, rendered to PDF.
func fsOfficePdf(d Deps, w http.ResponseWriter, r *http.Request) {
	s := resolveOwned(d, w, r)
	if s == nil {
		return
	}
	rel := r.URL.Query().Get("path")
	if !isOfficePdfName(rel) {
		writeErr(w, http.StatusBadRequest, "unsupported file type")
		return
	}
	target, ok := filesResolve(w, s.Cwd, rel)
	if !ok {
		return
	}
	info, err := os.Stat(target)
	if err != nil || info.IsDir() {
		writeErr(w, http.StatusNotFound, "file not found")
		return
	}
	if info.Size() > officePdfMaxSize {
		writeErr(w, http.StatusRequestEntityTooLarge, "file too large to preview")
		return
	}
	key := officePdfKey([]string{"local", target}, info.Size(), info.ModTime())
	pdf, err := officeToPDF(key, target, func(dst *os.File) error {
		in, err := os.Open(target)
		if err != nil {
			return err
		}
		defer in.Close()
		_, err = io.Copy(dst, in)
		return err
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	serveOfficePdf(w, r, pdf, target, key)
}

// GET /api/remote/office-pdf?host=&path=<absolute> — same, for a file on a
// remote host (streamed over the SFTP connection, then converted locally).
func remoteOfficePdf(w http.ResponseWriter, r *http.Request) {
	host, ok := remoteHostParam(w, r)
	if !ok {
		return
	}
	p := r.URL.Query().Get("path")
	if !strings.HasPrefix(p, "/") || !isOfficePdfName(p) {
		writeErr(w, http.StatusBadRequest, "unsupported path")
		return
	}
	p = path.Clean(p)
	st, err := getRemotePool().OpenStream(host, p)
	if err != nil {
		if err == remotefs.ErrIsDir {
			writeErr(w, http.StatusBadRequest, "Not a file")
			return
		}
		remoteErr(w, err)
		return
	}
	defer st.Close()
	if st.Info.Size() > officePdfMaxSize {
		writeErr(w, http.StatusRequestEntityTooLarge, "file too large to preview")
		return
	}
	key := officePdfKey([]string{"remote", host, p}, st.Info.Size(), st.Info.ModTime())
	pdf, err := officeToPDF(key, p, func(dst *os.File) error {
		_, err := io.Copy(dst, st)
		return err
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	serveOfficePdf(w, r, pdf, p, key)
}
