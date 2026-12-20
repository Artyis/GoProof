package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/tools/go/packages"
	"goproof/testdata/broken"
)

func testSolver(t *testing.T) string {
	t.Helper()
	if path, err := exec.LookPath("z3"); err == nil {
		return path
	}
	if path, err := exec.LookPath("./.tools/bin/z3"); err == nil {
		return path
	}
	t.Fatal("install Z3 to run the integration tests")
	return ""
}

func TestBank(t *testing.T) {
	results := scan([]string{"./examples", "./testdata/broken"}, testSolver(t), 5*time.Second)
	if len(results) != 3 {
		t.Fatal(results)
	}
	for _, r := range results {
		if r.Function != "goproof/testdata/broken.Transfer" {
			if r.Status != "VERIFIED" {
				t.Fatal(r)
			}
			continue
		}
		if r.Status != "FAILED" || !strings.Contains(r.Reason, "overflow int64") {
			t.Fatal(r)
		}
		input := func(name string) int64 {
			x, err := strconv.ParseInt(r.Inputs[name], 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			return x
		}
		from, to, amount := input("from"), input("to"), input("amount")
		_, balance := broken.Transfer(from, to, amount)
		if amount <= 0 || from < amount || to < 0 || balance >= 0 {
			t.Fatalf("invalid witness: %+v", r)
		}
	}
}

func checkSource(t *testing.T, src, path string, timeout time.Duration) result {
	t.Helper()
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, "sample.go", "package sample\n"+src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	info := &types.Info{Instances: map[*ast.Ident]types.Instance{}, Selections: map[*ast.SelectorExpr]*types.Selection{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}, Scopes: map[ast.Node]*types.Scope{}, Types: map[ast.Expr]types.TypeAndValue{}}
	cfg := types.Config{}
	checked, err := cfg.Check("sample", fs, []*ast.File{file}, info)
	if err != nil {
		t.Fatal(err)
	}
	f := file.Decls[0].(*ast.FuncDecl)
	cs, err := contracts(f.Doc)
	if err != nil {
		t.Fatal(err)
	}
	pkg := &packages.Package{Types: checked, Syntax: []*ast.File{file}, TypesInfo: info, Fset: fs, TypesSizes: types.SizesFor("gc", runtime.GOARCH)}
	return verify(pkg, f, "sample", cs, path, timeout)
}
func TestContracts(t *testing.T) {
	solver := testSolver(t)
	for _, tc := range []struct{ name, want, reason, src string }{
		{"branches", "VERIFIED", "", `// proof:ensures result >= a && result >= b
func Max(a,b int) int { if a>b {return a}; return b }`},
		{"shadow", "VERIFIED", "", `// proof:ensures result == old(a)
func F(a int) int { if a>0 {a:=1; _=a};return a }`},
		{"parallel", "VERIFIED", "", `// proof:ensures left == b && right == a
func Swap(a,b int)(left,right int){a,b=b,a;left,right=a,b;return}`},
		{"short circuit", "VERIFIED", "", `// proof:ensures result == (x != 0)
func F(x int)bool{return x!=0 && x/x==1}`},
		{"division", "VERIFIED", "", `// proof:requires x == -7
// proof:ensures q == -2 && r == -1
func F(x int8)(q,r int8){return x/3,x%3}`},
		{"zero", "FAILED", "division by zero", `// proof:ensures true
func F(x int)int{return 1/x}`},
		{"min", "FAILED", "overflow", `// proof:ensures true
func F(x int8)int8{return -x}`},
		{"underflow", "FAILED", "overflow", `// proof:ensures true
func F(x uint8)uint8{return x-1}`},
		{"intermediate", "FAILED", "overflow", `// proof:ensures result == x
func F(x int32)int32{return (x+1)-1}`},
		{"post", "FAILED", "proof:ensures", `// proof:ensures result == a
func F(a bool)bool{return !a}`},
		{"impossible", "UNKNOWN", "inconsistent", `// proof:requires x > 127
// proof:ensures false
func F(x int8)bool{return true}`},
		{"loop", "UNKNOWN", "unsupported", `// proof:ensures true
func F(x int)int{for x>0{x--};return x}`},
		{"typo", "UNKNOWN", "missing", `// proof:ensures missing == 0
func F()int{return 0}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := checkSource(t, tc.src, solver, 5*time.Second)
			if r.Status != tc.want || !strings.Contains(r.Reason, tc.reason) {
				t.Fatalf("%+v", r)
			}
		})
	}
}
func TestNoProofWithoutSolver(t *testing.T) {
	const src = "// proof:ensures true\nfunc F()bool{return true}"
	for _, r := range []result{checkSource(t, src, "./missing-z3", time.Second), checkSource(t, src, testSolver(t), 0)} {
		if r.Status != "UNKNOWN" {
			t.Fatal(r)
		}
	}
}
