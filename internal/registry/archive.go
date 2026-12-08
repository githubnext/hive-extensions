package registry

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Tree is an extension's folder as the archive will hold it: relative slash paths, their bytes and whether
// they're executable. Reading a tree is where the source's shape is checked.
type Tree struct {
	Files map[string]TreeFile
}

// TreeFile is one file of a Tree.
type TreeFile struct {
	Data []byte
	Exec bool
}

// goSourceOnly are left out of a Go extension's archive: the registry builds them, it doesn't ship them.
func goSourceOnly(rel string) bool {
	base := filepath.Base(rel)
	return strings.HasSuffix(base, ".go") || base == "go.mod" || base == "go.sum" || base == "go.work" ||
		base == "go.work.sum" || rel == "vendor" || strings.HasPrefix(rel, "vendor/") ||
		rel == "testdata" || strings.HasPrefix(rel, "testdata/") || strings.Contains(rel, "/testdata/")
}

// ReadTree reads dir: no symlinks or special files, no native executables (the only program in an archive is
// the one the registry compiled), and within the policy's limits. Go sources are left out for a Go build.
func ReadTree(dir, kind string, lim Limits) (*Tree, []string) {
	t := &Tree{Files: map[string]TreeFile{}}
	var ps []string
	var total int64
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if kind == KindGo && goSourceOnly(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			ps = append(ps, rel+": a symlink (archives hold only files)")
			return nil
		case info.IsDir():
			return nil
		case !info.Mode().IsRegular():
			ps = append(ps, rel+": not a regular file")
			return nil
		}
		if info.Size() > lim.MaxFileBytes {
			ps = append(ps, fmt.Sprintf("%s: %d bytes, over the %d limit", rel, info.Size(), lim.MaxFileBytes))
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if kind := nativeBinary(data); kind != "" {
			ps = append(ps, fmt.Sprintf("%s: a prebuilt %s binary: only programs the registry compiles from source ship", rel, kind))
			return nil
		}
		total += int64(len(data))
		t.Files[rel] = TreeFile{Data: data, Exec: info.Mode()&0o111 != 0}
		return nil
	})
	if err != nil {
		ps = append(ps, err.Error())
	}
	if len(t.Files) > lim.MaxFiles {
		ps = append(ps, fmt.Sprintf("%d files, over the %d limit", len(t.Files), lim.MaxFiles))
	}
	if total > lim.MaxArchiveBytes {
		ps = append(ps, fmt.Sprintf("%d bytes, over the %d limit", total, lim.MaxArchiveBytes))
	}
	if _, ok := t.Files[ManifestFile]; !ok {
		ps = append(ps, "no "+ManifestFile)
	}
	return t, ps
}

// nativeBinary names the executable format data starts with: ELF, Mach-O (thin or fat) or PE.
func nativeBinary(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("\x7fELF")):
		return "ELF"
	case bytes.HasPrefix(data, []byte{0xfe, 0xed, 0xfa, 0xce}), bytes.HasPrefix(data, []byte{0xfe, 0xed, 0xfa, 0xcf}),
		bytes.HasPrefix(data, []byte{0xce, 0xfa, 0xed, 0xfe}), bytes.HasPrefix(data, []byte{0xcf, 0xfa, 0xed, 0xfe}),
		bytes.HasPrefix(data, []byte{0xca, 0xfe, 0xba, 0xbe}):
		return "Mach-O"
	case bytes.HasPrefix(data, []byte("MZ")) && len(data) > 0x40:
		return "PE"
	}
	return ""
}

// epoch is every entry's modification time: archives depend on nothing but their files.
var epoch = time.Unix(0, 0).UTC()

// Pack writes the tree as a deterministic .tar.gz: entries sorted, folders implied by files listed once each,
// owner 0, mode 0644 or 0755, time zero, no gzip name or time. The same tree gives the same bytes with the same
// Go release (compress/flate's output is pinned by the toolchain in go.mod).
func Pack(t *Tree) ([]byte, error) {
	var names []string
	dirs := map[string]bool{}
	for n := range t.Files {
		names = append(names, n)
		for d := filepath.ToSlash(filepath.Dir(n)); d != "."; d = filepath.ToSlash(filepath.Dir(d)) {
			dirs[d+"/"] = true
		}
	}
	for d := range dirs {
		names = append(names, d)
	}
	sort.Strings(names)

	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	gz.Header = gzip.Header{OS: 255}
	tw := tar.NewWriter(gz)
	for _, n := range names {
		h := &tar.Header{Name: n, ModTime: epoch, Format: tar.FormatPAX}
		if strings.HasSuffix(n, "/") {
			h.Typeflag, h.Mode = tar.TypeDir, 0o755
		} else {
			f := t.Files[n]
			h.Typeflag, h.Mode, h.Size = tar.TypeReg, 0o644, int64(len(f.Data))
			if f.Exec {
				h.Mode = 0o755
			}
		}
		if len(n) <= 100 {
			h.Format = tar.FormatUSTAR
		}
		if err := tw.WriteHeader(h); err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write(t.Files[n].Data); err != nil {
				return nil, err
			}
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ReadArchive lists a .tar.gz's regular files, refusing anything but plain relative paths, files and folders.
func ReadArchive(data []byte) (map[string][]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	files := map[string][]byte{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return files, nil
		}
		if err != nil {
			return nil, err
		}
		clean := path.Clean(h.Name)
		if path.IsAbs(h.Name) || clean == ".." || strings.HasPrefix(clean, "../") {
			return nil, fmt.Errorf("entry %q leaves the archive", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
		case tar.TypeReg:
			b, err := io.ReadAll(io.LimitReader(tr, 1<<30))
			if err != nil {
				return nil, err
			}
			files[clean] = b
		default:
			return nil, fmt.Errorf("entry %q isn't a file or folder", h.Name)
		}
	}
}

func archiveHasManifest(archive, manifest []byte) error {
	files, err := ReadArchive(archive)
	if err != nil {
		return err
	}
	if !bytes.Equal(files[ManifestFile], manifest) {
		return fmt.Errorf("its %s isn't the one checked", ManifestFile)
	}
	return nil
}
