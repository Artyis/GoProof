#!/bin/sh
# Install the pinned portable release. No sudo, no shell profile changes.
set -eu
version=0.3.0
case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) echo "Use a Windows portable ZIP from GitHub Releases." >&2; exit 1 ;;
esac
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) echo "Unsupported CPU" >&2; exit 1 ;;
esac
prefix=${GOPROOF_PREFIX:-"$HOME/.local"}
case "$prefix" in /*) ;; *) echo "Use an absolute GOPROOF_PREFIX" >&2; exit 1 ;; esac
pkg=goproof-$version-$os-$arch-portable
url=https://github.com/Artyis/GoProof/releases/download/v$version
mkdir -p "$prefix/bin" "$prefix/lib"
target=$prefix/lib/$pkg
bin=$prefix/bin/goproof
if [ -e "$bin" ] || [ -L "$bin" ]; then
  case "$(readlink "$bin" || true)" in
    "$prefix"/lib/goproof-*-portable/goproof|"$prefix"/lib/goproof-*-portable/launch) ;;
    *) echo "Refusing to replace $bin" >&2; exit 1 ;;
  esac
fi
tmp=$(mktemp -d "$prefix/lib/.goproof.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT
cd "$tmp"
curl -fsSL --retry 3 "$url/$pkg.tar.gz" -o "$pkg.tar.gz"
curl -fsSL --retry 3 "$url/SHA256SUMS" -o SHA256SUMS
awk -v file="$pkg.tar.gz" '$2==file {print $1"  "file; n++} END {exit n!=1}' SHA256SUMS > check
if command -v sha256sum >/dev/null; then sha256sum -c check; else shasum -a 256 -c check; fi
tar -xzf "$pkg.tar.gz"
"./$pkg/goproof" doctor >/dev/null
if [ -e "$target" ] || [ -L "$target" ]; then
  cmp "$pkg/goproof" "$target/goproof"
  cmp "$pkg/libexec/z3" "$target/libexec/z3"
else
  mv "$pkg" "$target"
fi
# Darwin may return the symlink from os.Executable. Launch via the real
# path so that the portable binary always finds its private libexec/z3.
cat > launch <<'END'
#!/bin/sh
set -eu
launcher=$(readlink "$0")
exec "${launcher%/*}/goproof" "$@"
END
chmod 755 launch
mv -f launch "$target/launch"
ln -sfn "$target/launch" "$bin"
"$bin" doctor
printf 'Installed %s\n' "$bin"
case ":$PATH:" in *:"$prefix/bin":*) ;; *) printf 'Add %s/bin to PATH.\n' "$prefix" ;; esac
