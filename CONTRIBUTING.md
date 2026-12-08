# Adding to the registry

## A new version of a listed extension

Append a version to `extensions/<publisher>/<name>.json`. Versions are listed oldest first and never edited
once listed:

```json
{ "version": "0.3.0", "commit": "<the full 40-hex commit to build>" }
```

- The manifest at that commit must say this `version`, keep the record's name as its `id`, and target a host
  API this registry speaks (`hostapi/capabilities.json`).
- Every sensitive or risky capability it uses needs a `why` in the manifest.
- If the version asks for more than the one before (a new sensitive or risky capability, a new permission or
  a higher overall power), add `"escalation": "why it needs this now"`. Hive shows that note when it asks
  people to approve the update.
- **Third-party (non-`hive`) versions also need a review** by a registry reviewer of exactly that commit:
  `"review": {"by": ["<reviewer>"], "commit": "<same commit>", "date": "YYYY-MM-DD", "notes": "…"}`.
  The review gate then needs that reviewer's approval on the PR.

CI checks all of this against the base branch's rules, fetches the commit and dry-builds it with the network
cut, twice, comparing the results. It posts the capability table and the archive digests to the job summary.
After the merge, `publish.yml` builds, signs and publishes.

## A new extension

A new record needs its publisher to exist (`publishers/<publisher>.json`). Only registry admins add
publishers, in a PR of their own. Third-party extensions are listed only by invitation, as reviewed
exceptions: most belong on Hive's direct-install path, not here.

```json
{
  "id": "hive/example",
  "source": { "repo": "https://github.com/githubnext/hive-example" },
  "build": { "kind": "script" },
  "versions": [{ "version": "0.1.0", "commit": "…" }]
}
```

For a Go extension: `"build": {"kind": "go", "go": "1.27.4", "main": "./cmd/example", "output":
"bin/example"}`. The manifest's `run` must be `["./bin/example"]`. Use pure Go only: CGO is off, and the
program is built for darwin-arm64, darwin-amd64, linux-amd64 and linux-arm64. Don't commit built binaries:
any native executable in the source is refused.

## Pulling a version

Add `revocations/<publisher>/<name>.json` (see `schemas/v1/revocation.schema.json`). On merge it publishes
within minutes without building anything, and Hive disables or warns on matching installs, by version and by
digest. Revocations are never deleted.
