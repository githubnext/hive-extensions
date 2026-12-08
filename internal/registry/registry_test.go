package registry

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/githubnext/hive-extensions/client"
	"github.com/githubnext/hive-extensions/hostapi"
)

// The fixture registry (testdata/registry) is valid: a first-party script extension, hive/hello (0.1.0, and
// 0.2.0, which escalates to the network with a note), and a reviewed partner Go extension, partner/hello-go.
// Each testdata/cases/<case> is copied over it to make one thing wrong. testdata/sources/<name>/<version> are
// the source trees: each becomes one commit of a local git repository, which the records reach through a source
// map, the same fetch-by-commit path CI uses.

// fixtureSeed is the fixture keyset's key (testdata/registry/keys/registry.json). Test only.
var fixtureSeed = sha256.Sum256([]byte("hive-extensions fixture key: test only"))

func fixtureKey() ed25519.PrivateKey { return ed25519.NewKeyFromSeed(fixtureSeed[:]) }

var now = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

var fx struct {
	once    sync.Once
	err     error
	dir     string
	commits map[string]string // "hello/0.1.0" -> commit
	smap    map[string]string
	gomod   string
}

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "hive-extensions-test-")
	if err != nil {
		panic(err)
	}
	fx.dir = dir
	// The first build of each reproducibility pair uses the machine's warm cache; the second a cache of its own
	// that lives for the whole run. They still never share a cache.
	if warm, err := exec.Command("go", "env", "GOCACHE").Output(); err == nil {
		second := filepath.Join(dir, "gocache-second")
		CacheDirs = func(string) [2]string { return [2]string{strings.TrimSpace(string(warm)), second} }
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// sources turns testdata/sources into git repositories, one commit per version, with fixed dates.
func sources(t *testing.T) {
	t.Helper()
	fx.once.Do(func() {
		fx.commits = map[string]string{}
		repos := filepath.Join(fx.dir, "repos")
		fx.smap = map[string]string{
			"https://github.com/fixtures/":         "file://" + repos + "/",
			"https://github.com/partner-fixtures/": "file://" + repos + "/",
		}
		fx.gomod = filepath.Join(fx.dir, "gomodcache")
		names, _ := os.ReadDir("../../testdata/sources")
		for _, n := range names {
			repo := filepath.Join(repos, n.Name())
			if fx.err = os.MkdirAll(repo, 0o755); fx.err != nil {
				return
			}
			run := func(args ...string) string {
				if fx.err != nil {
					return ""
				}
				cmd := exec.Command("git", args...)
				cmd.Dir = repo
				cmd.Env = append(gitEnv(), "GIT_AUTHOR_NAME=fixture", "GIT_AUTHOR_EMAIL=fixture@example.com",
					"GIT_COMMITTER_NAME=fixture", "GIT_COMMITTER_EMAIL=fixture@example.com",
					"GIT_AUTHOR_DATE=2026-12-01T00:00:00Z", "GIT_COMMITTER_DATE=2026-12-01T00:00:00Z")
				out, err := cmd.CombinedOutput()
				if err != nil {
					fx.err = errors.New(strings.Join(args, " ") + ": " + string(out))
				}
				return strings.TrimSpace(string(out))
			}
			run("init", "--quiet", "-b", "main")
			run("config", "uploadpack.allowAnySHA1InWant", "true")
			vers, _ := os.ReadDir(filepath.Join("../../testdata/sources", n.Name()))
			var vs []string
			for _, v := range vers {
				vs = append(vs, v.Name())
			}
			sort.Slice(vs, func(i, j int) bool { return CompareSemver(vs[i], vs[j]) < 0 })
			for _, v := range vs {
				run("rm", "-rq", "--ignore-unmatch", ".")
				if fx.err == nil {
					fx.err = os.CopyFS(repo, os.DirFS(filepath.Join("../../testdata/sources", n.Name(), v)))
				}
				run("add", "-A")
				run("commit", "--quiet", "-m", v)
				fx.commits[n.Name()+"/"+v] = run("rev-parse", "HEAD")
			}
		}
	})
	if fx.err != nil {
		t.Fatal(fx.err)
	}
}

// loadCase is the fixture registry with the named cases copied over it, templates filled in.
func loadCase(t *testing.T, cases ...string) string {
	t.Helper()
	sources(t)
	goVersion, err := GoVersion(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for _, src := range append([]string{"../../testdata/registry"}, prefix("../../testdata/cases/", cases)...) {
		if err := copyOver(root, src); err != nil {
			t.Fatal(err)
		}
	}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, _ := os.ReadFile(p)
		s := strings.ReplaceAll(string(b), "{{go}}", goVersion)
		for k, c := range fx.commits {
			s = strings.ReplaceAll(s, "{{commit:"+k+"}}", c)
		}
		if strings.Contains(s, "{{") {
			t.Fatalf("%s: unfilled template", p)
		}
		return os.WriteFile(p, []byte(s), 0o644)
	})
	return root
}

func prefix(p string, xs []string) []string {
	var out []string
	for _, x := range xs {
		out = append(out, p+x)
	}
	return out
}

func copyOver(dst, src string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
	})
}

// load reads root and fails on schema problems.
func load(t *testing.T, root string) *Repo {
	t.Helper()
	r, ps := Load(root)
	if len(ps) > 0 {
		t.Fatalf("load: %v", ps)
	}
	return r
}

// validate is the PR check: policy against trusted, then every new version's source, dry-built.
func validate(t *testing.T, r, trusted *Repo) []string {
	t.Helper()
	var out []string
	for _, p := range Check(r, trusted) {
		out = append(out, p.String())
	}
	if len(out) > 0 {
		return out
	}
	table, _ := hostapi.Load()
	for _, v := range ValidateSources(context.Background(), &Fetcher{SourceMap: fx.smap}, r, table, Plan(r, nil), t.TempDir(), true) {
		for _, p := range v.Problems {
			out = append(out, v.ID+" "+v.Version+": "+p)
		}
	}
	return out
}

// publishAll is the release workflow: fetch, build (twice, compared), sign, index.
func publishAll(t *testing.T, r *Repo, prev *client.Index, prevRv *client.Revoked) *Published {
	t.Helper()
	table, _ := hostapi.Load()
	ctx := context.Background()
	f := &Fetcher{SourceMap: fx.smap}
	var rels []Release
	work := t.TempDir()
	for _, p := range Plan(r, prev) {
		rec, v, _ := findVersion(r, p.ID, p.Version)
		c, ps := CheckSource(ctx, f, r, table, rec, v, work)
		if len(ps) > 0 {
			t.Fatalf("%s %s: %v", p.ID, p.Version, ps)
		}
		if err := Download(ctx, c, fx.gomod); err != nil {
			t.Fatal(err)
		}
		builds, err := Build(ctx, c, r.Policy.Limits, fx.gomod, filepath.Join(work, "build-"+p.Version))
		if err != nil {
			t.Fatal(err)
		}
		// Through build.json and back, as the publish job reads a build job's output.
		dir := filepath.Join(work, "out", strings.ReplaceAll(p.ID, "/", "--")+"-"+p.Version)
		if err := WriteBuild(dir, c, builds); err != nil {
			t.Fatal(err)
		}
		rel, err := ReadBuild(dir, r, table)
		if err != nil {
			t.Fatal(err)
		}
		rels = append(rels, rel)
	}
	pub := &Publish{Repo: r, Prev: prev, PrevRevoked: prevRv, New: rels, Key: fixtureKey(),
		BaseURL: "https://github.com/githubnext/hive-extensions/releases/download", Registry: "test", Now: now}
	out, err := pub.Run()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func findVersion(r *Repo, id, version string) (*Record, RecordVersion, bool) {
	rec := r.Record(id)
	for _, v := range rec.Versions {
		if v.Version == version {
			return rec, v, true
		}
	}
	return nil, RecordVersion{}, false
}

func wantProblem(t *testing.T, got []string, substr string) {
	t.Helper()
	for _, g := range got {
		if strings.Contains(g, substr) {
			return
		}
	}
	t.Fatalf("want a problem containing %q, got:\n  %s", substr, strings.Join(got, "\n  "))
}

func assetFor(out *Published, a *client.Artifact) []byte {
	for _, x := range out.Assets {
		if strings.HasSuffix(a.URL, "/"+x.Tag+"/"+x.Name) {
			return x.Data
		}
	}
	return nil
}

// --- The scenarios -------------------------------------------------------------------------------------------

// A first-party script extension passes, is built, signed, and installs through the client's checks.
func TestValidSignedFirstParty(t *testing.T) {
	r := load(t, loadCase(t))
	if ps := validate(t, r, r); len(ps) > 0 {
		t.Fatalf("valid registry has problems:\n%s", strings.Join(ps, "\n"))
	}
	out := publishAll(t, r, nil, nil)
	ks := r.Keys
	ix, err := client.ParseIndex(out.Index, out.IndexSig, ks, 0)
	if err != nil {
		t.Fatal(err)
	}
	rv, err := client.ParseRevoked(out.Revoked, out.RevokedSig, ks, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	c, err := client.Resolve(ix, rv, ks, "hive/hello", "darwin-arm64", "1.6")
	if err != nil {
		t.Fatal(err)
	}
	if c.Version.Version != "0.2.0" || c.Artifact.Platform != "any" || !c.Extension.FirstParty {
		t.Fatalf("resolved %s %s %s firstParty=%v", c.Extension.ID, c.Version.Version, c.Artifact.Platform, c.Extension.FirstParty)
	}
	data := assetFor(out, c.Artifact)
	if err := client.VerifyArchive(c, data, ks, rv); err != nil {
		t.Fatal(err)
	}
	files, err := ReadArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	if !client.ManifestMatches(c.Version, files[ManifestFile]) || files["main.js"] == nil || files["themes/dusk.json"] == nil {
		t.Fatalf("archive holds %v", keys(files))
	}
	// The legacy flat id finds it, and the update's escalation is in the index with its note.
	if ix.Find("hello-legacy") == nil {
		t.Fatal("formerly id doesn't find hive/hello")
	}
	if d := c.Version.Diff; d == nil || !d.Escalates || d.From != "0.1.0" || c.Version.Escalation == "" {
		t.Fatalf("0.2.0's diff: %+v, escalation %q", d, c.Version.Escalation)
	}
	// Built twice from the same commit, the archive is byte for byte the same.
	again := publishAll(t, r, nil, nil)
	ix2, _ := client.ParseIndex(again.Index, again.IndexSig, ks, 0)
	if a, b := c.Artifact.SHA256, ix2.Find("hive/hello").Versions[0].Artifacts[0].SHA256; a != b {
		t.Fatalf("not reproducible: %s then %s", a, b)
	}
}

// A reviewed partner Go extension builds for all four platforms, reproducibly, and is signed like any entry.
func TestValidReviewedThirdPartyGo(t *testing.T) {
	r := load(t, loadCase(t))
	out := publishAll(t, r, nil, nil)
	ix, err := client.ParseIndex(out.Index, out.IndexSig, r.Keys, 0)
	if err != nil {
		t.Fatal(err)
	}
	e := ix.Find("partner/hello-go")
	if e == nil || e.FirstParty || e.Versions[0].Review == nil {
		t.Fatalf("partner/hello-go: %+v", e)
	}
	if n := len(e.Versions[0].Artifacts); n != 4 {
		t.Fatalf("%d artifacts, want 4", n)
	}
	for _, plat := range client.GoPlatforms {
		c, err := client.Resolve(ix, nil, r.Keys, "partner/hello-go", plat, "1.6")
		if err != nil {
			t.Fatal(err)
		}
		if c.Artifact.Platform != plat {
			t.Fatalf("%s resolved %s", plat, c.Artifact.Platform)
		}
		data := assetFor(out, c.Artifact)
		if err := client.VerifyArchive(c, data, r.Keys, nil); err != nil {
			t.Fatal(err)
		}
		files, _ := ReadArchive(data)
		if nativeBinary(files["bin/hello-go"]) == "" {
			t.Fatalf("%s: no compiled program in the archive (%v)", plat, keys(files))
		}
		for name := range files {
			if strings.HasSuffix(name, ".go") || name == "go.mod" {
				t.Fatalf("%s: source file %s shipped", plat, name)
			}
		}
	}
	// The statement binds the review: the signature covers the reviewed commit.
	v := &e.Versions[0]
	if client.StatementFor(e, v, &v.Artifacts[0]).Reviewed != v.Commit {
		t.Fatal("statement doesn't carry the reviewed commit")
	}
}

// Every listing is signed: a client refuses an artifact with no signature, or one by a key it doesn't hold.
func TestUnsignedRefused(t *testing.T) {
	r := load(t, loadCase(t))
	out := publishAll(t, r, nil, nil)
	ix, _ := client.ParseIndex(out.Index, out.IndexSig, r.Keys, 0)
	e := ix.Find("hive/hello")
	for i := range e.Versions {
		for j := range e.Versions[i].Artifacts {
			e.Versions[i].Artifacts[j].Signature = client.Signature{}
		}
	}
	if _, err := client.Resolve(ix, nil, r.Keys, "hive/hello", "linux-amd64", "1.6"); !errors.Is(err, client.ErrNoInstallable) || !strings.Contains(err.Error(), "not signed") {
		t.Fatalf("unsigned: %v", err)
	}
	// An index signed by a stranger's key doesn't read at all.
	other := ed25519.NewKeyFromSeed(make([]byte, 32))
	sig, _ := marshal(client.Sign(client.RoleIndex, out.Index, other))
	if _, err := client.ParseIndex(out.Index, sig, r.Keys, 0); !errors.Is(err, client.ErrUnknownKey) {
		t.Fatalf("stranger's index: %v", err)
	}
	// Nor does an index edited after signing.
	edited := []byte(strings.Replace(string(out.Index), `"latest": "0.2.0"`, `"latest": "0.1.0"`, 1))
	if _, err := client.ParseIndex(edited, out.IndexSig, r.Keys, 0); !errors.Is(err, client.ErrBadSignature) {
		t.Fatalf("edited index: %v", err)
	}
}

// Bytes that aren't the signed digest are refused, and so is an index whose digest was changed to match them.
func TestBadSHA256(t *testing.T) {
	r := load(t, loadCase(t))
	out := publishAll(t, r, nil, nil)
	ix, _ := client.ParseIndex(out.Index, out.IndexSig, r.Keys, 0)
	c, err := client.Resolve(ix, nil, r.Keys, "hive/hello", "any", "1.6")
	if err != nil {
		t.Fatal(err)
	}
	data := append([]byte{}, assetFor(out, c.Artifact)...)
	data[len(data)/2] ^= 0xff
	if err := client.VerifyArchive(c, data, r.Keys, nil); !errors.Is(err, client.ErrDigest) {
		t.Fatalf("tampered archive: %v", err)
	}
	// Point the index at the tampered bytes: the artifact's signed statement no longer verifies.
	sum := sha256.Sum256(data)
	c.Artifact.SHA256 = hexString(sum[:])
	if err := client.VerifyArchive(c, data, r.Keys, nil); !errors.Is(err, client.ErrBadSignature) {
		t.Fatalf("re-pointed digest: %v", err)
	}
	// And a publish job refuses a build whose archive isn't its build.json digest.
	table, _ := hostapi.Load()
	dir := t.TempDir()
	rec, v, _ := findVersion(r, "hive/hello", "0.1.0")
	ch, _ := CheckSource(context.Background(), &Fetcher{SourceMap: fx.smap}, r, table, rec, v, t.TempDir())
	builds, _ := Build(context.Background(), ch, r.Policy.Limits, fx.gomod, t.TempDir())
	if err := WriteBuild(dir, ch, builds); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, AssetName("hive/hello", "0.1.0", "any"))
	b, _ := os.ReadFile(f)
	os.WriteFile(f, append(b, 0), 0o644)
	if _, err := ReadBuild(dir, r, table); err == nil || !strings.Contains(err.Error(), "build.json says") {
		t.Fatalf("tampered build output: %v", err)
	}
}

// A sensitive or risky capability with no why is refused before anything is built.
func TestRiskyCapabilityWithoutWhy(t *testing.T) {
	r := load(t, loadCase(t, "risky-no-why"))
	wantProblem(t, validate(t, r, r), `uses risky capability "processes" with no why`)
}

// A manifest for an API the host doesn't speak is refused; a client skips such a version.
func TestIncompatibleAPI(t *testing.T) {
	r := load(t, loadCase(t, "incompatible-api"))
	wantProblem(t, validate(t, r, r), `api "1.99": needs extension API 1.99`)

	// Client side: a Hive on API 1.5 skips hive/hello 0.2.0 (api 1.6) and installs 0.1.0; on 2.0 nothing.
	r = load(t, loadCase(t))
	out := publishAll(t, r, nil, nil)
	ix, _ := client.ParseIndex(out.Index, out.IndexSig, r.Keys, 0)
	c, err := client.Resolve(ix, nil, r.Keys, "hive/hello", "any", "1.5")
	if err != nil || c.Version.Version != "0.1.0" {
		t.Fatalf("host 1.5 resolved %v, %v", c, err)
	}
	if _, err := client.Resolve(ix, nil, r.Keys, "hive/hello", "any", "2.0"); !errors.Is(err, client.ErrNoInstallable) {
		t.Fatalf("host 2.0: %v", err)
	}
}

// Revoking a version takes it out of resolution, matches installed copies by digest, and keeps the rest.
func TestRevocation(t *testing.T) {
	base := load(t, loadCase(t))
	first := publishAll(t, base, nil, nil)
	ix1, _ := client.ParseIndex(first.Index, first.IndexSig, base.Keys, 0)
	installed := ix1.Find("hive/hello").Versions[0] // 0.2.0, as someone installed it

	r := load(t, loadCase(t, "revoked"))
	if ps := Check(r, base); len(ps) > 0 {
		t.Fatal(ps)
	}
	out := publishAll(t, r, first.IndexDoc, first.RevokedDoc) // the fast path: nothing new to build
	if len(out.Assets) != 0 {
		t.Fatalf("a revocation rebuilt %d archives", len(out.Assets))
	}
	ix, err := client.ParseIndex(out.Index, out.IndexSig, r.Keys, ix1.Serial)
	if err != nil {
		t.Fatal(err)
	}
	rv, err := client.ParseRevoked(out.Revoked, out.RevokedSig, r.Keys, first.RevokedDoc.Serial, now)
	if err != nil {
		t.Fatal(err)
	}
	e := ix.Find("hive/hello")
	if e.Latest != "0.1.0" || !e.Versions[0].Revoked {
		t.Fatalf("latest %s, 0.2.0 revoked=%v", e.Latest, e.Versions[0].Revoked)
	}
	c, err := client.Resolve(ix, rv, r.Keys, "hive/hello", "any", "1.6")
	if err != nil || c.Version.Version != "0.1.0" {
		t.Fatalf("resolved %v, %v", c, err)
	}
	// The installed 0.2.0 is matched by its digest alone, and the action says to turn it off.
	m := rv.Match("", "", installed.Artifacts[0].SHA256)
	if m == nil || m.Action != "disable" || m.Severity != "vulnerable" {
		t.Fatalf("installed copy: %+v", m)
	}
	// Even with an old index that doesn't mark it, the revocation list alone stops 0.2.0.
	c, _ = client.Resolve(ix1, rv, r.Keys, "hive/hello", "any", "1.6")
	if c == nil || c.Version.Version != "0.1.0" {
		t.Fatalf("old index + new revocations resolved %v", c)
	}
	// Serving the earlier index again is a rollback.
	if _, err := client.ParseIndex(first.Index, first.IndexSig, r.Keys, ix.Serial); !errors.Is(err, client.ErrRollback) {
		t.Fatalf("rollback: %v", err)
	}
	// Past expiry the list still applies, and says it's stale.
	if _, err := client.ParseRevoked(out.Revoked, out.RevokedSig, r.Keys, 0, now.Add(8*24*time.Hour)); !errors.Is(err, client.ErrRevokedExpired) {
		t.Fatalf("expired: %v", err)
	}
	// Deleting the revocation later is refused.
	if ps := CompareBase(r, base); len(ps) == 0 {
		t.Fatal("withdrawing a revocation by deleting it passed")
	}

	all := load(t, loadCase(t, "revoked-all"))
	out = publishAll(t, all, first.IndexDoc, first.RevokedDoc)
	ix, _ = client.ParseIndex(out.Index, out.IndexSig, all.Keys, 0)
	rv, _ = client.ParseRevoked(out.Revoked, out.RevokedSig, all.Keys, 0, now)
	if _, err := client.Resolve(ix, rv, all.Keys, "hive/hello", "any", "1.6"); !errors.Is(err, client.ErrNoInstallable) {
		t.Fatalf("every version revoked: %v", err)
	}
	if ix.Find("hive/hello").Latest != "" || len(rv.Revocations[0].SHA256) != 2 {
		t.Fatalf("latest %q, %d digests", ix.Find("hive/hello").Latest, len(rv.Revocations[0].SHA256))
	}
}

// Third-party code is listed only with a registry reviewer's sign-off on the exact commit built.
func TestThirdPartyNeedsReview(t *testing.T) {
	base := load(t, loadCase(t))

	r := load(t, loadCase(t, "unreviewed-partner"))
	wantProblem(t, validate(t, r, base), "a third-party version needs a review")

	r = load(t, loadCase(t, "review-wrong-commit"))
	wantProblem(t, validate(t, r, base), "the review must be of the commit that's built")

	// A pull request that adds its own author as a reviewer is judged by the base branch's policy.
	r = load(t, loadCase(t, "reviewer-added-in-pr"))
	wantProblem(t, validate(t, r, base), "partner-dev isn't a registry reviewer")
}

// An update that asks for more needs a note saying why; with it, the index shows the diff.
func TestEscalationNeedsNote(t *testing.T) {
	r := load(t, loadCase(t, "escalation-without-note"))
	wantProblem(t, validate(t, r, r), "asks for more than 0.1.0 (network (sensitive), network): say why in its escalation")
}

// The only program an archive holds is one the registry compiled.
func TestPrebuiltBinaryRefused(t *testing.T) {
	r := load(t, loadCase(t, "prebuilt-binary"))
	wantProblem(t, validate(t, r, r), "lib/helper: a prebuilt ELF binary")
}

// Names are unique across publishers (Hive installs by name), and the hive scope is Hive's alone.
func TestScopes(t *testing.T) {
	r := load(t, loadCase(t, "name-collision"))
	wantProblem(t, validate(t, r, r), `name "hello" is taken by hive/hello`)

	root := loadCase(t)
	os.WriteFile(filepath.Join(root, "publishers", "hive-tools.json"), []byte(`{"id":"hive-tools","displayName":"Not Hive","firstParty":true,"maintainers":["someone"],"sources":["https://github.com/someone/"]}`), 0o644)
	r = load(t, root)
	ps := validate(t, r, r)
	wantProblem(t, ps, `"hive-tools" is reserved`)
	wantProblem(t, ps, `only "hive" is first-party`)
}

// Published versions never change: a new commit is a new version.
func TestAppendOnly(t *testing.T) {
	base := load(t, loadCase(t))
	root := loadCase(t)
	p := filepath.Join(root, "extensions", "hive", "hello.json")
	b, _ := os.ReadFile(p)
	os.WriteFile(p, []byte(strings.Replace(string(b), fx.commits["hello/0.1.0"], fx.commits["hello/0.2.0"], 1)), 0o644)
	wantProblem(t, problemsOf(CompareBase(base, load(t, root))), "version 0.1.0 changed after it was listed")
}

func problemsOf(ps Problems) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.String())
	}
	return out
}

// Key roles and states: a retired key still verifies what it signed but signs no new index; a revoked key, or
// one revoked.json revokes, verifies nothing.
func TestKeyStates(t *testing.T) {
	priv := fixtureKey()
	_, k := NewKey(fixtureSeed[:], now, "")
	msg := []byte("statement")
	art := client.Sign(client.RoleArtifact, msg, priv)
	idx := client.Sign(client.RoleIndex, msg, priv)

	k.Status = client.KeyRetired
	ks := client.Keyset{Keys: []client.Key{k}}
	if err := ks.Verify(client.RoleArtifact, msg, art); err != nil {
		t.Fatalf("retired key, old artifact: %v", err)
	}
	if err := ks.Verify(client.RoleIndex, msg, idx); !errors.Is(err, client.ErrKeyRole) {
		t.Fatalf("retired key, new index: %v", err)
	}
	k.Status = client.KeyActive
	ks = client.Keyset{Keys: []client.Key{k}}
	if err := ks.Verify(client.RoleArtifact, msg, art, k.ID); !errors.Is(err, client.ErrKeyRevoked) {
		t.Fatalf("revoked by revoked.json: %v", err)
	}
	// A signature for one role never verifies as another.
	if err := ks.Verify(client.RoleIndex, msg, art); !errors.Is(err, client.ErrBadSignature) {
		t.Fatalf("cross-role: %v", err)
	}
	k.Roles = []string{client.RoleArtifact}
	ks = client.Keyset{Keys: []client.Key{k}}
	if err := ks.Verify(client.RoleIndex, msg, idx); !errors.Is(err, client.ErrKeyRole) {
		t.Fatalf("artifact-only key signing an index: %v", err)
	}
}

func keys(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func hexString(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, c := range b {
		out[i*2], out[i*2+1] = digits[c>>4], digits[c&15]
	}
	return string(out)
}
