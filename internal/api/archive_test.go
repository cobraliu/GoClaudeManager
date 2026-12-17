package api

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/pierrec/lz4/v4"
	"github.com/ulikunitz/xz"
	"github.com/ulikunitz/xz/lzma"
)

// Every multi-file fixture holds the same tree:
//   a.txt ("hello\n"), 中文目录/数字.txt (seq 1 50000), 中文目录/sub/d.txt ("deep\n")
// testdata/arc: *.rar made with RAR 7.21, *.7z with 7-Zip 26.00,
// *.bz2 with bzip2 (enc = password on contents, henc = names encrypted too).
// Formats Go can write are generated here.

var arcTree = func() map[string]string {
	var b strings.Builder
	for i := 1; i <= 50000; i++ {
		b.WriteString(strconv.Itoa(i))
		b.WriteByte('\n')
	}
	return map[string]string{"a.txt": "hello\n", "中文目录/数字.txt": b.String(), "中文目录/sub/d.txt": "deep\n"}
}()

func arcNames() []string {
	var n []string
	for k := range arcTree {
		n = append(n, k)
	}
	sort.Strings(n)
	return n
}

func compressWriter(t *testing.T, comp string, w io.Writer) io.WriteCloser {
	t.Helper()
	var (
		wc  io.WriteCloser
		err error
	)
	switch comp {
	case "":
		return nopWC{w}
	case "gz":
		wc = gzip.NewWriter(w)
	case "xz":
		wc, err = xz.NewWriter(w)
	case "lzma":
		wc, err = lzma.NewWriter(w)
	case "zst":
		wc, err = zstd.NewWriter(w)
	case "lz4":
		wc = lz4.NewWriter(w)
	default:
		t.Fatalf("no writer for %q", comp)
	}
	if err != nil {
		t.Fatal(err)
	}
	return wc
}

type nopWC struct{ io.Writer }

func (nopWC) Close() error { return nil }

func writeTar(t *testing.T, path, comp string, extra map[string]string) {
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cw := compressWriter(t, comp, f)
	tw := tar.NewWriter(cw)
	_ = tw.WriteHeader(&tar.Header{Name: "中文目录/", Typeflag: tar.TypeDir, Mode: 0o755})
	files := map[string]string{}
	for k, v := range arcTree {
		files[k] = v
	}
	for k, v := range extra {
		files[k] = v
	}
	for k, v := range files {
		if err := tw.WriteHeader(&tar.Header{Name: k, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(v))}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(v))
	}
	_ = tw.WriteHeader(&tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"})
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := cw.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeZip(t *testing.T, path string) {
	f, _ := os.Create(path)
	defer f.Close()
	zw := zip.NewWriter(f)
	for k, v := range arcTree {
		w, _ := zw.Create(k)
		_, _ = w.Write([]byte(v))
	}
	_ = zw.Close()
}

func checkTree(t *testing.T, label, dest string) {
	t.Helper()
	for k, want := range arcTree {
		b, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(k)))
		if err != nil || string(b) != want {
			t.Errorf("%s: %s err=%v len=%d want %d", label, k, err, len(b), len(want))
		}
	}
}

func checkList(t *testing.T, label string, got []string) {
	t.Helper()
	var files []string
	for _, e := range got {
		if !strings.HasSuffix(e, "/") && e != "link" {
			files = append(files, e)
		}
	}
	sort.Strings(files)
	if strings.Join(files, "|") != strings.Join(arcNames(), "|") {
		t.Errorf("%s: list %q", label, got)
	}
}

func TestArchiveMultiFile(t *testing.T) {
	gen := t.TempDir()
	writeZip(t, filepath.Join(gen, "t.zip"))
	for _, c := range []struct{ name, comp string }{
		{"t.tar", ""}, {"t.tar.gz", "gz"}, {"t.tgz", "gz"}, {"t.tar.xz", "xz"}, {"t.txz", "xz"},
		{"t.tar.zst", "zst"}, {"t.tzst", "zst"}, {"t.tar.lz4", "lz4"}, {"t.tar.lzma", "lzma"},
	} {
		writeTar(t, filepath.Join(gen, c.name), c.comp, nil)
	}
	paths, _ := filepath.Glob(filepath.Join(gen, "*"))
	for _, n := range []string{"tree.tar.bz2", "v5.rar", "solid.rar", "solid.7z", "ppmd.7z", "bzip2.7z"} {
		paths = append(paths, filepath.Join("testdata", "arc", n))
	}
	if dir := os.Getenv("ARC_MULTI_DIR"); dir != "" { // split sets made ad hoc
		paths = append(paths, filepath.Join(dir, "multi.7z.001"), filepath.Join(dir, "multi.part01.rar"))
	}
	for _, p := range paths {
		label := filepath.Base(p)
		if !filesIsArchiveName(label) {
			t.Errorf("%s: not recognised", label)
			continue
		}
		got, err := listArchive(p)
		if err != nil {
			t.Errorf("%s: list: %v", label, err)
			continue
		}
		checkList(t, label, got)
		dest := filepath.Join(t.TempDir(), "out")
		if err := extractArchive(p, dest); err != nil {
			t.Errorf("%s: extract: %v", label, err)
			continue
		}
		checkTree(t, label, dest)
		if _, err := os.Lstat(filepath.Join(dest, "link")); err == nil {
			t.Errorf("%s: symlink was extracted", label)
		}
	}
}

func TestArchiveSingleFile(t *testing.T) {
	gen := t.TempDir()
	body := arcTree["中文目录/数字.txt"]
	for _, comp := range []string{"gz", "xz", "zst", "lz4", "lzma"} {
		p := filepath.Join(gen, "数字.txt."+comp)
		f, _ := os.Create(p)
		w := compressWriter(t, comp, f)
		_, _ = w.Write([]byte(body))
		_ = w.Close()
		_ = f.Close()
	}
	check := func(p, name, want string) {
		label := filepath.Base(p)
		got, err := listArchive(p)
		if err != nil || len(got) != 1 || got[0] != name {
			t.Errorf("%s: list %q %v", label, got, err)
		}
		dest := filepath.Join(t.TempDir(), "out")
		if err := extractArchive(p, dest); err != nil {
			t.Errorf("%s: extract: %v", label, err)
			return
		}
		if b, _ := os.ReadFile(filepath.Join(dest, name)); string(b) != want {
			t.Errorf("%s: content len=%d", label, len(b))
		}
	}
	for _, comp := range []string{"gz", "xz", "zst", "lz4", "lzma"} {
		check(filepath.Join(gen, "数字.txt."+comp), "数字.txt", body)
	}
	check(filepath.Join("testdata", "arc", "note.txt.bz2"), "note.txt", "hello bz2\n")
}

func TestArchiveEncrypted(t *testing.T) {
	for _, n := range []string{"enc.rar", "henc.rar", "enc.7z", "henc.7z"} {
		p := filepath.Join("testdata", "arc", n)
		err := extractArchive(p, filepath.Join(t.TempDir(), "out"))
		if err != errArcPassword {
			t.Errorf("%s: extract err = %v, want password error", n, err)
		}
		got, err := listArchive(p)
		if strings.HasPrefix(n, "henc") {
			if err != errArcPassword {
				t.Errorf("%s: list err = %v, want password error", n, err)
			}
		} else if err != nil || len(got) < 3 { // names are readable
			t.Errorf("%s: list %q %v", n, got, err)
		}
	}
}

func TestArchiveTraversalAndLimit(t *testing.T) {
	gen := t.TempDir()
	p := filepath.Join(gen, "evil.tar.gz")
	writeTar(t, p, "gz", map[string]string{"../escape.txt": "x", "/abs.txt": "x"})
	dest := filepath.Join(gen, "out")
	if err := extractArchive(p, dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(gen, "escape.txt")); err == nil {
		t.Error("../ member escaped dest")
	}
	checkTree(t, "evil", dest)

	old := arcMaxOut
	arcMaxOut = 1000
	defer func() { arcMaxOut = old }()
	if err := extractArchive(p, filepath.Join(gen, "out2")); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Errorf("want size-limit error, got %v", err)
	}
}

func TestArcFormatOf(t *testing.T) {
	for name, want := range map[string]string{
		"a.tar.gz": ".tar.gz", "A.TGZ": ".tgz", "x.gz": ".gz", "x.tar.zst": ".tar.zst",
		"x.7z.001": ".7z.001", "x.part01.rar": ".rar", "x.lzma": ".lzma", "x.tar.lzma": ".tar.lzma",
	} {
		if f, ok := arcFormatOf(name); !ok || f.Suffix != want {
			t.Errorf("%s: %+v %v", name, f, ok)
		}
	}
	for _, name := range []string{"x.txt", ".gz", "x.zipx", "x.7z.002"} {
		if _, ok := arcFormatOf(name); ok {
			t.Errorf("%s: should not be an archive", name)
		}
	}
}
