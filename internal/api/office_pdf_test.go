package api

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneOfficePdfCache(t *testing.T) {
	dir := t.TempDir()
	mk := func(name string, age time.Duration) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		mt := time.Now().Add(-age)
		_ = os.Chtimes(p, mt, mt)
		return p
	}
	fresh := mk("a-1.pdf", time.Hour)
	old := mk("b-1.pdf", officePdfCacheKeep+time.Hour)
	tmpOld := mk("c-1.pdf.tmp", 2*time.Hour)
	tmpNew := mk("d-1.pdf.tmp", time.Minute)
	pruneOfficePdfCache(dir)
	for p, want := range map[string]bool{fresh: true, old: false, tmpOld: false, tmpNew: true} {
		_, err := os.Stat(p)
		if (err == nil) != want {
			t.Errorf("%s: exists=%v want %v", filepath.Base(p), err == nil, want)
		}
	}
}

func TestOfficePdfKeySharesSourcePrefix(t *testing.T) {
	now := time.Now()
	a := officePdfKey([]string{"local", "/x/a.pptx"}, 10, now)
	b := officePdfKey([]string{"local", "/x/a.pptx"}, 11, now)
	c := officePdfKey([]string{"local", "/x/c.pptx"}, 10, now)
	if a == b || a[:16] != b[:16] || a[:16] == c[:16] {
		t.Fatalf("keys: %s %s %s", a, b, c)
	}
}
