"""Build local archives. Native Linux releases also run the smoke suite."""
import argparse
import hashlib
import json
import urllib.request
import zipfile
import re
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

parser = argparse.ArgumentParser()
parser.add_argument("--portable", action="store_true", help="bundle pinned Z3")
solvers = json.loads((Path(__file__).parent / "solvers.json").read_text())
parser.add_argument("--target", choices=["linux-amd64", *solvers], default="linux-amd64")
args = parser.parse_args()
portable = args.portable
target = args.target
native = target == "linux-amd64"
ext = ".exe" if target.startswith("windows") else ""
if not native and not portable:
    parser.error("cross builds require --portable")
root = Path(__file__).resolve().parents[1]
os.chdir(root)
env = dict(os.environ, CGO_ENABLED="0", GOOS="linux", GOARCH="amd64", GOAMD64="v1")
env["PATH"] = str(root / ".tools/bin") + os.pathsep + env["PATH"]


def read(*cmd):
    return subprocess.check_output(cmd, env=env, text=True).strip()


if read("go", "env", "GOHOSTOS", "GOHOSTARCH").split() != ["linux", "amd64"]:
    raise SystemExit("Linux/amd64 required for native smoke tests")
with tempfile.TemporaryDirectory() as tmp:
    staging = Path(tmp)
    binary = staging / ("goproof" + ext)
    goos, arch = target.split("-")
    build_env = dict(env, GOOS=goos, GOARCH=arch)
    ldflags = "-s -w"
    if portable and not native:
        pin = solvers[target]
        wheel = root / ".goproof/b7" / (target + ".whl")
        wheel.parent.mkdir(exist_ok=True, parents=True)
        if not wheel.exists():
            with urllib.request.urlopen(pin["url"], timeout=120) as response:
                data = response.read()
            if hashlib.sha256(data).hexdigest() != pin["sha256"]:
                raise SystemExit("Z3 download checksum mismatch")
            wheel.write_bytes(data)
        if hashlib.sha256(wheel.read_bytes()).hexdigest() != pin["sha256"]:
            raise SystemExit("Z3 wheel checksum mismatch")
        solver = staging / ("z3" + ext)
        with zipfile.ZipFile(wheel) as package:
            entry, = [n for n in package.namelist() if n.endswith("/bin/z3" + ext)]
            solver.write_bytes(package.read(entry))
        solver.chmod(0o755)
    if portable and native:
        # z3-solver 5.5.0.0, manylinux_2_27_x86_64 wheel, data/bin/z3.
        solver = root / ".tools/bin/z3"
        digest = "da6ff4e0768c4deb4fff02b9feb77d7f0a300fcef85dccb96dff896330e874fa"
        if not solver.is_file() or hashlib.sha256(solver.read_bytes()).hexdigest() != digest:
            raise SystemExit("Portable build needs the pinned Linux x86-64 z3-solver==5.5.0.0 in .tools")
    if portable:
        ldflags += " -X main.portable=true"
    subprocess.run(["go", "build", "-trimpath", "-buildvcs=false", "-ldflags=" + ldflags,
                    "-o", binary, "."], env=build_env, check=True)
    version = re.search(r'const version = "([^"]+)"', Path("release.go").read_text())[1]
    if native and read(binary, "version") != "goproof " + version:
        raise SystemExit("unexpected version")
    name = "goproof-" + version + "-" + target
    if portable:
        name += "-portable"
    tree = staging / name
    tree.mkdir()
    binary.rename(tree / binary.name)
    for doc in ("LICENSE", "README.md", "README.ru.md", "README.zh-CN.md"):
        shutil.copyfile(doc, tree / doc)
    shutil.copytree("docs", tree / "docs")
    (tree / "demo").mkdir()
    shutil.copyfile("examples/bank.go", tree / "demo/bank.go")
    (tree / "demo/go.mod").write_text("module demo\n\ngo 1.26.0\n")
    notices = tree / "licenses"
    notices.mkdir()
    if portable:
        (tree / "libexec").mkdir()
        shutil.copy(solver, tree / ("libexec/z3" + ext))
        shutil.copyfile("ci/Z3-LICENSE.txt", notices / "Z3.txt")
        # A broken bundle must never pass smoke tests via the build host's Z3.
        trap = staging / "trap"
        trap.mkdir()
        (trap / "z3").write_text("#!/bin/sh\nexit 99\n")
        (trap / "z3").chmod(0o755)
        env["PATH"] = str(trap) + os.pathsep + env["PATH"]
    shutil.copyfile(Path(read("go", "env", "GOROOT")) / "LICENSE", notices / "Go.txt")
    for mod in ("tools", "mod", "sync"):
        directory = read("go", "list", "-m", "-f", "{{.Dir}}", "golang.org/x/" + mod)
        shutil.copyfile(Path(directory) / "LICENSE", notices / ("x-" + mod + ".txt"))
    if ext:
        archive = staging / (name + ".zip")
        with zipfile.ZipFile(archive, "w", zipfile.ZIP_DEFLATED) as z:
            for path in sorted(tree.rglob("*")):
                if path.is_file():
                    item = zipfile.ZipInfo(path.relative_to(staging).as_posix())
                    z.writestr(item, path.read_bytes(), zipfile.ZIP_DEFLATED)
    else:
        archive = staging / (name + ".tar.gz")
        subprocess.run(["tar", "--sort=name", "--mtime=@0", "--owner=0", "--group=0",
                        "-czf", archive, "-C", staging, name], check=True)
    clean = staging / "clean"
    shutil.unpack_archive(archive, clean)
    unpacked = clean / name
    for original in tree.rglob("*"):
        if original.is_file() and (unpacked / original.relative_to(tree)).read_bytes() != original.read_bytes():
            raise SystemExit("archive mismatch")
    if native:
        subprocess.run([sys.executable, "ci/smoke.py", unpacked], env=env, check=True)
    else:
        print("Cross-compiled and unpacked only:", target)
    digest = hashlib.sha256(archive.read_bytes()).hexdigest()
    dist = root / "dist"
    dist.mkdir(exist_ok=True)
    shutil.copyfile(archive, dist / archive.name)
    (dist / (archive.name + ".sha256")).write_text(f"{digest}  {archive.name}\n")
    print(digest, dist / archive.name)
