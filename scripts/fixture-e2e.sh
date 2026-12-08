#!/usr/bin/env bash
# Runs the whole registry pipeline through the CLI on the test fixtures, as the workflows run it:
# validate against a base → plan → fetch → build (offline on Linux) → publish (signed with the fixture key) →
# verify every signature and archive → refuse an edited index → publish a revocation without building.
#
#   scripts/fixture-e2e.sh        OFFLINE=0 builds without offline.sh (macOS, or no sudo)
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=fixture GIT_AUTHOR_EMAIL=fixture@example.com GIT_COMMITTER_NAME=fixture GIT_COMMITTER_EMAIL=fixture@example.com
export GIT_AUTHOR_DATE=2026-12-01T00:00:00Z GIT_COMMITTER_DATE=2026-12-01T00:00:00Z
base_url=https://github.com/githubnext/hive-extensions/releases/download

go build -o "$tmp/registry" "$here/cmd/registry"
reg="$tmp/registry"
offline=()
if [ "${OFFLINE:-1}" = 1 ] && [ "$(uname -s)" = Linux ]; then offline=("$here/scripts/offline.sh"); fi

# Source repositories: one commit per version folder; then the fixture registry with its templates filled.
subst="$tmp/subst.sed"
gov=$(go env GOVERSION); echo "s/{{go}}/${gov#go}/g" >"$subst"
for src in "$here"/testdata/sources/*/; do
	name=$(basename "$src"); repo="$tmp/repos/$name"
	git init -q -b main "$repo"; git -C "$repo" config uploadpack.allowAnySHA1InWant true
	for v in $(ls "$src" | sort -V); do
		git -C "$repo" rm -rq --ignore-unmatch .; cp -R "$src/$v/." "$repo/"
		git -C "$repo" add -A; git -C "$repo" commit -qm "$v"
		echo "s|{{commit:$name/$v}}|$(git -C "$repo" rev-parse HEAD)|g" >>"$subst"
	done
done
base="$tmp/base"; head="$tmp/head"
cp -R "$here/testdata/registry" "$base"
find "$base" -name '*.json' -exec sed -i.bak -f "$subst" {} \; ; find "$base" -name '*.bak' -delete
cp -R "$base" "$head"
map=(--source-map "https://github.com/fixtures/=file://$tmp/repos/" --source-map "https://github.com/partner-fixtures/=file://$tmp/repos/")
export HIVE_REGISTRY_SIGNING_KEY=$(printf 'hive-extensions fixture key: test only' | openssl dgst -sha256 -binary | base64)

echo "== validate (a pull request, judged by the base branch)"
"$reg" validate --root "$head" --base "$base" --fetch "${map[@]}" | grep -E '^(###|####)'
echo "== plan"
"$reg" plan --root "$head" | tee "$tmp/plan.json" | jq -r '.[] | "  \(.id) \(.version) (\(.kind))"'
echo "== fetch, then build${offline:+ under offline.sh}"
jq -c '.[]' "$tmp/plan.json" | while read -r p; do
	id=$(jq -r .id <<<"$p"); ver=$(jq -r .version <<<"$p"); slug=$(jq -r .slug <<<"$p")
	"$reg" fetch --root "$head" --id "$id" --version "$ver" --work "$tmp/work/$slug" "${map[@]}"
	${offline[@]+"${offline[@]}"} "$reg" build --root "$head" --id "$id" --version "$ver" --work "$tmp/work/$slug" --out "$tmp/builds/$slug" "${map[@]}" | sed 's/^/  /'
done
echo "== publish (signed)"
"$reg" publish --root "$head" --builds "$tmp/builds" --out "$tmp/pub" --base-url "$base_url" --registry fixture
jq -r '"  releases: \([.versions[].tag] | join(", ")); index: \(.index.tag)"' "$tmp/pub/releases.json"
echo "== verify every signature and archive"
"$reg" verify --root "$head" --index "$tmp/pub/v1/index.json" --download --assets "$tmp/pub/assets"
echo "== an index edited after signing is refused"
mkdir -p "$tmp/edited/v1"; cp "$tmp/pub/v1/"* "$tmp/edited/v1/"
sed -i.bak 's/"latest": "0.2.0"/"latest": "0.1.0"/' "$tmp/edited/v1/index.json"
if "$reg" verify --root "$head" --index "$tmp/edited/v1/index.json" 2>"$tmp/err"; then echo "  accepted!" >&2; exit 1; fi
sed 's/^/  /' "$tmp/err"
echo "== a publish on top of a tampered index is refused"
if "$reg" publish --root "$head" --out "$tmp/bad" --base-url "$base_url" --registry fixture \
	--index "$tmp/edited/v1/index.json" --revoked "$tmp/edited/v1/revoked.json" 2>"$tmp/err"; then echo "  accepted!" >&2; exit 1; fi
sed 's/^/  /' "$tmp/err"
echo "== revoke hive/hello 0.2.0: published without a build"
cp -R "$here/testdata/cases/revoked/revocations/." "$head/revocations/"
"$reg" validate --root "$head" --base "$base" >/dev/null
"$reg" publish --root "$head" --out "$tmp/pub2" --base-url "$base_url" --registry fixture \
	--index "$tmp/pub/v1/index.json" --revoked "$tmp/pub/v1/revoked.json"
jq -e '.versions == []' "$tmp/pub2/releases.json" >/dev/null || { echo "  releases.json versions isn't []" >&2; exit 1; }
"$reg" verify --root "$head" --index "$tmp/pub2/v1/index.json" --download --assets "$tmp/pub/assets"
jq -r '.extensions[] | select(.id=="hive/hello") | "  hive/hello latest \(.latest); revoked: \([.versions[]|select(.revoked)|.version]|join(","))"' "$tmp/pub2/v1/index.json"
jq -r '"  revoked.json #\(.serial): \(.revocations[0].id) \(.revocations[0].versions|join(",")) \(.revocations[0].action), \(.revocations[0].sha256|length) digest(s), expires \(.expires)"' "$tmp/pub2/v1/revoked.json"
echo "fixture e2e: pass"
