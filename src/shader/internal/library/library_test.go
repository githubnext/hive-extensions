package library

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestStartersAndFresh(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "plasma.metal"), []byte("mine"), 0o644)
	starters := fstest.MapFS{"plasma.metal": {Data: []byte("starter")}, "rings.metal": {Data: []byte("rings")}}
	l, err := Open(dir, starters)
	if err != nil {
		t.Fatal(err)
	}
	if src, _ := l.Read("plasma"); src != "mine" {
		t.Errorf("a starter overwrote an edited shader: %q", src)
	}
	if src, _ := l.Read("rings"); src != "rings" {
		t.Errorf("missing starter wasn't copied: %q", src)
	}
	if got := l.Names(); len(got) != 2 || got[0] != "plasma" || got[1] != "rings" {
		t.Errorf("names: %v", got)
	}
	if err := l.Write("../evil", "x"); err == nil {
		t.Error("wrote outside the folder")
	}
	if !l.Fresh("rings", "a") || l.Fresh("rings", "a") || !l.Fresh("rings", "b") {
		t.Error("Fresh should be true only for content not loaded before")
	}
}
