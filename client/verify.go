package client

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Errors the checks below end in, for a client to say plainly.
var (
	ErrRollback        = errors.New("older than one already seen")
	ErrRevokedExpired  = errors.New("the revocation list has expired")
	ErrDigest          = errors.New("archive doesn't match its SHA-256")
	ErrSize            = errors.New("archive isn't the size the index says")
	ErrNotFound        = errors.New("not in the registry")
	ErrNoInstallable   = errors.New("no installable version")
	ErrRevokedArtifact = errors.New("revoked")
)

// ParseIndex verifies index.json's detached signature (sig is index.json.sig) and reads it. minSerial is the
// highest serial the client has seen; 0 for none.
func ParseIndex(data, sig []byte, ks Keyset, minSerial int64, revokedKeys ...string) (*Index, error) {
	var s Signature
	if err := json.Unmarshal(sig, &s); err != nil {
		return nil, fmt.Errorf("index signature: %w", ErrUnsigned)
	}
	if err := ks.Verify(RoleIndex, data, s, revokedKeys...); err != nil {
		return nil, fmt.Errorf("index: %w", err)
	}
	var ix Index
	if err := json.Unmarshal(data, &ix); err != nil {
		return nil, fmt.Errorf("index: %w", err)
	}
	if ix.Format != IndexFormat {
		return nil, fmt.Errorf("index is format %q, not %q: update Hive to read it", ix.Format, IndexFormat)
	}
	if ix.Serial < minSerial {
		return nil, fmt.Errorf("index serial %d: %w (%d)", ix.Serial, ErrRollback, minSerial)
	}
	return &ix, nil
}

// ParseRevoked verifies and reads revoked.json. Past Expires it still returns the list, with ErrRevokedExpired:
// a client keeps enforcing what it says, and installs nothing new until it reads a fresh one.
func ParseRevoked(data, sig []byte, ks Keyset, minSerial int64, now time.Time) (*Revoked, error) {
	var s Signature
	if err := json.Unmarshal(sig, &s); err != nil {
		return nil, fmt.Errorf("revoked signature: %w", ErrUnsigned)
	}
	var rv Revoked
	if err := json.Unmarshal(data, &rv); err != nil {
		return nil, fmt.Errorf("revoked: %w", err)
	}
	// The list may revoke the key that signs it no more than any other: check with its own revocations applied.
	if err := ks.Verify(RoleRevoked, data, s, rv.RevokedKeys...); err != nil {
		return nil, fmt.Errorf("revoked: %w", err)
	}
	if rv.Format != RevokedFormat {
		return nil, fmt.Errorf("revoked is format %q, not %q", rv.Format, RevokedFormat)
	}
	if rv.Serial < minSerial {
		return nil, fmt.Errorf("revoked serial %d: %w (%d)", rv.Serial, ErrRollback, minSerial)
	}
	if now.After(rv.Expires) {
		return &rv, ErrRevokedExpired
	}
	return &rv, nil
}

// Find is the extension with id, or the one that lists id in formerly.
func (ix *Index) Find(id string) *Extension {
	for i := range ix.Extensions {
		if ix.Extensions[i].ID == id {
			return &ix.Extensions[i]
		}
	}
	for i := range ix.Extensions {
		if slices.Contains(ix.Extensions[i].Formerly, id) {
			return &ix.Extensions[i]
		}
	}
	return nil
}

// Match is the revocation that covers version (or digest) of id, or nil.
func (rv *Revoked) Match(id, version, sha string) *Revocation {
	if rv == nil {
		return nil
	}
	for i := range rv.Revocations {
		r := &rv.Revocations[i]
		if sha != "" && slices.Contains(r.SHA256, sha) {
			return r
		}
		if r.ID == id && (slices.Contains(r.Versions, "*") || slices.Contains(r.Versions, version)) {
			return r
		}
	}
	return nil
}

// Choice is what Resolve picked.
type Choice struct {
	Extension *Extension
	Version   *Version
	Artifact  *Artifact
}

// Resolve picks what to install for id on platform under hostAPI: the newest version that isn't revoked (in the
// index or rv), runs on hostAPI, has an artifact for the platform (or "any") and is signed by a key in ks. It
// says why each newer version was passed over when none qualifies.
func Resolve(ix *Index, rv *Revoked, ks Keyset, id, platform, hostAPI string) (*Choice, error) {
	e := ix.Find(id)
	if e == nil {
		return nil, fmt.Errorf("%s: %w", id, ErrNotFound)
	}
	var revokedKeys []string
	if rv != nil {
		revokedKeys = rv.RevokedKeys
	}
	var why []string
	for i := range e.Versions {
		v := &e.Versions[i]
		if v.Revoked || rv.Match(e.ID, v.Version, "") != nil {
			why = append(why, v.Version+": revoked")
			continue
		}
		if err := APISupported(v.API, hostAPI); err != nil {
			why = append(why, v.Version+": "+err.Error())
			continue
		}
		a := v.artifactFor(platform)
		if a == nil {
			why = append(why, v.Version+": nothing built for "+platform)
			continue
		}
		if rv.Match(e.ID, v.Version, a.SHA256) != nil {
			why = append(why, v.Version+": revoked")
			continue
		}
		if err := ks.Verify(RoleArtifact, StatementFor(e, v, a).Bytes(), a.Signature, revokedKeys...); err != nil {
			why = append(why, v.Version+": "+err.Error())
			continue
		}
		return &Choice{Extension: e, Version: v, Artifact: a}, nil
	}
	return nil, fmt.Errorf("%s: %w (%s)", e.ID, ErrNoInstallable, strings.Join(why, "; "))
}

func (v *Version) artifactFor(platform string) *Artifact {
	for _, p := range []string{platform, PlatformAny} {
		for i := range v.Artifacts {
			if v.Artifacts[i].Platform == p {
				return &v.Artifacts[i]
			}
		}
	}
	return nil
}

// VerifyArchive checks downloaded bytes against the chosen artifact: its size, its SHA-256 and its signed
// statement. Install only after this passes.
func VerifyArchive(c *Choice, data []byte, ks Keyset, rv *Revoked) error {
	if int64(len(data)) != c.Artifact.Size {
		return fmt.Errorf("%s %s: %w", c.Extension.ID, c.Version.Version, ErrSize)
	}
	sum := sha256.Sum256(data)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), c.Artifact.SHA256) {
		return fmt.Errorf("%s %s: %w", c.Extension.ID, c.Version.Version, ErrDigest)
	}
	var revokedKeys []string
	if rv != nil {
		revokedKeys = rv.RevokedKeys
	}
	if r := rv.Match(c.Extension.ID, c.Version.Version, c.Artifact.SHA256); r != nil {
		return fmt.Errorf("%s %s: %w: %s", c.Extension.ID, c.Version.Version, ErrRevokedArtifact, r.Reason)
	}
	return ks.Verify(RoleArtifact, StatementFor(c.Extension, c.Version, c.Artifact).Bytes(), c.Artifact.Signature, revokedKeys...)
}

// ManifestMatches checks the manifest bytes found in an archive against the version's manifestSha256.
func ManifestMatches(v *Version, manifest []byte) bool {
	sum := sha256.Sum256(manifest)
	return hex.EncodeToString(sum[:]) == v.ManifestSHA256
}

// APISupported says whether a host speaking host runs an extension written for api: the same major, and a minor
// no newer than the host's (Hive's internal/ext/apiversion.go rule).
func APISupported(api, host string) error {
	maj, min, err := ParseAPI(api)
	if err != nil {
		return err
	}
	hMaj, hMin, err := ParseAPI(host)
	if err != nil {
		return err
	}
	if maj != hMaj || min > hMin {
		return fmt.Errorf("needs extension API %d.%d, and this Hive has %s", maj, min, host)
	}
	return nil
}

// ParseAPI reads "1.4" or a bare "1".
func ParseAPI(s string) (major, minor int, err error) {
	ma, mi, has := strings.Cut(s, ".")
	num := func(p string) (int, error) {
		if p == "" || strings.TrimLeft(p, "0123456789") != "" {
			return 0, fmt.Errorf("api %q: a version like \"1.4\"", s)
		}
		return strconv.Atoi(p)
	}
	if major, err = num(ma); err != nil {
		return
	}
	if has {
		if minor, err = num(mi); err != nil {
			return
		}
	}
	if major < 1 {
		return 0, 0, fmt.Errorf("api %q: the major is 1 or more", s)
	}
	return major, minor, nil
}
