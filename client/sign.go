package client

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Roles a registry key can sign for.
const (
	RoleArtifact = "artifact" // the statement of one artifact
	RoleIndex    = "index"    // index.json
	RoleRevoked  = "revoked"  // revoked.json
)

// Key statuses. A retired key still verifies artifacts it signed while active (old versions stay installable) but
// no new index or revoked list; a revoked key verifies nothing.
const (
	KeyActive  = "active"
	KeyRetired = "retired"
	KeyRevoked = "revoked"
)

// Keyset is the registry's public keys. Hive ships it compiled in (from keys/registry.json): a client never takes
// keys from the index it is verifying.
type Keyset struct {
	Keys []Key `json:"keys"`
}

// AlgEd25519 is the one signature algorithm this client verifies. Others (a post-quantum one beside it) are
// recognised by name only once a client supports them.
const AlgEd25519 = "ed25519"

// Key is one public key.
type Key struct {
	ID        string    `json:"id"` // KeyID(PublicKey)
	Algorithm string    `json:"algorithm"`
	PublicKey string    `json:"publicKey"` // base64 of the 32-byte key
	Roles     []string  `json:"roles"`
	Status    string    `json:"status"`
	Created   time.Time `json:"created"`
	Comment   string    `json:"comment,omitempty"`
}

// KeyID is the first 16 hex digits of the SHA-256 of the public key.
func KeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:8])
}

// Domain-separation prefixes: a signature over one kind of document never verifies as another.
const (
	domainArtifact = "hive-extensions/artifact/v1\n"
	domainIndex    = "hive-extensions/index/v1\n"
	domainRevoked  = "hive-extensions/revoked/v1\n"
)

func domainFor(role string) string {
	switch role {
	case RoleArtifact:
		return domainArtifact
	case RoleIndex:
		return domainIndex
	case RoleRevoked:
		return domainRevoked
	}
	return ""
}

// Errors a verification can end in.
var (
	ErrUnsigned     = errors.New("not signed")
	ErrUnknownKey   = errors.New("signed by a key this Hive doesn't know")
	ErrKeyRevoked   = errors.New("signed by a revoked key")
	ErrKeyRole      = errors.New("signed by a key not allowed to sign this")
	ErrBadSignature = errors.New("signature doesn't verify")
	ErrAlgorithm    = errors.New("signed in an algorithm this client doesn't verify")
)

// supported is whether this client verifies alg.
func supported(alg string) bool { return alg == AlgEd25519 }

// algorithm is the algorithm sig claims: its own, else its key's ("" for a key ks doesn't have).
func (ks Keyset) algorithm(sig Signature) string {
	if sig.Algorithm != "" {
		return sig.Algorithm
	}
	if i := slices.IndexFunc(ks.Keys, func(k Key) bool { return k.ID == sig.KeyID }); i >= 0 {
		return ks.Keys[i].Algorithm
	}
	return ""
}

// VerifyAny checks a set of signatures over msg for role: at least one must verify, by a trusted key in an
// algorithm this client supports. A signature in an algorithm it doesn't know is skipped (a newer one signed
// beside ed25519); one in an algorithm it knows must verify, by a known, unrevoked key allowed the role, or the
// whole set fails.
func (ks Keyset) VerifyAny(role string, msg []byte, sigs []Signature, extraRevoked ...string) error {
	verified := false
	for _, s := range sigs {
		if alg := ks.algorithm(s); alg != "" && !supported(alg) {
			continue
		}
		if err := ks.Verify(role, msg, s, extraRevoked...); err != nil {
			return err
		}
		verified = true
	}
	if !verified {
		if len(sigs) > 0 {
			return fmt.Errorf("%w (%s)", ErrUnsigned, ErrAlgorithm)
		}
		return ErrUnsigned
	}
	return nil
}

// Verify checks one signature, sig, over msg for role. extraRevoked are key ids revoked.json revokes on top of the keyset.
func (ks Keyset) Verify(role string, msg []byte, sig Signature, extraRevoked ...string) error {
	if sig.KeyID == "" || sig.Sig == "" {
		return ErrUnsigned
	}
	i := slices.IndexFunc(ks.Keys, func(k Key) bool { return k.ID == sig.KeyID })
	if i < 0 {
		return fmt.Errorf("%w (%s)", ErrUnknownKey, sig.KeyID)
	}
	k := ks.Keys[i]
	if k.Status == KeyRevoked || slices.Contains(extraRevoked, k.ID) {
		return fmt.Errorf("%w (%s)", ErrKeyRevoked, k.ID)
	}
	if !slices.Contains(k.Roles, role) {
		return fmt.Errorf("%w: %s can't sign %s", ErrKeyRole, k.ID, role)
	}
	if k.Status != KeyActive && role != RoleArtifact {
		return fmt.Errorf("%w: %s is %s and signs no new %s", ErrKeyRole, k.ID, k.Status, role)
	}
	if k.Algorithm != AlgEd25519 {
		return fmt.Errorf("%w: algorithm %q", ErrKeyRole, k.Algorithm)
	}
	if sig.Algorithm != "" && sig.Algorithm != k.Algorithm {
		return fmt.Errorf("%w: %s signature by %s key %s", ErrBadSignature, sig.Algorithm, k.Algorithm, k.ID)
	}
	pub, err := base64.StdEncoding.DecodeString(k.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize || KeyID(pub) != k.ID {
		return fmt.Errorf("keyset entry %s is malformed", k.ID)
	}
	raw, err := base64.StdEncoding.DecodeString(sig.Sig)
	if err != nil || len(raw) != ed25519.SignatureSize {
		return ErrBadSignature
	}
	if !ed25519.Verify(pub, append([]byte(domainFor(role)), msg...), raw) {
		return ErrBadSignature
	}
	return nil
}

// Sign signs msg for role with priv. The registry's publish job is the only caller with a real key.
func Sign(role string, msg []byte, priv ed25519.PrivateKey) Signature {
	sig := ed25519.Sign(priv, append([]byte(domainFor(role)), msg...))
	return Signature{KeyID: KeyID(priv.Public().(ed25519.PublicKey)), Algorithm: AlgEd25519, Sig: base64.StdEncoding.EncodeToString(sig)}
}

// Statement is what an artifact's signature covers: everything a client relies on about the bytes it installs.
// The URL is left out on purpose: moving the archives (GitHub Releases to Reforge) re-points URLs without
// re-signing anything.
type Statement struct {
	Type           string          `json:"_type"`
	ID             string          `json:"id"`
	Version        string          `json:"version"`
	Platform       string          `json:"platform"`
	SHA256         string          `json:"sha256"`
	Size           int64           `json:"size"`
	API            string          `json:"api"`
	Kind           string          `json:"kind"`
	ManifestSHA256 string          `json:"manifestSha256"`
	Source         StatementSource `json:"source"`
	// Reviewed is the commit a registry reviewer signed off on ("" for first-party without a review).
	Reviewed string `json:"reviewed"`
}

// StatementSource pins where it was built from.
type StatementSource struct {
	Repo   string `json:"repo"`
	Path   string `json:"path"`
	Commit string `json:"commit"`
}

// StatementType is Statement.Type.
const StatementType = "hive-extensions/artifact/v1"

// StatementFor is the statement for artifact a of version v of extension e, as the index describes it.
func StatementFor(e *Extension, v *Version, a *Artifact) Statement {
	s := Statement{Type: StatementType, ID: e.ID, Version: v.Version, Platform: a.Platform, SHA256: a.SHA256,
		Size: a.Size, API: v.API, Kind: v.Kind, ManifestSHA256: v.ManifestSHA256,
		Source: StatementSource{Repo: e.Source.Repo, Path: e.Source.Path, Commit: v.Commit}}
	if v.Review != nil {
		s.Reviewed = v.Review.Commit
	}
	return s
}

// Bytes is the statement's canonical encoding: encoding/json of the struct (fixed field order, no spaces).
func (s Statement) Bytes() []byte {
	b, _ := json.Marshal(s)
	return b
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
