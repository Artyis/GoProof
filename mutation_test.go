package main

import (
	"fmt"
	"math/rand/v2"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The oracle compiles the generated functions with Go, then executes every
// input in [-32,32]. It shares no parser, SMT translation or solver with scan.
func TestGeneratedMutations(t *testing.T) {
	o := agentOptions(t)
	o.jobs = 4
	o.mode = "verify"
	for _, path := range []string{"cvc5", "./.tools/bin/cvc5"} {
		if tool, err := exec.LookPath(path); err == nil {
			o.cross, _ = filepath.Abs(tool)
			break
		}
	}
	rng := rand.New(rand.NewPCG(14, 16))
	const cases = 12
	var src, driver strings.Builder
	src.WriteString("package main\n")
	driver.WriteString("func main(){for x:=-32;x<=32;x++{\n")
	var want []int
	for i := range cases {
		k, a, b := rng.IntN(21)-10, 1+rng.IntN(6), 1+rng.IntN(10)
		for j := range 4 {
			name := fmt.Sprintf("Case%d_%d", i, j)
			fmt.Fprintf(&src, "// proof:requires -32 <= x && x <= 32\n// proof:ensures (x < %d && result == x * %d + %d) || (x >= %d && result == x * %d - %d)\n", k, a, b, k, a, b)
			op, yes, no := "<", "+", "-"
			switch j {
			case 1:
				op = "<="
			case 2:
				yes = "-"
			case 3:
				no = "+"
			}
			fmt.Fprintf(&src, "func %s(x int)int{ y:=x*%d; if x %s %d {return y%s%d};return y%s%d }\n", name, a, op, k, yes, b, no, b)
			fmt.Fprintf(&driver, "println(%s(x))\n", name)
		}
		for x := -32; x <= 32; x++ {
			y := x*a - b
			if x < k {
				y = x*a + b
			}
			want = append(want, y)
		}
	}
	sampleModule(t, src.String()+driver.String()+"}}\n")
	data, err := exec.Command("go", "run", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, data)
	}
	runtime := strings.Fields(string(data))
	rows := o.scan([]string{"."})
	if len(rows) != 4*cases || len(runtime) != 65*len(rows) {
		t.Fatal(len(rows), len(runtime), rows)
	}
	killed, replayed, falseProofs := 0, 0, 0
	for i, r := range rows {
		wrong := func(x int) bool { return runtime[(x+32)*len(rows)+i] != strconv.Itoa(want[i/4*65+x+32]) }
		violates := false
		for x := -32; x <= 32; x++ {
			if wrong(x) {
				violates = true
				break
			}
		}
		if violates != (i%4 != 0) {
			t.Fatalf("invalid oracle or equivalent mutation %s", r.Function)
		}
		if violates && r.Status == "VERIFIED" {
			falseProofs++
		}
		if !violates && r.Status == "VERIFIED" {
			continue
		}
		if violates && r.Status == "FAILED" {
			killed++
			x, e := strconv.Atoi(r.Inputs["x"])
			if e == nil && x >= -32 && x <= 32 && wrong(x) {
				replayed++
				continue
			}
		}
		t.Errorf("oracle mismatch %+v", r)
	}
	t.Logf("programs=%d mutants=%d detected=%d replayed=%d false_VERIFIED=%d cvc5=%t", cases, cases*3, killed, replayed, falseProofs, o.cross != "")
}
