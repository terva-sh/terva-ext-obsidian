set shell := ["bash", "-eu", "-o", "pipefail", "-c"]

# Maintainer-only release plumbing (mirror + curated release branches). Optional
# import: the public tree ships without release.just and this justfile still works.
import? 'release.just'

# List recipes.
default:
    @just --list

# Unit-test the pure logic (no SDK / no terva needed).
test *ARGS:
    go test -race ./internal/... {{ARGS}}

# Vet + gofmt check. Excludes vendor/ — third-party vendored code is not ours to
# reformat and isn't necessarily gofmt-clean under our toolchain (`go vet ./...`
# already skips vendor by convention).
lint:
    go vet ./...
    @test -z "$(gofmt -l $(find . -path ./vendor -prune -o -name '*.go' -print) | tee /dev/stderr)" || { echo "gofmt issues (run \`just fmt\`)"; exit 1; }

# Format all Go sources (excluding vendored deps).
fmt:
    gofmt -w $(find . -path ./vendor -prune -o -name '*.go' -print)

# Build the launcher's binary (./terva-ext-obsidian, the run.sh exec target).
build:
    go build -trimpath -o terva-ext-obsidian .
    @echo "built ./terva-ext-obsidian"

# Build, then (re)install into terva's extensions dir so the latest binary loads.
# terva (>= v0.109.1) installs under the manifest NAME ("obsidian"), not the repo
# basename ("terva-ext-obsidian"), so the install lands at extensions/obsidian
# directly — we just locate it by name and drop in the freshly-built binary.
install: build
    #!/usr/bin/env bash
    set -euo pipefail
    name="obsidian"
    bin="terva-ext-obsidian"
    terva ext remove "$name" -y >/dev/null 2>&1 || true
    terva ext install .
    # Locate the install dir by extension NAME (column 2). The dir is the
    # remaining columns — strip the 5 leading ones (scope name version enabled
    # language) so a path containing spaces survives intact.
    dir="$(terva ext list | awk -v n="$name" '$2==n { sub(/^([^ ]+[ ]+){5}/,""); print; exit }')"
    [[ -n "$dir" ]] || { echo "install: '$name' not found in 'terva ext list'" >&2; exit 1; }
    # `ext install` is git-aware and skips .gitignore'd files — including the
    # built binary — so copy it in so the extension runs immediately.
    cp -f "$bin" "$dir/$bin"
    echo "installed -> $dir"
    terva ext list

# Build, then load into a one-off terva session for manual testing (DIR = cwd).
try DIR=".": build
    terva --ext . --cwd "{{DIR}}"

# Pre-push gate: lint + race tests.
ci: lint
    go test -race ./internal/...

# Tidy go.mod / go.sum.
tidy:
    go mod tidy

# Remove build output.
clean:
    rm -f terva-ext-obsidian
    rm -rf bin
