package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/tools/go/packages"
	"goproof/internal/audit"
)

func TestByteStringModel(t *testing.T) {
	for _, tc := range []struct{ want, src string }{
		{"VERIFIED", `// proof:requires len(s)>0
// proof:ensures len(result)==len(s)-1
func F(s string)string{return s[1:]}`},
		{"FAILED", `// proof:ensures true
func F(s string)byte{return s[len(s)]}`},
		{"VERIFIED", `// proof:requires len(s)<4096
// proof:ensures len(result)==len(s)+2
func F(s string)string{return s+"я"}`},
		{"VERIFIED", `// proof:ensures result == 195
func F()byte{return "é"[0]}`},
		{"VERIFIED", `// proof:ensures result >= 0 && result <= 100
func F(x int)int{return min(100,max(0,x))}`},
		{"UNKNOWN", `// proof:ensures true
func F(s string)int{n:=0;for i:=range s{_=i;n++};return n}`},
	} {
		r := checkSource(t, tc.src, testSolver(t), time.Second*5)
		if r.Status != tc.want {
			t.Errorf("%s: %+v", tc.src, r)
		}
	}
}

func TestIndependentSolver(t *testing.T) {
	cvc5, err := exec.LookPath("cvc5")
	if err != nil {
		cvc5, err = exec.LookPath("./.tools/bin/cvc5")
	}
	if err != nil {
		t.Skip("install cvc5 for cross checks")
	}
	o := agentOptions(t)
	o.mode = "verify"
	o.cross = cvc5
	for _, pkg := range []string{"./examples", "./testdata/broken"} {
		for _, r := range o.scan([]string{pkg}) {
			want := "VERIFIED"
			if strings.HasPrefix(pkg, "./testdata") {
				want = "FAILED"
			}
			if r.Status != want {
				t.Fatal(r)
			}
		}
	}
	o.cross = filepath.Join(t.TempDir(), "missing")
	for _, r := range o.scan([]string{"./examples"}) {
		if r.Status != "UNKNOWN" {
			t.Fatal(r)
		}
	}
}

func TestAutomaticSafetyReplay(t *testing.T) {
	o := agentOptions(t)
	sampleModule(t, `package sample
func Bad(a,b int8)int8{return a+b}
func Quot(a,b int)int{return a/b}
func Nil(p *int)int{return *p}
func End(s string)byte{return s[len(s)]}
func First(xs []int)int{return xs[0]}
func Safe(a int)int{return max(0,a)}
`)
	pkgs, err := packages.Load(&packages.Config{Mode: packages.LoadSyntax}, ".")
	if err != nil {
		t.Fatal(err)
	}
	report, err := audit.Analyze(pkgs, safetyCheck(o.solver, "", time.Second*5))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Findings) != 5 || report.ScalarVerified != 1 {
		t.Fatal(report)
	}
	if err = report.Generate(t.TempDir(), true, time.Minute); err != nil {
		t.Fatal(err)
	}
	for _, r := range report.Findings {
		if r.Status != "CONFIRMED" {
			t.Fatal(r)
		}
	}
}

// Compare the symbolic evaluator with actual Go int8 operators. A result
// outside the int8 range is always a violation of the checked-arithmetic model.
func FuzzIntegerSemantics(f *testing.F) {
	for _, seed := range [][3]int{{127, 1, 0}, {-128, 1, 1}, {-16, 9, 2}, {-128, -1, 3}, {-7, 3, 3}, {-7, 3, 4}, {1, 0, 3}, {5, -3, 4}, {-128, -1, 4}} {
		f.Add(int8(seed[0]), int8(seed[1]), uint8(seed[2]))
	}
	f.Fuzz(func(t *testing.T, a, b int8, k uint8) {
		op := "+-*/%"[int(k)%5]
		var actual int8
		var exact int
		bad := false
		switch op {
		case '+':
			actual = a + b
			exact = int(a) + int(b)
		case '-':
			actual = a - b
			exact = int(a) - int(b)
		case '*':
			actual = a * b
			exact = int(a) * int(b)
		case '/':
			if b == 0 {
				bad = true
			} else {
				actual = a / b
				exact = int(a) / int(b)
			}
		case '%':
			if b == 0 {
				bad = true
			} else {
				actual = a % b
				exact = int(a) % int(b)
			}
		}
		src := fmt.Sprintf("// proof:requires x==%d && y==%d\n// proof:ensures result==%d\nfunc F(x,y int8)int8{return x%c y}", a, b, actual, op)
		r := checkSource(t, src, testSolver(t), 5*time.Second)
		want := "VERIFIED"
		if bad || exact < -128 || exact > 127 {
			want = "FAILED"
		}
		if r.Status != want || want == "FAILED" && strings.Contains(r.Reason, "ensures") {
			t.Fatalf("%s: %+v", src, r)
		}
	})
}

func TestScaledCertificate(t *testing.T) {
	o := agentOptions(t)
	sampleModule(t, `package sample
// proof:requires -30 <= x && x <= 30
// proof:ensures result >= -120 && result <= 120
// proof:ensures result == 4*x
func F(x int8)int8{return x*4}
`)
	o.dir = t.TempDir()
	o.mode = "certify"
	single(t, o, "VERIFIED")
	o.mode = "check"
	o.solver = "/missing"
	single(t, o, "VERIFIED")
}

func TestTargetWidth(t *testing.T) {
	o := agentOptions(t)
	sampleModule(t, `package sample
// proof:requires x==2147483647
// proof:ensures result > x
func F(x int)int{return x+1}`)
	o.mode = "verify"
	var err error
	o.cache, err = newCache(t.TempDir(), o.solver)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOARCH", "amd64")
	single(t, o, "VERIFIED")
	t.Setenv("GOARCH", "386")
	single(t, o, "FAILED")
}
