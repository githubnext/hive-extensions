package registry

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/githubnext/hive-extensions/client"
	"github.com/githubnext/hive-extensions/schemas"
)

// Release is a version built in this run, ready to sign.
type Release struct {
	Checked *Checked
	Builds  []Built
}

// Asset is a file to upload to a GitHub release.
type Asset struct {
	Tag  string // the release it belongs to
	Name string
	Data []byte
}

// Published is what a publish run uploads.
type Published struct {
	Index, IndexSig, Revoked, RevokedSig []byte
	IndexDoc                             *client.Index
	RevokedDoc                           *client.Revoked
	Assets                               []Asset // new archives, one release per version
}

// Publish is everything a publish run needs.
type Publish struct {
	Repo        *Repo
	Prev        *client.Index   // the index published now (nil for the first)
	PrevRevoked *client.Revoked // likewise
	New         []Release
	Key         ed25519.PrivateKey
	// BaseURL is where release assets download from: https://github.com/<owner>/<repo>/releases/download. Moving
	// to Reforge changes this and nothing signed.
	BaseURL  string
	Registry string
	Now      time.Time
}

// ReleaseTag is the GitHub release that holds a version's archives.
func ReleaseTag(id, version string) string {
	return strings.ReplaceAll(id, "/", "--") + "--v" + version
}

// AssetName is an archive's file name.
func AssetName(id, version, platform string) string {
	return strings.ReplaceAll(id, "/", "--") + "--" + version + "--" + platform + ".tar.gz"
}

// IndexTag is the release that holds index serial n. Each index is its own release, marked latest, so
// releases/latest/download/index.json always names a whole, signed index and no upload ever replaces a file.
func IndexTag(serial int64) string { return fmt.Sprintf("index-v1-%06d", serial) }

// CheckEscalation refuses a version that asks for more than the one before without a note saying why.
func CheckEscalation(v RecordVersion, d *client.CapabilityDiff) string {
	if d != nil && d.Escalates && strings.TrimSpace(v.Escalation) == "" {
		var adds []string
		for _, c := range d.Added {
			adds = append(adds, c.Name+" ("+c.Power+")")
		}
		adds = append(adds, d.PermissionsAdded...)
		return fmt.Sprintf("%s asks for more than %s (%s): say why in its escalation", v.Version, d.From, strings.Join(adds, ", "))
	}
	return ""
}

// Run signs the new builds and generates the index and the revocation list.
func (p *Publish) Run() (*Published, error) {
	if p.Key == nil {
		return nil, errors.New("no signing key")
	}
	p.Now = p.Now.UTC().Truncate(time.Second)
	kid := client.KeyID(p.Key.Public().(ed25519.PublicKey))
	if err := p.keyAllowed(kid); err != nil {
		return nil, err
	}
	prevVersions := map[string]client.Version{}
	if p.Prev != nil {
		for _, e := range p.Prev.Extensions {
			for _, v := range e.Versions {
				prevVersions[e.ID+"@"+v.Version] = v
			}
		}
	}
	fresh := map[string]Release{}
	for _, rel := range p.New {
		fresh[rel.Checked.Record.ID+"@"+rel.Checked.Version.Version] = rel
	}
	revoked := p.revokedSet()

	out := &Published{}
	ix := &client.Index{Format: client.IndexFormat, Serial: 1, Generated: p.Now.UTC(), Registry: p.Registry}
	if p.Prev != nil {
		ix.Serial = p.Prev.Serial + 1
	}
	var problems []string
	for _, rec := range p.Repo.Records {
		pub, name := SplitID(rec.ID)
		e := client.Extension{ID: rec.ID, Publisher: pub, Name: name, Formerly: rec.Formerly,
			FirstParty: pub == FirstPartyPublisher, Homepage: rec.Homepage, Source: rec.Source}
		var listed []client.Version // oldest first
		for _, rv := range rec.Versions {
			key := rec.ID + "@" + rv.Version
			var v client.Version
			if old, ok := prevVersions[key]; ok {
				if old.Commit != rv.Commit {
					problems = append(problems, fmt.Sprintf("%s: published %s from %s, the record now says %s", rec.ID, rv.Version, old.Commit, rv.Commit))
					continue
				}
				v = old
			} else if rel, ok := fresh[key]; ok {
				var err error
				if v, err = p.newVersion(&e, rec, rv, rel, out); err != nil {
					return nil, err
				}
			} else {
				continue // not built yet
			}
			v.Diff = nil
			if n := len(listed); n > 0 {
				v.Diff = client.Diff(listed[n-1].Version, listed[n-1].Capabilities, v.Capabilities)
				if msg := CheckEscalation(rv, v.Diff); msg != "" && !prevHas(prevVersions, key) {
					problems = append(problems, rec.ID+": "+msg)
				}
			}
			v.Escalation = rv.Escalation
			v.Revoked = revoked(rec.ID, v.Version)
			listed = append(listed, v)
		}
		if len(listed) == 0 {
			continue
		}
		slices.Reverse(listed)
		e.Versions = listed
		for _, v := range listed {
			if !v.Revoked {
				e.Latest = v.Version
				break
			}
		}
		newest := listed[0]
		var m Manifest
		_ = json.Unmarshal(newest.Manifest, &m)
		e.DisplayName = rec.DisplayName
		if e.DisplayName == "" {
			e.DisplayName = m.Name
		}
		e.Description = m.Description
		ix.Extensions = append(ix.Extensions, e)
	}
	if len(problems) > 0 {
		return nil, errors.New(strings.Join(problems, "\n"))
	}
	if ix.Extensions == nil {
		ix.Extensions = []client.Extension{}
	}

	rv := p.revokedDoc(ix)
	var err error
	if out.Index, err = marshal(ix); err != nil {
		return nil, err
	}
	if out.Revoked, err = marshal(rv); err != nil {
		return nil, err
	}
	if err := schemas.Validate(schemas.Index, out.Index); err != nil {
		return nil, fmt.Errorf("generated index.json fails its schema: %v", err)
	}
	if err := schemas.Validate(schemas.Revoked, out.Revoked); err != nil {
		return nil, fmt.Errorf("generated revoked.json fails its schema: %v", err)
	}
	out.IndexSig, _ = marshal(client.Sign(client.RoleIndex, out.Index, p.Key))
	out.RevokedSig, _ = marshal(client.Sign(client.RoleRevoked, out.Revoked, p.Key))
	out.IndexDoc, out.RevokedDoc = ix, rv

	// What was just written must read back through the client's own checks.
	if _, err := client.ParseIndex(out.Index, out.IndexSig, p.Repo.Keys, ix.Serial); err != nil {
		return nil, fmt.Errorf("the new index doesn't verify: %w", err)
	}
	if _, err := client.ParseRevoked(out.Revoked, out.RevokedSig, p.Repo.Keys, rv.Serial, p.Now); err != nil {
		return nil, fmt.Errorf("the new revocation list doesn't verify: %w", err)
	}
	return out, nil
}

func prevHas(m map[string]client.Version, key string) bool { _, ok := m[key]; return ok }

func (p *Publish) newVersion(e *client.Extension, rec *Record, rv RecordVersion, rel Release, out *Published) (client.Version, error) {
	c := rel.Checked
	sum := sha256.Sum256(c.ManifestRaw)
	var manifest bytes.Buffer
	if err := json.Compact(&manifest, c.ManifestRaw); err != nil {
		return client.Version{}, err
	}
	v := client.Version{Version: rv.Version, API: c.Manifest.APILevel(), Kind: rec.Build.Kind, Commit: rv.Commit,
		Published: p.Now.UTC(), Review: rv.Review, ManifestSHA256: hex.EncodeToString(sum[:]),
		Manifest: manifest.Bytes(), Capabilities: c.Capabilities}
	want := rec.Build.Platforms()
	tag := ReleaseTag(rec.ID, rv.Version)
	for _, b := range rel.Builds {
		if digest(b.Archive) != b.SHA256 {
			return v, fmt.Errorf("%s %s %s: the archive isn't the build's digest", rec.ID, rv.Version, b.Platform)
		}
		if !slices.Contains(want, b.Platform) {
			return v, fmt.Errorf("%s %s: built for %s, which a %s build doesn't make", rec.ID, rv.Version, b.Platform, rec.Build.Kind)
		}
		name := AssetName(rec.ID, rv.Version, b.Platform)
		a := client.Artifact{Platform: b.Platform, URL: p.BaseURL + "/" + tag + "/" + name, Size: int64(len(b.Archive)), SHA256: b.SHA256}
		a.Signature = client.Sign(client.RoleArtifact, client.StatementFor(e, &v, &a).Bytes(), p.Key)
		v.Artifacts = append(v.Artifacts, a)
		out.Assets = append(out.Assets, Asset{Tag: tag, Name: name, Data: b.Archive})
	}
	if len(v.Artifacts) != len(want) {
		return v, fmt.Errorf("%s %s: built %d of %d platforms", rec.ID, rv.Version, len(v.Artifacts), len(want))
	}
	sort.Slice(v.Artifacts, func(i, j int) bool { return v.Artifacts[i].Platform < v.Artifacts[j].Platform })
	return v, nil
}

func (p *Publish) keyAllowed(kid string) error {
	for _, k := range p.Repo.Keys.Keys {
		if k.ID == kid {
			if k.Status != client.KeyActive {
				return fmt.Errorf("signing key %s is %s", kid, k.Status)
			}
			for _, r := range []string{client.RoleArtifact, client.RoleIndex, client.RoleRevoked} {
				if !slices.Contains(k.Roles, r) {
					return fmt.Errorf("signing key %s can't sign %s", kid, r)
				}
			}
			return nil
		}
	}
	return fmt.Errorf("signing key %s isn't in keys/registry.json", kid)
}

func (p *Publish) revokedSet() func(id, version string) bool {
	return func(id, version string) bool {
		for _, rf := range p.Repo.Revocations {
			if rf.ID != id {
				continue
			}
			for _, e := range rf.Revocations {
				if slices.Contains(e.Versions, "*") || slices.Contains(e.Versions, version) {
					return true
				}
			}
		}
		return false
	}
}

func (p *Publish) revokedDoc(ix *client.Index) *client.Revoked {
	ttl := p.Repo.Policy.RevokedTTLDays
	if ttl <= 0 {
		ttl = 7
	}
	rv := &client.Revoked{Format: client.RevokedFormat, Serial: 1, Generated: p.Now.UTC(),
		Expires: p.Now.UTC().Add(time.Duration(ttl) * 24 * time.Hour), Revocations: []client.Revocation{}}
	if p.PrevRevoked != nil {
		rv.Serial = p.PrevRevoked.Serial + 1
	}
	digests := map[string][]string{} // id@version -> artifact digests
	for _, e := range ix.Extensions {
		for _, v := range e.Versions {
			for _, a := range v.Artifacts {
				digests[e.ID+"@"+v.Version] = append(digests[e.ID+"@"+v.Version], a.SHA256)
				digests[e.ID+"@*"] = append(digests[e.ID+"@*"], a.SHA256)
			}
		}
	}
	for _, rf := range p.Repo.Revocations {
		for _, e := range rf.Revocations {
			r := client.Revocation{ID: rf.ID, Versions: e.Versions, Severity: e.Severity, Action: e.Action,
				Reason: e.Reason, Revoked: e.Revoked, Advisory: e.Advisory}
			for _, v := range e.Versions {
				r.SHA256 = append(r.SHA256, digests[rf.ID+"@"+v]...)
			}
			sort.Strings(r.SHA256)
			r.SHA256 = slices.Compact(r.SHA256)
			rv.Revocations = append(rv.Revocations, r)
		}
	}
	for _, k := range p.Repo.Keys.Keys {
		if k.Status == client.KeyRevoked {
			rv.RevokedKeys = append(rv.RevokedKeys, k.ID)
		}
	}
	return rv
}

func marshal(v any) ([]byte, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	return append(b, '\n'), err
}

// ParseSeed reads a signing key: the base64 of its 32-byte Ed25519 seed (HIVE_REGISTRY_SIGNING_KEY in CI).
func ParseSeed(s string) (ed25519.PrivateKey, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("signing key: want the base64 of a 32-byte Ed25519 seed")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// NewKey makes a key and its keyset entry.
func NewKey(seed []byte, now time.Time, comment string) (ed25519.PrivateKey, client.Key) {
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	return priv, client.Key{ID: client.KeyID(pub), Algorithm: "ed25519", PublicKey: base64.StdEncoding.EncodeToString(pub),
		Roles: []string{client.RoleArtifact, client.RoleIndex, client.RoleRevoked}, Status: client.KeyActive,
		Created: now.UTC().Truncate(time.Second), Comment: comment}
}

func checkKey(k client.Key) error {
	pub, err := base64.StdEncoding.DecodeString(k.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("publicKey isn't 32 bytes of base64")
	}
	if client.KeyID(pub) != k.ID {
		return fmt.Errorf("id should be %s (the first 16 hex of the key's SHA-256)", client.KeyID(pub))
	}
	return nil
}
