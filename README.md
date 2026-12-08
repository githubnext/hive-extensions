# hive-extensions

Hive's curated extension registry. Every extension listed here was **built by this repo's CI from a pinned
source commit and signed** with the registry's Ed25519 key. The Hive team publishes its own extensions under
`hive/…`. A third party is listed only as a rare, reviewed exception, signed off by a registry reviewer at the
exact commit that's built.

This is not an open registry. If your extension isn't Hive's own or a reviewed partner's, people install it
directly in Hive from its git URL or a folder, and Hive tells them nobody has checked it.

- **Design and threat model:** [DESIGN.md](DESIGN.md)
- **Adding a version:** [CONTRIBUTING.md](CONTRIBUTING.md)
- **Clients read:** `https://github.com/githubnext/hive-extensions/releases/latest/download/index.json`, plus
  `index.json.sig`, `revoked.json` and `revoked.json.sig`. The contract is in `client/` and `schemas/v1/`.

```sh
go run ./cmd/registry validate                 # schemas + policy for the whole registry
go run ./cmd/registry validate --fetch --build  # …and fetch + dry-build every unpublished version
go test ./...                                  # fixture-driven tests of every rule
scripts/fixture-e2e.sh                         # the whole pipeline through the CLI (Linux: builds offline)
```
