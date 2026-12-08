// Package registry is the hive-extensions tooling: it loads the registry's source files (publishers, extension
// records, revocations, policy, keys), checks them, fetches and checks each version's pinned source, builds
// deterministic archives, signs them, and generates the published v1 index and revocation list.
package registry

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/githubnext/hive-extensions/client"
	"github.com/githubnext/hive-extensions/schemas"
)

// Publisher is publishers/<id>.json.
type Publisher struct {
	Schema      string   `json:"$schema,omitempty"`
	ID          string   `json:"id"`
	DisplayName string   `json:"displayName"`
	FirstParty  bool     `json:"firstParty"`
	Maintainers []string `json:"maintainers"`
	Sources     []string `json:"sources"`
	Contact     string   `json:"contact,omitempty"`
}

// Record is extensions/<publisher>/<name>.json.
type Record struct {
	Schema      string          `json:"$schema,omitempty"`
	ID          string          `json:"id"`
	DisplayName string          `json:"displayName,omitempty"`
	Formerly    []string        `json:"formerly,omitempty"`
	Homepage    string          `json:"homepage,omitempty"`
	Source      client.Source   `json:"source"`
	Build       BuildSpec       `json:"build"`
	Versions    []RecordVersion `json:"versions"`

	File string `json:"-"` // repo-relative path it was read from
}

// BuildSpec is how the registry turns source into artifacts.
type BuildSpec struct {
	Kind   string `json:"kind"` // KindScript or KindGo
	Go     string `json:"go,omitempty"`
	Module string `json:"module,omitempty"`
	Main   string `json:"main,omitempty"`
	Output string `json:"output,omitempty"`
}

// Build kinds.
const (
	KindScript = "script"
	KindGo     = "go"
)

// Platforms the build produces.
func (b BuildSpec) Platforms() []string {
	if b.Kind == KindGo {
		return client.GoPlatforms
	}
	return []string{client.PlatformAny}
}

// RecordVersion is one version to build: its pinned commit, and for a third-party exception its review.
type RecordVersion struct {
	Version    string         `json:"version"`
	Commit     string         `json:"commit"`
	Escalation string         `json:"escalation,omitempty"`
	Review     *client.Review `json:"review,omitempty"`
}

// RevocationFile is revocations/<publisher>/<name>.json.
type RevocationFile struct {
	Schema      string            `json:"$schema,omitempty"`
	ID          string            `json:"id"`
	Revocations []RevocationEntry `json:"revocations"`

	File string `json:"-"`
}

// RevocationEntry is one revocation as written in the repo.
type RevocationEntry struct {
	Versions []string `json:"versions"`
	Severity string   `json:"severity"`
	Action   string   `json:"action"`
	Reason   string   `json:"reason"`
	Revoked  string   `json:"revoked"`
	Advisory string   `json:"advisory,omitempty"`
}

// Policy is policy/registry.json.
type Policy struct {
	Schema             string   `json:"$schema,omitempty"`
	Reviewers          []string `json:"reviewers"`
	ReservedPublishers []string `json:"reservedPublishers"`
	ScriptInterpreters []string `json:"scriptInterpreters"`
	Limits             Limits   `json:"limits"`
	RevokedTTLDays     int      `json:"revokedTTLDays"`
}

// Limits bound an archive.
type Limits struct {
	MaxArchiveBytes int64 `json:"maxArchiveBytes"`
	MaxFiles        int   `json:"maxFiles"`
	MaxFileBytes    int64 `json:"maxFileBytes"`
}

// Repo is a registry checkout, loaded.
type Repo struct {
	Root        string
	Policy      Policy
	Keys        client.Keyset
	Publishers  map[string]*Publisher
	Records     []*Record // sorted by id
	Revocations []*RevocationFile
}

// Record is the record with id, or nil.
func (r *Repo) Record(id string) *Record {
	for _, rec := range r.Records {
		if rec.ID == id {
			return rec
		}
	}
	return nil
}

// Problem is one thing wrong, in a file.
type Problem struct {
	File string
	Msg  string
}

func (p Problem) String() string { return p.File + ": " + p.Msg }

// Problems is a list of Problem, as an error.
type Problems []Problem

func (ps Problems) Error() string {
	var b strings.Builder
	for i, p := range ps {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(p.String())
	}
	return b.String()
}

// Err is ps as an error, nil when empty.
func (ps Problems) Err() error {
	if len(ps) == 0 {
		return nil
	}
	return ps
}

// readStrict validates path's JSON against schema, then decodes it refusing unknown fields.
func readStrict(root, rel, schema string, v any) error {
	data, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		return err
	}
	if err := schemas.Validate(schema, data); err != nil {
		return fmt.Errorf("schema: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// Load reads the registry at root. Every file is checked against its schema; a file that fails is reported and
// left out, so one bad record doesn't hide the problems of the others.
func Load(root string) (*Repo, Problems) {
	r := &Repo{Root: root, Publishers: map[string]*Publisher{}}
	var ps Problems
	add := func(file string, err error) { ps = append(ps, Problem{file, err.Error()}) }

	if err := readStrict(root, "policy/registry.json", schemas.Policy, &r.Policy); err != nil {
		add("policy/registry.json", err)
	}
	var keys struct {
		Schema string       `json:"$schema,omitempty"`
		Keys   []client.Key `json:"keys"`
	}
	if err := readStrict(root, "keys/registry.json", schemas.Keys, &keys); err != nil {
		add("keys/registry.json", err)
	}
	r.Keys = client.Keyset{Keys: keys.Keys}
	for _, rel := range glob(root, "publishers", 1) {
		var p Publisher
		if err := readStrict(root, rel, schemas.Publisher, &p); err != nil {
			add(rel, err)
			continue
		}
		r.Publishers[p.ID] = &p
		if want := "publishers/" + p.ID + ".json"; rel != want {
			add(rel, fmt.Errorf("publisher %q belongs in %s", p.ID, want))
		}
	}
	for _, rel := range glob(root, "extensions", 2) {
		rec := &Record{File: rel}
		if err := readStrict(root, rel, schemas.Record, rec); err != nil {
			add(rel, err)
			continue
		}
		if want := "extensions/" + rec.ID + ".json"; rel != want {
			add(rel, fmt.Errorf("record %q belongs in %s", rec.ID, want))
		}
		r.Records = append(r.Records, rec)
	}
	sort.Slice(r.Records, func(i, j int) bool { return r.Records[i].ID < r.Records[j].ID })
	for _, rel := range glob(root, "revocations", 2) {
		rf := &RevocationFile{File: rel}
		if err := readStrict(root, rel, schemas.Revocation, rf); err != nil {
			add(rel, err)
			continue
		}
		if want := "revocations/" + rf.ID + ".json"; rel != want {
			add(rel, fmt.Errorf("revocations for %q belong in %s", rf.ID, want))
		}
		r.Revocations = append(r.Revocations, rf)
	}
	return r, ps
}

// glob lists the .json files exactly depth folders below root/dir, repo-relative with slashes. Files at any
// other depth are reported by Check (stray).
func glob(root, dir string, depth int) []string {
	var out []string
	base := filepath.Join(root, dir)
	_ = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".json") {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if strings.Count(rel, "/") == depth {
			out = append(out, rel)
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// strays are files under dir not at depth (a record at extensions/foo.json): never silently ignored.
func strays(root, dir string, depth int) []string {
	var out []string
	_ = filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if filepath.Base(rel) == "README.md" || filepath.Base(rel) == ".gitkeep" {
			return nil
		}
		if !strings.HasSuffix(rel, ".json") || strings.Count(rel, "/") != depth {
			out = append(out, rel)
		}
		return nil
	})
	return out
}
