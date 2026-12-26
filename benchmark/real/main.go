// Command real checks external Go packages without rewriting their bodies.
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type difference struct {
	Args      []int
	Got, Want int
}

type sample struct {
	MinusOne                     string       `json:",omitempty"`
	Differences                  []difference `json:",omitempty"`
	AutomaticReplay              *difference  `json:",omitempty"`
	DecimalNew1MinInt32IsInteger bool         `json:"DecimalNew1MinInt32IsInteger,omitempty"`
	VerifyHit, ControlHit        bool         `json:",omitempty"`
	Runs, Violations             int
	FirstBad                     []int `json:",omitempty"`
	FirstGood                    []int `json:",omitempty"`
}
type verdict struct {
	Function, Status string
	Reason           string            `json:",omitempty"`
	Inputs           map[string]string `json:",omitempty"`
}
type row struct {
	Module, Version, Source, Requires, Ensures string
	Go                                         sample
	Verify, Control                            verdict
	Automatic                                  *verdict `json:",omitempty"`
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}
func run(dir, bin string, args ...string) []byte {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=")
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil && !((args[0] == "verify" || args[0] == "scan") && cmd.ProcessState != nil && (cmd.ProcessState.ExitCode() == 1 || cmd.ProcessState.ExitCode() == 2)) {
		fmt.Fprintf(os.Stderr, "%s", out)
		must(err)
	}
	return out
}

// Copy only the original package and its module metadata from the pinned
// module ZIP. Never write into the Go module cache or execute upstream tests.
func unpack(dir string, p target) {
	var mod struct{ Zip, Sum string }
	must(json.Unmarshal(run(dir, "go", "mod", "download", "-json", p.module+"@"+p.version), &mod))
	if mod.Sum != p.sum {
		panic("module checksum mismatch: " + p.module)
	}
	z, err := zip.OpenReader(mod.Zip)
	must(err)
	defer z.Close()
	prefix := p.module + "@" + p.version + "/"
	for _, f := range z.File {
		rel, ok := strings.CutPrefix(f.Name, prefix)
		if !ok || !filepath.IsLocal(rel) {
			panic("unexpected path in module archive")
		}
		if rel != "go.mod" && rel != "go.sum" && (path.Dir(rel) != p.dir || !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go")) {
			continue
		}
		r, err := f.Open()
		must(err)
		b, err := io.ReadAll(r)
		must(err)
		must(r.Close())
		name := filepath.Join(dir, rel)
		must(os.MkdirAll(filepath.Dir(name), 0755))
		must(os.WriteFile(name, b, 0644))
	}
	if p.pkg == "blackfriday" {
		// v2.0.1 does not declare this import in its go.mod.
		must(os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+p.module+"\n\ngo 1.17\nrequire github.com/shurcooL/sanitized_anchor_name v1.0.0\n"), 0644))
		must(os.WriteFile(filepath.Join(dir, "go.sum"), []byte("github.com/shurcooL/sanitized_anchor_name v1.0.0 h1:PdmoCO6wvbs+7yrJyMORt4/BmY5IYyJwS/kOiWx8mHo=\ngithub.com/shurcooL/sanitized_anchor_name v1.0.0/go.mod h1:1NzhyTcUVG4SuEtjjoZeVRXNmyL/1OwPU0+IJeTBvfc=\n"), 0644))
	}
	if p.module == imath {
		must(os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+imath+"\n\ngo 1.17\n"), 0644))
	}
}

const testBody = `
import ("testing";"encoding/json";"os")
type diff struct{Args []int;Got,Want int}
type observation struct{AutomaticReplay *diff;MinusOne string;Runs,Violations int;FirstBad,FirstGood []int; Differences []diff;DecimalNew1MinInt32IsInteger,VerifyHit,ControlHit bool}
func TestGoProofReal(t *testing.T){
 results:=map[string]observation{}
 record:=func(name string,got,want int,in ...int){a:=results[name];a.Differences=append(a.Differences,diff{in,got,want});results[name]=a}
 _=record
 var probes map[string][3][]int
 raw,err:=os.ReadFile("probes.json");if err!=nil{t.Fatal(err)}
 if err=json.Unmarshal(raw,&probes);err!=nil{t.Fatal(err)}
 match:=func(a,b []int)bool{if len(a)!=len(b){return false};for i:=range a{if a[i]!=b[i]{return false}};return true}
 check:=func(name string,ok bool,in ...int){
 a:=results[name];a.Runs++
 if !ok && match(in,probes[name][0]){a.VerifyHit=true}
 if match(in,probes[name][1]) && ok {a.ControlHit=true}
 if !ok{a.Violations++;if a.FirstBad==nil{a.FirstBad=in}}else if a.FirstGood==nil{a.FirstGood=in}
 results[name]=a
 }
 %s
 b,err:=json.Marshal(results);if err!=nil{t.Fatal(err)}
 if err=os.WriteFile("samples.json",b,0600);err!=nil{t.Fatal(err)}
}
`

func execute(dir string, p target) map[string]sample {
	imports := ""
	if strings.Contains(p.oracle, "strings.") {
		imports = "import \"strings\"\n"
	}
	if strings.Contains(p.oracle, "big.Int") {
		imports += "import \"math/big\"\n"
	}
	code := "package " + p.pkg + "\n" + imports + fmt.Sprintf(testBody, p.oracle)
	must(os.WriteFile(filepath.Join(dir, "stage23_test.go"), []byte(code), 0644))
	_ = run(dir, "go", "test", "-count=1", "-timeout=30s", "-vet=off", "-run=^TestGoProofReal$", "-v", ".")
	b, err := os.ReadFile(filepath.Join(dir, "samples.json"))
	must(err)
	var m map[string]sample
	must(json.Unmarshal(b, &m))
	return m
}
func verifyArgs(cross string, limit int) []string {
	args := []string{"verify", "-json", "-timeout", "5s"}
	if limit != 0 {
		args = append(args, "-unroll", strconv.Itoa(limit))
	}
	if cross != "" {
		args = append(args, "-cvc5", cross)
	}
	return args
}

func verify(dir, bin, cross string, p target, original []byte, control bool, limit int) map[string]verdict {
	data := original
	for _, c := range p.contracts {
		mark := []byte("\nfunc " + c.name + "(")
		if bytes.Count(data, mark) != 1 {
			panic("missing or ambiguous function: " + c.name)
		}
		comment := ""
		if c.requires != "" {
			comment += "\n// proof:requires " + c.requires
		}
		prop := c.ensures
		if control {
			prop = "!(" + prop + ")"
		}
		comment += "\n// proof:ensures " + prop
		data = bytes.Replace(data, mark, append([]byte(comment), mark...), 1)
	}
	must(os.WriteFile(filepath.Join(dir, p.file), data, 0644))
	args := verifyArgs(cross, limit)
	var rows []verdict
	must(json.Unmarshal(run(dir, bin, append(args, ".")...), &rows))
	if len(rows) != len(p.contracts) {
		panic(fmt.Sprintf("unexpected results for %s: %+v", p.module, rows))
	}
	m := map[string]verdict{}
	for _, v := range rows {
		name, ok := strings.CutPrefix(v.Function, path.Join(p.module, p.dir)+".")
		if !ok || m[name].Status != "" {
			panic(fmt.Sprintf("wrong function: %+v", v))
		}
		v.Reason = strings.ReplaceAll(v.Reason, dir+string(filepath.Separator), "")
		m[name] = v
	}
	return m
}

// Position arguments exactly as in the compiled reference checks.
func inputs(name string, v verdict) []int {
	if v.Status != "FAILED" {
		return nil
	}
	keys := map[string]string{
		"Ordinal": "x", "abs": "n", "Binomial": "n k", "NumPermutations": "n k", "Card": "dims[0] dims[1]", "IdxFor": "sub[0] sub[1]",
		"Min": "value_0 value_1", "Max": "value_0 value_1", "Mins": "value values[0]", "Maxs": "value values[0]",
		"MinSlice": "values[0] values[1]", "MaxSlice": "values[0] values[1]",
		"LineCount": "screenWidth w", "IsPrintable": "key", "IsWordBreak": "i",
	}[name]
	if keys == "" {
		keys = "c"
	}
	var args []int
	for _, key := range strings.Fields(keys) {
		i, err := strconv.Atoi(v.Inputs[key])
		must(err)
		args = append(args, i)
	}
	return args
}

// Separate the first automatic finding from a check with explicit assumptions.
// Run on pristine sources and only on the two arithmetic helpers under study.
func automatic(dir, bin, cross string, p target, limit int) map[string]*verdict {
	found := map[string]*verdict{}
	for _, c := range p.contracts {
		if c.name != "abs" && c.name != "Binomial" {
			continue
		}
		name := path.Join(p.module, p.dir) + "." + c.name
		var results []verdict
		args := append(verifyArgs(cross, limit), "-auto", "-func", name, ".")
		must(json.Unmarshal(run(dir, bin, args...), &results))
		if len(results) != 1 || results[0].Function != name {
			panic("unexpected automatic selection: " + name)
		}
		v := results[0]
		v.Reason = strings.ReplaceAll(v.Reason, dir+string(filepath.Separator), "")
		found[c.name] = &v
	}
	return found
}

func check(bin, cross string, p target, limit int) []row {
	root, err := os.MkdirTemp("", "verify-real-*")
	must(err)
	defer os.RemoveAll(root)
	unpack(root, p)
	dir := filepath.Join(root, p.dir)
	original, err := os.ReadFile(filepath.Join(dir, p.file))
	must(err)
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, p.file, original, 0)
	must(err)
	lines := map[string]int{}
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil {
			lines[fn.Name.Name] = fs.Position(fn.Pos()).Line
		}
	}

	if p.pkg == "combin" {
		checkFactorial(dir, bin, cross, p)
	}
	auto := automatic(dir, bin, cross, p, limit)
	actual := verify(dir, bin, cross, p, original, false, limit)
	negative := verify(dir, bin, cross, p, original, true, limit)
	// Restore the exact upstream file before running the native checks.
	must(os.WriteFile(filepath.Join(dir, p.file), original, 0644))
	probes := map[string][3][]int{}
	for _, c := range p.contracts {
		n := c.name
		var witness []int
		if v := auto[n]; v != nil {
			witness = inputs(n, *v)
		}
		probes[n] = [3][]int{inputs(n, actual[n]), inputs(n, negative[n]), witness}
	}
	data, err := json.Marshal(probes)
	must(err)
	must(os.WriteFile(filepath.Join(dir, "probes.json"), data, 0600))
	native := execute(dir, p)
	var out []row
	for _, c := range p.contracts {
		n := c.name
		a, b, s := actual[n], negative[n], native[n]
		// Integer overflow is a violation even when the negated
		// postcondition holds for the wrapped value.
		if b.Status == "FAILED" && strings.Contains(b.Reason, " overflow ") {
			s.ControlHit = false
			for _, d := range s.Differences {
				if !slices.Equal(d.Args, probes[n][1]) {
					continue
				}
				switch n {
				case "abs":
					s.ControlHit = d.Args[0] == -2147483648
				case "Binomial":
					s.ControlHit = d.Args[1] == 2 && d.Args[0] > 9223372036854775807/(d.Args[0]-1)
				}
			}
		}
		if !slices.Contains([]string{"VERIFIED", "FAILED", "UNKNOWN"}, a.Status) || !slices.Contains([]string{"VERIFIED", "FAILED", "UNKNOWN"}, b.Status) {
			panic("invalid verdict")
		}
		if lines[n] == 0 || a.Status == "" || b.Status == "" || s.Runs == 0 || s.FirstGood == nil {
			panic("missing evidence: " + n)
		}
		if v := auto[n]; v != nil {
			fmt.Printf("  automatic %s %s %s %v\n", v.Function, v.Status, v.Reason, v.Inputs)
		}
		fmt.Printf("%-48s %s control=%s native=%d/%d\n", a.Function, a.Status, b.Status, s.Violations, s.Runs)
		out = append(out, row{p.module, p.version, path.Join(p.dir, p.file) + ":" + strconv.Itoa(lines[n]), c.requires, c.ensures, s, a, b, auto[n]})
	}
	return out
}
func main() {
	bin := flag.String("bin", "./goproof", "Verify executable")
	gonumOut := flag.String("gonum-out", "", "run only the extended Gonum experiment and write its JSON report")
	out := flag.String("out", ".goproof/real.json", "output file")
	cross := flag.String("cvc5", "", "optional second solver")
	limit := flag.Int("unroll", 0, "optional Verify loop unfolding limit")
	flag.Parse()
	if strconv.IntSize != 64 {
		panic("64-bit int required")
	}
	exe, err := filepath.Abs(*bin)
	must(err)
	if *gonumOut != "" {
		for _, p := range projects {
			if p.pkg == "combin" {
				checkCombin(exe, *gonumOut, p)
				return
			}
		}
		panic("missing combin target")
	}
	var rows []row
	falseProofs, badWitness := 0, 0
	counts := map[string]int{}
	runs, violations := 0, 0
	for _, p := range projects {
		for _, r := range check(exe, *cross, p, *limit) {
			if v := r.Automatic; v != nil {
				if v.Status == "VERIFIED" && r.Go.Violations > 0 {
					falseProofs++
				}
				if v.Status == "FAILED" {
					d := r.Go.AutomaticReplay
					if d == nil || d.Got == d.Want || !slices.Equal(d.Args, inputs(v.Function[strings.LastIndexByte(v.Function, '.')+1:], *v)) {
						badWitness++
					}
				}
			}
			counts[r.Verify.Status]++
			runs += r.Go.Runs
			violations += r.Go.Violations
			if r.Verify.Status == "VERIFIED" && r.Go.Violations > 0 {
				falseProofs++
			}
			if r.Control.Status == "VERIFIED" {
				falseProofs++
			}
			if r.Verify.Status == "FAILED" && !r.Go.VerifyHit || r.Control.Status == "FAILED" && !r.Go.ControlHit {
				badWitness++
			}
			rows = append(rows, r)
		}
	}
	data, err := json.MarshalIndent(rows, "", "  ")
	must(err)
	must(os.MkdirAll(filepath.Dir(*out), 0755))
	must(os.WriteFile(*out, append(data, '\n'), 0644))
	fmt.Printf("%d contracts and %d negative controls, false VERIFIED: %d\n", len(rows), len(rows), falseProofs)
	fmt.Println("unconfirmed witnesses:", badWitness)
	fmt.Printf("Contracts: %v, native checks: %d, differences: %d\n", counts, runs, violations)
	if falseProofs+badWitness != 0 {
		os.Exit(1)
	}
}
