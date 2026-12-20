package api

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/loki/goclaudemanager/internal/auth"
	"github.com/loki/goclaudemanager/internal/model"
)

func TestMediaViewResolve(t *testing.T) {
	cwd := t.TempDir()                               // under the system temp dir → allowed anyway; use a non-temp root below
	outside, err := os.MkdirTemp(".", "mv-outside-") // inside the package dir: not cwd, not temp
	if err != nil {
		t.Fatal(err)
	}
	outside, _ = filepath.Abs(outside)
	defer os.RemoveAll(outside)
	if underRoot(outside, mediaViewRoots(cwd)) {
		t.Skip("package dir lies under a temp root; cannot test the outside case here")
	}
	write := func(p string) {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(cwd, "a.png"))
	write(filepath.Join(outside, "secret.png"))
	if err := os.Symlink(filepath.Join(outside, "secret.png"), filepath.Join(cwd, "link.png")); err != nil {
		t.Fatal(err)
	}

	sess := &model.Session{Cwd: cwd}
	user := &auth.Identity{Username: "u", Role: "user"}
	admin := &auth.Identity{Username: "root", Role: "admin", IsAdmin: true}
	cases := []struct {
		who  *auth.Identity
		path string
		code int // 0 = ok
	}{
		{user, "a.png", 0},
		{user, filepath.Join(cwd, "a.png"), 0},
		{user, filepath.Join(outside, "secret.png"), 403},
		{user, "link.png", 403}, // symlink escaping the allowed roots
		{user, "../../../../../../etc/hostname", 403},
		{user, "missing.png", 404},
		{user, "", 422},
		{admin, filepath.Join(outside, "secret.png"), 0},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		_, _, ok := mediaViewResolve(w, sess, c.who, c.path)
		if c.code == 0 && !ok {
			t.Errorf("%s as %s: rejected %d %s", c.path, c.who.Username, w.Code, w.Body.String())
		}
		if c.code != 0 && (ok || w.Code != c.code) {
			t.Errorf("%s as %s: ok=%v code=%d want %d", c.path, c.who.Username, ok, w.Code, c.code)
		}
	}
}

func TestMediaViewKind(t *testing.T) {
	for name, want := range map[string]string{"a.PNG": "image", "b.jpeg": "image", "c.webm": "video", "d.mov": "video", "e.txt": "text", "f.html": "text", "x.JSONL": "text", "g": "", "h.bin": ""} {
		if got := mediaViewKind(name); got != want {
			t.Errorf("%s: %q want %q", name, got, want)
		}
	}
}

func TestMediaViewTextSniff(t *testing.T) {
	dir := t.TempDir()
	files := map[string][]byte{
		"Makefile":   []byte("all:\n\tgo build\n"),
		"run.weird":  []byte("plain words, 中文\n"),
		"blob.weird": {0x7f, 'E', 'L', 'F', 0, 0, 1},
		"pic.png":    {0x89, 'P', 'N', 'G'},
		"arc.zip":    []byte("PK no nul but known binary"),
	}
	for n, b := range files {
		if err := os.WriteFile(filepath.Join(dir, n), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]string{"Makefile": "text", "run.weird": "text", "blob.weird": "", "pic.png": "image", "arc.zip": ""}
	for n, k := range want {
		st, _ := os.Stat(filepath.Join(dir, n))
		if got := mediaViewFileKind(filepath.Join(dir, n), st); got != k {
			t.Errorf("%s: %q want %q", n, got, k)
		}
	}
}
