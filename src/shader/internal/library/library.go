// Package library keeps the shader files: one `<name>.metal` per shader in a folder people and agents both edit.
// The starters are copied in the first time and never overwritten, so edits survive updates.
package library

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/githubnext/hive-extensions/src/shader/internal/msl"
)

// MaxSource bounds one shader file.
const MaxSource = 256 << 10

// Library is a folder of shaders.
type Library struct {
	Dir string

	mu     sync.Mutex
	hashes map[string][32]byte // content last loaded, per shader
}

// Open uses dir, creating it and copying in any starter (name.metal in starters) it doesn't have yet.
func Open(dir string, starters fs.FS) (*Library, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	l := &Library{Dir: dir, hashes: map[string][32]byte{}}
	if starters == nil {
		return l, nil
	}
	ents, err := fs.ReadDir(starters, ".")
	if err != nil {
		return nil, err
	}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".metal") {
			continue
		}
		dst := filepath.Join(dir, e.Name())
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		data, err := fs.ReadFile(starters, e.Name())
		if err != nil {
			return nil, err
		}
		if err := writeAtomic(dst, data); err != nil {
			return nil, err
		}
	}
	return l, nil
}

func (l *Library) path(name string) string { return filepath.Join(l.Dir, name+".metal") }

// Names is every shader in the folder, sorted.
func (l *Library) Names() []string {
	ents, _ := os.ReadDir(l.Dir)
	var out []string
	for _, e := range ents {
		n := strings.TrimSuffix(e.Name(), ".metal")
		if e.Type().IsRegular() && n != e.Name() && msl.ValidShaderName(n) == nil {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// Read is a shader's source.
func (l *Library) Read(name string) (string, error) {
	if err := msl.ValidShaderName(name); err != nil {
		return "", err
	}
	data, err := os.ReadFile(l.path(name))
	if os.IsNotExist(err) {
		return "", fmt.Errorf("no shader %q (shaders: %s)", name, strings.Join(l.Names(), ", "))
	}
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// Write replaces (or creates) a shader's file.
func (l *Library) Write(name, source string) error {
	if err := msl.ValidShaderName(name); err != nil {
		return err
	}
	if len(source) > MaxSource {
		return fmt.Errorf("shader %q is %d bytes; the most is %d", name, len(source), MaxSource)
	}
	return writeAtomic(l.path(name), []byte(source))
}

// Fresh reports whether source differs from what was last marked loaded for name, and marks it loaded. The
// watcher sees the library's own writes too; this keeps a write from compiling twice.
func (l *Library) Fresh(name, source string) bool {
	h := sha256.Sum256([]byte(source))
	l.mu.Lock()
	defer l.mu.Unlock()
	if old, ok := l.hashes[name]; ok && old == h {
		return false
	}
	l.hashes[name] = h
	return true
}

// Forget drops what Fresh knows about name, so its next load counts as fresh.
func (l *Library) Forget(name string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.hashes, name)
}

func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}
