package api

// Git base path: the git views (FILES "Git" menu, Git panel, commit list) run
// in the session cwd by default. A session whose cwd holds several repos — or
// whose repo sits in a subdirectory — picks one with ?base=<dir>, a directory
// at or under the session cwd (relative = cwd-relative). The base is resolved
// to its work-tree root when that root is still inside cwd.
//
//   GET /{id}/git/repos   repos found under cwd (for the picker)

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/loki/goclaudemanager/internal/model"
)

func pathWithin(p, root string) bool {
	return p == root || strings.HasPrefix(p, strings.TrimSuffix(root, string(filepath.Separator))+string(filepath.Separator))
}

// gitBaseResolve validates raw against the session cwd and returns the
// directory git should run in.
func gitBaseResolve(ctx context.Context, s *model.Session, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "." {
		return s.Cwd, nil
	}
	p := raw
	if !filepath.IsAbs(p) {
		p = filepath.Join(s.Cwd, p)
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(p))
	if err != nil {
		return "", errors.New("git base path not found: " + raw)
	}
	cwd := realpath(s.Cwd)
	if !pathWithin(real, cwd) {
		return "", errors.New("git base path must be inside the session directory: " + raw)
	}
	if st, err := os.Stat(real); err != nil || !st.IsDir() {
		return "", errors.New("git base path is not a directory: " + raw)
	}
	out, err := exec.CommandContext(ctx, "git", "-C", real, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", errors.New("not a git repository: " + raw)
	}
	if top := realpath(strings.TrimSpace(string(out))); pathWithin(top, cwd) {
		return top, nil
	}
	return real, nil // cwd itself is inside a larger repo: stay at the chosen dir
}

// resolveGitSession is resolveOwned for the /git/* routes: the returned copy's
// Cwd is the chosen git base (the store hands out a fresh struct per call, and
// git handlers never write the session back).
func resolveGitSession(d Deps, w http.ResponseWriter, r *http.Request) *model.Session {
	s := resolveOwned(d, w, r)
	if s == nil {
		return nil
	}
	if raw := r.URL.Query().Get("base"); raw != "" {
		base, err := gitBaseResolve(r.Context(), s, raw)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return nil
		}
		cp := *s
		cp.Cwd = base
		return &cp
	}
	return s
}

const (
	gitReposMaxDepth = 4
	gitReposMax      = 200
)

var gitReposSkipDirs = map[string]bool{
	"node_modules": true, "vendor": true, "dist": true, "build": true, "target": true,
	"__pycache__": true, ".venv": true, "venv": true, ".cache": true, ".next": true,
}

// gitReposHandler lists git work trees at or under the session cwd
// (relative paths, "." = cwd itself), breadth-limited for big trees.
func gitReposHandler(d Deps, w http.ResponseWriter, r *http.Request) {
	s := resolveOwned(d, w, r)
	if s == nil {
		return
	}
	root := s.Cwd
	repos := []string{}
	truncated := false
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if truncated {
			return
		}
		des, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, de := range des {
			if de.Name() == ".git" { // dir (repo) or file (linked worktree / submodule)
				rel, _ := filepath.Rel(root, dir)
				if len(repos) >= gitReposMax {
					truncated = true
					return
				}
				repos = append(repos, rel)
				break
			}
		}
		if depth >= gitReposMaxDepth {
			return
		}
		for _, de := range des {
			n := de.Name()
			if !de.IsDir() || strings.HasPrefix(n, ".") || gitReposSkipDirs[n] {
				continue
			}
			walk(filepath.Join(dir, n), depth+1)
		}
	}
	walk(root, 0)
	sort.Strings(repos) // "." sorts first
	// Is cwd itself inside a repo (cwd below a work-tree root)?
	inRepo := false
	if len(repos) == 0 || repos[0] != "." {
		inRepo = exec.CommandContext(r.Context(), "git", "-C", root, "rev-parse", "--is-inside-work-tree").Run() == nil
	}
	writeJSON(w, http.StatusOK, map[string]any{"cwd": root, "repos": repos, "cwd_in_repo": inRepo, "truncated": truncated})
}
