package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeveloperExperience(t *testing.T) {
	sampleModule(t, `package sample
func Divide(a,b int)int{
 return a/b
}
// proof:ensures result >= 0
func Clamp(x int)int{return x}
func Add(a,b int)int{return a+b}
`)
	var buf bytes.Buffer
	scan := func(args ...string) int { buf.Reset(); return scanCLI(args, &buf, &buf) }
	if code := scan("-generate-tests", "-sarif", "new.sarif", "."); code != 1 || !strings.Contains(buf.String(), "3 |  return a/b") || !strings.Contains(buf.String(), "^") {
		t.Fatal(code, buf.String())
	}
	data, err := os.ReadFile("new.sarif")
	if err != nil || !json.Valid(data) || !bytes.Contains(data, []byte(`"startLine": 3`)) || !bytes.Contains(data, []byte("GoProof/FAILED")) {
		t.Fatal(err, string(data))
	}
	files, _ := filepath.Glob("goproof_*_test.go")
	if len(files) != 2 {
		t.Fatal(files, buf.String())
	}
	for _, name := range []string{"Divide", "Clamp"} {
		b, e := exec.Command("go", "test", "-run", "TestGoProof_"+name, ".").CombinedOutput()
		if e == nil || !bytes.Contains(b, []byte("--- FAIL: TestGoProof_"+name)) {
			t.Fatal(e, string(b))
		}
	}
	put(t, files[0], "package sample\n")
	if scan("-generate-tests", ".") != 1 || !strings.Contains(buf.String(), "Kept existing") {
		t.Fatal(buf.String())
	}
	if b, _ := os.ReadFile(files[0]); string(b) != "package sample\n" {
		t.Fatal("overwritten test")
	}
	if scan("-sarif", "new.sarif", ".") != 2 {
		t.Fatal("overwritten SARIF")
	}
	if scan("-write-baseline", "base.json", ".") != 0 || scan("-baseline", "base.json", "-sarif", "delta.sarif", ".") != 0 {
		t.Fatal(buf.String())
	}
	if b, e := os.ReadFile("delta.sarif"); e != nil || !bytes.Contains(b, []byte(`"results": []`)) {
		t.Fatal(e, string(b))
	}
}
