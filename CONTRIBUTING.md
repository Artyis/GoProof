# Contributing

Use Go 1.26+ and Z3 on PATH. Run `go test ./...` for a quick check and `sh ci/check.sh` on Linux for race tests, signed examples and the benchmark. Install cvc5 to include cross-checks.

Include a minimal reproducer and expected verdict for a verifier change. Cover both positive and negative examples. Explain any new assumptions. Never convert unsupported cases into VERIFIED to improve coverage.

For reports include `goproof doctor`, the invocation, expected result and a minimal public Go module. Remove secrets and customer data.
