package api

import (
	"net/url"
	"strings"
)

// attachmentDisposition builds a Content-Disposition header that survives
// non-ASCII names (中文 etc.): an RFC 5987 filename* carrying the UTF-8 name,
// plus an ASCII-only filename= fallback. A raw UTF-8 filename="…" is mojibake
// in the browser — fetch() decodes header bytes as Latin-1.
func attachmentDisposition(name string) string {
	var fb strings.Builder
	for _, r := range name {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			fb.WriteByte('_')
		} else {
			fb.WriteRune(r)
		}
	}
	// QueryEscape also escapes ; , and friends that PathEscape leaves alone;
	// %20 rather than + since this is not form encoding.
	enc := strings.ReplaceAll(url.QueryEscape(name), "+", "%20")
	return `attachment; filename="` + fb.String() + `"; filename*=UTF-8''` + enc
}
