"""Run the ixgo2 parity gate on native Go and JS/Wasm."""
import argparse
import collections
import csv
import json
import os
from pathlib import Path
import shutil
import subprocess

HERE = Path(__file__).resolve().parent
BRIDGE = "-replace=bridge=" + str(HERE / "bridge")


def read(file):
    return json.loads(file.read_text(encoding="utf8"))


def run(cmd, cwd, env, log=None):
    result = subprocess.run(cmd, cwd=cwd, env=env, text=True, stdout=subprocess.PIPE,
                            stderr=subprocess.STDOUT, timeout=240)
    if log:
        log.write_text(result.stdout)
    if result.returncode:
        raise SystemExit(result.stdout[-4000:])
    return result.stdout.strip()


def native(samples, out, env):
    # Initialize each sample once, then run the same input sequence as
    # compatibility_test.go. The bridge module is shared with the interpreters.
    root = out / "native"
    root.mkdir()
    (root / "go.mod").write_text("module parity\n\ngo 1.26.0\n\nrequire bridge v0.0.0\n")
    run(["go", "mod", "edit", BRIDGE], root, env)
    shutil.copytree(HERE.parent / "ixgo/internal/snapshot", root / "internal/snapshot")
    imports, calls = [], []
    for name, _, body in samples:
        sub = root / name
        sub.mkdir()
        (sub / "sample.go").write_text("package sample\n" + body + "\n")
        imports.append(f'c_{name} "parity/{name}"')
        calls.append(f'for _, n := range []int{{0,1,5,2}} {{record("{name}", c_{name}.Frame(n))}}')
    src = """package main
import (
    "encoding/json"
    "os"
    "parity/internal/snapshot"
%s
)
var out = map[string]snapshot.Results{}
func record(key string, v any) {
    s := out[key]
    if err := s.Add(v); err != nil { panic(err) }
    out[key] = s
}
func main() {
    %s
    b, err := json.MarshalIndent(out, "", "  ")
    if err != nil { panic(err) }
    if err = os.WriteFile("../native.json", b, 0644); err != nil { panic(err) }
}
""" % ("\n".join(imports), "\n".join(calls))
    (root / "main.go").write_text(src)
    run(["go", "run", "."], root, env, out / "native.log")
    return read(out / "native.json")


def replay(repo, local, xgo, runner, folder, env):
    # Keep the checkout read-only. The comparison uses the existing Go
    # compatibility helpers with a temporary test file and module graph.
    folder.mkdir()
    bench = repo / "bench/ixgo"
    for ext in ("mod", "sum"):
        shutil.copy2(bench / ("go." + ext), folder / ("probe." + ext))
    mod = "-modfile=" + str(folder / "probe.mod")
    edit = ["go", "mod", "edit", mod, "-replace=github.com/joeykchen/ixgo2=" + str(repo),
            "-require=bridge@v0.0.0", BRIDGE]
    if local:
        edit.append("-replace=github.com/goplus/ixgo=" + str(local))
    if xgo:
        edit.append("-replace=github.com/goplus/xgo=" + str(xgo))
    run(edit, bench, env)
    overlay = folder / "overlay.json"
    files = {str(bench / "extra_probe_test.go"): str(HERE / "testdata/probe_test.go")}
    overlay.write_text(json.dumps({"Replace": files}))
    job = dict(env, REPORT=str(folder / "results.json"), IXGO2_MATRIX=str(folder / "existing.json"))
    test = ["go", "test", "-mod=readonly", mod, "-count=1", "-timeout=90s",
            "-overlay=" + str(overlay), "-run", "^Test(DiffSamples|GoCompatibility|XGoEntry)$", "-v"]
    if runner:
        job.update(GOOS="js", GOARCH="wasm", GOMAXPROCS="1")
        test.append("-exec=" + str(runner))
    run(test + ["."], bench, job, folder / "run.log")
    if read(folder / "existing.json")["counts"].get("matched", 0) < 24:
        raise SystemExit("Missing original Go fixtures")


def same_rejection(reference, lowered, candidate):
    # Only remove ixgo2's phase and virtual directory. Compare the entire
    # diagnostic, including positions and secondary errors, with ixgo.
    if lowered["phase"] != "front" or candidate != dict(lowered, phase="compile"):
        return False
    message = lowered["error"]
    for prefix in ("XGo parse: ", "XGo compile: "):
        if message.startswith(prefix):
            detail = message[len(prefix):].removeprefix("/project/")
            return reference == {"phase": "compile", "error": detail}
    return False


def compare(samples, baseline, folder, allowed):
    rows = read(folder / "results.json")
    if [r["Name"] for r in rows] != [s[0] for s in samples]:
        raise SystemExit("Missing, reordered or duplicate rows")
    states = {}
    errors = []
    counts = collections.Counter()

    def check(name, path, value):
        phase = value["phase"]
        expected = baseline[name]
        if phase == "done":
            if value.get("values") != expected["values"] or value.get("resultTypes") != expected["resultTypes"]:
                phase = "mismatch"
        if phase != "done":
            errors.append((name, path, phase, value, expected))
        states[name][path] = phase
        counts[path + "." + phase] += 1

    for (name, title, _), row in zip(samples, rows):
        states[name] = {"name": name, "title": title}
        check(name, "ixgo", row["IX"])
        check(name, "host" if name.startswith("api_") else "go", row["IX2"])
        check(name, "go_loaded", row["GoLoaded"])
        reference, lowered, candidate = row["IXRawXGo"], row["IXAfterXGo"], row["XGo"]
        if name in allowed and same_rejection(reference, lowered, candidate):
            states[name]["front"] = "matched_rejection"
            counts["front.matched_rejection"] += 1
            continue
        check(name, "ixgo_xgo", reference)
        check(name, "lowered", lowered)
        check(name, "xgo", candidate)
        check(name, "xgo_loaded", row["XGoLoaded"])
    with (folder / "summary.csv").open("w", encoding="utf-8-sig", newline="") as f:
        fields = ["name", "title", "ixgo", "go", "host", "go_loaded", "front", "ixgo_xgo", "lowered", "xgo", "xgo_loaded"]
        writer = csv.DictWriter(f, fieldnames=fields)
        writer.writeheader()
        writer.writerows(states.values())
    print(folder.name, dict(counts), flush=True)
    (folder / "counts.json").write_text(json.dumps(counts, indent=2) + "\n")
    if errors:
        raise SystemExit(json.dumps(errors, ensure_ascii=False, indent=2))
    return states


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path, help="ixgo2 checkout")
    parser.add_argument("output", type=Path, help="new or empty output directory")
    parser.add_argument("--ixgo", type=Path, help="also compare against this local ixgo checkout")
    parser.add_argument("--xgo", type=Path, help="use this XGo module for both interpreters")
    parser.add_argument("--require-all", action="store_true", help="fail even on matching frontend rejections")
    parser.add_argument("--native-only", action="store_true")
    args = parser.parse_args()
    repo, out = args.root.resolve(), args.output.resolve()
    out.mkdir(parents=True, exist_ok=True)
    if any(out.iterdir()):
        parser.error("use a new output directory")
    env = dict(os.environ, GOWORK="off", GOMAXPROCS="2", CASES=str(HERE / "cases.json"))
    env.setdefault("GOTOOLCHAIN", "go1.26.12")
    for key in ["GOOS", "GOARCH"]:
        env.pop(key, None)
    samples = read(HERE / "cases.json")
    allowed = set() if args.require_all else set(read(HERE / "allowed.json")["front"])
    names = {s[0] for s in samples}
    if len(names) != len(samples) or len(samples) < 101 or not allowed <= names or not all(n.isidentifier() for n in names):
        parser.error("invalid corpus")
    baseline = native(samples, out, env)
    refs = {"pinned": None}
    if args.ixgo:
        refs["local"] = args.ixgo.resolve()
    xgo = args.xgo.resolve() if args.xgo else None
    targets = {"native": None}
    if not args.native_only:
        goroot = run(["go", "env", "GOROOT"], repo, env)
        targets["wasm"] = Path(goroot) / "lib/wasm/go_js_wasm_exec"
    previous = None
    for ref, local in refs.items():
        for target, runner in targets.items():
            folder = out / f"{ref}-{target}"
            replay(repo, local, xgo, runner, folder, env)
            states = compare(samples, baseline, folder, allowed)
            if previous and states != previous:
                raise SystemExit("Different status across reference versions or platforms")
            previous = states
    print("PASS", out)


if __name__ == "__main__":
    main()
