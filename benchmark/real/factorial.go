package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Exercise the unannotated implementation separately from the frozen 27
// contracts. Use the normal automatic budget, regardless of the grid limit.
func checkFactorial(dir, bin, cross string, p target) {
	name := p.module + "/" + p.dir + ".factorial"
	args := append(verifyArgs(cross, 0), "-auto", "-func", name, ".")
	var rows []verdict
	must(json.Unmarshal(run(dir, bin, args...), &rows))
	if len(rows) != 1 || rows[0].Function != name || rows[0].Status != "FAILED" || !strings.Contains(rows[0].Reason, " overflow int") {
		panic(fmt.Sprintf("missing factorial overflow: %+v", rows))
	}
	a, err := strconv.Atoi(rows[0].Inputs["a"])
	must(err)
	if a < 21 || a > 1024 {
		panic("invalid or excessive factorial witness")
	}
	file := filepath.Join(dir, "factorial_replay_test.go")
	must(os.WriteFile(file, []byte(fmt.Sprintf(`package combin
import ("math/big";"testing")
func TestFactorialReplay(t *testing.T) {
 for _,n:=range []int{20,21,%d} {
  exact:=new(big.Int).MulRange(1,int64(n))
  got:=factorial(n)
  if exact.IsInt64()!=(n==20) || uint64(got)!=new(big.Int).And(exact,new(big.Int).SetUint64(^uint64(0))).Uint64() {t.Fatal(n,got,exact)}
  t.Logf("factorial(%%d) = %%d, exact %%s",n,got,exact)
 }
}
`, a)), 0600))
	out := run(dir, "go", "test", "-count=1", "-timeout=30s", "-run=^TestFactorialReplay$", "-v", ".")
	must(os.Remove(file))
	fmt.Printf("automatic %s FAILED a=%d\n%s", name, a, out)
}
