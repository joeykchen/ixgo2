#!/bin/sh
# Measure equivalent, stripped embedding hosts. Supply the same ixgo checkout
# used for execution benchmarks. The pinned release has a different export API.
set -eu
export GOWORK=off GOTOOLCHAIN=${GOTOOLCHAIN:-local}
: "${IXGO_ROOT:?set IXGO_ROOT to a checkout of github.com/goplus/ixgo}"
ixgo=$(cd "$IXGO_ROOT" && pwd)
cd "$(dirname "$0")/ixgo"
tmp=$(mktemp -d "${TMPDIR:-/tmp}/ixgo-size.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
cp go.mod "$tmp/size.mod"
cp go.sum "$tmp/size.sum"
go mod edit -modfile="$tmp/size.mod" -replace="github.com/goplus/ixgo=$ixgo"
go version
node --version
git -C "$ixgo" rev-parse HEAD
printf 'target\tengine\tartifact\tbytes\tgzip-9\n'

build() {
    output=$1 tags=$2
    shift 2
    go build -mod=readonly -modfile="$tmp/size.mod" -trimpath -ldflags='-s -w' \
        -tags "$tags" -o "$tmp/$output" "$@"
}

measure() {
    size=$(wc -c < "$tmp/$3")
    gzip -9n -c "$tmp/$3" > "$tmp/packed"
    printf '%s\t%s\t%s\t%d\t%d\n' "$GOOS/$GOARCH" "$1" "$2" "$size" "$(wc -c < "$tmp/packed")"
}

run() {
    if [ "$GOARCH" = wasm ]; then
        GOMAXPROCS=1 "$wasm" "$@"
    else
        "$@"
    fi
}

# The host reads source or a separate image from disk. Build from explicit
# files so no image writer or unused compiler gets linked through the harness.
host() {
    engine=$1 phase=$2 profile=$3
    input=frame.go
    if [ "$phase" = load ]; then input=$engine.bin; fi
    build host "$4" size/main.go "size/$engine.go" "size/${engine}_$phase.go"
    run "$tmp/host" "$tmp/$input" "$profile"
    if [ "$engine" = ixgo ]; then profile="ixgo-$profile"; fi
    measure "$profile" "$phase" host
}

wasm="$(go env GOROOT)/lib/wasm/go_js_wasm_exec"
for platform in "$(go env GOHOSTOS)/$(go env GOHOSTARCH)" js/wasm; do
    export GOOS=${platform%/*} GOARCH=${platform#*/}
    build export instruction size/export.go
    run "$tmp/export" "$tmp"
    measure ixgo image ixgo.bin
    measure ixgo2 image ixgo2.bin
    host ixgo source stack ""
    host ixgo source dispatch instruction
    host ixgo2 source ixgo2 ""
    host ixgo load dispatch instruction
    host ixgo2 load ixgo2 ""
    host ixgo2 load ixgo2-trim ixgo2_noreflect,ixgo2_nomemo
done
