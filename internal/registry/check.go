package registry

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/githubnext/hive-extensions/client"
)

// FirstPartyPublisher is the Hive team's scope. It alone is first-party; everything else listed is a reviewed
// exception.
const FirstPartyPublisher = "hive"

// SplitID is publisher and name of "publisher/name".
func SplitID(id string) (publisher, name string) {
	publisher, name, _ = strings.Cut(id, "/")
	return
}

// Check is everything that can be checked without fetching source: scopes, who may publish what from where,
// reviews, version order, uniqueness, revocations. policy and publishers come from trusted (the base branch in a
// pull request, so a PR can't add its own reviewer or widen its own sources); pass r itself on main.
func Check(r, trusted *Repo) Problems {
	var ps Problems
	add := func(file, f string, a ...any) { ps = append(ps, Problem{file, fmt.Sprintf(f, a...)}) }
	pol := trusted.Policy

	for _, dir := range []struct {
		name  string
		depth int
	}{{"publishers", 1}, {"extensions", 2}, {"revocations", 2}} {
		for _, s := range strays(r.Root, dir.name, dir.depth) {
			add(s, "isn't where a %s file goes (%s/…json)", strings.TrimSuffix(dir.name, "s"), dir.name)
		}
	}

	for id, p := range r.Publishers {
		file := "publishers/" + id + ".json"
		if p.FirstParty != (id == FirstPartyPublisher) {
			add(file, "only %q is first-party", FirstPartyPublisher)
		}
		if id != FirstPartyPublisher && (slices.Contains(pol.ReservedPublishers, id) || strings.HasPrefix(id, "hive-")) {
			add(file, "%q is reserved", id)
		}
		if tp := trusted.Publishers[id]; tp == nil && r != trusted {
			add(file, "a new publisher: a registry admin adds it in its own pull request")
		}
	}

	names := map[string]string{}  // name -> id: host API 1.x installs into a flat folder by name
	legacy := map[string]string{} // formerly -> id
	for _, rec := range r.Records {
		pub, name := SplitID(rec.ID)
		tp := trusted.Publishers[pub]
		if tp == nil {
			add(rec.File, "no publisher %q (publishers/%s.json)", pub, pub)
			continue
		}
		if other, ok := names[name]; ok {
			add(rec.File, "name %q is taken by %s: Hive installs extensions into a folder by name, so names are unique across publishers", name, other)
		}
		names[name] = rec.ID
		for _, f := range rec.Formerly {
			if other, ok := legacy[f]; ok {
				add(rec.File, "formerly %q is claimed by %s too", f, other)
			}
			legacy[f] = rec.ID
			if f == rec.ID {
				add(rec.File, "formerly lists its own id")
			}
		}
		if !slices.ContainsFunc(tp.Sources, func(s string) bool { return strings.HasPrefix(rec.Source.Repo+"/", s) }) {
			add(rec.File, "source %s isn't under %s's sources (%s)", rec.Source.Repo, pub, strings.Join(tp.Sources, ", "))
		}
		checkBuild(rec, add)
		prev := ""
		seen := map[string]bool{}
		for _, v := range rec.Versions {
			if seen[v.Version] {
				add(rec.File, "version %s is listed twice", v.Version)
			}
			seen[v.Version] = true
			if prev != "" && CompareSemver(v.Version, prev) <= 0 {
				add(rec.File, "version %s comes after %s: versions are listed oldest first", v.Version, prev)
			}
			prev = v.Version
			if !tp.FirstParty {
				checkReview(rec, v, pol, add)
			} else if v.Review != nil {
				checkReview(rec, v, pol, add)
			}
		}
	}
	for _, id := range sortedKeys(legacy) {
		if other, ok := names[id]; ok && legacy[id] != other {
			add(r.Record(legacy[id]).File, "formerly %q is %s's current name", id, other)
		}
		if r.Record(id) != nil {
			add(r.Record(legacy[id]).File, "formerly %q is a listed extension", id)
		}
	}

	for _, rf := range r.Revocations {
		rec := r.Record(rf.ID)
		for _, e := range rf.Revocations {
			for _, v := range e.Versions {
				if v != "*" && rec != nil && !slices.ContainsFunc(rec.Versions, func(rv RecordVersion) bool { return rv.Version == v }) {
					add(rf.File, "revokes %s %s, which the registry never listed", rf.ID, v)
				}
			}
		}
		if rec == nil {
			if pub, _ := SplitID(rf.ID); trusted.Publishers[pub] == nil {
				add(rf.File, "no publisher for %s", rf.ID)
			}
		}
	}

	if len(r.Keys.Keys) > 0 {
		for _, k := range r.Keys.Keys {
			if err := checkKey(k); err != nil {
				add("keys/registry.json", "%s: %v", k.ID, err)
			}
		}
	}
	return ps
}

func checkBuild(rec *Record, add func(string, string, ...any)) {
	b := rec.Build
	if b.Kind != KindGo {
		return
	}
	if path.Clean(b.Output) != b.Output || strings.HasPrefix(b.Output, "..") {
		add(rec.File, "build.output %q must be a clean path inside the extension", b.Output)
	}
}

// checkReview requires a reviewer's sign-off on exactly the commit being published.
func checkReview(rec *Record, v RecordVersion, pol Policy, add func(string, string, ...any)) {
	if v.Review == nil {
		add(rec.File, "%s: a third-party version needs a review by a registry reviewer (review.by, review.commit)", v.Version)
		return
	}
	if v.Review.Commit != v.Commit {
		add(rec.File, "%s: reviewed %s, but pins %s: the review must be of the commit that's built", v.Version, short(v.Review.Commit), short(v.Commit))
	}
	for _, by := range v.Review.By {
		if !slices.ContainsFunc(pol.Reviewers, func(r string) bool { return strings.EqualFold(r, by) }) {
			add(rec.File, "%s: %s isn't a registry reviewer (policy/registry.json)", v.Version, by)
		}
	}
}

// CompareBase checks that head only appends to base: a published version's commit, review and escalation never
// change, versions are never removed (a bad one is revoked instead), and an extension is never deleted or
// re-pointed at another repository.
func CompareBase(base, head *Repo) Problems {
	var ps Problems
	add := func(file, f string, a ...any) { ps = append(ps, Problem{file, fmt.Sprintf(f, a...)}) }
	for _, b := range base.Records {
		h := head.Record(b.ID)
		if h == nil {
			add(b.File, "removed: a listed extension is revoked, never deleted")
			continue
		}
		if h.Source != b.Source {
			add(h.File, "source changed from %s: a new source is a new extension", b.Source.Repo+"/"+b.Source.Path)
		}
		if h.Build.Kind != b.Build.Kind {
			add(h.File, "build kind changed from %s", b.Build.Kind)
		}
		for i, bv := range b.Versions {
			if i >= len(h.Versions) || h.Versions[i].Version != bv.Version {
				add(h.File, "version %s was removed or moved: versions are append-only", bv.Version)
				continue
			}
			hv := h.Versions[i]
			if hv.Commit != bv.Commit || hv.Escalation != bv.Escalation || !sameReview(hv.Review, bv.Review) {
				add(h.File, "version %s changed after it was listed: publish a new version", bv.Version)
			}
		}
	}
	for _, b := range base.Revocations {
		h := slices.IndexFunc(head.Revocations, func(x *RevocationFile) bool { return x.ID == b.ID })
		if h < 0 || len(head.Revocations[h].Revocations) < len(b.Revocations) {
			add(b.File, "revocations are never withdrawn by deleting them")
		}
	}
	return ps
}

func sameReview(a, b *client.Review) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Commit == b.Commit && a.Date == b.Date && slices.Equal(a.By, b.By) && a.Notes == b.Notes
}

func short(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	return c
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
