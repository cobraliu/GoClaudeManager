// Package httpgz adds transparent gzip Content-Encoding to whole-file
// responses whose payload is compressible regardless of its MIME type.
//
// chi's middleware.Compress only handles a fixed list of text/JSON types, but
// many "binary" files compress well on the wire — xlsx written with stored zip
// entries (45MB → 10MB), ndjson transcripts, some PDFs. The browser
// decodes Content-Encoding itself, so previews (fetch → blob) and downloads
// (saved file = original bytes) are unaffected.
package httpgz

import (
	"compress/gzip"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	MinSize     = 256 << 10 // below this the saving isn't worth the CPU
	sampleSize  = 128 << 10 // probe this much of the payload…
	sampleRatio = 0.85      // …and only gzip when it shrinks below this
	level       = 4         // ~same ratio as 6 on real files, noticeably faster
)

// eligible reports whether the request can take a gzip whole-file response.
// Range requests (video seeking, resumed downloads) need byte offsets into the
// original — those stay with http.ServeContent.
func eligible(r *http.Request, size, min int64) bool {
	return r.Header.Get("Range") == "" && size >= min &&
		strings.Contains(r.Header.Get("Accept-Encoding"), "gzip")
}

// GzETag derives the validator for the gzip representation of etag (which
// must differ from the identity one). "" in → "" out.
func GzETag(etag string) string {
	if etag == "" {
		return ""
	}
	return strings.TrimSuffix(etag, `"`) + `-gz"`
}

// Serve writes rs (size bytes, modified at mod) gzip-encoded when the client
// accepts it, the request isn't a Range request and a sample of the content
// actually compresses. It returns false — with rs rewound — when it did
// nothing, so the caller falls back to http.ServeContent. etag is the caller's
// identity ETag ("" for none); the gzip response uses GzETag(etag).
func Serve(w http.ResponseWriter, r *http.Request, rs io.ReadSeeker, size int64, mod time.Time, etag string) bool {
	if !eligible(r, size, MinSize) {
		return false
	}
	worth := worthIt(rs)
	if _, err := rs.Seek(0, io.SeekStart); err != nil || !worth {
		return false
	}
	h := w.Header()
	h.Add("Vary", "Accept-Encoding")
	if gz := GzETag(etag); gz != "" {
		h.Set("ETag", gz)
		if inm := r.Header.Get("If-None-Match"); inm != "" && strings.Contains(inm, gz) {
			w.WriteHeader(http.StatusNotModified)
			return true
		}
	}
	if !mod.IsZero() {
		h.Set("Last-Modified", mod.UTC().Format(http.TimeFormat))
	}
	h.Set("Content-Encoding", "gzip")
	h.Del("Content-Length")
	h.Set("X-Original-Size", strconv.FormatInt(size, 10))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return true
	}
	zw, _ := gzip.NewWriterLevel(w, level)
	_, _ = io.Copy(zw, rs)
	_ = zw.Close()
	return true
}

// worthIt compresses a sample from the start of r and reports whether it
// shrank enough — already-compressed media (jpg, mp4, deflated zips) won't.
func worthIt(r io.Reader) bool {
	buf := make([]byte, sampleSize)
	n, err := io.ReadFull(r, buf)
	if n == 0 || (err != nil && err != io.ErrUnexpectedEOF) {
		return false
	}
	var cw countWriter
	zw, _ := gzip.NewWriterLevel(&cw, gzip.BestSpeed)
	_, _ = zw.Write(buf[:n])
	_ = zw.Close()
	return float64(cw) < float64(n)*sampleRatio
}

type countWriter int64

func (c *countWriter) Write(p []byte) (int, error) { *c += countWriter(len(p)); return len(p), nil }
