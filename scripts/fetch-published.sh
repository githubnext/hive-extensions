#!/usr/bin/env bash
# Downloads what the registry publishes now (the latest index release's index.json, revoked.json and their
# signatures) into DIR, through the GitHub API, so it works for a private repository too. With nothing
# published yet it leaves DIR empty and says so; once an index exists, failing to read it is an error, never
# "nothing published" (which would restart the serial and rebuild everything).
#
#   GH_TOKEN=… scripts/fetch-published.sh DIR [OWNER/REPO]
set -euo pipefail
out=${1:?usage: fetch-published.sh DIR [OWNER/REPO]}
repo=${2:-${GITHUB_REPOSITORY:?set GITHUB_REPOSITORY or pass OWNER/REPO}}
mkdir -p "$out"
count=$(gh release list --repo "$repo" --limit 1000 --exclude-drafts --json tagName \
	--jq '[.[].tagName | select(startswith("index-v1-"))] | length')
if [ "$count" = 0 ]; then
	echo "Nothing published yet."
	exit 0
fi
tag=$(gh release view --repo "$repo" --json tagName --jq .tagName) # the release marked latest
case $tag in
index-v1-*) ;;
*)
	echo "fetch-published: the latest release is $tag, not an index release" >&2
	exit 1
	;;
esac
gh release download "$tag" --repo "$repo" --dir "$out" --clobber \
	--pattern index.json --pattern index.json.sig --pattern revoked.json --pattern revoked.json.sig
for f in index.json index.json.sig revoked.json revoked.json.sig; do
	[ -s "$out/$f" ] || { echo "fetch-published: $tag has no $f" >&2; exit 1; }
done
echo "Published: $tag"
