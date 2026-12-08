package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/githubnext/hive-extensions/client"
	"github.com/githubnext/hive-extensions/hostapi"
)

// BuildFile is build.json, what a build job hands the publish job beside its archives. The publish job trusts
// none of it but the bytes: it re-checks the manifest and recomputes every digest itself.
type BuildFile struct {
	ID        string          `json:"id"`
	Version   string          `json:"version"`
	Commit    string          `json:"commit"`
	Manifest  []byte          `json:"manifest"` // hive-extension.json's bytes
	Artifacts []BuildArtifact `json:"artifacts"`
}

// BuildArtifact is one archive in a build's folder.
type BuildArtifact struct {
	Platform string `json:"platform"`
	File     string `json:"file"`
	SHA256   string `json:"sha256"`
}

// WriteBuild writes a version's archives and build.json into dir.
func WriteBuild(dir string, c *Checked, builds []Built) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	bf := BuildFile{ID: c.Record.ID, Version: c.Version.Version, Commit: c.Version.Commit, Manifest: c.ManifestRaw}
	for _, b := range builds {
		name := AssetName(c.Record.ID, c.Version.Version, b.Platform)
		if err := os.WriteFile(filepath.Join(dir, name), b.Archive, 0o644); err != nil {
			return err
		}
		bf.Artifacts = append(bf.Artifacts, BuildArtifact{Platform: b.Platform, File: name, SHA256: b.SHA256})
	}
	data, _ := json.MarshalIndent(bf, "", "  ")
	return os.WriteFile(filepath.Join(dir, "build.json"), data, 0o644)
}

// ReadBuild reads a build folder back as a Release, holding it to the repo's record and re-checking the manifest.
func ReadBuild(dir string, r *Repo, table *hostapi.Table) (Release, error) {
	var bf BuildFile
	data, err := os.ReadFile(filepath.Join(dir, "build.json"))
	if err != nil {
		return Release{}, err
	}
	if err := json.Unmarshal(data, &bf); err != nil {
		return Release{}, fmt.Errorf("%s: %w", dir, err)
	}
	rec := r.Record(bf.ID)
	if rec == nil {
		return Release{}, fmt.Errorf("%s: no record for %s", dir, bf.ID)
	}
	var rv *RecordVersion
	for i := range rec.Versions {
		if rec.Versions[i].Version == bf.Version {
			rv = &rec.Versions[i]
		}
	}
	if rv == nil || rv.Commit != bf.Commit {
		return Release{}, fmt.Errorf("%s: %s %s from %s isn't what the record pins", dir, bf.ID, bf.Version, bf.Commit)
	}
	m, err := ParseManifest(bf.Manifest)
	if err != nil {
		return Release{}, err
	}
	caps, ps := CheckManifest(m, rec, *rv, table, r.Policy)
	if len(ps) > 0 {
		return Release{}, fmt.Errorf("%s %s: %s", bf.ID, bf.Version, strings.Join(ps, "; "))
	}
	c := &Checked{Record: rec, Version: *rv, ManifestRaw: bf.Manifest, Manifest: m, Capabilities: caps}
	rel := Release{Checked: c}
	for _, a := range bf.Artifacts {
		if filepath.Base(a.File) != a.File || a.File != AssetName(bf.ID, bf.Version, a.Platform) {
			return Release{}, fmt.Errorf("%s: unexpected archive name %q", dir, a.File)
		}
		archive, err := os.ReadFile(filepath.Join(dir, a.File))
		if err != nil {
			return Release{}, err
		}
		if got := digest(archive); got != a.SHA256 {
			return Release{}, fmt.Errorf("%s: %s is %s, build.json says %s", dir, a.File, got, a.SHA256)
		}
		if err := archiveHasManifest(archive, bf.Manifest); err != nil {
			return Release{}, fmt.Errorf("%s: %w", a.File, err)
		}
		rel.Builds = append(rel.Builds, Built{Platform: a.Platform, Archive: archive, SHA256: a.SHA256})
	}
	return rel, nil
}

// Validation is what checking one version's source found.
type Validation struct {
	ID, Version string
	Problems    []string
	Diff        *client.CapabilityDiff
	Caps        client.Capabilities
}

// ValidateSources fetches and checks every planned version, and the version before each (to diff capabilities
// and hold escalations to a note). With build set it also builds each one (a dry build: nothing is signed).
func ValidateSources(ctx context.Context, f *Fetcher, r *Repo, table *hostapi.Table, plan []Planned, work string, build bool) []Validation {
	var out []Validation
	for _, p := range plan {
		rec := r.Record(p.ID)
		var rv RecordVersion
		for _, v := range rec.Versions {
			if v.Version == p.Version {
				rv = v
			}
		}
		val := Validation{ID: p.ID, Version: p.Version}
		c, ps := CheckSource(ctx, f, r, table, rec, rv, work)
		val.Problems = ps
		if c != nil {
			val.Caps = c.Capabilities
			if prev, ok := Previous(rec, rv.Version); ok {
				pc, pps := CheckSource(ctx, f, r, table, rec, prev, work)
				if pc != nil {
					val.Diff = client.Diff(prev.Version, pc.Capabilities, c.Capabilities)
					if msg := CheckEscalation(rv, val.Diff); msg != "" {
						val.Problems = append(val.Problems, msg)
					}
				} else {
					val.Problems = append(val.Problems, "the version before it doesn't check: "+strings.Join(pps, "; "))
				}
			}
			if build && len(val.Problems) == 0 {
				gomod := filepath.Join(work, "gomodcache")
				if err := Download(ctx, c, gomod); err != nil {
					val.Problems = append(val.Problems, err.Error())
				} else if _, err := Build(ctx, c, r.Policy.Limits, gomod, filepath.Join(work, "build-"+strings.ReplaceAll(p.ID, "/", "--")+"-"+p.Version)); err != nil {
					val.Problems = append(val.Problems, err.Error())
				}
			}
		}
		out = append(out, val)
	}
	return out
}
