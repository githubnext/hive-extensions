#!/usr/bin/env bash
# Runs a command with the network cut: a new network namespace holding only a down loopback, then back to the
# calling user. The build half of every registry build runs under it, so nothing compiled can reach out, and
# nothing in the build can fetch what fetch didn't already pin and verify.
#
#   scripts/offline.sh bin/registry build --id hive/x --version 1.0.0 --work "$W" --out "$O"
#
# Linux only (the GitHub-hosted Ubuntu runners: passwordless sudo, util-linux unshare).
set -euo pipefail
if [ "$(uname -s)" != Linux ]; then
	echo "offline.sh: runs on Linux CI runners only" >&2
	exit 2
fi
user=$(id -un)
exec sudo --preserve-env unshare --net -- sudo --preserve-env -u "$user" -- env "PATH=$PATH" "HOME=$HOME" "$@"
