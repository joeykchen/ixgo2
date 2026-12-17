#!/bin/sh
# Work in the comparison module using a private modfile and sum file.
# Resolve caller-relative paths before changing directories.
set -eu
export GOWORK=off
if [ -n "${IXGO_ROOT:-}" ]; then
    IXGO_ROOT=$(CDPATH='' cd "$IXGO_ROOT" && pwd -P)
fi
CDPATH='' cd "$(dirname "$0")/ixgo"
tmp=$(mktemp -d "${TMPDIR:-/tmp}/ixgo-bench.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
mod="$tmp/bench.mod"
cp go.mod "$mod"
cp go.sum "$tmp/bench.sum"
if [ -n "${IXGO_ROOT:-}" ]; then
    # Let Go quote paths that contain spaces or @.
    format='{{if eq .Path "github.com/goplus/ixgo"}}replace {{.Path}} => {{printf "%q" .Dir}}{{end}}'
    if [ ! -f "$IXGO_ROOT/go.mod" ] ||
        ! replace=$(go -C "$IXGO_ROOT" list -m -f "$format") || [ -z "$replace" ]; then
        echo 'IXGO_ROOT must point to the github.com/goplus/ixgo module' >&2
        exit 1
    fi
    printf '%s\n' "$replace" >> "$mod"
fi
runner="$(go env GOROOT)/lib/wasm/go_js_wasm_exec"

benchmark_setup() {
    go version
    node --version
    if [ -z "${IXGO_ROOT:-}" ]; then
        go list -mod=readonly -m github.com/goplus/ixgo
    elif [ -e "$IXGO_ROOT/.git" ]; then
        git -C "$IXGO_ROOT" rev-parse HEAD
    else
        echo "local ixgo source: $IXGO_ROOT"
    fi

    # Probe only the export adapter before measuring either host.
    dispatch=instruction
    if [ -n "${IXGO_ROOT:-}" ] &&
       go build -mod=readonly -modfile="$mod" -tags=instruction,ixgo_main ./internal/snapshot 2>/dev/null; then
        dispatch=instruction,ixgo_main
    fi
}

run_benchmark() {
    if [ "$GOARCH" = wasm ]; then set -- "$runner" "$@"; fi
    GOMAXPROCS=1 "$@"
}
