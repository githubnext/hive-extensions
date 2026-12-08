// Package client is the hive-extensions v1 contract as a client reads it: the published index.json and
// revoked.json, their detached signatures, the signed statement every artifact carries, and the checks Hive runs
// before it installs anything from the registry.
//
// It depends on nothing but the standard library so Hive can import it (or vendor it) as is. Every type here is
// part of the v1 wire format: fields are only ever added, and a client ignores fields it doesn't know.
//
// The registry lists only curated extensions: every artifact in it was built from a pinned source commit by the
// registry's CI and signed with a registry key. An artifact without a valid signature is never installable from
// here. Extensions that aren't in the registry are installed by a person directly (a git URL, a folder) on their
// own responsibility, through Hive's separate direct-install path; nothing in this package vouches for those.
package client

import (
	"encoding/json"
	"time"
)

// Format names the contract. A client refuses a document of another format.
const (
	IndexFormat   = "hive-extensions/index/v1"
	RevokedFormat = "hive-extensions/revoked/v1"
)

// Platforms an artifact can be built for. PlatformAny is a script or manifest-only extension.
const (
	PlatformAny         = "any"
	PlatformDarwinARM64 = "darwin-arm64"
	PlatformDarwinAMD64 = "darwin-amd64"
	PlatformLinuxAMD64  = "linux-amd64"
	PlatformLinuxARM64  = "linux-arm64"
)

// GoPlatforms are the platforms a compiled Go extension is built for.
var GoPlatforms = []string{PlatformDarwinARM64, PlatformDarwinAMD64, PlatformLinuxAMD64, PlatformLinuxARM64}

// Index is v1/index.json.
type Index struct {
	Format string `json:"format"`
	// Serial goes up by one with every index published. A client keeps the highest it has seen and refuses a
	// lower one (a rollback to an index from before a fix or a revocation).
	Serial    int64     `json:"serial"`
	Generated time.Time `json:"generated"`
	// Registry is where it was published from ("github.com/githubnext/hive-extensions"), for people.
	Registry   string      `json:"registry"`
	Extensions []Extension `json:"extensions"`
}

// Extension is one curated extension and every version the registry has built of it.
type Extension struct {
	// ID is "publisher/name". Name is the manifest's id (host API 1.x installs into a flat folder by it).
	ID        string `json:"id"`
	Publisher string `json:"publisher"`
	Name      string `json:"name"`
	// Formerly are ids it was listed under before: legacy flat store ids ("design") and earlier scoped ones. A
	// client that has one of them installed treats it as this extension.
	Formerly []string `json:"formerly,omitempty"`
	// FirstParty is the Hive team's own (publisher "hive"). Anything else here is a reviewed exception.
	FirstParty  bool   `json:"firstParty"`
	DisplayName string `json:"displayName"`
	Description string `json:"description,omitempty"`
	Homepage    string `json:"homepage,omitempty"`
	Source      Source `json:"source"`
	// Latest is the newest version that isn't revoked, "" if every version is.
	Latest string `json:"latest"`
	// Versions newest first.
	Versions []Version `json:"versions"`
}

// Source is the repository the registry builds from and the extension's folder in it.
type Source struct {
	Repo string `json:"repo"`
	Path string `json:"path,omitempty"`
}

// Version is one built and signed release of an extension.
type Version struct {
	Version   string    `json:"version"`
	API       string    `json:"api"`
	Kind      string    `json:"kind"` // "script" or "go"
	Commit    string    `json:"commit"`
	Published time.Time `json:"published"`
	// Review is who reviewed this exact commit, for a reviewed third-party exception. First-party versions may
	// carry one too.
	Review *Review `json:"review,omitempty"`
	// ManifestSHA256 is the digest of hive-extension.json's bytes in the artifact; Manifest is that file.
	ManifestSHA256 string          `json:"manifestSha256"`
	Manifest       json.RawMessage `json:"manifest"`
	Capabilities   Capabilities    `json:"capabilities"`
	// Diff is what changed in capabilities since the version before it; Escalation is the publisher's note on
	// why, required whenever Diff.Escalates.
	Diff       *CapabilityDiff `json:"capabilityDiff,omitempty"`
	Escalation string          `json:"escalation,omitempty"`
	Revoked    bool            `json:"revoked,omitempty"`
	Artifacts  []Artifact      `json:"artifacts"`
}

// Review is a registry reviewer's sign-off on one commit of a third-party extension.
type Review struct {
	By     []string `json:"by"`
	Commit string   `json:"commit"`
	Date   string   `json:"date"`
	Notes  string   `json:"notes,omitempty"`
}

// Capabilities are what the manifest says it uses, resolved against the host API's capability table.
type Capabilities struct {
	// Power is the highest power of anything it uses: normal, sensitive or risky.
	Power       string           `json:"power"`
	Permissions []string         `json:"permissions"`
	Used        []UsedCapability `json:"used"`
}

// UsedCapability is one capability it uses, with the manifest's why.
type UsedCapability struct {
	Name      string `json:"name"`
	Power     string `json:"power"`
	Stability string `json:"stability"`
	Why       string `json:"why,omitempty"`
}

// Artifact is one archive (a deterministic .tar.gz) for one platform.
type Artifact struct {
	Platform  string    `json:"platform"`
	URL       string    `json:"url"`
	Size      int64     `json:"size"`
	SHA256    string    `json:"sha256"`
	Signature Signature `json:"signature"`
	// Signatures are more signatures of the same statement, by other keys or in other algorithms (dual signing
	// ed25519 with a post-quantum one), so a new algorithm needs no flag day. See Keyset.VerifyAny.
	Signatures []Signature `json:"signatures,omitempty"`
}

// AllSignatures are the artifact's signature and its others, leaving out empty ones.
func (a *Artifact) AllSignatures() []Signature {
	return nonEmpty(append([]Signature{a.Signature}, a.Signatures...))
}

// Signature is a signature by a registry key.
type Signature struct {
	KeyID string `json:"keyId"`
	// Algorithm is the signature's algorithm ("ed25519"). Omitted, it is the key's.
	Algorithm string `json:"alg,omitempty"`
	Sig       string `json:"sig"` // base64 (standard, padded)
}

// Detached is a .sig file (index.json.sig, revoked.json.sig): one signature, as v1 began, and any number more in
// Signatures. A file may hold either or both.
type Detached struct {
	Signature
	Signatures []Signature `json:"signatures,omitempty"`
}

// ParseDetached reads a .sig file into its signatures.
func ParseDetached(data []byte) ([]Signature, error) {
	var d Detached
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, err
	}
	return nonEmpty(append([]Signature{d.Signature}, d.Signatures...)), nil
}

func nonEmpty(sigs []Signature) []Signature {
	out := sigs[:0:0]
	for _, s := range sigs {
		if s != (Signature{}) {
			out = append(out, s)
		}
	}
	return out
}

// Revoked is v1/revoked.json, published beside the index and refreshed daily so Expires stays ahead.
type Revoked struct {
	Format    string    `json:"format"`
	Serial    int64     `json:"serial"`
	Generated time.Time `json:"generated"`
	// Expires bounds how long a client may trust this list: past it, a client can't tell whether something was
	// revoked since, so it installs nothing new from the registry until it reads a fresh one.
	Expires     time.Time    `json:"expires"`
	Revocations []Revocation `json:"revocations"`
	// RevokedKeys are registry key ids no longer trusted for anything, ahead of a Hive release that drops them.
	RevokedKeys []string `json:"revokedKeys,omitempty"`
}

// Revocation pulls versions of an extension.
type Revocation struct {
	ID       string   `json:"id"`
	Versions []string `json:"versions"` // ["*"] for every version
	// SHA256 are the digests of every artifact of those versions, so an installed copy is matched by its bytes
	// too.
	SHA256   []string `json:"sha256,omitempty"`
	Severity string   `json:"severity"` // malicious, vulnerable, broken, withdrawn
	Action   string   `json:"action"`   // disable: turn it off now; warn: keep it, say so
	Reason   string   `json:"reason"`
	Revoked  string   `json:"revoked"` // date, YYYY-MM-DD
	Advisory string   `json:"advisory,omitempty"`
}
