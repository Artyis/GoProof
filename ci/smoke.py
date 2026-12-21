"""Smoke-test a temporary copy of the release, including MCP stdio."""
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile


def smoke(root):
    binary = root / ("goproof.exe" if sys.platform == "win32" else "goproof")
    with tempfile.TemporaryDirectory() as tmp:
        demo = Path(tmp) / "demo"
        shutil.copytree(root / "demo", demo)

        def run(*args, expected=0, stdin=None):
            p = subprocess.run([binary, *args], cwd=demo, text=True, input=stdin,
                               capture_output=True, timeout=60)
            if p.returncode != expected:
                raise RuntimeError(f"{args} exit {p.returncode} {p.stdout} {p.stderr}")
            return p.stdout

        version = run("version").split()[1]
        assert json.loads(run("doctor", "-json"))["solver"] == "ok"
        assert "VERIFIED 2" in run("scan")
        original = json.loads(run("verify", "-report", "."))
        assert original["version"] == version and original["counts"]["VERIFIED"] == 2
        assert original["schema"] == "goproof.verify.v1" and original["exitCode"] == 0
        source = demo / "bank.go"
        source.write_text("""package demo
// proof:requires a >= 0 && b >= 0 && a <= 100 && b <= 100
// proof:ensures result == a + b
func Sum(a, b int) int { return a - b }
""")
        annotated = source.read_bytes()
        source.write_text("package demo\nfunc Divide(a,b int)int{return a/b}\n")
        raw = source.read_bytes()
        files = set(demo.rglob("*"))
        summary = run("scan", expected=1)
        assert "bank.go:2" in summary and "demo.Divide" in summary and "FAILED 1" in summary
        scan = json.loads(run("scan", "-json", expected=1))
        assert scan["schema"] == "goproof.scan.v1" and scan["results"][0]["inputs"]["b"] == "0"
        assert set(demo.rglob("*")) == files and source.read_bytes() == raw
        sarif = Path(tmp) / "report.sarif"
        run("scan", "-sarif", str(sarif), "-generate-tests", expected=1)
        result, = json.loads(sarif.read_text())["runs"][0]["results"]
        assert result["locations"][0]["physicalLocation"]["region"]["startLine"] == 2
        test, = demo.glob("goproof_*_test.go")
        assert "TestGoProof_Divide" in test.read_text()
        test.unlink()
        baseline = Path(tmp) / "baseline.json"
        run("scan", "-write-baseline", str(baseline))
        assert json.loads(run("scan", "-baseline", str(baseline), "-json"))["baseline"]["known"] == 1
        source.write_text(source.read_text().replace("a/b", "b/a"))
        changed = json.loads(run("scan", "-baseline", str(baseline), "-json", expected=1))
        assert changed["baseline"]["new"] == 1 and changed["baseline"]["absent"] == 1
        source.write_bytes(annotated)
        before = source.read_bytes()
        bad = json.loads(run("verify", "-report", ".", expected=1))
        assert bad["counts"]["FAILED"] == 1 and bad["results"][0]["inputs"]["b"] != "0"

        def mcp(tool, arguments):
            request = [{"id": 1, "method": "initialize", "params": {"protocolVersion": "2025-06-18"}},
                       {"method": "notifications/initialized"},
                       {"id": 2, "method": "tools/call", "params": {"name": tool, "arguments": arguments}}]
            wire = "".join(json.dumps(dict(r, jsonrpc="2.0")) + "\n" for r in request)
            init, result = map(json.loads, run("mcp", ".", stdin=wire).splitlines())
            assert init["result"]["serverInfo"]["version"] == version
            assert not result["result"]["isError"], result
            return json.loads(result["result"]["content"][0]["text"])

        proposal = mcp("suggest_fix", {"function": "Sum"})[0]
        assert proposal["status"] == "PROPOSED"
        edit = proposal["edit"]
        i = edit["offset"]
        assert before[i:i + len(edit["before"])] == edit["before"].encode()
        fixed = before[:i] + edit["after"].encode() + before[i + len(edit["before"]):]
        check = mcp("verify_patch", {"path": "bank.go", "source": fixed.decode()})
        assert check["verified"] == 1 and source.read_bytes() == before
        run("fix", "-func", "Sum", "-write", ".")
        assert source.read_bytes() == fixed
        assert json.loads(run("verify", "-json", "."))[0]["status"] == "VERIFIED"
        source.write_text("""package demo
import ("net/http"; "time")
func Endpoint(w http.ResponseWriter,r *http.Request){_=time.Now(); w.WriteHeader(200)}
""")
        partial = json.loads(run("verify", "-http", "-report", ".", expected=2))
        assert partial["counts"]["PARTIAL"] == 1 and partial["exitCode"] == 2
        assert mcp("verify_http", {}) == partial
        assert json.loads(run("scan", "-json", expected=2))["counts"] == partial["counts"]
        print("PASS", version, "doctor, scan/CLI 0/1/2, MCP proposal, overlay, fix, recheck, HTTP partial")


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("run without python -O")
    smoke(Path(sys.argv[1]).resolve())
