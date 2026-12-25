"""Run the pinned Go 1.26.5 linux/amd64 testdir matrix from the module root."""
import base64
import collections
import concurrent.futures
import itertools
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

ROOT = Path(os.getenv("IXGO2_GO_TEST") or
            Path(subprocess.check_output(["go", "env", "GOROOT"], text=True).strip()) / "test")
STAGES = {10: "infra", 11: "compile", 12: "marshal", 13: "load", 14: "init",
          15: "bind", 16: "run", 17: "budget", 18: "blocked", 19: "deadline"}


def read_cases(probe):
    rows = json.loads(subprocess.check_output([probe, "-list"], cwd=ROOT))
    return {row["Name"]: (row["Level"], row["SHA256"], base64.b64decode(row["Want"] or ""))
            for row in rows}


def execute(probe, name, profile, mode, want, budget, seconds):
    args = ["prlimit", "--as=2147483648", "--fsize=4194304", "--",
            probe, name, profile, mode, str(budget), f"{seconds}s"]
    env = dict(os.environ, GOMAXPROCS="2", GOMEMLIMIT="320MiB", GOTRACEBACK="single")
    with tempfile.TemporaryFile() as log:
        try:
            proc = subprocess.run(args, cwd=ROOT, env=env, stdout=log,
                                  stderr=subprocess.STDOUT, timeout=seconds + 10)
        except subprocess.TimeoutExpired:
            return "timeout", ""
        log.seek(0)
        actual = log.read().replace(b"\r\n", b"\n")
    if proc.returncode == 0:
        if actual == want:
            return "pass", ""
        return "output", f"got {actual[:300]!r}, want {want[:300]!r}"
    return STAGES.get(proc.returncode, "crash"), actual[:600].decode(errors="replace")


def main():
    counts = collections.defaultdict(collections.Counter)
    failures = []

    def check(task):
        name, profile, mode = task
        level, sha, want = cases[name]
        required = level == "core" or level == profile
        args = probe, name, profile, mode, want
        first, detail = execute(*args, 100_000_000, 6)
        status = first
        if required and first in {"timeout", "budget", "deadline"}:
            status, detail = execute(*args, 5_000_000_000, 180)
        return dict(file=name, sha256=sha, profile=profile, mode=mode, required=required,
                    first=first, status=status, detail=detail)

    with tempfile.TemporaryDirectory() as temp, open("go-testdir.jsonl", "w") as report:
        probe = Path(temp) / "probe"
        subprocess.run(["go", "build", "-tags=ixgo2_gotestdir", "-o", probe, "./tests/gotestdir"], check=True)
        cases = read_cases(probe)
        tasks = itertools.product(cases, ("core", "std"), ("source", "image"))
        with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
            for row in pool.map(check, tasks):
                print(json.dumps(row), file=report, flush=True)
                label = row["profile"] + "/" + row["mode"]
                status = row["status"]
                counts[label][status] += 1
                if status in {"infra", "crash"} or (row["required"] and status != "pass"):
                    failures.append(f"{label} {row['file']} {status} {row['detail']}")
    for label, summary in counts.items():
        print(label, dict(summary))
    if failures:
        sys.exit("\n".join(failures))


if __name__ == "__main__":
    main()
