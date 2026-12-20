package api

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/loki/goclaudemanager/internal/model"
)

func TestGitBaseResolve(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	tmp, _ := filepath.EvalSymlinks(t.TempDir())
	cwd := filepath.Join(tmp, "ws")
	repo := filepath.Join(cwd, "proj")
	other := filepath.Join(tmp, "elsewhere")
	for _, d := range []string{filepath.Join(repo, "src"), filepath.Join(cwd, "plain"), other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{repo, other} {
		if out, err := exec.Command("git", "init", "-q", d).CombinedOutput(); err != nil {
			t.Fatalf("git init: %v %s", err, out)
		}
	}
	if err := os.Symlink(other, filepath.Join(cwd, "escape")); err != nil {
		t.Fatal(err)
	}
	s := &model.Session{Cwd: cwd}
	ok := map[string]string{
		"":                         cwd,
		".":                        cwd,
		"proj":                     repo,
		"proj/src":                 repo, // normalised to the work-tree root
		filepath.Join(repo, "src"): repo,
	}
	for raw, want := range ok {
		got, err := gitBaseResolve(context.Background(), s, raw)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{"plain", "missing", "..", other, "escape", "../elsewhere"} {
		if got, err := gitBaseResolve(context.Background(), s, raw); err == nil {
			t.Errorf("%q: accepted as %q", raw, got)
		}
	}
}
