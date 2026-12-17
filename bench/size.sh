#!/bin/sh
# Measure stripped embedding hosts built from the same Numeric source.
export GOTOOLCHAIN=${GOTOOLCHAIN:-local}
. "$(dirname "$0")/benchmark.sh"
benchmark_setup
printf 'target\tengine\tartifact\tbytes\tgzip-9\n'

build() {
    output=$1 tags=$2
    shift 2
    go build -mod=readonly -modfile="$mod" -trimpath -ldflags='-s -w' \
        -tags "$tags" -o "$tmp/$output" "$@"
}

measure() {
    size=$(wc -c < "$tmp/$3")
    gzip -9n -c "$tmp/$3" > "$tmp/packed"
    printf '%s\t%s\t%s\t%d\t%d\n' "$GOOS/$GOARCH" "$1" "$2" "$size" "$(wc -c < "$tmp/packed")"
}

# The host reads source or a separate image from disk. Build from explicit
# files so no image writer or unused compiler gets linked through the harness.
host() {
    engine=$1 phase=$2 profile=$3
    input=frame.go
    if [ "$phase" = load ]; then input=$engine.bin; fi
    build host "$4" size/main.go "size/$engine.go" "size/${engine}_$phase.go"
    run_benchmark "$tmp/host" "$tmp/$input" "$profile"
    if [ "$engine" = ixgo ]; then profile="ixgo-$profile"; fi
    measure "$profile" "$phase" host
}

for platform in "$(go env GOHOSTOS)/$(go env GOHOSTARCH)" js/wasm; do
    export GOOS=${platform%/*} GOARCH=${platform#*/}
    build export "$dispatch" size/export.go
    run_benchmark "$tmp/export" "$tmp"
    measure ixgo image ixgo.bin
    measure ixgo2 image ixgo2.bin
    host ixgo source stack ""
    host ixgo source dispatch instruction
    host ixgo2 source ixgo2 ""
    host ixgo load dispatch instruction
    host ixgo2 load ixgo2 ""
    host ixgo2 load ixgo2-trim ixgo2_noreflect,ixgo2_nomemo
done
