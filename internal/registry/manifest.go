package registry

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/githubnext/hive-extensions/client"
	"github.com/githubnext/hive-extensions/hostapi"
)

// ManifestFile is an extension's manifest, as Hive names it.
const ManifestFile = "hive-extension.json"

// Manifest is the part of hive-extension.json the registry checks. Hive checks the rest (contributes, views,
// tools…) when it loads the extension; the registry keeps the whole file in the index as written.
type Manifest struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	API         json.RawMessage   `json:"api"` // "1.6", or the legacy number 1
	Formerly    []string          `json:"formerly,omitempty"`
	Type        string            `json:"type,omitempty"`
	Description string            `json:"description,omitempty"`
	Run         []string          `json:"run,omitempty"`
	Permissions []string          `json:"permissions,omitempty"`
	Uses        []string          `json:"uses,omitempty"`
	Preview     []string          `json:"preview,omitempty"`
	Why         map[string]string `json:"why,omitempty"`
}

// APILevel is the manifest's api as a string ("1" for the legacy number).
func (m *Manifest) APILevel() string {
	var s string
	if json.Unmarshal(m.API, &s) == nil {
		return s
	}
	var n json.Number
	if json.Unmarshal(m.API, &n) == nil {
		return n.String()
	}
	return ""
}

// ParseManifest reads a manifest's bytes.
func ParseManifest(data []byte) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", ManifestFile, err)
	}
	return &m, nil
}

// CheckManifest holds a version's manifest to the registry's rules: it's the version the record lists, under the
// record's name, for an API this registry's host table speaks, every capability known and every sensitive or risky
// one explained, no kernel-only capability, and a run line the build produces. It returns the resolved
// capabilities with the problems.
func CheckManifest(m *Manifest, rec *Record, v RecordVersion, table *hostapi.Table, pol Policy) (client.Capabilities, []string) {
	var ps []string
	bad := func(f string, a ...any) { ps = append(ps, fmt.Sprintf(f, a...)) }
	_, name := SplitID(rec.ID)

	if m.ID != name {
		bad("manifest id %q isn't the record's name %q", m.ID, name)
	}
	if strings.TrimSpace(m.Name) == "" {
		bad("manifest has no name")
	}
	if m.Version != v.Version {
		bad("manifest version %q isn't the record's %q", m.Version, v.Version)
	}
	api := m.APILevel()
	if err := client.APISupported(api, table.API); err != nil {
		bad("api %q: %v (the registry checks against host API %s)", api, err, table.API)
	}

	for _, p := range m.Permissions {
		if !slices.Contains(table.Permissions, p) {
			bad("permissions names %q, which isn't one of Hive's permissions", p)
		}
	}
	for _, n := range m.Uses {
		if _, ok := table.Named(n); !ok {
			bad("uses names %q, which isn't one of Hive's capabilities", n)
		}
	}
	var caps client.Capabilities
	caps.Power = "normal"
	caps.Permissions = append([]string{}, m.Permissions...)
	sort.Strings(caps.Permissions)
	caps.Permissions = slices.Compact(caps.Permissions)
	for _, c := range table.Capabilities {
		if !slices.Contains(m.Uses, c.Name) && !(c.Permission != "" && slices.Contains(m.Permissions, c.Permission)) {
			continue
		}
		why := strings.TrimSpace(m.Why[c.Name])
		caps.Used = append(caps.Used, client.UsedCapability{Name: c.Name, Power: c.Power, Stability: c.Stability, Why: why})
		if client.PowerRank(c.Power) > client.PowerRank(caps.Power) {
			caps.Power = c.Power
		}
		if c.Power != "normal" && why == "" {
			bad("uses %s capability %q with no why: say why it needs it in why[%q]", c.Power, c.Name, c.Name)
		}
		if c.Stability == "preview" && !slices.Contains(m.Preview, c.Name) {
			bad("uses preview capability %q without listing it in preview", c.Name)
		}
		if c.Stability == "kernel-only" {
			bad("uses kernel-only capability %q, which only extensions shipped inside Hive may", c.Name)
		}
	}
	if caps.Used == nil {
		caps.Used = []client.UsedCapability{}
	}
	for _, n := range m.Preview {
		c, ok := table.Named(n)
		if !ok {
			bad("preview names %q, which isn't one of Hive's capabilities", n)
		} else if c.Stability != "preview" {
			bad("preview names %q, which is %s, not preview", n, c.Stability)
		}
	}
	for n := range m.Why {
		if !slices.ContainsFunc(caps.Used, func(u client.UsedCapability) bool { return u.Name == n }) {
			bad("why explains %q, which it doesn't use (uses or permissions)", n)
		}
	}

	switch rec.Build.Kind {
	case KindGo:
		want := rec.Build.Output
		if len(m.Run) == 0 || strings.TrimPrefix(m.Run[0], "./") != want {
			bad("run must start with ./%s, the program the registry builds", want)
		}
	case KindScript:
		if len(m.Run) > 0 {
			r := m.Run[0]
			switch {
			case strings.HasPrefix(r, "builtin:"):
				bad("run %q: builtin programs ship inside Hive, not from the registry", r)
			case !strings.Contains(r, "/") && !slices.Contains(pol.ScriptInterpreters, r):
				bad("run %q: a script extension runs one of %s, or a script in its folder", r, strings.Join(pol.ScriptInterpreters, ", "))
			}
		}
	}
	return caps, ps
}
