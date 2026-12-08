// Command registry checks, builds, signs and publishes the hive-extensions registry.
//
//	registry validate [--base DIR] [--index FILE] [--fetch] [--build] [--summary FILE]
//	registry plan     [--index FILE]
//	registry fetch    --id ID --version V --work DIR
//	registry build    --id ID --version V --work DIR --out DIR      (offline: run under scripts/offline.sh)
//	registry publish  --builds DIR --out DIR --base-url URL [--index FILE] [--revoked FILE]
//	registry verify   --index FILE|URL [--keys FILE] [--download]
//	registry keygen   [--comment TEXT] [--seed-out FILE]
//	registry caps-import --in FILE --commit SHA --out FILE
//
// Every command takes --root (the registry checkout, default .) and --source-map FROM=TO (rewrite a source
// repository URL prefix, for fixtures).
package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/githubnext/hive-extensions/client"
	"github.com/githubnext/hive-extensions/hostapi"
	"github.com/githubnext/hive-extensions/internal/registry"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "validate":
		err = validate(args)
	case "plan":
		err = plan(args)
	case "fetch":
		err = fetchCmd(args)
	case "build":
		err = buildCmd(args)
	case "publish":
		err = publish(args)
	case "verify":
		err = verify(args)
	case "keygen":
		err = keygen(args)
	case "caps-import":
		err = capsImport(args)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "registry "+cmd+": "+err.Error())
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: registry validate|plan|fetch|build|publish|verify|keygen|caps-import [flags]")
	os.Exit(2)
}

type sourceMap map[string]string

func (m sourceMap) String() string { return fmt.Sprint(map[string]string(m)) }
func (m sourceMap) Set(s string) error {
	from, to, ok := strings.Cut(s, "=")
	if !ok {
		return fmt.Errorf("want FROM=TO")
	}
	m[from] = to
	return nil
}

type common struct {
	root string
	smap sourceMap
}

func flags(name string) (*flag.FlagSet, *common) {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	c := &common{smap: sourceMap{}}
	fs.StringVar(&c.root, "root", ".", "registry checkout")
	fs.Var(c.smap, "source-map", "FROM=TO: rewrite a source repository URL prefix")
	return fs, c
}

func (c *common) load() (*registry.Repo, *hostapi.Table, error) {
	r, ps := registry.Load(c.root)
	if len(ps) > 0 {
		return nil, nil, ps
	}
	t, err := hostapi.Load()
	return r, t, err
}

func readIndex(p string) (*client.Index, error) {
	if p == "" {
		return nil, nil
	}
	data, err := readURLOrFile(p)
	if err != nil || len(data) == 0 {
		return nil, err
	}
	var ix client.Index
	return &ix, json.Unmarshal(data, &ix)
}

func readRevoked(p string) (*client.Revoked, error) {
	if p == "" {
		return nil, nil
	}
	data, err := readURLOrFile(p)
	if err != nil || len(data) == 0 {
		return nil, err
	}
	var rv client.Revoked
	return &rv, json.Unmarshal(data, &rv)
}

// readURLOrFile reads a file or an https URL. A missing file or a 404 is empty: the registry's first publish has
// nothing before it.
func readURLOrFile(p string) ([]byte, error) {
	if strings.HasPrefix(p, "https://") {
		res, err := (&http.Client{Timeout: 60 * time.Second}).Get(p)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		if res.StatusCode == 404 {
			return nil, nil
		}
		if res.StatusCode != 200 {
			return nil, fmt.Errorf("%s: %s", p, res.Status)
		}
		return io.ReadAll(io.LimitReader(res.Body, 1<<30))
	}
	data, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return nil, nil
	}
	return data, err
}

func validate(args []string) error {
	fs, c := flags("validate")
	base := fs.String("base", "", "the base branch's checkout: policy, publishers and published versions come from it")
	index := fs.String("index", "", "the published index (file or URL): only versions it lacks are fetched")
	fetch := fs.Bool("fetch", false, "fetch and check each new version's source")
	build := fs.Bool("build", false, "with --fetch: dry-build each new version (nothing is signed)")
	work := fs.String("work", "", "scratch folder (default: a temporary one)")
	summary := fs.String("summary", "", "append a Markdown summary here ($GITHUB_STEP_SUMMARY)")
	fs.Parse(args)

	r, ps := registry.Load(c.root)
	trusted := r
	if *base != "" {
		b, bps := registry.Load(*base)
		if len(bps) > 0 {
			return fmt.Errorf("the base branch doesn't load:\n%v", bps)
		}
		trusted = b
		ps = append(ps, registry.CompareBase(b, r)...)
	}
	ps = append(ps, registry.Check(r, trusted)...)
	var vals []registry.Validation
	if *fetch && len(ps) == 0 {
		t, err := hostapi.Load()
		if err != nil {
			return err
		}
		ix, err := readIndex(*index)
		if err != nil {
			return err
		}
		w := *work
		if w == "" {
			if w, err = os.MkdirTemp("", "registry-validate-"); err != nil {
				return err
			}
			defer os.RemoveAll(w)
		}
		vals = registry.ValidateSources(context.Background(), &registry.Fetcher{SourceMap: c.smap}, r, t, registry.Plan(r, ix), w, *build)
		for _, v := range vals {
			for _, p := range v.Problems {
				ps = append(ps, registry.Problem{File: "extensions/" + v.ID + ".json", Msg: v.Version + ": " + p})
			}
		}
	}
	md := summaryMarkdown(ps, vals)
	if *summary != "" {
		f, err := os.OpenFile(*summary, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			f.WriteString(md)
			f.Close()
		}
	}
	fmt.Print(md)
	return ps.Err()
}

func summaryMarkdown(ps registry.Problems, vals []registry.Validation) string {
	var b strings.Builder
	if len(ps) == 0 {
		b.WriteString("### Registry checks passed\n\n")
	} else {
		fmt.Fprintf(&b, "### %d registry problem(s)\n\n", len(ps))
		for _, p := range ps {
			fmt.Fprintf(&b, "- `%s`: %s\n", p.File, p.Msg)
		}
		b.WriteString("\n")
	}
	for _, v := range vals {
		fmt.Fprintf(&b, "#### %s %s: %s power\n\n", v.ID, v.Version, v.Caps.Power)
		for _, u := range v.Caps.Used {
			why := u.Why
			if why == "" {
				why = "—"
			}
			fmt.Fprintf(&b, "- `%s` (%s, %s): %s\n", u.Name, u.Power, u.Stability, why)
		}
		if d := v.Diff; d != nil {
			fmt.Fprintf(&b, "\nSince %s:", d.From)
			for _, a := range d.Added {
				fmt.Fprintf(&b, " +%s", a.Name)
			}
			for _, p := range d.PermissionsAdded {
				fmt.Fprintf(&b, " +permission:%s", p)
			}
			for _, r := range d.Removed {
				fmt.Fprintf(&b, " −%s", r)
			}
			if d.Escalates {
				b.WriteString(" **(escalates: Hive asks again before updating)**")
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}

func plan(args []string) error {
	fs, c := flags("plan")
	index := fs.String("index", "", "the published index (file or URL)")
	fs.Parse(args)
	r, _, err := c.load()
	if err != nil {
		return err
	}
	ix, err := readIndex(*index)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(registry.Plan(r, ix))
}

func findVersion(r *registry.Repo, id, version string) (*registry.Record, registry.RecordVersion, error) {
	rec := r.Record(id)
	if rec == nil {
		return nil, registry.RecordVersion{}, fmt.Errorf("no record %s", id)
	}
	for _, v := range rec.Versions {
		if v.Version == version {
			return rec, v, nil
		}
	}
	return nil, registry.RecordVersion{}, fmt.Errorf("%s has no version %s", id, version)
}

// fetchCmd is the networked half of a build: the source at its commit and, for Go, its modules.
func fetchCmd(args []string) error {
	fs, c := flags("fetch")
	id := fs.String("id", "", "extension id")
	version := fs.String("version", "", "version")
	work := fs.String("work", "", "work folder, shared with build")
	fs.Parse(args)
	r, t, err := c.load()
	if err != nil {
		return err
	}
	rec, v, err := findVersion(r, *id, *version)
	if err != nil {
		return err
	}
	ch, ps := registry.CheckSource(context.Background(), &registry.Fetcher{SourceMap: c.smap}, r, t, rec, v, *work)
	if len(ps) > 0 {
		return fmt.Errorf("%s %s:\n  %s", *id, *version, strings.Join(ps, "\n  "))
	}
	return registry.Download(context.Background(), ch, filepath.Join(*work, "gomodcache"))
}

// buildCmd is the offline half: it reads the fetched source again and builds every platform.
func buildCmd(args []string) error {
	fs, c := flags("build")
	id := fs.String("id", "", "extension id")
	version := fs.String("version", "", "version")
	work := fs.String("work", "", "work folder, shared with fetch")
	out := fs.String("out", "", "folder for the archives and build.json")
	fs.Parse(args)
	r, t, err := c.load()
	if err != nil {
		return err
	}
	rec, v, err := findVersion(r, *id, *version)
	if err != nil {
		return err
	}
	ctx := context.Background()
	ch, ps := registry.CheckSource(ctx, &registry.Fetcher{SourceMap: c.smap}, r, t, rec, v, *work)
	if len(ps) > 0 {
		return fmt.Errorf("%s %s:\n  %s", *id, *version, strings.Join(ps, "\n  "))
	}
	builds, err := registry.Build(ctx, ch, r.Policy.Limits, filepath.Join(*work, "gomodcache"), filepath.Join(*work, "build"))
	if err != nil {
		return err
	}
	for _, b := range builds {
		fmt.Printf("%s %s %s %s\n", *id, *version, b.Platform, b.SHA256)
	}
	return registry.WriteBuild(*out, ch, builds)
}

func publish(args []string) error {
	fs, c := flags("publish")
	builds := fs.String("builds", "", "folder of build folders (each with build.json)")
	out := fs.String("out", "", "output: v1/, assets/<tag>/ and releases.json")
	baseURL := fs.String("base-url", "", "release download base, https://github.com/OWNER/REPO/releases/download")
	index := fs.String("index", "", "the published index (file or URL)")
	revoked := fs.String("revoked", "", "the published revocation list (file or URL)")
	registryName := fs.String("registry", "github.com/githubnext/hive-extensions", "registry name for the index")
	keyEnv := fs.String("key-env", "HIVE_REGISTRY_SIGNING_KEY", "environment variable holding the signing seed")
	fs.Parse(args)
	r, t, err := c.load()
	if err != nil {
		return err
	}
	if ps := registry.Check(r, r); len(ps) > 0 {
		return ps
	}
	key, err := registry.ParseSeed(os.Getenv(*keyEnv))
	if err != nil {
		return err
	}
	prev, err := readIndex(*index)
	if err != nil {
		return err
	}
	prevRv, err := readRevoked(*revoked)
	if err != nil {
		return err
	}
	// What was published before is carried into the new index, so it must be what the registry signed.
	if err := verifyPrevious(*index, *revoked, prev, prevRv, r.Keys); err != nil {
		return err
	}
	var rels []registry.Release
	if *builds != "" {
		dirs, _ := filepath.Glob(filepath.Join(*builds, "*", "build.json"))
		sort.Strings(dirs)
		for _, bj := range dirs {
			rel, err := registry.ReadBuild(filepath.Dir(bj), r, t)
			if err != nil {
				return err
			}
			rels = append(rels, rel)
		}
	}
	p := &registry.Publish{Repo: r, Prev: prev, PrevRevoked: prevRv, New: rels, Key: key,
		BaseURL: strings.TrimRight(*baseURL, "/"), Registry: *registryName, Now: time.Now()}
	res, err := p.Run()
	if err != nil {
		return err
	}
	return writePublished(*out, res)
}

// verifyPrevious checks the published index and revocation list a publish builds on against their signatures
// (index.json.sig and revoked.json.sig beside them).
func verifyPrevious(indexPath, revokedPath string, prev *client.Index, prevRv *client.Revoked, ks client.Keyset) error {
	var revokedKeys []string
	if prevRv != nil {
		data, _ := readURLOrFile(revokedPath)
		sig, err := readURLOrFile(revokedPath + ".sig")
		if err != nil || sig == nil {
			return fmt.Errorf("%s.sig: missing (%v)", revokedPath, err)
		}
		rv, err := client.ParseRevoked(data, sig, ks, 0, time.Now())
		if err != nil && !errors.Is(err, client.ErrRevokedExpired) {
			return fmt.Errorf("the published revocation list: %w", err)
		}
		revokedKeys = rv.RevokedKeys
	}
	if prev != nil {
		data, _ := readURLOrFile(indexPath)
		sig, err := readURLOrFile(indexPath + ".sig")
		if err != nil || sig == nil {
			return fmt.Errorf("%s.sig: missing (%v)", indexPath, err)
		}
		if _, err := client.ParseIndex(data, sig, ks, 0, revokedKeys...); err != nil {
			return fmt.Errorf("the published index: %w", err)
		}
	}
	return nil
}

// releases.json tells the workflow what to upload: one release per new version, then the index release.
type releasesFile struct {
	Versions []releaseEntry `json:"versions"`
	Index    releaseEntry   `json:"index"`
}

type releaseEntry struct {
	Tag    string   `json:"tag"`
	Title  string   `json:"title"`
	Assets []string `json:"assets"` // paths under out
}

func writePublished(out string, res *registry.Published) error {
	v1 := filepath.Join(out, "v1")
	if err := os.MkdirAll(v1, 0o755); err != nil {
		return err
	}
	files := map[string][]byte{"index.json": res.Index, "index.json.sig": res.IndexSig, "revoked.json": res.Revoked, "revoked.json.sig": res.RevokedSig}
	rf := releasesFile{Index: releaseEntry{Tag: registry.IndexTag(res.IndexDoc.Serial), Title: fmt.Sprintf("Index v1 #%d", res.IndexDoc.Serial)}}
	for _, n := range []string{"index.json", "index.json.sig", "revoked.json", "revoked.json.sig"} {
		if err := os.WriteFile(filepath.Join(v1, n), files[n], 0o644); err != nil {
			return err
		}
		rf.Index.Assets = append(rf.Index.Assets, "v1/"+n)
	}
	for _, a := range res.Assets {
		dir := filepath.Join(out, "assets", a.Tag)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, a.Name), a.Data, 0o644); err != nil {
			return err
		}
	}
	rf.Versions = []releaseEntry{} // [] not null: the workflow iterates it
	seen := map[string]int{}
	for _, a := range res.Assets {
		i, ok := seen[a.Tag]
		if !ok {
			rf.Versions = append(rf.Versions, releaseEntry{Tag: a.Tag, Title: a.Tag})
			i = len(rf.Versions) - 1
			seen[a.Tag] = i
		}
		rf.Versions[i].Assets = append(rf.Versions[i].Assets, "assets/"+a.Tag+"/"+a.Name)
	}
	data, _ := json.MarshalIndent(rf, "", "  ")
	fmt.Printf("index serial %d, %d new archive(s)\n", res.IndexDoc.Serial, len(res.Assets))
	return os.WriteFile(filepath.Join(out, "releases.json"), data, 0o644)
}

// verify reads a published index as Hive would: signatures, then every artifact's statement, and with
// --download every archive's bytes.
func verify(args []string) error {
	fs, c := flags("verify")
	index := fs.String("index", "", "index.json (file or URL); its .sig and revoked.json are read beside it")
	keys := fs.String("keys", "", "keyset (default: the checkout's keys/registry.json)")
	download := fs.Bool("download", false, "download and check every archive")
	assets := fs.String("assets", "", "with --download: read archives from DIR/<tag>/<name> instead of their URLs (a publish's out/assets)")
	onlyPresent := fs.Bool("only-present", false, "with --assets: check only the archives present there (signatures are still checked for all)")
	fs.Parse(args)
	kp := *keys
	if kp == "" {
		kp = filepath.Join(c.root, "keys", "registry.json")
	}
	var ks client.Keyset
	kd, err := os.ReadFile(kp)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(kd, &ks); err != nil {
		return err
	}
	base := strings.TrimSuffix(*index, "index.json")
	get := func(n string) ([]byte, error) {
		b, err := readURLOrFile(base + n)
		if err == nil && b == nil {
			err = fmt.Errorf("%s%s: not found", base, n)
		}
		return b, err
	}
	data, err := get("index.json")
	if err != nil {
		return err
	}
	sig, err := get("index.json.sig")
	if err != nil {
		return err
	}
	rvData, err := get("revoked.json")
	if err != nil {
		return err
	}
	rvSig, err := get("revoked.json.sig")
	if err != nil {
		return err
	}
	rv, err := client.ParseRevoked(rvData, rvSig, ks, 0, time.Now())
	if err != nil {
		return err
	}
	ix, err := client.ParseIndex(data, sig, ks, 0, rv.RevokedKeys...)
	if err != nil {
		return err
	}
	n := 0
	for i := range ix.Extensions {
		e := &ix.Extensions[i]
		for j := range e.Versions {
			v := &e.Versions[j]
			for k := range v.Artifacts {
				a := &v.Artifacts[k]
				if err := ks.VerifyAny(client.RoleArtifact, client.StatementFor(e, v, a).Bytes(), a.AllSignatures(), rv.RevokedKeys...); err != nil {
					return fmt.Errorf("%s %s %s: %w", e.ID, v.Version, a.Platform, err)
				}
				if *download {
					src := a.URL
					if *assets != "" {
						parts := strings.Split(a.URL, "/")
						src = filepath.Join(*assets, parts[len(parts)-2], parts[len(parts)-1])
					}
					b, err := readURLOrFile(src)
					if err == nil && b == nil && *onlyPresent && *assets != "" {
						n++
						continue
					}
					if err == nil && b == nil {
						err = fmt.Errorf("%s: not found", src)
					}
					if err != nil {
						return err
					}
					if err := client.VerifyArchive(&client.Choice{Extension: e, Version: v, Artifact: a}, b, ks, nil); err != nil {
						return err
					}
				}
				n++
			}
		}
	}
	fmt.Printf("index serial %d: %d extension(s), %d signed artifact(s) verified; %d revocation(s), expires %s\n",
		ix.Serial, len(ix.Extensions), n, len(rv.Revocations), rv.Expires.Format(time.RFC3339))
	return nil
}

func keygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ExitOnError)
	comment := fs.String("comment", "", "the key's comment in keys/registry.json")
	seedOut := fs.String("seed-out", "", "write the secret seed (base64) to this new file, mode 0600, instead of stderr")
	fs.Parse(args)
	seed := make([]byte, 32)
	if _, err := rand.Read(seed); err != nil {
		return err
	}
	_, k := registry.NewKey(seed, time.Now(), *comment)
	entry, _ := json.MarshalIndent(k, "", "  ")
	secret := base64.StdEncoding.EncodeToString(seed)
	if *seedOut != "" {
		f, err := os.OpenFile(*seedOut, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		if _, err := f.WriteString(secret); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(os.Stderr, "Secret seed (store it as the release environment's HIVE_REGISTRY_SIGNING_KEY, then clear your scrollback):\n")
		fmt.Fprintf(os.Stderr, "%s\n\n", secret)
	}
	fmt.Printf("%s\n", entry)
	return nil
}

func capsImport(args []string) error {
	fs := flag.NewFlagSet("caps-import", flag.ExitOnError)
	in := fs.String("in", "", "dump from scripts/sync-capabilities.sh")
	commit := fs.String("commit", "", "the Hive commit it came from")
	out := fs.String("out", "", "hostapi/capabilities.json")
	fs.Parse(args)
	data, err := os.ReadFile(*in)
	if err != nil {
		return err
	}
	var t hostapi.Table
	if err := json.Unmarshal(data, &t); err != nil {
		return err
	}
	t.Comment = "Generated by scripts/sync-capabilities.sh from Hive's internal/ext capability table. Do not edit by hand."
	t.Source = hostapi.Source{Repo: "https://git.nexthub.sh/hive/hive", Commit: *commit}
	b, _ := json.MarshalIndent(t, "", "  ")
	return os.WriteFile(*out, append(b, '\n'), 0o644)
}
