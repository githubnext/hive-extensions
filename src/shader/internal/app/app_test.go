package app

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/githubnext/hive-extensions/src/shader/internal/msl"
	"github.com/githubnext/hive-extensions/src/shader/internal/render"
	"github.com/githubnext/hive-extensions/src/shader/internal/uniforms"
	"github.com/githubnext/hive-extensions/src/shader/internal/watch"
)

type host struct {
	mu       sync.Mutex
	views    map[string][]Block
	opened   []string
	presents []string
	cleared  []string
}

func (h *host) PresentIOSurface(key string, id uint32) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.presents = append(h.presents, fmt.Sprintf("%s=%d", key, id))
}
func (h *host) ClearSurface(key string) {
	h.mu.Lock()
	h.cleared = append(h.cleared, key)
	h.mu.Unlock()
}
func (h *host) UpdateView(key string, b []Block) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.views[key] = b
}
func (h *host) OpenPane(view, key string) error {
	h.opened = append(h.opened, view+":"+key)
	return nil
}
func (h *host) Log(string) {}

// gpu stands in for Metal: a source containing BROKEN fails to compile, and each pane presents surface id 1.
type gpu struct {
	s        render.Surfaces
	compiled map[string]string
}

func (g *gpu) Compile(name, src string) error {
	if strings.Contains(src, "BROKEN") {
		return errors.New(name + ".metal:2:5: error: use of undeclared identifier 'BROKEN'")
	}
	g.compiled[name] = src
	return nil
}
func (g *gpu) Present(draws []render.Draw) []error {
	for _, d := range draws {
		g.s.PresentIOSurface(d.Key, 1)
	}
	return make([]error, len(draws))
}
func (g *gpu) Clear(key string) { g.s.ClearSurface(key) }
func (g *gpu) Close()           {}

type direct struct{ p render.Presenter }

func (d direct) Do(f func(render.Presenter)) error { f(d.p); return nil }

const good = "float4 mainImage(float2 fragCoord, constant ShaderUniforms& u) { return float4(u.hue); }\n"

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newApp(t *testing.T, p func(render.Surfaces) render.Presenter) (*App, *host, *clock) {
	t.Helper()
	h := &host{views: map[string][]Block{}}
	c := &clock{time.Unix(1000, 0)}
	starters := fstest.MapFS{}
	for _, n := range []string{"plasma", "rings", "sdf", "voronoi"} {
		starters[n+".metal"] = &fstest.MapFile{Data: []byte(good)}
	}
	a, err := New(h, direct{p(h)}, uniforms.New(c.now), t.TempDir(), starters)
	if err != nil {
		t.Fatal(err)
	}
	a.LoadAll()
	return a, h, c
}

func metalGPU(s render.Surfaces) render.Presenter { return &gpu{s: s, compiled: map[string]string{}} }

func call(t *testing.T, a *App, name, args string) (string, bool) {
	t.Helper()
	text, err := a.CallTool(name, json.RawMessage(args))
	var te *ToolError
	if errors.As(err, &te) {
		return te.Msg, true
	}
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return text, false
}

func f32(b []byte, off int) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(b[off:])) }

func TestPanesShareDialsAndClock(t *testing.T) {
	a, h, c := newApp(t, metalGPU)
	for i, k := range []string{"p1", "p2", "p3", "p4", "p5"} {
		if err := a.OpenView(ShaderView, k, 400+float64(i), 300, 2); err != nil {
			t.Fatal(err)
		}
	}
	panes := a.Panes()
	if len(panes) != MaxPanes {
		t.Fatalf("%d panes drawing, want %d", len(panes), MaxPanes)
	}
	seen := map[string]bool{}
	for _, p := range panes {
		seen[p.Shader] = true
	}
	if len(seen) != 4 {
		t.Errorf("four panes should open on four different shaders: %+v", panes)
	}
	if b := h.views["p5"]; len(b) != 1 || b[0].Tone != "warning" {
		t.Errorf("a fifth pane should say why it isn't drawing: %+v", b)
	}
	if b := h.views["p1"]; b[0].Type != "surface" || b[0].Key != "p1" {
		t.Errorf("a shader pane leads with its surface block: %+v", b)
	}

	a.Input("p2", uniforms.Pointer{Kind: "down", X: 10, Y: 300})
	call(t, a, "shader_set_uniforms", `{"values":{"hue":0.75},"glide_ms":0}`)
	c.t = c.t.Add(1500 * time.Millisecond)
	draws := a.Frame()
	if len(draws) != 4 {
		t.Fatalf("%d draws", len(draws))
	}
	hue := 48 + 4*2 // the third default dial
	for _, d := range draws {
		if f32(d.Uniforms, 24) != 1.5 || f32(d.Uniforms, hue) != 0.75 {
			t.Errorf("%s: iTime %v hue %v; every pane should read the same", d.Key, f32(d.Uniforms, 24), f32(d.Uniforms, hue))
		}
	}
	if d := draws[0]; d.Key != "p1" || d.Size != (render.Size{W: 800, H: 600}) || f32(d.Uniforms, 16) != 800 {
		t.Errorf("p1 is 400×300 points at 2x: %+v", d.Size)
	}
	if m := draws[1].Uniforms; f32(m, 0) != 20 || f32(m, 4) != 0 || f32(m, 8) != 20 {
		t.Errorf("p2's iMouse = %v %v %v", f32(m, 0), f32(m, 4), f32(m, 8))
	}
	if m := draws[0].Uniforms; f32(m, 0) != 0 {
		t.Error("the pointer over p2 leaked into p1")
	}

	a.CloseView("p1")
	if len(h.cleared) != 1 || h.cleared[0] != "p1" || len(a.Frame()) != 3 {
		t.Errorf("closing p1 should clear its surface and stop drawing it: %v", h.cleared)
	}
}

func TestWriteShowAndHotReload(t *testing.T) {
	a, h, _ := newApp(t, metalGPU)
	a.OpenView(DialsView, "dials", 300, 600, 2)
	a.OpenView(ShaderView, "p1", 400, 300, 2)

	msg, isErr := call(t, a, "shader_write", `{"name":"glow","source":"float4 mainImage(float2 fragCoord, constant ShaderUniforms& u) {\n    return BROKEN;\n}"}`)
	if !isErr || !strings.Contains(msg, "glow.metal:2:5") {
		t.Errorf("a shader that doesn't compile should return Metal's error: %v %q", isErr, msg)
	}
	if !blocksMention(h.views["dials"], "glow: glow.metal:2:5") {
		t.Errorf("the dials pane should show the error: %+v", h.views["dials"])
	}

	if msg, isErr := call(t, a, "shader_write", fmt.Sprintf(`{"name":"glow","source":%q}`, good)); isErr {
		t.Fatal(msg)
	}
	if msg, isErr := call(t, a, "shader_show", `{"shader":"glow","pane":"p1"}`); isErr {
		t.Fatal(msg)
	}
	if p := a.Panes()[0]; p.Shader != "glow" {
		t.Errorf("p1 shows %s", p.Shader)
	}

	// shader_show with no pane asks Hive for one, and the pane opens on that shader.
	msg, _ = call(t, a, "shader_show", `{"shader":"rings"}`)
	if len(h.opened) != 1 || !strings.Contains(msg, "shader-1") {
		t.Fatalf("opened %v, %q", h.opened, msg)
	}
	a.OpenView(ShaderView, "shader-1", 400, 300, 2)
	if p := a.Panes()[1]; p.Key != "shader-1" || p.Shader != "rings" {
		t.Errorf("new pane: %+v", p)
	}

	// An edit on disk (a person, or an agent's own file tools) recompiles once; the library's own write doesn't.
	w := watch.New(a.Lib.Dir, time.Millisecond)
	os.WriteFile(filepath.Join(a.Lib.Dir, "glow.metal"), []byte(strings.Replace(good, "u.hue", "BROKEN", 1)), 0o644)
	w.Scan()
	for _, ev := range w.Scan() {
		a.Reload(ev)
	}
	if st := a.Statuses()["glow"]; st.State != "error" {
		t.Errorf("hot reload didn't recompile glow: %+v", st)
	}
	if !blocksMention(h.views["p1"], "BROKEN") {
		t.Errorf("p1 should show glow's error: %+v", h.views["p1"])
	}
	// The pane keeps animating on glow's last good pipeline while the error shows.
	if d := a.Frame(); len(d) != 2 || d[0].Shader != "glow" {
		t.Errorf("draws after a failed reload: %+v", d)
	}

	// A shader that has never compiled has nothing to draw.
	call(t, a, "shader_write", `{"name":"neverok","source":"BROKEN"}`)
	call(t, a, "shader_show", `{"shader":"neverok","pane":"p1"}`)
	if d := a.Frame(); len(d) != 1 || d[0].Key != "shader-1" {
		t.Errorf("draws with a never-compiled shader: %+v", d)
	}
}

func TestDefineDialRecompilesFailures(t *testing.T) {
	a, _, _ := newApp(t, func(s render.Surfaces) render.Presenter { return &needsWarp{metalGPU(s).(*gpu)} })
	src := strings.Replace(good, "u.hue", "u.warp", 1)
	if _, isErr := call(t, a, "shader_write", fmt.Sprintf(`{"name":"warped","source":%q}`, src)); !isErr {
		t.Fatal("u.warp compiled before warp was a dial")
	}
	if msg, isErr := call(t, a, "shader_define_dial", `{"name":"warp","min":0,"max":4,"default":2}`); isErr {
		t.Fatal(msg)
	}
	if st := a.Statuses()["warped"]; st.State != "ok" {
		t.Errorf("defining warp should recompile warped: %+v", st)
	}
	if _, isErr := call(t, a, "shader_define_dial", `{"name":"iTime","min":0,"max":1}`); !isErr {
		t.Error("iTime accepted as a dial")
	}
	if _, isErr := call(t, a, "shader_set_uniforms", `{"values":{"nope":1}}`); !isErr {
		t.Error("unknown dial accepted")
	}
	if _, isErr := call(t, a, "shader_read", `{"name":"../../etc/passwd"}`); !isErr {
		t.Error("read outside the folder")
	}
}

// needsWarp fails to compile a program reading u.warp unless the struct declares it, as Metal would.
type needsWarp struct{ *gpu }

func (g *needsWarp) Compile(name, src string) error {
	if strings.Contains(src, "u.warp") && !strings.Contains(src, "float warp;") {
		return errors.New("no member named 'warp' in 'ShaderUniforms'")
	}
	return g.gpu.Compile(name, src)
}

func TestNoMetal(t *testing.T) {
	a, h, _ := newApp(t, render.NewStub)
	a.OpenView(ShaderView, "p1", 400, 300, 2)
	if st := a.Statuses()["plasma"]; st.State != "unchecked" {
		t.Errorf("without Metal a shader is unchecked, not broken: %+v", st)
	}
	if d := a.Frame(); len(d) != 0 {
		t.Errorf("nothing compiled, so nothing should draw: %d", len(d))
	}
	if !blocksMention(h.views["p1"], "Metal needs macOS") {
		t.Errorf("the pane should say why it's blank: %+v", h.views["p1"])
	}
	msg, isErr := call(t, a, "shader_write", fmt.Sprintf(`{"name":"glow","source":%q}`, good))
	if isErr || !strings.Contains(msg, "Not compiled") {
		t.Errorf("%v %q", isErr, msg)
	}
}

func TestActions(t *testing.T) {
	a, _, _ := newApp(t, metalGPU)
	a.OpenView(ShaderView, "p1", 400, 300, 2)
	if err := a.Action("dials", "dial:speed", 2.5); err != nil {
		t.Fatal(err)
	}
	if d := a.State.Dials()[0]; d.Name != "speed" || d.Value != 2.5 {
		t.Errorf("slider: %+v", d)
	}
	a.Action("dials", "pause", nil)
	if !a.State.Snapshot().Paused {
		t.Error("pause button didn't pause")
	}
	if err := a.Action("p1", "shader", "sdf"); err != nil || a.Panes()[0].Shader != "sdf" {
		t.Errorf("picker: %v %+v", err, a.Panes())
	}
	if a.Action("dials", "dial:speed", "fast") == nil || a.Action("dials", "nope", nil) == nil {
		t.Error("bad actions accepted")
	}
}

func TestToolsDocumentDials(t *testing.T) {
	// The fixed fields agents are told about must be the ones the struct declares.
	s := msl.Struct(nil)
	for _, f := range []string{"iTime", "iTimeDelta", "iFrame", "iResolution", "iPixelRatio", "iMouse"} {
		if !strings.Contains(shaderContract, f) || !strings.Contains(s, " "+f+";") {
			t.Errorf("%s isn't both documented and declared", f)
		}
	}
}

func blocksMention(bs []Block, s string) bool {
	for _, b := range bs {
		if strings.Contains(b.Text, s) {
			return true
		}
	}
	return false
}
