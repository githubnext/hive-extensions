package shaderext

import (
	"encoding/json"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/githubnext/hive-extensions/src/shader/internal/app"
	"github.com/githubnext/hive-extensions/src/shader/internal/msl"
	"github.com/githubnext/hive-extensions/src/shader/internal/uniforms"
)

// Metal can't run here, so this checks what it can: each starter assembles, and reads only uniforms that exist.
func TestStarters(t *testing.T) {
	var dials []string
	for _, d := range uniforms.Defaults {
		dials = append(dials, d.Name)
	}
	decl := msl.Struct(dials)
	member := regexp.MustCompile(`\bu\.([A-Za-z_][A-Za-z0-9_]*)`)
	names, _ := fs.Glob(Starters(), "*.metal")
	if len(names) < 3 {
		t.Fatalf("%d starters", len(names))
	}
	for _, n := range names {
		src, _ := fs.ReadFile(Starters(), n)
		name := strings.TrimSuffix(n, ".metal")
		if _, err := msl.Assemble(name, string(src), dials); err != nil {
			t.Errorf("%s: %v", n, err)
		}
		for _, m := range member.FindAllStringSubmatch(string(src), -1) {
			if !strings.Contains(decl, " "+m[1]+";") {
				t.Errorf("%s reads u.%s, which ShaderUniforms doesn't declare", n, m[1])
			}
		}
		if strings.Count(string(src), "{") != strings.Count(string(src), "}") {
			t.Errorf("%s: unbalanced braces", n)
		}
	}
}

// The manifest declares the views and tools the program serves.
func TestManifestMatchesProgram(t *testing.T) {
	data, err := os.ReadFile("hive-extension.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Run         []string `json:"run"`
		API         string   `json:"api"`
		Contributes struct {
			Views []struct {
				ID string `json:"id"`
			} `json:"views"`
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"contributes"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(m.Run, []string{"./bin/shader"}) || m.API != "1.8" {
		t.Errorf("run %v api %s", m.Run, m.API)
	}
	var views, tools, want []string
	for _, v := range m.Contributes.Views {
		views = append(views, v.ID)
	}
	if !slices.Equal(views, []string{app.ShaderView, app.DialsView}) {
		t.Errorf("manifest views %v", views)
	}
	for _, v := range m.Contributes.Tools {
		tools = append(tools, v.Name)
	}
	for _, tl := range app.Tools {
		want = append(want, tl.Name)
		var schema map[string]any
		if err := json.Unmarshal(tl.InputSchema, &schema); err != nil {
			t.Errorf("%s input schema: %v", tl.Name, err)
		}
	}
	if !slices.Equal(tools, want) {
		t.Errorf("manifest tools %v, program serves %v", tools, want)
	}
}
