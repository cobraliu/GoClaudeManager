package api

import (
	"archive/zip"
	"bytes"
	"mime"
	"testing"
)

func TestAttachmentDispositionNonASCII(t *testing.T) {
	for _, name := range []string{"报告 2024;终稿.zip", "plain.txt", `a"b\c.txt`, "表格.xlsx"} {
		cd := attachmentDisposition(name)
		for _, b := range []byte(cd) {
			if b < 0x20 || b > 0x7e {
				t.Fatalf("%q: header not pure ASCII: %q", name, cd)
			}
		}
		// mime.ParseMediaType implements RFC 2231/5987 and prefers filename*.
		_, params, err := mime.ParseMediaType(cd)
		if err != nil {
			t.Fatalf("%q: parse %q: %v", name, cd, err)
		}
		if params["filename"] != name {
			t.Fatalf("%q: round-trip got %q (header %q)", name, params["filename"], cd)
		}
	}
}

// Zip entries with non-ASCII names must carry the UTF-8 flag (bit 11), or
// Windows Explorer / unzip decode them with the local code page (GBK → 乱码).
func TestZipEntryUTF8Flag(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if _, err := zw.CreateHeader(&zip.FileHeader{Name: "中文目录/文件.txt", Method: zip.Deflate}); err != nil {
		t.Fatal(err)
	}
	_ = zw.Close()
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if f := zr.File[0]; f.Flags&0x800 == 0 || f.NonUTF8 {
		t.Fatalf("UTF-8 flag not set: flags=%#x", f.Flags)
	}
}
