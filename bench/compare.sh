#!/bin/sh
# Build once per target. Rotate execution order across independent samples.
export GOTOOLCHAIN=${GOTOOLCHAIN:-local}
. "$(dirname "$0")/benchmark.sh"
benchmark_setup
count=${COUNT:-5}
case "$count" in
    *[!0-9]*|0*) echo 'COUNT must be a positive integer' >&2; exit 1 ;;
esac
engines="ixgo-stack ixgo-dispatch ixgo2"

build() {
    if [ "$1" = ixgo2 ]; then
        go -C ../.. test -c -mod=readonly -o "$tmp/$1" .
    else
        tags=""
        if [ "$1" = ixgo-dispatch ]; then tags=$dispatch; fi
        go test -c -tags="$tags" -mod=readonly -modfile="$mod" -o "$tmp/$1" .
    fi
}

for target in "$(go env GOHOSTOS)/$(go env GOHOSTARCH)" js/wasm; do
    export GOOS=${target%/*} GOARCH=${target#*/}
    for engine in $engines; do build "$engine"; done
    sample=1
    while [ "$sample" -le "$count" ]; do
        for engine in $engines; do
            echo "# $target $engine $sample"
            run_benchmark "$tmp/$engine" '-test.run=^TestFrames$' -test.benchmem \
                '-test.bench=^Benchmark(Source|Reload|Tick|Numeric|Host|Composite)$' \
                "-test.benchtime=${BENCHTIME:-300ms}"
        done
        engines="${engines#* } ${engines%% *}"
        sample=$((sample + 1))
    done
done
