#!/bin/sh
# Recheck the shared VM and recursive calls alongside the two targeted loops.
set -eu
export GOWORK=off
out=${1:-$(mktemp -d "${TMPDIR:-/tmp}/ixgo2-leaf.XXXXXX")}
mkdir -p "$out"
out=$(cd "$out" && pwd)
cd "$(dirname "$0")/.."
{
 git rev-parse HEAD
 go version
 node --version
} > "$out/environment.txt"
bench='^Benchmark(Copies|Leaves|Numeric|Host|Tick|BoundRecursion)$'
tests='^Test(CopyPair.*|Leaf.*|ReusedCallWindows)$'
set -- -run "$tests" -count=3 -bench "$bench" -benchmem -benchtime=100ms . ./compiler
go test "$@" > "$out/native.log"
GOOS=js GOARCH=wasm go test -exec="env GOMAXPROCS=1 $(go env GOROOT)/lib/wasm/go_js_wasm_exec" "$@" > "$out/wasm.log"
{
 printf 'target\tbenchmark\tmedian_ns_per_op\n'
 for target in native wasm;do
  awk -v target="$target" '/^Benchmark/ && $4=="ns/op" {
   name=$1;sub(/-[0-9]+$/, "", name)
   x=$3+0
   if(!n[name]++||x<lo[name])lo[name]=x
   if(n[name]==1||x>hi[name])hi[name]=x
   sum[name]+=x
  }
  END{
   for(name in n){
    if(n[name]!=3)exit 1
    printf "%s\t%s\t%.2f\n",target,name,sum[name]-lo[name]-hi[name]
   }
  }' "$out/$target.log"
 done
} > "$out/summary.tsv"
cat "$out/summary.tsv"
echo "Full output in $out"
