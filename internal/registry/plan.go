package registry

import (
	"strings"

	"github.com/githubnext/hive-extensions/client"
)

// Planned is a version to build.
type Planned struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Kind    string `json:"kind"`
	// Go is the toolchain a Go build pins (the workflow sets it up); Slug names its build artifact.
	Go   string `json:"go,omitempty"`
	Slug string `json:"slug"`
}

// Plan lists the record versions the published index doesn't have yet, oldest first within each extension.
func Plan(r *Repo, published *client.Index) []Planned {
	have := map[string]bool{}
	if published != nil {
		for _, e := range published.Extensions {
			for _, v := range e.Versions {
				have[e.ID+"@"+v.Version] = true
			}
		}
	}
	out := []Planned{}
	for _, rec := range r.Records {
		for _, v := range rec.Versions {
			if !have[rec.ID+"@"+v.Version] {
				out = append(out, Planned{ID: rec.ID, Version: v.Version, Commit: v.Commit, Kind: rec.Build.Kind,
					Go: rec.Build.Go, Slug: strings.ReplaceAll(rec.ID, "/", "--") + "--" + v.Version})
			}
		}
	}
	return out
}

// Previous is the version listed before v in rec, if any.
func Previous(rec *Record, version string) (RecordVersion, bool) {
	for i, v := range rec.Versions {
		if v.Version == version && i > 0 {
			return rec.Versions[i-1], true
		}
	}
	return RecordVersion{}, false
}
