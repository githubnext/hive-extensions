package registry

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/githubnext/hive-extensions/client"
	"github.com/githubnext/hive-extensions/hostapi"
)

// Fetcher gets a repository's pinned commit into a folder. SourceMap rewrites repository URLs (a fixture's
// https://github.com/fixtures/x to a local repository) so tests run the same path CI does, offline.
type Fetcher struct {
	SourceMap map[string]string
}

// gitEnv runs git as nothing but itself: no user or system config (hooks, LFS smudge, credential helpers,
// rewrites), no prompts.
func gitEnv() []string {
	env := []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0",
		"GIT_LFS_SKIP_SMUDGE=1", "GIT_ASKPASS=true", "SSH_ASKPASS=true"}
	for _, k := range []string{"PATH", "HOME", "TMPDIR"} {
		env = append(env, k+"="+os.Getenv(k))
	}
	return env
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// Fetch puts repo at commit into dest (created): a fresh repository, a shallow fetch of exactly that commit, a
// detached checkout, and a check that HEAD is the commit. Tags and branches play no part.
func (f *Fetcher) Fetch(ctx context.Context, repo, commit, dest string) error {
	url := repo
	for from, to := range f.SourceMap {
		if strings.HasPrefix(repo, from) {
			url = to + strings.TrimPrefix(repo, from)
		}
	}
	marker := dest + ".fetched"
	if b, err := os.ReadFile(marker); err == nil && string(b) == commit {
		return nil // fetched already (the networked fetch step, before an offline build)
	}
	if err := os.RemoveAll(dest); err != nil {
		return err
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	for _, args := range [][]string{
		{"init", "--quiet"},
		{"-c", "protocol.version=2", "fetch", "--quiet", "--depth", "1", "--no-tags", url, commit},
		{"-c", "advice.detachedHead=false", "-c", "core.symlinks=true", "checkout", "--quiet", "--detach", "FETCH_HEAD"},
	} {
		if _, err := git(ctx, dest, args...); err != nil {
			return err
		}
	}
	head, err := git(ctx, dest, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if head != commit {
		return fmt.Errorf("fetched %s, not the pinned %s", head, commit)
	}
	if err := os.RemoveAll(filepath.Join(dest, ".git")); err != nil {
		return err
	}
	return os.WriteFile(marker, []byte(commit), 0o644)
}

// Checked is one version's source, fetched and checked: its manifest and capabilities.
type Checked struct {
	Record       *Record
	Version      RecordVersion
	Dir          string // the extension's folder in the checkout
	Checkout     string // the checkout's root
	ManifestRaw  []byte
	Manifest     *Manifest
	Capabilities client.Capabilities
	Tree         *Tree
}

// CheckSource fetches one version and checks its manifest and files. work is a scratch folder.
func CheckSource(ctx context.Context, f *Fetcher, r *Repo, table *hostapi.Table, rec *Record, v RecordVersion, work string) (*Checked, []string) {
	co := filepath.Join(work, strings.ReplaceAll(rec.ID, "/", "--")+"--"+v.Version)
	if err := f.Fetch(ctx, rec.Source.Repo, v.Commit, co); err != nil {
		return nil, []string{err.Error()}
	}
	dir := filepath.Join(co, filepath.FromSlash(rec.Source.Path))
	c := &Checked{Record: rec, Version: v, Dir: dir, Checkout: co}
	raw, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		return nil, []string{"no " + ManifestFile + " at " + rec.Source.Path + ": " + err.Error()}
	}
	c.ManifestRaw = raw
	if c.Manifest, err = ParseManifest(raw); err != nil {
		return nil, []string{err.Error()}
	}
	caps, ps := CheckManifest(c.Manifest, rec, v, table, r.Policy)
	c.Capabilities = caps
	tree, tps := ReadTree(dir, rec.Build.Kind, r.Policy.Limits)
	c.Tree = tree
	ps = append(ps, tps...)
	if rec.Build.Kind == KindGo {
		if _, err := os.Stat(filepath.Join(co, filepath.FromSlash(rec.Build.Module), "go.mod")); err != nil {
			ps = append(ps, "no go.mod at build.module "+rec.Build.Module)
		}
	}
	return c, ps
}

// Built is one artifact before it's signed.
type Built struct {
	Platform string
	Archive  []byte
	SHA256   string
}

// GoEnv is the environment of every Go step: nothing from the machine's go env, no cgo, no toolchain switching,
// no workspace, modules verified against go.sum and the checksum database, a pinned instruction-set level.
func GoEnv(goos, goarch, gocache, gomodcache string, offline bool) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "TMPDIR=" + os.TempDir(),
		"GOENV=off", "GOTOOLCHAIN=local", "GOWORK=off", "GOFLAGS=-mod=readonly", "CGO_ENABLED=0",
		"GOCACHE=" + gocache, "GOMODCACHE=" + gomodcache, "GOAMD64=v1", "GOARM64=v8.0",
		"GONOSUMDB=", "GOPRIVATE=", "GOINSECURE=", "GOVCS=*:off",
	}
	if goos != "" {
		env = append(env, "GOOS="+goos, "GOARCH="+goarch)
	}
	if offline {
		env = append(env, "GOPROXY=off", "GOSUMDB=off") // modules are already downloaded and verified
	} else {
		env = append(env, "GOPROXY=https://proxy.golang.org", "GOSUMDB=sum.golang.org")
	}
	return env
}

// CacheDirs are the two Go build caches a reproducibility check compiles in: separate, so the second build
// can't be a cache hit of the first. Tests point the first at a warm cache to stay quick.
var CacheDirs = func(work string) [2]string {
	return [2]string{filepath.Join(work, "gocache-0"), filepath.Join(work, "gocache-1")}
}

// GoVersion is the local go's version ("1.27.4").
func GoVersion(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "go", "env", "GOVERSION").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(strings.TrimSpace(string(out)), "go"), nil
}

// Download fetches and verifies a Go build's modules: the only networked Go step. Build runs after it with the
// network cut (scripts/offline.sh in CI).
func Download(ctx context.Context, c *Checked, gomodcache string) error {
	if c.Record.Build.Kind != KindGo {
		return nil
	}
	mod := filepath.Join(c.Checkout, filepath.FromSlash(c.Record.Build.Module))
	for _, args := range [][]string{{"mod", "download"}, {"mod", "verify"}} {
		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Dir = mod
		cmd.Env = GoEnv("", "", filepath.Join(os.TempDir(), "hive-ext-gocache-dl"), gomodcache, false)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("go %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	return nil
}

// Build makes every platform's archive for a checked version. A Go build compiles each platform twice, in
// separate caches, and refuses a program whose two builds differ: a registry build is reproducible or it isn't
// published.
func Build(ctx context.Context, c *Checked, lim Limits, gomodcache, work string) ([]Built, error) {
	rec := c.Record
	if rec.Build.Kind == KindScript {
		data, err := Pack(c.Tree)
		if err != nil {
			return nil, err
		}
		return []Built{{Platform: client.PlatformAny, Archive: data, SHA256: digest(data)}}, nil
	}
	if have, err := GoVersion(ctx); err != nil || have != rec.Build.Go {
		return nil, fmt.Errorf("the record pins Go %s; this builder has %s (%v)", rec.Build.Go, have, err)
	}
	var out []Built
	for _, plat := range rec.Build.Platforms() {
		goos, goarch, _ := strings.Cut(plat, "-")
		var bins [2][]byte
		for i := range bins {
			bin := filepath.Join(work, fmt.Sprintf("%s-%d", plat, i), "prog")
			cache := CacheDirs(work)[i]
			args := []string{"build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w -buildid=", "-o", bin, rec.Build.Main}
			cmd := exec.CommandContext(ctx, "go", args...)
			cmd.Dir = filepath.Join(c.Checkout, filepath.FromSlash(rec.Build.Module))
			cmd.Env = GoEnv(goos, goarch, cache, gomodcache, true)
			if o, err := cmd.CombinedOutput(); err != nil {
				return nil, fmt.Errorf("go build %s: %v: %s", plat, err, o)
			}
			data, err := os.ReadFile(bin)
			if err != nil {
				return nil, err
			}
			bins[i] = data
		}
		if !bytes.Equal(bins[0], bins[1]) {
			return nil, fmt.Errorf("%s: two builds of %s differ: the build isn't reproducible", rec.ID, plat)
		}
		t := &Tree{Files: map[string]TreeFile{}}
		for k, v := range c.Tree.Files {
			t.Files[k] = v
		}
		t.Files[rec.Build.Output] = TreeFile{Data: bins[0], Exec: true}
		data, err := Pack(t)
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > lim.MaxArchiveBytes {
			return nil, fmt.Errorf("%s: archive is %d bytes, over the %d limit", plat, len(data), lim.MaxArchiveBytes)
		}
		out = append(out, Built{Platform: plat, Archive: data, SHA256: digest(data)})
	}
	return out, nil
}

func digest(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
