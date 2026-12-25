"""Run the pinned Go 1.26.5 linux/amd64 testdir matrix from the module root."""
import collections
import concurrent.futures
import hashlib
import itertools
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = Path(subprocess.check_output(["go", "env", "GOROOT"], text=True).strip()) / "test"
STAGES = {10: "infra", 11: "compile", 12: "marshal", 13: "load", 14: "init",
          15: "bind", 16: "run", 17: "budget", 18: "blocked", 19: "deadline"}
DIGEST = "8e63e19543468827b1e82932f86512065124c063e099738c1bf7eb2b789a45cb"


def read_cases():
    # A changed input, missing .out or removed row invalidates this baseline.
    cases = {}
    digest = hashlib.sha256()
    for line in (HERE / "baseline.txt").read_text().splitlines():
        level, name, *flags = line.split()
        if flags not in ([], ["pr"]) or name in cases or level not in {"core", "std", "-"}:
            sys.exit(f"Invalid baseline row {line!r}")
        src = (ROOT / name).read_bytes()
        out = (ROOT / name).with_suffix(".out")
        want = out.read_bytes() if out.exists() else b""
        digest.update(b"\0".join([line.encode(), src, want, b""]))
        cases[name] = (level, hashlib.sha256(src).hexdigest(), want)
    if digest.hexdigest() != DIGEST:
        sys.exit(f"Review testdir inputs and baseline against Go 1.26.5 ({digest.hexdigest()})")
    return cases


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
    cases = read_cases()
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
        subprocess.run(["go", "build", "-o", probe, HERE / "probe.go"], check=True)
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
