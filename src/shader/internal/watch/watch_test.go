package watch

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSettledChanges(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "glow.metal")
	os.WriteFile(filepath.Join(dir, "old.metal"), []byte("a"), 0o644)
	w := New(dir, time.Millisecond)
	if evs := w.Scan(); len(evs) != 0 {
		t.Fatalf("files there at the start were reported: %v", evs)
	}

	os.WriteFile(p, []byte("one"), 0o644)
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644)
	if evs := w.Scan(); len(evs) != 0 {
		t.Fatalf("a file was reported before it held still: %v", evs)
	}
	if evs := w.Scan(); len(evs) != 1 || evs[0] != (Event{"glow", p, Changed}) {
		t.Fatalf("want glow changed, got %v", evs)
	}
	if evs := w.Scan(); len(evs) != 0 {
		t.Fatalf("reported twice: %v", evs)
	}

	os.WriteFile(p, []byte("two!"), 0o644)
	w.Scan()
	if evs := w.Scan(); len(evs) != 1 || evs[0].Op != Changed {
		t.Fatalf("edit: %v", evs)
	}

	os.Remove(p)
	if evs := w.Scan(); len(evs) != 1 || evs[0] != (Event{"glow", p, Removed}) {
		t.Fatalf("remove: %v", evs)
	}
}
