package client

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestAPISupported(t *testing.T) {
	for _, c := range []struct {
		api, host string
		ok        bool
	}{{"1.4", "1.6", true}, {"1", "1.6", true}, {"1.6", "1.6", true}, {"1.7", "1.6", false}, {"2.0", "1.6", false},
		{"1.6", "2.0", false}, {"0.9", "1.6", false}, {"1.x", "1.6", false}, {"", "1.6", false}} {
		if err := APISupported(c.api, c.host); (err == nil) != c.ok {
			t.Errorf("APISupported(%q, %q) = %v", c.api, c.host, err)
		}
	}
}

func TestDiff(t *testing.T) {
	from := Capabilities{Power: "normal", Permissions: []string{}, Used: []UsedCapability{{Name: "views", Power: "normal"}}}
	to := Capabilities{Power: "risky", Permissions: []string{"processes"},
		Used: []UsedCapability{{Name: "processes", Power: "risky"}, {Name: "toasts", Power: "normal"}}}
	d := Diff("1.0.0", from, to)
	if !d.Escalates || len(d.Added) != 2 || d.Removed[0] != "views" || d.PermissionsAdded[0] != "processes" {
		t.Fatalf("%+v", d)
	}
	// Adding only a normal capability isn't an escalation.
	d = Diff("1.0.0", from, Capabilities{Power: "normal", Used: []UsedCapability{{Name: "views", Power: "normal"}, {Name: "toasts", Power: "normal"}}})
	if d.Escalates {
		t.Fatalf("normal addition escalated: %+v", d)
	}
}

// The signed statement covers every field a client relies on, and not the URL, so archives can move hosts.
func TestStatementCoversEverythingButURL(t *testing.T) {
	priv := ed25519.NewKeyFromSeed(make([]byte, 32))
	pub := priv.Public().(ed25519.PublicKey)
	ks := Keyset{Keys: []Key{{ID: KeyID(pub), Algorithm: "ed25519", PublicKey: b64(pub), Roles: []string{RoleArtifact}, Status: KeyActive}}}
	fresh := func() (*Extension, *Version, *Artifact) {
		e := &Extension{ID: "hive/x", Source: Source{Repo: "https://github.com/githubnext/x"}}
		v := &Version{Version: "1.0.0", API: "1.6", Kind: "script", Commit: strings.Repeat("a", 40), ManifestSHA256: strings.Repeat("b", 64)}
		a := &Artifact{Platform: "any", URL: "https://github.com/x", Size: 10, SHA256: strings.Repeat("c", 64)}
		return e, v, a
	}
	e, v, a := fresh()
	sig := Sign(RoleArtifact, StatementFor(e, v, a).Bytes(), priv)

	a.URL = "https://git.nexthub.sh/hive/extensions/x" // moving hosts needs no re-signing
	if err := ks.Verify(RoleArtifact, StatementFor(e, v, a).Bytes(), sig); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(e *Extension, v *Version, a *Artifact){
		"commit":   func(_ *Extension, v *Version, _ *Artifact) { v.Commit = strings.Repeat("d", 40) },
		"api":      func(_ *Extension, v *Version, _ *Artifact) { v.API = "1.5" },
		"manifest": func(_ *Extension, v *Version, _ *Artifact) { v.ManifestSHA256 = strings.Repeat("e", 64) },
		"repo":     func(e *Extension, _ *Version, _ *Artifact) { e.Source.Repo = "https://github.com/evil/x" },
		"platform": func(_ *Extension, _ *Version, a *Artifact) { a.Platform = "linux-amd64" },
		"size":     func(_ *Extension, _ *Version, a *Artifact) { a.Size = 11 },
		"review":   func(_ *Extension, v *Version, _ *Artifact) { v.Review = &Review{Commit: strings.Repeat("f", 40)} },
	} {
		e, v, a := fresh()
		mutate(e, v, a)
		if err := ks.Verify(RoleArtifact, StatementFor(e, v, a).Bytes(), sig); err == nil {
			t.Errorf("changing %s kept the signature valid", name)
		}
	}
}

// A detached .sig may carry more than one signature: one valid ed25519 signature beside one in an algorithm this
// client doesn't know (ml-dsa-65, a future dual signature) verifies, the unknown one skipped; a bad ed25519
// signature fails the set whatever else is in it; a set with nothing this client verifies is unsigned; and the
// single-object .sig v1 began with still reads.
func TestDetachedSignaturesSkipUnknownAlgorithms(t *testing.T) {
	priv := ed25519.NewKeyFromSeed(make([]byte, 32))
	pub := priv.Public().(ed25519.PublicKey)
	ks := Keyset{Keys: []Key{{ID: KeyID(pub), Algorithm: AlgEd25519, PublicKey: b64(pub), Roles: []string{RoleIndex}, Status: KeyActive}}}
	doc := []byte(`{"format":"hive-extensions/index/v1","serial":1,"extensions":[]}`)
	good := Sign(RoleIndex, doc, priv)
	if good.Algorithm != AlgEd25519 {
		t.Fatalf("Sign left alg %q", good.Algorithm)
	}
	pq := Signature{KeyID: "0123456789abcdef", Algorithm: "ml-dsa-65", Sig: b64(make([]byte, 3309))}
	bad := good
	bad.Sig = b64(make([]byte, ed25519.SignatureSize))
	envelope := func(sigs ...Signature) []byte {
		b, _ := json.Marshal(Detached{Signatures: sigs})
		return b
	}

	if _, err := ParseIndex(doc, envelope(good, pq), ks, 0); err != nil {
		t.Fatalf("ed25519 + ml-dsa-65: %v", err)
	}
	if _, err := ParseIndex(doc, envelope(pq, bad), ks, 0); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("bad ed25519 + ml-dsa-65: %v", err)
	}
	if _, err := ParseIndex(append(doc, ' '), envelope(good, pq), ks, 0); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("a tampered document: %v", err)
	}
	if _, err := ParseIndex(doc, envelope(pq), ks, 0); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("only ml-dsa-65: %v", err)
	}
	// alg must be the key's: an ed25519 key's signature labelled as something else this client knows fails.
	single, _ := json.Marshal(Signature{KeyID: good.KeyID, Sig: good.Sig}) // v1's single object, no alg
	if _, err := ParseIndex(doc, single, ks, 0); err != nil {
		t.Fatalf("a single signature without alg: %v", err)
	}
	both, _ := json.Marshal(Detached{Signature: good, Signatures: []Signature{pq}})
	if _, err := ParseIndex(doc, both, ks, 0); err != nil {
		t.Fatalf("a single signature with more beside it: %v", err)
	}

	// An artifact's signatures follow the same rule.
	e := &Extension{ID: "hive/x", Source: Source{Repo: "https://github.com/githubnext/x"}}
	v := &Version{Version: "1.0.0", API: "1.6", Kind: "script", Commit: strings.Repeat("a", 40), ManifestSHA256: strings.Repeat("b", 64)}
	a := &Artifact{Platform: "any", Size: 10, SHA256: strings.Repeat("c", 64)}
	ks.Keys[0].Roles = append(ks.Keys[0].Roles, RoleArtifact)
	a.Signature = Sign(RoleArtifact, StatementFor(e, v, a).Bytes(), priv)
	a.Signatures = []Signature{pq}
	if err := ks.VerifyAny(RoleArtifact, StatementFor(e, v, a).Bytes(), a.AllSignatures()); err != nil {
		t.Fatalf("artifact ed25519 + ml-dsa-65: %v", err)
	}
	a.Signatures = []Signature{pq, bad}
	if err := ks.VerifyAny(RoleArtifact, StatementFor(e, v, a).Bytes(), a.AllSignatures()); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("artifact with a bad ed25519 beside a good one: %v", err)
	}
}
