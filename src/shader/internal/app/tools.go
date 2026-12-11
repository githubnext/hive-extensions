package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/githubnext/hive-extensions/src/shader/internal/msl"
	"github.com/githubnext/hive-extensions/src/shader/internal/uniforms"
)

// Tool is an MCP tool definition.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

const shaderContract = "A shader file defines `float4 mainImage(float2 fragCoord, constant ShaderUniforms& u)` in Metal " +
	"Shading Language (metal_stdlib is included, `using namespace metal`). fragCoord is in pixels, origin bottom-left. " +
	"u has iTime, iTimeDelta, iFrame, iResolution (float2, pixels), iPixelRatio, iMouse (float4, ShaderToy " +
	"convention; xy also follows hover) and one float per dial (u.speed, u.scale, u.hue, u.distortion, …). " +
	"Helpers: " + msl.Helpers + "."

// Tools are the MCP tools agents use to drive the shaders. The manifest lists the same names.
var Tools = []Tool{
	{
		Name: "shader_status",
		Description: "List the shader panes, every shader with its compile status, the dials with their values and " +
			"ranges, and the clock.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
	},
	{
		Name: "shader_set_uniforms",
		Description: "Move dials (named float uniforms shared by every pane) and control the clock. Values are clamped " +
			"to each dial's range and glide there over glide_ms (default 350; 0 jumps).",
		InputSchema: json.RawMessage(`{"type":"object","properties":{
"values":{"type":"object","additionalProperties":{"type":"number"},"description":"dial name to value, e.g. {\"speed\":2,\"hue\":0.6}"},
"glide_ms":{"type":"number","minimum":0,"maximum":10000},
"paused":{"type":"boolean","description":"stop or restart iTime"},
"rewind":{"type":"boolean","description":"set iTime back to 0"},
"reset":{"type":"boolean","description":"move every dial back to its default"}},
"additionalProperties":false}`),
	},
	{
		Name: "shader_define_dial",
		Description: "Add a dial (a named float uniform shaders read as u.<name>, with a slider in the dials pane), or " +
			"change an existing dial's label and range. A shader must be rewritten (shader_write) to read a new dial.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{
"name":{"type":"string","pattern":"^[A-Za-z][A-Za-z0-9_]{0,31}$"},
"label":{"type":"string"},
"min":{"type":"number"},"max":{"type":"number"},"default":{"type":"number"}},
"required":["name","min","max"],"additionalProperties":false}`),
	},
	{
		Name:        "shader_read",
		Description: "Read a shader's .metal source. " + shaderContract,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}},"required":["name"],"additionalProperties":false}`),
	},
	{
		Name: "shader_write",
		Description: "Create or replace a shader's .metal source and compile it. Panes showing it switch to the new " +
			"program at once; if it doesn't compile they keep the last good one and the result is Metal's error. " +
			shaderContract,
		InputSchema: json.RawMessage(`{"type":"object","properties":{
"name":{"type":"string","pattern":"^[a-z0-9][a-z0-9_-]{0,63}$"},
"source":{"type":"string"}},
"required":["name","source"],"additionalProperties":false}`),
	},
	{
		Name: "shader_show",
		Description: fmt.Sprintf("Show a shader in a pane: pass pane (a key from shader_status) to swap that pane's "+
			"shader, or leave it out to open a new pane (at most %d draw at once).", MaxPanes),
		InputSchema: json.RawMessage(`{"type":"object","properties":{
"shader":{"type":"string"},"pane":{"type":"string"}},
"required":["shader"],"additionalProperties":false}`),
	},
}

// ToolError is a tool call that ran and failed: the text goes back to the agent with isError set.
type ToolError struct{ Msg string }

func (e *ToolError) Error() string { return e.Msg }

func toolErr(f string, a ...any) error { return &ToolError{fmt.Sprintf(f, a...)} }

func decode(args json.RawMessage, v any) error {
	if len(bytes.TrimSpace(args)) == 0 {
		args = json.RawMessage(`{}`)
	}
	d := json.NewDecoder(bytes.NewReader(args))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return toolErr("arguments: %v", err)
	}
	return nil
}

func pretty(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}

// CallTool runs a tool. A *ToolError is the tool failing (reported to the agent); any other error means no such
// tool.
func (a *App) CallTool(name string, args json.RawMessage) (string, error) {
	switch name {
	case "shader_status":
		if err := decode(args, &struct{}{}); err != nil {
			return "", err
		}
		snap := a.State.Snapshot()
		return pretty(map[string]any{
			"panes":   a.Panes(),
			"shaders": a.Statuses(),
			"dials":   a.State.Dials(),
			"clock":   map[string]any{"iTime": snap.Time, "paused": snap.Paused},
			"folder":  a.Lib.Dir,
		}), nil

	case "shader_set_uniforms":
		var in struct {
			Values  map[string]float64 `json:"values"`
			GlideMS *float64           `json:"glide_ms"`
			Paused  *bool              `json:"paused"`
			Rewind  bool               `json:"rewind"`
			Reset   bool               `json:"reset"`
		}
		if err := decode(args, &in); err != nil {
			return "", err
		}
		glide := uniforms.Glide
		if in.GlideMS != nil {
			if *in.GlideMS < 0 || *in.GlideMS > 10000 {
				return "", toolErr("glide_ms must be between 0 and 10000")
			}
			glide = time.Duration(*in.GlideMS * float64(time.Millisecond))
		}
		if in.Reset {
			a.State.Reset()
		}
		if len(in.Values) > 0 {
			if err := a.State.Set(in.Values, glide); err != nil {
				return "", toolErr("%v", err)
			}
		}
		if in.Paused != nil {
			a.State.Pause(*in.Paused)
		}
		if in.Rewind {
			a.State.Rewind()
		}
		return pretty(map[string]any{"dials": a.State.Dials(), "paused": a.State.Snapshot().Paused}), nil

	case "shader_define_dial":
		var in struct {
			Name    string   `json:"name"`
			Label   string   `json:"label"`
			Min     *float64 `json:"min"`
			Max     *float64 `json:"max"`
			Default *float64 `json:"default"`
		}
		if err := decode(args, &in); err != nil {
			return "", err
		}
		if in.Min == nil || in.Max == nil {
			return "", toolErr("min and max are required")
		}
		d := uniforms.Dial{Name: in.Name, Label: in.Label, Min: *in.Min, Max: *in.Max, Default: *in.Min}
		if in.Default != nil {
			d.Default = *in.Default
		}
		added, err := a.State.Define(d)
		if err != nil {
			return "", toolErr("%v", err)
		}
		if added {
			// Shaders that failed may have been waiting for this dial.
			for n, st := range a.Statuses() {
				if st.State == "error" {
					_ = a.Compile(n)
				}
			}
			return fmt.Sprintf("Added dial %s; shaders read it as u.%s once rewritten with shader_write.", in.Name, in.Name), nil
		}
		return fmt.Sprintf("Updated dial %s.", in.Name), nil

	case "shader_read":
		var in struct {
			Name string `json:"name"`
		}
		if err := decode(args, &in); err != nil {
			return "", err
		}
		src, err := a.Lib.Read(in.Name)
		if err != nil {
			return "", toolErr("%v", err)
		}
		return src, nil

	case "shader_write":
		var in struct {
			Name   string `json:"name"`
			Source string `json:"source"`
		}
		if err := decode(args, &in); err != nil {
			return "", err
		}
		if strings.TrimSpace(in.Source) == "" {
			return "", toolErr("source is empty")
		}
		if err := a.Lib.Write(in.Name, in.Source); err != nil {
			return "", toolErr("%v", err)
		}
		a.Lib.Fresh(in.Name, in.Source)
		if err := a.compileSource(in.Name, in.Source); err != nil {
			return "", toolErr("Saved %s.metal, but it doesn't compile; panes keep the last good program.\n%v", in.Name, err)
		}
		if a.Statuses()[in.Name].State == "unchecked" {
			return fmt.Sprintf("Saved %s.metal. Not compiled: Metal needs macOS.", in.Name), nil
		}
		return fmt.Sprintf("Saved and compiled %s.metal.", in.Name), nil

	case "shader_show":
		var in struct {
			Shader string `json:"shader"`
			Pane   string `json:"pane"`
		}
		if err := decode(args, &in); err != nil {
			return "", err
		}
		key, err := a.Show(in.Shader, in.Pane)
		if err != nil {
			return "", toolErr("%v", err)
		}
		return fmt.Sprintf("Showing %s in pane %s.", in.Shader, key), nil
	}
	return "", fmt.Errorf("no tool %q", name)
}
