#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
export PATH="$PWD/.tools/bin:$PATH"
mkdir -p .goproof
go mod verify
go vet ./...
go test -race -count=1 ./...
go build -o .goproof/goproof .
bin=.goproof/goproof
"$bin" doctor
"$bin" verify ./...
"$bin" coverage -min 100 -json -contracts ci/examples.json -signature ci/examples.sig \
  -public "${GOPROOF_PUBLIC_KEY:-ci/examples.pub}" ./examples/... ./models > .goproof/coverage.json
cat .goproof/coverage.json
# Keep the release check usable locally with Z3 alone.
if command -v cvc5 >/dev/null 2>&1; then
  go run ./benchmark -bin "$bin" -max-unknown 60 -cvc5 cvc5
else
  go run ./benchmark -bin "$bin" -max-unknown 60
fi
