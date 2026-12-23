#!/usr/bin/env python3
"""Compare Go benchmark output with bench/baseline.txt.

Allocations and allocated bytes are gated: an allocation added to a hot path
fails. The allocation count is compared with a 0.1 % allowance because a load
that goes through a channel allocates a few batches whose count follows the
scheduler — on the 20k-line load benchmark that is ~15 allocations of noise
against the thousands a per-record regression adds.
Timings are compared only when the baseline was recorded on the same
GOOS/GOARCH and Go version; pass --allocs (or run on another machine) and the
timings are reported but not gated.
"""

import os
import re
import subprocess
import sys

BASELINE = os.path.join("bench", "baseline.txt")
BENCH_LINE = re.compile(
    r"^(Benchmark\S+?)(?:-\d+)?\s+\d+\s+([\d.]+)\s+ns/op"
    r"(?:\s+([\d.]+)\s+B/op)?(?:\s+([\d.]+)\s+allocs/op)?"
)

# A timing change under this is noise (a bench run is one sample).
NS_REGRESSION = 1.25
BYTES_REGRESSION = 1.10
# 0.1 % of noise on the allocation count: see the docstring. A small benchmark
# (10 allocs) still fails on a single added allocation.
ALLOCS_REGRESSION = 1.001


def parse(text):
    out = {}
    for line in text.splitlines():
        m = BENCH_LINE.match(line.strip())
        if not m:
            continue
        out[m.group(1)] = {
            "ns": float(m.group(2)),
            "bytes": float(m.group(3) or 0),
            "allocs": float(m.group(4) or 0),
        }
    return out


def meta_now():
    goos = subprocess.check_output(["go", "env", "GOOS"], text=True).strip()
    goarch = subprocess.check_output(["go", "env", "GOARCH"], text=True).strip()
    version = subprocess.check_output(["go", "version"], text=True).split()[2]
    return {"goos": goos, "goarch": goarch, "go": version}


def header():
    m = meta_now()
    return f"goos={m['goos']} goarch={m['goarch']} go={m['go']}"


def read_baseline(path):
    meta = {}
    body = []
    with open(path) as f:
        for line in f:
            if line.startswith("# meta:"):
                for item in line[len("# meta:"):].split():
                    if "=" in item:
                        k, v = item.split("=", 1)
                        meta[k] = v
            elif line.startswith("Benchmark"):
                body.append(line.rstrip("\n"))
    return meta, parse("\n".join(body))


def write_baseline(path, text):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w") as f:
        f.write("# perf baseline — regenerate with ./scripts/bench.sh --write\n")
        f.write(f"# meta: {header()}\n")
        for line in text.splitlines():
            if line.startswith("Benchmark"):
                f.write(line.rstrip("\n") + "\n")
    print(f"wrote {path} ({header()})")


def main():
    args = sys.argv[1:]
    write = "--write" in args
    allocs_only = "--allocs" in args
    args = [a for a in args if a not in ("--write", "--allocs")]
    if not args:
        print("usage: bench_compare.py [--write] [--allocs] <go test -bench output>", file=sys.stderr)
        return 2
    current_text = open(args[-1]).read()
    current = parse(current_text)

    if write:
        write_baseline(BASELINE, current_text)
        return 0

    if not os.path.exists(BASELINE):
        print(f"{BASELINE} is missing: run ./scripts/bench.sh --write", file=sys.stderr)
        return 1
    meta, baseline = read_baseline(BASELINE)
    compare_ns = meta == meta_now() and not allocs_only

    failed = []
    rows = []
    for name in sorted(set(baseline) | set(current)):
        old = baseline.get(name)
        new = current.get(name)
        if old is None:
            failed.append(f"{name}: new benchmark (record the baseline with --write)")
            rows.append((name, "-", "-", "-", "NEW"))
            continue
        if new is None:
            failed.append(f"{name}: benchmark disappeared (restore it or update the baseline)")
            rows.append((name, "-", "-", "-", "GONE"))
            continue
        verdict = "ok"
        if new["allocs"] > old["allocs"] * ALLOCS_REGRESSION:
            failed.append(f"{name}: allocations {old['allocs']:.0f} -> {new['allocs']:.0f}")
            verdict = "REGRESSED"
        if old["bytes"] > 0 and new["bytes"] > old["bytes"] * BYTES_REGRESSION:
            failed.append(f"{name}: bytes {old['bytes']:.0f} -> {new['bytes']:.0f}")
            verdict = "REGRESSED"
        if compare_ns and new["ns"] > old["ns"] * NS_REGRESSION:
            failed.append(f"{name}: time {old['ns']:.0f} -> {new['ns']:.0f} ns/op")
            verdict = "REGRESSED"
        ns_delta = (new["ns"] / old["ns"] - 1) * 100 if old["ns"] else 0
        rows.append((
            name,
            f"{old['ns']:.0f} -> {new['ns']:.0f} ({ns_delta:+.0f}%)",
            f"{old['bytes']:.0f} -> {new['bytes']:.0f}",
            f"{old['allocs']:.0f} -> {new['allocs']:.0f}",
            verdict,
        ))

    width = max((len(r[0]) for r in rows), default=10)
    print(f"baseline meta: {meta}; this run: {header()}")
    if not compare_ns:
        print("timings not gated on this machine/go version; allocations and bytes are")
    print(f"{'benchmark':<{width}}  {'ns/op':<26} {'B/op':<22} {'allocs/op':<18} verdict")
    for name, ns, bts, al, verdict in rows:
        print(f"{name:<{width}}  {ns:<26} {bts:<22} {al:<18} {verdict}")
    if failed:
        print(f"\n{len(failed)} regression(s):", file=sys.stderr)
        for line in failed:
            print(f"  {line}", file=sys.stderr)
        print("\nif the change is intended, record the new baseline: ./scripts/bench.sh --write", file=sys.stderr)
        return 1
    print(f"\nall {len(rows)} benchmarks within budget")
    return 0


if __name__ == "__main__":
    sys.exit(main())
