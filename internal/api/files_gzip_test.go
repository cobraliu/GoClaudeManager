package api

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func serveForTest(t *testing.T, path string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	serveFileContent(rec, req, path, info, false)
	return rec
}

func TestServeFileContentGzip(t *testing.T) {
	dir := t.TempDir()
	compressible := filepath.Join(dir, "a.xlsx")
	want := bytes.Repeat([]byte("<row><c r=\"A1\"><v>12345</v></c></row>\n"), 20000) // ~760KB
	if err := os.WriteFile(compressible, want, 0o644); err != nil {
		t.Fatal(err)
	}
	random := filepath.Join(dir, "b.bin")
	rnd := make([]byte, 512<<10)
	_, _ = rand.Read(rnd)
	if err := os.WriteFile(random, rnd, 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("compressible gets gzip and round-trips", func(t *testing.T) {
		rec := serveForTest(t, compressible, map[string]string{"Accept-Encoding": "gzip, deflate, br"})
		if rec.Code != 200 || rec.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("code=%d enc=%q", rec.Code, rec.Header().Get("Content-Encoding"))
		}
		if rec.Body.Len() >= len(want)/4 {
			t.Fatalf("not compressed enough: %d", rec.Body.Len())
		}
		zr, err := gzip.NewReader(rec.Body)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(zr)
		if !bytes.Equal(got, want) {
			t.Fatal("decoded body differs from file")
		}
		etag := rec.Header().Get("ETag")
		rec2 := serveForTest(t, compressible, map[string]string{"Accept-Encoding": "gzip", "If-None-Match": etag})
		if rec2.Code != http.StatusNotModified {
			t.Fatalf("revalidate: code=%d", rec2.Code)
		}
	})

	t.Run("no Accept-Encoding → identity", func(t *testing.T) {
		rec := serveForTest(t, compressible, nil)
		if rec.Header().Get("Content-Encoding") != "" || !bytes.Equal(rec.Body.Bytes(), want) {
			t.Fatal("expected identity body")
		}
	})

	t.Run("Range → identity partial", func(t *testing.T) {
		rec := serveForTest(t, compressible, map[string]string{"Accept-Encoding": "gzip", "Range": "bytes=0-9"})
		if rec.Code != http.StatusPartialContent || rec.Header().Get("Content-Encoding") != "" {
			t.Fatalf("code=%d enc=%q", rec.Code, rec.Header().Get("Content-Encoding"))
		}
	})

	t.Run("incompressible → identity", func(t *testing.T) {
		rec := serveForTest(t, random, map[string]string{"Accept-Encoding": "gzip"})
		if rec.Header().Get("Content-Encoding") != "" || !bytes.Equal(rec.Body.Bytes(), rnd) {
			t.Fatal("expected identity body for random data")
		}
	})
}
