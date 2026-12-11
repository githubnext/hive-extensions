package app

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// Block is one block of a blocks view. A shader pane is one "surface" block (Hive's native GPU surface, keyed by
// the pane) with a caption and a picker; the dials pane is sliders and buttons.
type Block struct {
	Type    string   `json:"type"` // surface, heading, text, slider, button, select
	ID      string   `json:"id,omitempty"`
	Key     string   `json:"key,omitempty"` // surface: the key PresentIOSurface and ClearSurface use
	Text    string   `json:"text,omitempty"`
	Label   string   `json:"label,omitempty"`
	Tone    string   `json:"tone,omitempty"` // text: "muted", "warning" or "error"
	Min     *float64 `json:"min,omitempty"`
	Max     *float64 `json:"max,omitempty"`
	Step    *float64 `json:"step,omitempty"`
	Value   any      `json:"value,omitempty"`
	Options []string `json:"options,omitempty"`
}

// Text is a text block.
func Text(s, tone string) Block { return Block{Type: "text", Text: s, Tone: tone} }

func f64(v float64) *float64 { return &v }

// PaneBlocks is what a shader pane shows.
func (a *App) PaneBlocks(key string) []Block {
	a.mu.Lock()
	p := a.panes[key]
	if p == nil {
		a.mu.Unlock()
		return nil
	}
	shader, perr, size := p.shader, p.err, p.pixels()
	st := a.status[shader]
	a.mu.Unlock()

	blocks := []Block{{Type: "surface", Key: key}}
	caption := fmt.Sprintf("%s · %d×%d", shader, size.W, size.H)
	if shader == "" {
		caption = "No shaders yet: write one with shader_write."
	}
	blocks = append(blocks,
		Block{Type: "select", ID: "shader", Label: "Shader", Value: shader, Options: a.Lib.Names()},
		Text(caption, "muted"))
	switch {
	case st.State == "error":
		blocks = append(blocks, Text(st.Error, "error"))
	case st.State == "unchecked":
		blocks = append(blocks, Text("Not compiled: Metal needs macOS.", "warning"))
	case perr != "":
		blocks = append(blocks, Text(perr, "error"))
	}
	return blocks
}

// DialsBlocks is what the dials pane shows.
func (a *App) DialsBlocks() []Block {
	snap := a.State.Snapshot()
	blocks := []Block{{Type: "heading", Text: "Dials"}}
	for _, d := range a.State.Dials() {
		step := (d.Max - d.Min) / 200
		blocks = append(blocks, Block{
			Type: "slider", ID: "dial:" + d.Name, Label: d.Label,
			Min: f64(d.Min), Max: f64(d.Max), Step: f64(step), Value: d.Value,
		})
	}
	play := "Pause"
	if snap.Paused {
		play = "Play"
	}
	blocks = append(blocks,
		Block{Type: "button", ID: "pause", Label: play},
		Block{Type: "button", ID: "rewind", Label: "Rewind"},
		Block{Type: "button", ID: "reset", Label: "Reset dials"},
		Text(fmt.Sprintf("iTime %s", time.Duration(snap.Time*float64(time.Second)).Truncate(100*time.Millisecond)), "muted"),
		Block{Type: "heading", Text: "Shaders"},
	)
	st := a.Statuses()
	names := make([]string, 0, len(st))
	for n := range st {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		s := st[n]
		switch s.State {
		case "error":
			blocks = append(blocks, Text(n+": "+firstLine(s.Error), "error"))
		case "unchecked":
			blocks = append(blocks, Text(n+": not compiled (no Metal here)", "warning"))
		default:
			blocks = append(blocks, Text(n+": ok", "muted"))
		}
	}
	return blocks
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i] + " …"
	}
	return s
}

func (a *App) refreshPane(key string) {
	if b := a.PaneBlocks(key); b != nil {
		a.host.UpdateView(key, b)
	}
}

func (a *App) refreshDials() {
	a.mu.Lock()
	keys := make([]string, 0, len(a.dials))
	for k := range a.dials {
		keys = append(keys, k)
	}
	a.mu.Unlock()
	if len(keys) == 0 {
		return
	}
	sort.Strings(keys)
	b := a.DialsBlocks()
	for _, k := range keys {
		a.host.UpdateView(k, b)
	}
}

// Action handles a control in one of the views: a slider moved, a button pressed, a shader picked.
func (a *App) Action(key, id string, value any) error {
	switch {
	case id == "shader":
		name, ok := value.(string)
		if !ok {
			return fmt.Errorf("shader: want a name, got %v", value)
		}
		_, err := a.Show(name, key)
		return err
	case strings.HasPrefix(id, "dial:"):
		v, ok := value.(float64)
		if !ok {
			return fmt.Errorf("%s: want a number, got %v", id, value)
		}
		// A person dragging a slider is already moving smoothly: no glide.
		return a.State.Set(map[string]float64{strings.TrimPrefix(id, "dial:"): v}, 0)
	case id == "pause":
		a.State.Pause(!a.State.Snapshot().Paused)
	case id == "rewind":
		a.State.Rewind()
	case id == "reset":
		a.State.Reset()
	default:
		return fmt.Errorf("no control %q", id)
	}
	return nil
}
