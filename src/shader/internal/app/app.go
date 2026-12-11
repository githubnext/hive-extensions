// Package app is the shader extension itself: shader panes (workspace panes whose one block is a GPU "surface"),
// a dials pane of controls, the MCP tools agents use, and hot reload of the `.metal` files. It talks to Hive
// through Host and to the GPU through a render.Presenter, so all of it runs and is tested without Metal.
package app

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"slices"
	"sort"
	"sync"

	"github.com/githubnext/hive-extensions/src/shader/internal/library"
	"github.com/githubnext/hive-extensions/src/shader/internal/msl"
	"github.com/githubnext/hive-extensions/src/shader/internal/render"
	"github.com/githubnext/hive-extensions/src/shader/internal/uniforms"
	"github.com/githubnext/hive-extensions/src/shader/internal/watch"
)

// The views the manifest contributes.
const (
	ShaderView = "shader" // one shader pane
	DialsView  = "dials"  // the dials and clock
)

// MaxPanes is how many shader panes draw at once.
const MaxPanes = 4

// Host is what the extension needs from Hive beyond the surface API.
type Host interface {
	render.Surfaces
	// UpdateView replaces the blocks an open view shows.
	UpdateView(key string, blocks []Block)
	// OpenPane asks Hive to open one of this extension's views in a new workspace pane under key.
	OpenPane(view, key string) error
	// Log writes to Hive's log.
	Log(msg string)
}

// Runner runs a function with the Presenter on the render thread (render.Engine.Do).
type Runner interface {
	Do(func(render.Presenter)) error
}

// Status is where a shader's last compile left it.
type Status struct {
	State string `json:"state"` // "ok", "error", or "unchecked" (no Metal on this platform)
	Error string `json:"error,omitempty"`
	// Live: a pipeline is drawing, the last good one if this compile failed.
	Live bool `json:"live"`
}

type pane struct {
	key    string
	shader string
	w, h   float64 // points
	scale  float64 // pixels per point
	mouse  uniforms.Mouse
	err    string // last draw error
}

func (p *pane) pixels() render.Size {
	return render.Size{W: int(math.Round(p.w * p.scale)), H: int(math.Round(p.h * p.scale))}.Clamp()
}

// App is the extension.
type App struct {
	host  Host
	run   Runner
	State *uniforms.State
	Lib   *library.Library

	mu       sync.Mutex
	panes    map[string]*pane
	full     map[string]bool   // shader views opened past MaxPanes: they show a note, not a surface
	dials    map[string]bool   // open dials views
	pending  map[string]string // pane key → shader, for panes asked for but not opened yet
	status   map[string]Status
	nextPane int
	frame    int32
	last     float64
}

// New is the extension over a shader folder (starters copied in). Call Compile or LoadAll before drawing.
func New(host Host, run Runner, state *uniforms.State, dir string, starters fs.FS) (*App, error) {
	lib, err := library.Open(dir, starters)
	if err != nil {
		return nil, err
	}
	a := &App{
		host: host, run: run, State: state, Lib: lib,
		panes: map[string]*pane{}, full: map[string]bool{}, dials: map[string]bool{},
		pending: map[string]string{}, status: map[string]Status{}, last: -1,
	}
	state.OnChange(a.refreshDials)
	return a, nil
}

// LoadAll compiles every shader in the folder.
func (a *App) LoadAll() {
	for _, n := range a.Lib.Names() {
		_ = a.Compile(n)
	}
}

// Compile builds a shader from its file against the current dials and records the result. It returns Metal's
// error, or nil when it compiled or there is no Metal here to check it.
func (a *App) Compile(name string) error {
	src, err := a.Lib.Read(name)
	if err != nil {
		return err
	}
	a.Lib.Fresh(name, src)
	return a.compileSource(name, src)
}

func (a *App) compileSource(name, src string) error {
	full, err := msl.Assemble(name, src, a.State.Names())
	if err == nil {
		if derr := a.run.Do(func(p render.Presenter) { err = p.Compile(name, full) }); derr != nil {
			err = derr
		}
	}
	st := Status{State: "ok", Live: true}
	a.mu.Lock()
	switch {
	case errors.Is(err, render.ErrUnsupported):
		st, err = Status{State: "unchecked"}, nil
	case err != nil:
		st = Status{State: "error", Error: err.Error(), Live: a.status[name].Live}
	}
	a.status[name] = st
	a.mu.Unlock()
	if err != nil {
		a.host.Log(fmt.Sprintf("shader %s: %v", name, err))
	}
	a.refreshPanesShowing(name)
	a.refreshDials()
	return err
}

// Reload handles the watcher's event for a changed or removed file.
func (a *App) Reload(ev watch.Event) {
	if msl.ValidShaderName(ev.Name) != nil {
		return
	}
	if ev.Op == watch.Removed {
		a.Lib.Forget(ev.Name)
		a.mu.Lock()
		delete(a.status, ev.Name)
		a.mu.Unlock()
		a.refreshDials()
		return
	}
	src, err := a.Lib.Read(ev.Name)
	if err != nil || !a.Lib.Fresh(ev.Name, src) {
		return
	}
	_ = a.compileSource(ev.Name, src)
}

// Statuses is every shader's last compile result.
func (a *App) Statuses() map[string]Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[string]Status, len(a.status))
	for k, v := range a.status {
		out[k] = v
	}
	return out
}

// OpenView handles Hive opening one of the views under key, w×h points at scale pixels per point.
func (a *App) OpenView(view, key string, w, h, scale float64) error {
	switch view {
	case DialsView:
		a.mu.Lock()
		a.dials[key] = true
		a.mu.Unlock()
		a.refreshDials()
		return nil
	case ShaderView:
	default:
		return fmt.Errorf("no view %q", view)
	}
	a.mu.Lock()
	if _, ok := a.panes[key]; !ok && len(a.panes) >= MaxPanes {
		a.full[key] = true
		a.mu.Unlock()
		a.host.UpdateView(key, []Block{Text(fmt.Sprintf("%d shader panes are already drawing; close one to use this pane.", MaxPanes), "warning")})
		return nil
	}
	p := a.panes[key]
	if p == nil {
		p = &pane{key: key, shader: a.pending[key]}
		delete(a.pending, key)
		if p.shader == "" {
			p.shader = a.defaultShaderLocked()
		}
		a.panes[key] = p
	}
	p.w, p.h, p.scale = w, h, scale
	if p.scale <= 0 {
		p.scale = 1
	}
	if p.w <= 0 || p.h <= 0 {
		p.w, p.h = 640, 360
	}
	a.mu.Unlock()
	a.refreshPane(key)
	return nil
}

// defaultShaderLocked picks a shader no open pane shows yet, so opening several panes shows several shaders.
func (a *App) defaultShaderLocked() string {
	names := a.Lib.Names()
	if len(names) == 0 {
		return ""
	}
	used := map[string]bool{}
	for _, p := range a.panes {
		used[p.shader] = true
	}
	for _, n := range names {
		if !used[n] {
			return n
		}
	}
	return names[len(a.panes)%len(names)]
}

// CloseView handles Hive closing a view: a shader pane's surface is cleared and freed.
func (a *App) CloseView(key string) {
	a.mu.Lock()
	_, wasPane := a.panes[key]
	delete(a.panes, key)
	delete(a.full, key)
	delete(a.dials, key)
	a.mu.Unlock()
	if wasPane {
		if err := a.run.Do(func(p render.Presenter) { p.Clear(key) }); err != nil {
			a.host.ClearSurface(key)
		}
	}
}

// Resize handles a shader pane changing size.
func (a *App) Resize(key string, w, h, scale float64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if p := a.panes[key]; p != nil && w > 0 && h > 0 {
		p.w, p.h = w, h
		if scale > 0 {
			p.scale = scale
		}
	}
}

// Input handles view/input on a shader pane: the pointer becomes that pane's iMouse.
func (a *App) Input(key string, ev uniforms.Pointer) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if p := a.panes[key]; p != nil {
		p.mouse.Apply(ev, p.h, p.scale)
	}
}

// Show puts a shader in a pane. With an empty key, or a key not open yet, it asks Hive to open a new pane.
// It returns the pane's key.
func (a *App) Show(shader, key string) (string, error) {
	if _, err := a.Lib.Read(shader); err != nil {
		return "", err
	}
	a.mu.Lock()
	if p := a.panes[key]; p != nil {
		p.shader = shader
		p.err = ""
		a.mu.Unlock()
		if _, ok := a.Statuses()[shader]; !ok {
			_ = a.Compile(shader)
		}
		a.refreshPane(key)
		return key, nil
	}
	if len(a.panes)+len(a.pending) >= MaxPanes {
		keys := a.paneKeysLocked()
		a.mu.Unlock()
		return "", fmt.Errorf("%d shader panes are open (%v); pass one as pane to swap its shader", MaxPanes, keys)
	}
	if key == "" {
		for {
			a.nextPane++
			key = fmt.Sprintf("shader-%d", a.nextPane)
			if _, taken := a.panes[key]; !taken && a.pending[key] == "" && !a.full[key] {
				break
			}
		}
	}
	a.pending[key] = shader
	a.mu.Unlock()
	if _, ok := a.Statuses()[shader]; !ok {
		_ = a.Compile(shader)
	}
	if err := a.host.OpenPane(ShaderView, key); err != nil {
		a.mu.Lock()
		delete(a.pending, key)
		a.mu.Unlock()
		return "", fmt.Errorf("open a pane: %w", err)
	}
	return key, nil
}

func (a *App) paneKeysLocked() []string {
	keys := make([]string, 0, len(a.panes))
	for k := range a.panes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// PaneInfo describes an open shader pane.
type PaneInfo struct {
	Key    string      `json:"key"`
	Shader string      `json:"shader"`
	Size   render.Size `json:"pixels"`
	Error  string      `json:"error,omitempty"`
}

// Panes is every open shader pane, by key.
func (a *App) Panes() []PaneInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []PaneInfo
	for _, k := range a.paneKeysLocked() {
		p := a.panes[k]
		out = append(out, PaneInfo{Key: k, Shader: p.shader, Size: p.pixels(), Error: p.err})
	}
	return out
}

// Frame is this tick's draws: every open pane whose shader has compiled, all reading one snapshot of the dials
// and clock. render.Engine calls it on the render thread.
func (a *App) Frame() []render.Draw {
	snap := a.State.Snapshot()
	a.mu.Lock()
	defer a.mu.Unlock()
	dt := 0.0
	if a.last >= 0 {
		dt = math.Max(snap.Time-a.last, 0)
	}
	var draws []render.Draw
	for _, k := range a.paneKeysLocked() {
		p := a.panes[k]
		if !a.status[p.shader].Live {
			continue
		}
		size := p.pixels()
		f := msl.Frame{
			Time:       float32(snap.Time),
			TimeDelta:  float32(dt),
			Frame:      a.frame,
			Resolution: [2]float32{float32(size.W), float32(size.H)},
			PixelRatio: float32(p.scale),
			Mouse:      p.mouse.Vec(),
		}
		draws = append(draws, render.Draw{Key: k, Shader: p.shader, Size: size, Uniforms: msl.Pack(f, snap.Values)})
	}
	a.last = snap.Time
	a.frame++
	return draws
}

// Report takes the results of drawing Frame's draws; a pane whose error changes is redrawn with the error shown.
func (a *App) Report(draws []render.Draw, errs []error) {
	var changed []string
	a.mu.Lock()
	for i, d := range draws {
		p := a.panes[d.Key]
		if p == nil || i >= len(errs) {
			continue
		}
		msg := ""
		if errs[i] != nil {
			msg = errs[i].Error()
		}
		if msg != p.err {
			p.err = msg
			changed = append(changed, d.Key)
		}
	}
	a.mu.Unlock()
	for _, k := range changed {
		a.refreshPane(k)
	}
}

func (a *App) refreshPanesShowing(shader string) {
	a.mu.Lock()
	var keys []string
	for k, p := range a.panes {
		if p.shader == shader {
			keys = append(keys, k)
		}
	}
	a.mu.Unlock()
	slices.Sort(keys)
	for _, k := range keys {
		a.refreshPane(k)
	}
}
