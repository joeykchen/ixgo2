#!/bin/sh
# Run the same upstream inputs and interpreter builds on native Go and JS/Wasm.
set -eu
export GOWORK=off
out=${1:-$(mktemp -d "${TMPDIR:-/tmp}/ixgo-align.XXXXXX")}
mkdir -p "$out"
out=$(cd "$out" && pwd)
echo "Alignment logs and reports in $out"
if [ -n "${IXGO_ROOT:-}" ]; then
    IXGO_ROOT=$(cd "$IXGO_ROOT" && pwd)
fi
# Run the consumer's own suite so its fixtures and runtime contracts stay
# outside the interpreter. Resolve user paths before changing directories.
if [ -n "${SPX_ROOT:-}" ]; then
    SPX_ROOT=$(cd "$SPX_ROOT" && pwd -P)
    if [ -n "${SAND_ROOT:-}" ]; then
        SAND_ROOT=$(cd "$SAND_ROOT" && pwd -P)
    fi
    root=$(cd "$(dirname "$0")/.." && pwd -P)
    (
        cd "$SPX_ROOT/tools/ixgo2" || exit 1
        used=$(go list -mod=readonly -m -f '{{.Dir}}' github.com/goplus/ixgo2)
        if [ -z "$used" ] || [ "$(cd "$used" && pwd -P)" != "$root" ]; then
            echo "SPX resolves ixgo2 to $used, expected $root" >&2
            exit 1
        fi
        git rev-parse HEAD 2>/dev/null || :
        GOMAXPROCS=1 sh build.sh --test -count=1 -v
    ) > "$out/spx.log" 2>&1 || { tail -40 "$out/spx.log" >&2; exit 1; }
    check_spx() {
        count=$(grep -c "^--- PASS: $1 " "$out/spx.log" || :)
        if [ "$count" != "$2" ]; then
            echo "Expected $2 passes for $1, found $count in $out/spx.log" >&2
            exit 1
        fi
    }
    check_spx TestOriginalSPXProjects 2
    if [ -n "${SAND_ROOT:-}" ]; then check_spx TestSandTick 2; fi
    if [ -n "${IXGO2_SPX_RUNTIME:-}" ]; then check_spx TestDesktopExtension 1; fi
    echo "SPX native and JS/Wasm tests passed."
fi
cd "$(dirname "$0")/ixgo"
tmp=$(mktemp -d "${TMPDIR:-/tmp}/ixgo-mod.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
mod="$tmp/align.mod"
cp go.mod "$mod"
cp go.sum "$tmp/align.sum"
# A checkout based on the pinned release can use its fixture baseline.
# Keep the stricter local baseline by default for development checkouts.
if [ -n "${IXGO_ROOT:-}" ]; then
    : "${IXGO_SUITE:=local}"
    go mod edit -modfile="$mod" -replace="github.com/goplus/ixgo=$IXGO_ROOT"
else
    : "${IXGO_SUITE:=pin}"
    go mod download -modfile="$mod" github.com/goplus/ixgo
fi
case "$IXGO_SUITE" in
    pin|local) export IXGO_SUITE ;;
    *) echo "IXGO_SUITE must be pin or local" >&2; exit 1 ;;
esac
IXGO_TEST_ROOT=$(go list -mod=readonly -modfile="$mod" -m -f '{{.Dir}}' github.com/goplus/ixgo)
export IXGO_TEST_ROOT
{
    go version
    node --version
    echo "Fixture baseline: $IXGO_SUITE"
    go list -mod=readonly -modfile="$mod" -m github.com/goplus/ixgo
    git -C "$IXGO_TEST_ROOT" rev-parse HEAD 2>/dev/null || :
    git rev-parse HEAD 2>/dev/null || :
} > "$out/versions.txt"
cat "$out/versions.txt"

test_packages() {
    go test -count=1 -v -mod=readonly -modfile="$mod" "$@"
}

run_tests() (
    log=$out/$1.log
    shift
    if ! "$@" > "$log" 2>&1; then
        tail -40 "$log" >&2
        exit 1
    fi
    grep -E 'unique scripts|standalone:|^ok[[:space:]]' "$log" || :
)

# TestTestdataFiles can print failures without failing the Go test process.
run_tests reference test_packages -run '^(TestTestdataFiles|TestExecutionStackSameLineRecursion|TestExecutionTrackerGoroutinesOnSameLine|TestBinOp.*|TestUnOp.*|TestOpTypeChange3|TestOpConvert|TestOpAlloc|TestRegisterExternal|TestStaticPackageCallUsesDirectCall|TestContextOverrideSkipsStaticDirectCall|TestStaticDirectCallUsesRegisteredSelector)$' github.com/goplus/ixgo
grep -q '^--- PASS: TestTestdataFiles ' "$out/reference.log"
if grep -q 'The following tests failed:' "$out/reference.log"; then
    tail -40 "$out/reference.log" >&2
    exit 1
fi

# Exercise the original host, type and recursive receiver contracts as
# well as the public API replays below.
run_tests reference-calls test_packages -run '^Test(DirectFuncs|DirectFuncsConcurrent|DirectFuncAbort|DirectFuncResults|DirectCallSymbolQualifiesMethods|NamedMapRecursiveConversion|GetPackageLoadsRegisteredFromReflectField|InterpreterReceiverFloat32AndNested|InterpreterReceiverAffine)$' github.com/goplus/ixgo
test "$(grep -c '^--- PASS: Test' "$out/reference-calls.log")" -eq 9

run_tests reference-directory test_packages -run '^(TestRunDirAndTestPkg|TestLoadTestPackageXTestAndMain|TestDeferContext)$' github.com/goplus/ixgo
test "$(grep -c '^--- PASS: Test' "$out/reference-directory.log")" -eq 3

# The pinned release predates the scoped exit contract.
if [ "$IXGO_SUITE" = local ]; then
    run_tests reference-scope test_packages -run '^TestScopedExit$' github.com/goplus/ixgo
    grep -q '^--- PASS: TestScopedExit ' "$out/reference-scope.log" || {
        echo 'Missing TestScopedExit. Use IXGO_SUITE=pin for checkouts based on the pinned release.' >&2
        exit 1
    }
fi

run_tests reference-recursive test_packages -tags instruction -run '^(TestBytecodeChildCacheDepth|TestBytecodeRecursiveReturnOperands|TestBytecodeMemoLinearRecursion|TestBytecodeMemoPlugin|TestBytecodeMemoEntryLeaf|TestNumericRejectedCallLayout)$' github.com/goplus/ixgo
test "$(grep -c '^--- PASS: Test' "$out/reference-recursive.log")" -eq 6

# The native Go tests also exercise the host scheduler's goroutine count.
run_tests reference-iter test_packages -run '^TestPull' github.com/goplus/ixgo/cmd/ixgotest/_data/iter
test "$(grep -c '^--- PASS: TestPull' "$out/reference-iter.log")" -ge 12

# These tests read the actual main.go next to each TestPatch.
run_tests reference-patch test_packages -run '^TestPatch$' github.com/goplus/ixgo/test/patch/...
test "$(grep -c '^--- PASS: TestPatch ' "$out/reference-patch.log")" -ge 15

run_tests reference-sccp test_packages -run '^(TestSCCPGoGolden|TestSCCPGoExecution)$' github.com/goplus/ixgo/transform/sccp
grep -q '^--- PASS: TestSCCPGoGolden ' "$out/reference-sccp.log"
grep -q '^--- PASS: TestSCCPGoExecution ' "$out/reference-sccp.log"

# Export type metadata from the selected module graph. Both runners read
# the same cache entries. No generated package archives are checked in.
IXGO_XGO_EXPORTS_FILE="$tmp/xgo.exports"
go list -mod=readonly -modfile="$mod" -export -f '{{.ImportPath}}={{.Export}}' \
    bytes fmt io math/big reflect strconv strings github.com/qiniu/x/gsh github.com/qiniu/x/osx \
    github.com/qiniu/x/errors github.com/qiniu/x/stringutil \
    github.com/qiniu/x/xgo/ng github.com/goplus/xgo/tpl \
    github.com/goplus/xgo/encoding/xgo github.com/goplus/xgo/dql/xgo github.com/goplus/xgo/dql/reflects > "$IXGO_XGO_EXPORTS_FILE"
export IXGO_XGO_EXPORTS_FILE
IXGO_XGO_ROOT=$(go list -mod=readonly -modfile="$mod" -m -f '{{.Dir}}' github.com/goplus/xgo)
export IXGO_XGO_ROOT
# Host registrations are process-wide. Keep both corpora separate from
# their focused tests, with complementary filters and one report writer.
replay_tests() (
    corpus=$1
    shift
    filter="^$corpus$"
    case "$corpus" in
        TestReplay)
            # The Wasm reference accumulates process-global registrations.
            # Run disjoint ranges in fresh processes and derive the final
            # exclusion from the same ranges so no test is lost or repeated.
            skip=$filter
            if [ "$target" = wasm ]; then
                for group in '^TestReplay[A-F]' '^TestReplay[G-O]' '^TestReplay[P-R]'; do
                    test_packages -run "$group" "$@" ./... || exit 1
                    skip="$skip|$group"
                done
            fi
            test_packages -skip "$skip" "$@" ./...
            ;;
        TestReplayLoadedCorpus)
            test_packages -run '^TestReplayLoaded' -skip "$filter" "$@" ./upstream || exit 1
            export IXGO_LOADED_REPORT="$out/loaded-$target.json"
            ;;
    esac || exit 1
    export IXGO_REPORT="$report"
    if [ "$target" = wasm ]; then
        # Each corpus keeps its original order. Only the final process
        # checks aggregate coverage and writes the full report.
        export IXGO_BATCH_PREFIX="$tmp/$corpus"
        for part in 1/4 2/4 3/4 4/4; do
            IXGO_BATCH="$part" test_packages -run "$filter" "$@" ./upstream || exit 1
        done
    else
        test_packages -run "$filter" "$@" ./upstream
    fi
)

# Isolate Wasm recursion replays in fresh processes. Compile the suite once.
recursion_tests='Recursion MemoEffects MemoByteOverflow NumericState MemoStateMatrix MemoConcurrent MemoReceiverOrder ShiftTree NestedState MixedState PointerOperand BitwiseTree'
replay_recursion() (
    if [ "$target" != wasm ]; then
        pattern=$(printf '%s' "$recursion_tests" | tr ' ' '|')
        test_packages -tags recursion -run "^TestReplay($pattern)$" "$@" ./upstream
        exit $?
    fi
    go test -c -mod=readonly -modfile="$mod" -tags recursion -o "$tmp/recursion.wasm" ./upstream || exit 1
    cd upstream || exit 1
    for name in $recursion_tests; do
        "$runner" "$tmp/recursion.wasm" -test.v -test.count=1 -test.timeout=10m -test.run "^TestReplay$name$" || exit 1
    done
)

run_target() (
    target=$1
    report=$out/$target.json
    shift
    run_tests "$target" replay_tests TestReplay "$@"
    grep -q '^--- PASS: TestReplay ' "$out/$target.log"
    test -s "$report"
    run_tests "recursion-$target" replay_recursion "$@"
    for name in $recursion_tests; do
        grep -q "^--- PASS: TestReplay$name " "$out/recursion-$target.log"
    done
    # The reference bytecode exporter requires the instruction build tag.
    run_tests "loaded-$target" replay_tests TestReplayLoadedCorpus -tags instruction "$@"
    grep -q '^--- PASS: TestReplayLoadedCorpus ' "$out/loaded-$target.log"
    cmp "$report" "$out/loaded-$target.json"
)
run_target native
runner="$(go env GOROOT)/lib/wasm/go_js_wasm_exec"
GOOS=js GOARCH=wasm GOMAXPROCS=1 run_target wasm -exec="$runner"
cmp "$out/native.json" "$out/wasm.json"
echo "Native and JS/Wasm reports are identical."
