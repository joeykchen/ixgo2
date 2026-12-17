#!/bin/sh
# Build once per target. Rotate execution order across independent samples.
set -eu
export GOWORK=off GOTOOLCHAIN=${GOTOOLCHAIN:-local}
if [ -n "${IXGO_ROOT:-}" ]; then
    IXGO_ROOT=$(cd "$IXGO_ROOT" && pwd)
fi
cd "$(dirname "$0")/.."
tmp=$(mktemp -d "${TMPDIR:-/tmp}/ixgo-compare.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
go version
node --version
mod="$tmp/compare.mod"
cp bench/ixgo/go.mod "$mod"
cp bench/ixgo/go.sum "$tmp/compare.sum"
engines="ixgo-stack ixgo2"
if [ -n "${IXGO_ROOT:-}" ]; then
    git -C "$IXGO_ROOT" rev-parse HEAD
    go -C bench/ixgo mod edit -modfile="$mod" -replace="github.com/goplus/ixgo=$IXGO_ROOT"
    engines="ixgo-stack ixgo-dispatch ixgo2"
else
    go -C bench/ixgo list -mod=readonly -m github.com/goplus/ixgo
fi

build() {
    if [ "$1" = ixgo2 ]; then
        go test -c -mod=readonly -o "$tmp/$1" .
    else
        tags=""
        if [ "$1" = ixgo-dispatch ]; then tags=instruction,ixgo_main; fi
        go -C bench/ixgo test -c -tags="$tags" -mod=readonly -modfile="$mod" -o "$tmp/$1" .
    fi
}

runner="$(go env GOROOT)/lib/wasm/go_js_wasm_exec"
for target in "$(go env GOHOSTOS)/$(go env GOHOSTARCH)" js/wasm; do
    export GOOS=${target%/*} GOARCH=${target#*/}
    for engine in $engines; do build "$engine"; done
    sample=1
    while [ "$sample" -le "${COUNT:-5}" ]; do
        for engine in $engines; do
            echo "# $target $engine $sample"
            set -- "$tmp/$engine" '-test.run=^TestFrames$' -test.benchmem \
                '-test.bench=^Benchmark(Source|Reload|Tick|Numeric|Host|Composite)$' \
                "-test.benchtime=${BENCHTIME:-300ms}"
            if [ "$GOARCH" = wasm ]; then set -- "$runner" "$@"; fi
            GOMAXPROCS=1 "$@"
        done
        engines="${engines#* } ${engines%% *}"
        sample=$((sample + 1))
    done
done
