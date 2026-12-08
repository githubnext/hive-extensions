#!/usr/bin/env bash
# Proves offline.sh cuts the network before any build trusts it: a request that works outside must fail inside.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
curl -fsS -o /dev/null --max-time 10 https://proxy.golang.org/ || { echo "selftest: no network even outside" >&2; exit 1; }
if "$here/offline.sh" curl -fsS -o /dev/null --max-time 10 https://proxy.golang.org/ 2>/dev/null; then
	echo "selftest: offline.sh let a request through" >&2
	exit 1
fi
echo "offline.sh: network is cut"
