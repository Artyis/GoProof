// Command benchmark builds the frozen Verify corpus and checks the public CLI
// against the Go compiler. It imports no GoProof implementation packages.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type task struct {
	Name     string `json:"name"`
	Category string `json:"category"`
	Want     string `json:"expected"`
}
type outcome struct {
	task
	Actual  string `json:"actual"`
	Reason  string `json:"reason,omitempty"`
	Witness *int   `json:"go_counterexample,omitempty"`
	Solver  *int   `json:"solver_x,omitempty"`
}
type result struct {
	Function, Status, Reason string
	Inputs                   map[string]string
}
type counts struct {
	CorrectProofs  int
	Detected       int
	FalseVerified  int
	FalseFailed    int
	UnknownValid   int
	UnknownInvalid int
	BadWitness     int
}
type report struct {
	Totals     counts
	Categories map[string]*counts
	Cases      []outcome
}

const oracleHeader = `package main
import("bench";"encoding/json";"os")
func old(x int)int{return x}
func invoke(f func()int)(r int,panicked bool){
 defer func(){if recover()!=nil{panicked=true}}()
 return f(),false
}
func main(){
 failures:=map[string][]int{}
 test:=func(name string, valid func(int)bool){
 failures[name]=nil
 for x:=-12;x<=12;x++{if !valid(x){failures[name]=append(failures[name],x)}}
 }
`

func generate() ([]task, []byte, []byte) {
	var cases []task
	var src, oracle strings.Builder
	src.WriteString(support)
	oracle.WriteString(oracleHeader)
	seen := map[string]bool{}
	index := 0
	for _, g := range groups {
		for _, f := range g.families {
			for j, k := range []int{1, 2, 3, 7, 11} {
				name := fmt.Sprintf("%s_%02d", f.name, k)
				want, repl := "VERIFIED", f.good
				if (index+j)%2 == 1 {
					want, repl = "FAILED", f.bad
				}
				sub := func(s string) string {
					s = strings.ReplaceAll(s, "$", repl)
					return strings.NewReplacer("@", strconv.Itoa(k), "#", strings.Repeat("a", k)).Replace(s)
				}
				typ, ret, output := "int", "int", "result"
				if strings.HasPrefix(f.name, "Int8") {
					typ, ret = "int8", "int8"
				}
				if strings.HasPrefix(f.property, "r==") {
					ret, output = "(r int)", "r"
				}
				prop, body := sub(f.property), sub(f.body)
				code := fmt.Sprintf("// proof:requires -12 <= x && x <= 12\n// proof:ensures %s\nfunc %s(x %s)%s{%s}\n", prop, name, typ, ret, body)
				key := strings.Replace(code, name, "_", 1)
				if seen[key] {
					panic("duplicate case " + name)
				}
				seen[key] = true
				src.WriteString(code)
				fmt.Fprintf(&oracle, "test(%q,func(x int)bool{%s,p:=invoke(func()int{return int(bench.%s(%s(x)))});return !p && (%s)})\n", name, output, name, typ, prop)
				cases = append(cases, task{name, g.name, want})
			}
			index++
		}
	}
	oracle.WriteString("if err:=json.NewEncoder(os.Stdout).Encode(failures);err!=nil{panic(err)}\n}")
	return cases, []byte(src.String()), []byte(oracle.String())
}

func put(path string, b []byte) {
	if err := os.WriteFile(path, b, 0644); err != nil {
		panic(err)
	}
}
func save(path string, v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		panic(err)
	}
	put(path, append(b, '\n'))
}
func source(path string, b []byte) {
	formatted, err := format.Source(b)
	if err != nil {
		put(path, b)
		panic(err)
	}
	put(path, formatted)
}

func main() {
	bin := flag.String("bin", "./goproof", "Verify executable")
	dir := flag.String("dir", ".goproof/benchmark", "dedicated output directory")
	prepare := flag.Bool("prepare", false, "only generate and validate reference cases")
	cross := flag.String("cvc5", "", "optional second solver")
	limit := flag.Int("max-unknown", 500, "fail if unresolved cases exceed this number")
	flag.Parse()
	if err := run(*dir, *bin, *cross, *prepare, *limit); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(dir, bin, cross string, prepare bool, limit int) error {
	cases, src, oracle := generate()
	if len(cases) != 500 {
		return fmt.Errorf("expected 500 cases, got %d", len(cases))
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	marker := filepath.Join(dir, ".goproof-benchmark")
	if len(entries) > 0 {
		if b, err := os.ReadFile(marker); err != nil || string(b) != "verify-v1" {
			return fmt.Errorf("use an empty benchmark directory: %s", dir)
		}
	}
	put(marker, []byte("verify-v1"))
	// Never compile stale files from a previous run.
	work, err := os.MkdirTemp("", "goproof-bench-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	for _, base := range []string{work, dir} {
		if err := os.MkdirAll(filepath.Join(base, "oracle"), 0755); err != nil {
			return err
		}
		put(filepath.Join(base, "go.mod"), []byte("module bench\n\ngo 1.26.0\n"))
		source(filepath.Join(base, "cases.go"), src)
		source(filepath.Join(base, "oracle/main.go"), oracle)
	}
	save(filepath.Join(dir, "expected.json"), cases)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "run", "./oracle")
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "GOWORK=off")
	data, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("runtime checks: %w\n%s", err, data)
	}
	var failed map[string][]int
	if err := json.Unmarshal(data, &failed); err != nil {
		return err
	}
	for _, c := range cases {
		xs, ok := failed[c.Name]
		if !ok || (len(xs) > 0) != (c.Want == "FAILED") {
			return fmt.Errorf("invalid reference %s: expected %s, violating inputs %v", c.Name, c.Want, xs)
		}
	}
	fmt.Printf("Go oracle: %d contracts, %d executions\n", len(cases), len(cases)*25)
	if prepare {
		return nil
	}
	bin, err = filepath.Abs(bin)
	if err != nil {
		return err
	}
	args := []string{"verify", "-json", "-timeout", "5s", "-j", "4"}
	if cross != "" {
		args = append(args, "-cvc5", cross)
	}
	verify := exec.CommandContext(ctx, bin, append(args, ".")...)
	verify.Dir, verify.Env = work, cmd.Env
	var stderr bytes.Buffer
	verify.Stderr = &stderr
	data, err = verify.Output()
	if err != nil && (verify.ProcessState == nil || verify.ProcessState.ExitCode() < 1 || verify.ProcessState.ExitCode() > 2) {
		return fmt.Errorf("verify: %w %s", err, stderr.String())
	}
	var rows []result
	if err := json.Unmarshal(data, &rows); err != nil {
		return fmt.Errorf("invalid Verify report: %w %s", err, stderr.String())
	}
	for i := range rows {
		rows[i].Reason = strings.ReplaceAll(rows[i].Reason, work+string(filepath.Separator), "")
	}
	r, err := score(cases, failed, rows)
	if err != nil {
		return err
	}
	save(filepath.Join(dir, "report.json"), r)
	fmt.Printf("%+v\n", r.Totals)
	if r.Totals.FalseVerified+r.Totals.FalseFailed+r.Totals.BadWitness > 0 {
		return fmt.Errorf("incorrect verdict or witness")
	}
	if n := r.Totals.UnknownValid + r.Totals.UnknownInvalid; n > limit {
		return fmt.Errorf("%d unknowns exceed limit %d", n, limit)
	}
	return nil
}
