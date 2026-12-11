package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/githubnext/hive-extensions/src/shader/internal/app"
	"github.com/githubnext/hive-extensions/src/shader/internal/render"
	"github.com/githubnext/hive-extensions/src/shader/internal/uniforms"
)

type direct struct{ p render.Presenter }

func (d direct) Do(f func(render.Presenter)) error { f(d.p); return nil }

func TestSession(t *testing.T) {
	var out bytes.Buffer
	c := NewConn(&out)
	src := "float4 mainImage(float2 fragCoord, constant ShaderUniforms& u) { return float4(1.0); }"
	a, err := app.New(c, direct{render.NewStub(c)}, uniforms.New(nil), t.TempDir(),
		fstest.MapFS{"plasma.metal": {Data: []byte(src)}})
	if err != nil {
		t.Fatal(err)
	}
	a.LoadAll()
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize"}`,
		`{"jsonrpc":"2.0","method":"view/open","params":{"view":"shader","key":"p1","width":400,"height":300,"scale":2}}`,
		`{"jsonrpc":"2.0","method":"view/input","params":{"key":"p1","kind":"move","x":5,"y":5}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"shader_set_uniforms","arguments":{"values":{"speed":2}}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"shader_set_uniforms","arguments":{"values":{"nope":2}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"no_such_tool"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"view/close","params":{"key":"p1"}}`,
		`not json`,
		`{"jsonrpc":"2.0","id":6,"method":"shutdown"}`,
		`{"jsonrpc":"2.0","id":7,"method":"initialize"}`,
	}, "\n")
	if err := Serve(context.Background(), strings.NewReader(in), c, a); err != nil {
		t.Fatal(err)
	}

	byID := map[string]map[string]any{}
	var methods []string
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("bad output line %q", line)
		}
		if id, ok := m["id"]; ok {
			b, _ := json.Marshal(id)
			byID[string(b)] = m
		} else {
			methods = append(methods, m["method"].(string))
		}
	}
	if tools := byID["1"]["result"].(map[string]any)["tools"].([]any); len(tools) != len(app.Tools) {
		t.Errorf("initialize lists %d tools", len(tools))
	}
	if r := byID["2"]["result"].(map[string]any); r["isError"] != false {
		t.Errorf("set speed: %v", r)
	}
	if r := byID["3"]["result"].(map[string]any); r["isError"] != true {
		t.Errorf("an unknown dial is a tool error the agent sees: %v", r)
	}
	if e := byID["4"]["error"].(map[string]any); e["code"] != float64(-32602) {
		t.Errorf("unknown tool: %v", e)
	}
	if _, ok := byID["5"]["result"]; !ok {
		t.Errorf("view/close needs a null result: %v", byID["5"])
	}
	if e := byID["null"]["error"].(map[string]any); e["code"] != float64(-32700) {
		t.Errorf("parse error: %v", byID["null"])
	}
	if _, ok := byID["7"]; ok {
		t.Error("kept reading after shutdown")
	}
	if !strings.Contains(strings.Join(methods, ","), "view/update") || !strings.Contains(strings.Join(methods, ","), "surface/clear") {
		t.Errorf("notifications: %v", methods)
	}
	if v := a.State.Dials()[0]; v.Value != 2 {
		t.Errorf("speed %v", v.Value)
	}
}
