package registry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/githubnext/hive-extensions/client"
	"github.com/githubnext/hive-extensions/hostapi"
	"github.com/githubnext/hive-extensions/schemas"
)

// TestInRepoSources holds each extension whose source lives in this repo (src/<name>/) to the checks a record for
// it would face: the record a Go build of it would need is valid against the record schema, and its manifest passes
// CheckManifest. Only the host API level may be newer than hostapi/capabilities.json, which is synced from a Hive
// checkout and can lag Hive; until it's synced, the rest is checked against the manifest's own level.
func TestInRepoSources(t *testing.T) {
	root := "../.."
	manifests, _ := filepath.Glob(filepath.Join(root, "src", "*", ManifestFile))
	if len(manifests) == 0 {
		t.Skip("no in-repo extension sources")
	}
	repo, ps := Load(root)
	if len(ps) > 0 {
		t.Fatalf("registry doesn't load: %v", ps)
	}
	for _, path := range manifests {
		name := filepath.Base(filepath.Dir(path))
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			m, err := ParseManifest(data)
			if err != nil {
				t.Fatal(err)
			}
			rec := &Record{
				ID:       "hive/" + name,
				Source:   client.Source{Repo: "https://github.com/githubnext/hive-extensions", Path: "src/" + name},
				Build:    BuildSpec{Kind: KindGo, Go: "1.27.4", Main: "./cmd/" + name, Output: "bin/" + name},
				Versions: []RecordVersion{{Version: m.Version, Commit: strings.Repeat("0", 40)}},
			}
			recJSON, _ := json.Marshal(rec)
			if err := schemas.Validate(schemas.Record, recJSON); err != nil {
				t.Errorf("the record it needs isn't valid: %v", err)
			}
			if _, ok := repo.Publishers["hive"]; !ok {
				t.Fatal("no hive publisher")
			}
			if !strings.HasPrefix(rec.Source.Repo+"/", repo.Publishers["hive"].Sources[0]) {
				t.Errorf("%s isn't under hive's sources", rec.Source.Repo)
			}

			table, err := hostapi.Load()
			if err != nil {
				t.Fatal(err)
			}
			if client.APISupported(m.APILevel(), table.API) != nil {
				t.Logf("manifest api %s is newer than hostapi/capabilities.json (%s): checking the rest against %s; "+
					"run scripts/sync-capabilities.sh against Hive at that level before listing it",
					m.APILevel(), table.API, m.APILevel())
				table.API = m.APILevel()
			}
			caps, problems := CheckManifest(m, rec, rec.Versions[0], table, repo.Policy)
			for _, p := range problems {
				t.Error(p)
			}
			for _, u := range caps.Used {
				t.Logf("uses %s (%s): %s", u.Name, u.Power, u.Why)
			}
		})
	}
}
