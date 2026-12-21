package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const identity = `package sample
// proof:ensures result == x
func Identity(x int) int { return x }
`

func TestSignedContracts(t *testing.T) {
	o := agentOptions(t)
	sampleModule(t, identity)
	for _, cmd := range []string{"contracts export -contracts rules.json", "contracts keygen -private seed -public pub", "contracts sign -private seed -contracts rules.json -signature sig"} {
		if err := contractCLI(strings.Fields(cmd)[1:]); err != nil {
			t.Fatal(err)
		}
	}
	if err := contractCLI(strings.Fields("keygen -private seed -public pub")); err == nil {
		t.Fatal("overwrote key")
	}
	files := policyFiles{"rules.json", "pub", "sig"}
	var err error
	o.trusted, err = files.read()
	if err != nil {
		t.Fatal(err)
	}
	single(t, o, "VERIFIED")
	external := strings.Replace(identity, "// proof:ensures result == x\n", "", 1)
	put(t, "sample.go", external)
	single(t, o, "VERIFIED")
	put(t, "sample.go", strings.Replace(external, "return x", "return 0", 1))
	single(t, o, "FAILED")
	for _, bad := range []string{"package sample", strings.Replace(identity, "result == x", "true", 1), strings.ReplaceAll(external, "int", "int64")} {
		put(t, "sample.go", bad)
		if single(t, o, "UNKNOWN").Function != "contracts" {
			t.Fatal("missed contract drift")
		}
	}
	put(t, "rules.json", string(read(t, "rules.json"))+" ")
	if _, err = files.read(); err == nil {
		t.Fatal("accepted altered manifest")
	}
}
func TestParallelCoverage(t *testing.T) {
	o := agentOptions(t)
	o.mode = "coverage"
	sampleModule(t, identity+`
func Bare(){}
 // proof:ensures result == x
func Fail(x int) int {return 1}
 // proof:ensures result == x
func Second(x int) int {return x}
`)
	o.jobs = 4
	c := coverage(o.scan([]string{"."}))
	if c.Functions != 4 || c.Annotated != 3 || c.Verified != 2 || c.Percent != 50 || c.Proved != 2 || c.Properties != 3 || c.Failed != 1 || c.Unknown != 0 {
		t.Fatal(c)
	}
	o.jobs = 1
	for i, r := range o.scan([]string{"."}) {
		if r.Function != c.Results[i].Function || r.Status != c.Results[i].Status {
			t.Fatal(r)
		}
	}
}
func exchange(t *testing.T, o options, msgs ...object) []string {
	t.Helper()
	var in, out bytes.Buffer
	for _, m := range msgs {
		m["jsonrpc"] = "2.0"
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if o.mode == "lsp" {
			fmt.Fprintf(&in, "Content-Length: %d\r\n\r\n%s", len(b), b)
		} else {
			fmt.Fprintln(&in, string(b))
		}
	}
	if err := serve(o, []string{"."}, &in, &out); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(&out)
	var replies []string
	for {
		b, err := packet(reader, o.mode == "lsp")
		if err == io.EOF {
			return replies
		}
		if err != nil || !json.Valid(b) {
			t.Fatalf("invalid reply %s %v", b, err)
		}
		replies = append(replies, string(b))
	}
}

func TestMCP(t *testing.T) {
	o := agentOptions(t)
	o.mode = "mcp"
	sampleModule(t, identity)
	patch := func(src string) object {
		return object{"id": 3, "method": "tools/call", "params": object{"name": "verify_patch", "arguments": object{"path": "sample.go", "source": src}}}
	}
	rows := exchange(t, o, object{"id": 1, "method": "initialize", "params": object{"protocolVersion": "2025-06-18"}}, object{"method": "notifications/initialized"}, object{"id": 2, "method": "tools/list"}, patch(strings.Replace(identity, "return x", "return 0", 1)), patch(strings.Replace(identity, "result == x", "true", 1)), patch(identity), object{"id": 4, "method": "tools/call", "params": object{"name": "coverage"}}, object{"id": 5, "method": "tools/call", "params": object{"name": "verify", "arguments": object{"write": "true"}}})
	if len(rows) != 7 {
		t.Fatal(rows)
	}
	for i, want := range []string{"2025-06-18", "generate_test", "FAILED", "contract changed", "VERIFIED", "provedProperties", "unexpected argument"} {
		if !strings.Contains(rows[i], want) {
			t.Fatal(rows[i])
		}
	}
	if string(read(t, "sample.go")) != identity {
		t.Fatal("modified file")
	}
	if _, err := localFile("../outside.go"); err == nil {
		t.Fatal("accepted parent path")
	}
}
func TestLSP(t *testing.T) {
	o := agentOptions(t)
	o.mode = "lsp"
	sampleModule(t, identity)
	path, _ := filepath.Abs("sample.go")
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	uri := (&url.URL{Scheme: "file", Path: path}).String()
	doc := object{"uri": uri, "text": strings.Replace(identity, "return x", "return 0", 1)}
	rows := exchange(t, o, object{"id": 1, "method": "initialize"},
		object{"method": "textDocument/didOpen", "params": object{"textDocument": doc}},
		object{"id": 2, "method": "textDocument/hover", "params": object{"textDocument": doc, "position": position(2, 6)}},
		object{"method": "textDocument/didChange", "params": object{"textDocument": doc, "contentChanges": []object{{"text": identity}}}},
		object{"method": "textDocument/didClose", "params": object{"textDocument": doc}},
		object{"id": 3, "method": "shutdown"}, object{"method": "exit"})
	if len(rows) != 6 {
		t.Fatal(rows)
	}
	for i, want := range []string{"hoverProvider", "FAILED", "FAILED sample.Identity", `"diagnostics":[]`, `"diagnostics":[]`, `"result":null`} {
		if !strings.Contains(rows[i], want) {
			t.Fatal(rows[i])
		}
	}
}

func TestMCPAgentTools(t *testing.T) {
	o := agentOptions(t)
	o.mode = "mcp"
	src := string(read(t, "testdata/agent/demo.go"))
	sampleModule(t, src)
	s := server{options: o, patterns: []string{"."}}
	for _, tc := range []struct{ name, fn, want string }{
		{"analyze", "", "safety_verified"}, {"generate_test", "", "func TestGoProofAuto"},
		{"explain", "Sum", "proof:ensures"}, {"verify", "Sum", "FAILED"},
		{"counterexample", "Last", "inputs"}, {"suggest_contract", "Add", "PROPOSED"},
		{"infer", "Count", "PROPOSED"}, {"suggest_fix", "Sum", "PROPOSED"},
	} {
		args := map[string]string{}
		if tc.fn != "" {
			args["function"] = tc.fn
		}
		raw, _ := json.Marshal(object{"name": tc.name, "arguments": args})
		r, err := s.call(raw)
		if err != nil || r["isError"] != false || !strings.Contains(fmt.Sprint(r["content"]), tc.want) {
			t.Fatalf("%s: %v %v", tc.name, r, err)
		}
	}
	pkgs, err := loadOverlay(s.patterns, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.trusted, err = bind(pkgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	external := strings.Replace(src, "// proof:requires a >= 0 && b >= 0 && a <= 100 && b <= 100\n// proof:ensures result == a + b\n", "", 1)
	put(t, "sample.go", external)
	v, err := s.invoke("suggest_fix", "fix", map[string]string{"function": "Sum"})
	if err != nil || v.([]result)[0].Status != "PROPOSED" || string(read(t, "sample.go")) != external {
		t.Fatal(v, err)
	}
}

func TestProtectedLoop(t *testing.T) {
	o := agentOptions(t)
	src := `package sample
// proof:requires n >= 0
// proof:ensures result == n
func Count(n int) int {
 count:=0
 // proof:invariant 0 <= i && i <= n
 // proof:invariant count == i
 for i:=0;i<n;i++{count++}
 return count
}
`
	sampleModule(t, src)
	pkgs, err := loadOverlay([]string{"."}, nil)
	if err != nil {
		t.Fatal(err)
	}
	o.trusted, err = bind(pkgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	o.mode = "coverage"
	if r := single(t, o, "VERIFIED"); r.Properties != 3 {
		t.Fatal(r)
	}
	put(t, "sample.go", strings.Replace(src, "count == i", "true", 1))
	if single(t, o, "UNKNOWN").Function != "contracts" {
		t.Fatal("unprotected loop")
	}
}

func TestWindowsFileURI(t *testing.T) {
	for uri, want := range map[string]string{
		"file:///C:/project/file.go":        "C:/project/file.go",
		"file:///d%3A/project%20files/a.go": "d:/project files/a.go",
		"file:///work/src/a.go":             "/work/src/a.go",
		"file:///1:/bad.go":                 "/1:/bad.go",
	} {
		u, err := url.Parse(uri)
		if err != nil || uriPath(u.Path, true) != want || uriPath(u.Path, false) != u.Path {
			t.Errorf("%s got %s", uri, uriPath(u.Path, true))
		}
	}
}
func TestLocalFileRejectsLink(t *testing.T) {
	sampleModule(t, identity)
	if err := os.Symlink("sample.go", "linked.go"); err != nil {
		t.Skip(err)
	}
	if _, err := localFile("linked.go"); err == nil {
		t.Fatal("symlink accepted")
	}
}
