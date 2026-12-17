package api

import (
	"archive/tar"
	"archive/zip"
	"compress/bzip2"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bodgit/sevenzip"
	"github.com/klauspost/compress/zstd"
	"github.com/nwaples/rardecode/v2"
	"github.com/pierrec/lz4/v4"
	"github.com/ulikunitz/xz"
	"github.com/ulikunitz/xz/lzma"
)

// Archive formats behind the FILES archive viewer (fs/archive-list) and
// Extract (fs/extract). All decoders are pure Go and read-only.
//
// Keep internal/fsutil archiveSuffixes and the frontend's isArchiveFile
// (CodePane.tsx) in sync with arcFormats.

type arcKind int

const (
	arcZip    arcKind = iota + 1
	arcTar            // tar, optionally compressed (Comp)
	arcSingle         // one compressed file (Comp), e.g. foo.log.gz
	arc7z
	arcRar
)

type arcFormat struct {
	Suffix string
	Kind   arcKind
	Comp   string // "", gz, bz2, xz, zst, lz4, lzma
}

// Longest-first: ".tar.gz" must win over ".gz".
var arcFormats = []arcFormat{
	{".tar.gz", arcTar, "gz"}, {".tgz", arcTar, "gz"},
	{".tar.bz2", arcTar, "bz2"}, {".tbz2", arcTar, "bz2"}, {".tbz", arcTar, "bz2"},
	{".tar.xz", arcTar, "xz"}, {".txz", arcTar, "xz"},
	{".tar.zst", arcTar, "zst"}, {".tzst", arcTar, "zst"},
	{".tar.lz4", arcTar, "lz4"},
	{".tar.lzma", arcTar, "lzma"},
	{".tar", arcTar, ""},
	{".zip", arcZip, ""},
	{".7z.001", arc7z, ""}, {".7z", arc7z, ""},
	{".rar", arcRar, ""},
	{".gz", arcSingle, "gz"}, {".bz2", arcSingle, "bz2"}, {".xz", arcSingle, "xz"},
	{".zst", arcSingle, "zst"}, {".lz4", arcSingle, "lz4"}, {".lzma", arcSingle, "lzma"},
}

func arcFormatOf(name string) (arcFormat, bool) {
	n := strings.ToLower(name)
	for _, f := range arcFormats {
		if strings.HasSuffix(n, f.Suffix) && len(n) > len(f.Suffix) {
			return f, true
		}
	}
	return arcFormat{}, false
}

func filesIsArchiveName(name string) bool {
	_, ok := arcFormatOf(name)
	return ok
}

// arcMaxDict caps decoder window/dictionary allocations (the libraries allow
// up to 4GB, which a crafted header can request). Real archives use ≤1GB.
const arcMaxDict = 1 << 30

// arcMaxOut caps the bytes one Extract may write, so a small archive can't
// fill the disk (archives themselves are capped at filesArchiveMaxSize).
var arcMaxOut int64 = 8 << 30

var errArcPassword = errors.New("password-protected archives are not supported")

func decompressor(comp string, r io.Reader) (io.ReadCloser, error) {
	switch comp {
	case "":
		return io.NopCloser(r), nil
	case "gz":
		return gzip.NewReader(r)
	case "bz2":
		return io.NopCloser(bzip2.NewReader(r)), nil
	case "xz":
		c := xz.ReaderConfig{DictCap: arcMaxDict}
		xr, err := c.NewReader(r)
		return io.NopCloser(xr), err
	case "lzma":
		c := lzma.ReaderConfig{DictCap: arcMaxDict}
		lr, err := c.NewReader(r)
		return io.NopCloser(lr), err
	case "zst":
		d, err := zstd.NewReader(r, zstd.WithDecoderMaxWindow(arcMaxDict), zstd.WithDecoderConcurrency(1))
		if err != nil {
			return nil, err
		}
		return d.IOReadCloser(), nil
	case "lz4":
		return io.NopCloser(lz4.NewReader(r)), nil
	}
	return nil, fmt.Errorf("unsupported compression %q", comp)
}

// ── List ─────────────────────────────────────────────────────────────────────

// listArchive returns member paths (directories end in "/"), capped at
// filesArchiveMaxEnts. An error is returned only when nothing could be read.
func listArchive(path string) ([]string, error) {
	af, ok := arcFormatOf(filepath.Base(path))
	if !ok {
		return nil, fmt.Errorf("not a supported archive format")
	}
	var entries []string
	add := func(name string, dir bool) bool {
		if dir && !strings.HasSuffix(name, "/") {
			name += "/"
		}
		entries = append(entries, name)
		return len(entries) < filesArchiveMaxEnts
	}
	var err error
	switch af.Kind {
	case arcZip:
		var zr *zip.ReadCloser
		if zr, err = zip.OpenReader(path); err == nil {
			defer zr.Close()
			for _, f := range zr.File {
				if !add(f.Name, false) {
					break
				}
			}
		}
	case arcTar:
		err = walkTar(path, af.Comp, func(hdr *tar.Header, _ io.Reader) (bool, error) {
			return add(hdr.Name, hdr.Typeflag == tar.TypeDir), nil
		})
	case arcSingle:
		base := filepath.Base(path)
		add(base[:len(base)-len(af.Suffix)], false)
	case arc7z:
		var r *sevenzip.ReadCloser
		if r, err = sevenzip.OpenReader(path); err == nil {
			defer r.Close()
			for _, f := range r.File {
				if !add(f.Name, f.FileInfo().IsDir()) {
					break
				}
			}
		}
	case arcRar:
		var files []*rardecode.File
		files, err = rardecode.List(path, rardecode.MaxDictionarySize(arcMaxDict))
		for _, f := range files {
			if !add(f.Name, f.IsDir) {
				break
			}
		}
	}
	if err != nil && len(entries) == 0 {
		return nil, arcErr(err)
	}
	return entries, nil
}

// walkTar calls fn for each member; fn returns false to stop.
func walkTar(path, comp string, fn func(*tar.Header, io.Reader) (bool, error)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	dr, err := decompressor(comp, f)
	if err != nil {
		return err
	}
	defer dr.Close()
	tr := tar.NewReader(dr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if more, err := fn(hdr, tr); err != nil || !more {
			return err
		}
	}
}

func arcErr(err error) error {
	var se *sevenzip.ReadError
	if errors.Is(err, rardecode.ErrBadPassword) || errors.Is(err, rardecode.ErrArchiveEncrypted) ||
		errors.Is(err, rardecode.ErrArchivedFileEncrypted) || (errors.As(err, &se) && se.Encrypted) {
		return errArcPassword
	}
	return err
}

// ── Extract ──────────────────────────────────────────────────────────────────

// extractArchive extracts src into dest (created fresh). Members with absolute
// paths or ".." are skipped (path-traversal guard), as are links and devices.
func extractArchive(src, dest string) error {
	af, ok := arcFormatOf(filepath.Base(src))
	if !ok {
		return fmt.Errorf("unsupported archive: %s", filepath.Base(src))
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	x := &arcExtractor{dest: dest, budget: arcMaxOut}
	var err error
	switch af.Kind {
	case arcZip:
		err = x.zip(src)
	case arcTar:
		err = walkTar(src, af.Comp, func(hdr *tar.Header, r io.Reader) (bool, error) {
			switch hdr.Typeflag {
			case tar.TypeDir:
				return true, x.dir(hdr.Name)
			case tar.TypeReg, tar.TypeRegA:
				return true, x.file(hdr.Name, r)
			}
			return true, nil
		})
	case arcSingle:
		var f *os.File
		if f, err = os.Open(src); err == nil {
			defer f.Close()
			var dr io.ReadCloser
			if dr, err = decompressor(af.Comp, f); err == nil {
				defer dr.Close()
				base := filepath.Base(src)
				err = x.file(base[:len(base)-len(af.Suffix)], dr)
			}
		}
	case arc7z:
		err = x.sevenZip(src)
	case arcRar:
		err = x.rar(src)
	}
	return arcErr(err)
}

type arcExtractor struct {
	dest   string
	budget int64
}

func (x *arcExtractor) target(name string) (string, bool) {
	if name == "" || filepath.IsAbs(name) || strings.HasPrefix(name, "/") || strings.Contains(name, "..") {
		return "", false
	}
	p := filepath.Join(x.dest, filepath.FromSlash(name))
	if p != x.dest && !strings.HasPrefix(p, x.dest+string(os.PathSeparator)) {
		return "", false
	}
	return p, true
}

func (x *arcExtractor) dir(name string) error {
	if p, ok := x.target(name); ok {
		return os.MkdirAll(p, 0o755)
	}
	return nil
}

func (x *arcExtractor) file(name string, r io.Reader) error {
	p, ok := x.target(name)
	if !ok {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	out, err := os.Create(p)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(r, x.budget+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if x.budget -= n; x.budget < 0 {
		return fmt.Errorf("extracted data exceeds the %dGB limit", arcMaxOut>>30)
	}
	return nil
}

func (x *arcExtractor) zip(src string) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			if err := x.dir(f.Name); err != nil {
				return err
			}
			continue
		}
		if !f.Mode().IsRegular() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		err = x.file(f.Name, rc)
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (x *arcExtractor) sevenZip(src string) error {
	r, err := sevenzip.OpenReader(src)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, f := range r.File {
		fi := f.FileInfo()
		if fi.IsDir() {
			if err := x.dir(f.Name); err != nil {
				return err
			}
			continue
		}
		if !fi.Mode().IsRegular() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		err = x.file(f.Name, rc)
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (x *arcExtractor) rar(src string) error {
	rc, err := rardecode.OpenReader(src, rardecode.MaxDictionarySize(arcMaxDict))
	if err != nil {
		return err
	}
	defer rc.Close()
	for {
		hdr, err := rc.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if hdr.Encrypted {
			return errArcPassword
		}
		if hdr.LinkType != 0 {
			continue
		}
		if hdr.IsDir {
			err = x.dir(hdr.Name)
		} else {
			err = x.file(hdr.Name, rc)
		}
		if err != nil {
			return err
		}
	}
}
