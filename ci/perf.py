"""Measure end-to-end wall time, including Go package loading and solver startup."""
import json
from pathlib import Path
import statistics
import subprocess
import sys
import tempfile
import time

binary = Path(sys.argv[1]).resolve()
root = Path(__file__).resolve().parents[1]
samples = {}
reference = None


def measure(label, flags):
    global reference
    start = time.perf_counter()
    data = json.loads(subprocess.check_output(
        [binary, "verify", "-report", *flags, "./examples/...", "./models"], cwd=root, timeout=120))
    elapsed = round(1000 * (time.perf_counter() - start), 1)
    results = [(r["function"], r["status"]) for r in data["results"]]
    if not results or any(s != "VERIFIED" for _, s in results):
        raise SystemExit("incomplete results")
    if reference is None:
        reference = results
    if results != reference:
        raise SystemExit("different results")
    if label is not None:
        samples.setdefault(label, []).append(elapsed)
    return sum(bool(r.get("cached")) for r in data["results"])


with tempfile.TemporaryDirectory() as tmp:
    cached = ["-j", "4", "-cache", tmp]
    measure(None, cached)
    for i in range(5):
        measure("serial", ["-j", "1"])
        measure("parallel", ["-j", "4"])
        hits = measure("warm", cached)
        if not hits:
            raise SystemExit("no cache hits")
    print(json.dumps({"functions": len(reference), "warmHits": hits, "ms": samples,
                      "medianMs": {k: statistics.median(v) for k, v in samples.items()}}, indent=2))
