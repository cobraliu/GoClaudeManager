package httpgz

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5/middleware"
)

// Through chi's Compress middleware (as on the /api router): the response must
// be gzipped exactly once and decode back to the original bytes.
func TestServeBehindChiCompress(t *testing.T) {
	want := bytes.Repeat([]byte(`{"type":"assistant","message":{"content":"hello"}}`+"\n"), 10000)
	mod := time.Unix(1700000000, 0)
	h := middleware.Compress(5)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		rs := bytes.NewReader(want)
		if !Serve(w, r, rs, int64(len(want)), mod, `"abc"`) {
			http.ServeContent(w, r, "x.jsonl", mod, rs)
		}
	}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("Content-Encoding") != "gzip" || rec.Header().Get("ETag") != `"abc-gz"` {
		t.Fatalf("headers: %v", rec.Header())
	}
	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(zr)
	if !bytes.Equal(got, want) {
		t.Fatalf("round-trip mismatch (double-compressed?): got %d bytes", len(got))
	}

	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	req2.Header.Set("Accept-Encoding", "gzip")
	req2.Header.Set("If-None-Match", `"abc-gz"`)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNotModified {
		t.Fatalf("revalidate code=%d", rec2.Code)
	}
}

func TestGzETag(t *testing.T) {
	if GzETag(`"k"`) != `"k-gz"` || GzETag("") != "" {
		t.Fatal("GzETag")
	}
}
