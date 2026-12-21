"""Action entry point. Never interpret project strings as workflow commands."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from urllib.parse import unquote


def escape(value):
    return (value.replace("%", "%25").replace("\n", "%0A").replace("\r", "%0D")
            .replace(":", "%3A").replace(",", "%2C"))


def main():
    report = Path(tempfile.mkdtemp(dir=os.environ["RUNNER_TEMP"])) / "scan.sarif"
    args = [sys.argv[1], "scan", "-sarif", str(report)]
    mode, baseline = os.environ["FAIL_ON"], os.environ["BASELINE"]
    if mode == "new" and baseline:
        args += ["-baseline", baseline]
    elif mode != "strict" or baseline:
        sys.exit("Use strict without baseline, or new with a reviewed baseline")
    patterns = os.environ["PACKAGES"].split()
    if not patterns or any(p.startswith("-") for p in patterns):
        sys.exit("Expected Go package patterns")
    with open(os.environ["GITHUB_OUTPUT"], "a") as out:
        print(f"sarif={report}", file=out)
    run = subprocess.run(args + patterns, text=True, capture_output=True, errors="replace")
    # Prefix every line so output containing workflow command syntax stays data.
    for line in (run.stdout + run.stderr).splitlines():
        print("GoProof | " + line.replace("##[", "# #["))
    if report.exists():
        for item in json.loads(report.read_text())["runs"][0]["results"]:
            if not item.get("locations"):
                continue
            loc = item["locations"][0]["physicalLocation"]
            path = escape(unquote(loc["artifactLocation"]["uri"]))
            line = int(loc["region"]["startLine"])
            msg = item["message"]["text"].replace("%", "%25").replace("\r", "%0D").replace("\n", "%0A")
            print(f"::{item['level']} file={path},line={line},title=GoProof::{msg}")
    return run.returncode if run.returncode else (0 if report.exists() else 2)


if __name__ == "__main__":
    sys.exit(main())
