#!/usr/bin/env bash
# Regenerates hostapi/capabilities.json from a Hive checkout's capability table (internal/ext/capabilities.go,
# manifest.go's Permissions, api/v1.Version). Hive's table is internal, so this compiles a throwaway test into
# internal/ext with `go test -overlay`: nothing is written into the Hive checkout.
#
#   scripts/sync-capabilities.sh /path/to/hive
set -euo pipefail
hive=${1:?usage: sync-capabilities.sh <hive checkout>}
here=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
cat >"$tmp/zz_dump_test.go" <<'GO'
package ext

import (
	"encoding/json"
	"os"
	"testing"
)

func TestZZDumpCaps(t *testing.T) {
	type c struct {
		Name       string `json:"name"`
		Power      string `json:"power"`
		Stability  string `json:"stability"`
		Permission string `json:"permission,omitempty"`
		Summary    string `json:"summary"`
	}
	var cs []c
	for _, h := range HostCapabilities {
		cs = append(cs, c{h.Name, string(h.Power), string(h.Stability), h.Permission, h.Summary})
	}
	data, _ := json.Marshal(map[string]any{"api": string(HostAPI), "permissions": Permissions, "capabilities": cs})
	if err := os.WriteFile(os.Getenv("DUMP_OUT"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}
GO
abs=$(cd "$hive" && pwd)
printf '{"Replace":{"%s/internal/ext/zz_dump_test.go":"%s/zz_dump_test.go"}}' "$abs" "$tmp" >"$tmp/overlay.json"
(cd "$abs" && DUMP_OUT="$tmp/caps.json" go test -count=1 -overlay "$tmp/overlay.json" -run TestZZDumpCaps ./internal/ext/ >/dev/null)
commit=$(git -C "$abs" rev-parse HEAD)
go run "$here/cmd/registry" caps-import --in "$tmp/caps.json" --commit "$commit" --out "$here/hostapi/capabilities.json"
echo "hostapi/capabilities.json now matches $commit"
