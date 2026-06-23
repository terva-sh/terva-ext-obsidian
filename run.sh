#!/usr/bin/env bash
# terva-ext-obsidian launcher.
#
# terva runs an extension by executing the manifest's `exec` verbatim — it never
# compiles Go. This wrapper builds the binary on first launch (and after any
# source change), then execs it, so `terva ext install <path|git-url>` works on
# any host with a Go toolchain, without committing a platform-specific binary.
#
# IMPORTANT: stdout is the protocol wire. Every byte of build chatter must go to
# stderr (terva captures it to $TERVA_HOME/logs/ext-obsidian.log); a stray
# stdout write corrupts the JSON stream.
set -euo pipefail
cd "$(dirname "$0")"

bin="./terva-ext-obsidian"

needs_build() {
	[ -x "$bin" ] || return 0
	if [ -n "$(find . -name '*.go' -newer "$bin" -print -quit 2>/dev/null)" ]; then
		return 0
	fi
	if [ go.mod -nt "$bin" ]; then
		return 0
	fi
	if [ -f go.sum ] && [ go.sum -nt "$bin" ]; then
		return 0
	fi
	return 1
}

if needs_build; then
	if ! command -v go >/dev/null 2>&1; then
		echo "[obsidian] Go toolchain not found on PATH; cannot build." >&2
		echo "[obsidian] Install Go 1.22+ (https://go.dev/dl/) and relaunch terva." >&2
		exit 1
	fi
	echo "[obsidian] building $bin (first launch or sources changed)…" >&2
	# Use a vendored build when a vendor/ tree is present: it is self-contained
	# (no network, and no dependency on a local dev replacement of the SDK), which
	# is what makes `terva ext install` work outside a development checkout.
	# A source-only release ships WITHOUT vendor/ and builds against the pinned
	# module instead — hence the auto-detect rather than a hardcoded -mod=vendor.
	modflag=""
	[ -d vendor ] && modflag="-mod=vendor"
	go build $modflag -o "$bin" . >&2
	echo "[obsidian] build complete." >&2
fi

exec "$bin" "$@"
