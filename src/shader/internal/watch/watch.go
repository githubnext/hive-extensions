// Package watch notices `.metal` files changing in a folder. It polls rather than using kqueue or inotify: a shader
// folder holds a handful of small files, polling behaves the same on every platform, and it needs no cgo. A change
// is reported once a file's size and modification time have held still for one poll, so a half-written file isn't
// read mid-save.
package watch

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Ext is the extension of the files watched.
const Ext = ".metal"

// Op is what happened to a file.
type Op int

const (
	Changed Op = iota // created or written
	Removed
)

// Event is one file's change. Name is the file's name without .metal.
type Event struct {
	Name string
	Path string
	Op   Op
}

type stamp struct {
	size int64
	mod  time.Time
}

// Watcher polls one folder.
type Watcher struct {
	Dir      string
	Interval time.Duration

	seen    map[string]stamp // what was last reported
	pending map[string]stamp // changed since then, waiting to hold still
}

// New watches dir every interval (150ms when zero). The files already there count as seen.
func New(dir string, interval time.Duration) *Watcher {
	if interval <= 0 {
		interval = 150 * time.Millisecond
	}
	w := &Watcher{Dir: dir, Interval: interval, pending: map[string]stamp{}}
	w.seen = w.list()
	return w
}

func (w *Watcher) list() map[string]stamp {
	out := map[string]stamp{}
	ents, err := os.ReadDir(w.Dir)
	if err != nil {
		return out
	}
	for _, e := range ents {
		n := e.Name()
		if !e.Type().IsRegular() || !strings.HasSuffix(n, Ext) || strings.HasPrefix(n, ".") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out[n] = stamp{info.Size(), info.ModTime()}
	}
	return out
}

// Scan polls once and returns the changes that have settled, sorted by name.
func (w *Watcher) Scan() []Event {
	now := w.list()
	var evs []Event
	for n, st := range now {
		if old, ok := w.seen[n]; ok && old == st {
			delete(w.pending, n)
			continue
		}
		if p, ok := w.pending[n]; ok && p == st {
			delete(w.pending, n)
			w.seen[n] = st
			evs = append(evs, w.event(n, Changed))
			continue
		}
		w.pending[n] = st
	}
	for n := range w.seen {
		if _, ok := now[n]; !ok {
			delete(w.seen, n)
			evs = append(evs, w.event(n, Removed))
		}
	}
	for n := range w.pending {
		if _, ok := now[n]; !ok {
			delete(w.pending, n)
		}
	}
	sort.Slice(evs, func(i, j int) bool { return evs[i].Name < evs[j].Name })
	return evs
}

func (w *Watcher) event(file string, op Op) Event {
	return Event{Name: strings.TrimSuffix(file, Ext), Path: filepath.Join(w.Dir, file), Op: op}
}

// Run polls until ctx is done, calling f for each settled change.
func (w *Watcher) Run(ctx context.Context, f func(Event)) {
	t := time.NewTicker(w.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			for _, ev := range w.Scan() {
				f(ev)
			}
		}
	}
}
