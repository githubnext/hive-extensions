// Package hostapi is the registry's copy of Hive's host capability table and manifest permissions
// (capabilities.json), taken from Hive's internal/ext by scripts/sync-capabilities.sh. Hive's table is internal to
// its module, so the registry carries a snapshot and checks manifests against the API level it names.
package hostapi

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
)

//go:embed capabilities.json
var raw []byte

// Table is capabilities.json.
type Table struct {
	Comment      string       `json:"$comment,omitempty"`
	API          string       `json:"api"`
	Source       Source       `json:"source"`
	Permissions  []string     `json:"permissions"`
	Capabilities []Capability `json:"capabilities"`
}

// Source is the Hive commit the table was taken from.
type Source struct {
	Repo   string `json:"repo"`
	Commit string `json:"commit"`
}

// Capability is one row of Hive's table.
type Capability struct {
	Name       string `json:"name"`
	Power      string `json:"power"`
	Stability  string `json:"stability"`
	Permission string `json:"permission,omitempty"`
	Summary    string `json:"summary"`
}

// Load is the embedded table.
func Load() (*Table, error) { return Parse(raw) }

// Raw is the embedded file's bytes.
func Raw() []byte { return raw }

// Parse reads a table.
func Parse(data []byte) (*Table, error) {
	var t Table
	if err := json.Unmarshal(data, &t); err != nil {
		return nil, fmt.Errorf("capabilities.json: %w", err)
	}
	if t.API == "" || len(t.Capabilities) == 0 {
		return nil, fmt.Errorf("capabilities.json: no api or capabilities")
	}
	return &t, nil
}

// Named is the capability called name.
func (t *Table) Named(name string) (Capability, bool) {
	i := slices.IndexFunc(t.Capabilities, func(c Capability) bool { return c.Name == name })
	if i < 0 {
		return Capability{}, false
	}
	return t.Capabilities[i], true
}
