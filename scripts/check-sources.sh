#!/usr/bin/env bash
# Checks every extension whose source lives in this repo (src/<name>/, each its own Go module): gofmt, vet and
# tests on this machine, then vet and a CGO_ENABLED=0 build for darwin-arm64 and darwin-amd64, the way the registry
# builds Go extensions. The root module's `go test ./...` doesn't reach these modules; this does.
#
#   scripts/check-sources.sh
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
for dir in "$here"/src/*/; do
	[ -f "$dir/go.mod" ] || continue
	echo "== ${dir#"$here"/}"
	cd "$dir"
	unformatted=$(gofmt -l .)
	if [ -n "$unformatted" ]; then
		echo "gofmt: $unformatted" >&2
		exit 1
	fi
	go vet ./...
	go test -count=1 ./...
	for arch in arm64 amd64; do
		GOOS=darwin GOARCH=$arch CGO_ENABLED=0 go vet ./...
		GOOS=darwin GOARCH=$arch CGO_ENABLED=0 go build ./...
	done
done
