package audit

import (
	"fmt"
	"go/token"
	"go/types"
	"strconv"

	"golang.org/x/tools/go/ssa"
)

// Conversion cannot restore a fractional part discarded by integer division.
// Whether truncation is intentional remains a business decision.
func (f function) truncated(c *ssa.Convert) *Finding {
	to, ok := c.Type().Underlying().(*types.Basic)
	if !ok || to.Info()&types.IsFloat == 0 {
		return nil
	}
	div, ok := c.X.(*ssa.BinOp)
	if !ok || div.Op != token.QUO {
		return nil
	}
	from, ok := div.Type().Underlying().(*types.Basic)
	if !ok || from.Info()&types.IsInteger == 0 {
		return nil
	}
	denominator, ok := integer(div.Y)
	if !ok || denominator >= -1 && denominator <= 1 {
		return nil
	}
	r := f.finding("division-before-float", "expression", "integer division truncates the fraction before floating-point conversion", div.Pos())
	r.Evidence = []string{div.String(), c.String()}
	// A direct return with one integral input allows an exact, small witness.
	fn := f.fn
	if fn.Signature.Recv() != nil || fn.Signature.TypeParams().Len() != 0 || len(fn.Params) != 1 || div.X != fn.Params[0] || len(fn.Blocks) != 1 || len(fn.Blocks[0].Instrs) != 3 {
		return &r
	}
	ret, ok := fn.Blocks[0].Instrs[2].(*ssa.Return)
	if !ok || len(ret.Results) != 1 || ret.Results[0] != c {
		return &r
	}
	r.Scope = "function"
	r.Inputs = map[string]string{fn.Params[0].Name(): "1"}
	divisor := strconv.FormatInt(denominator, 10)
	r.body = fmt.Sprintf(`
 got:=%s(1)
 want:=%s(1.0 / %s)
 if got==0 && want!=0{t.Errorf("GOPROOF_WITNESS 1 / %s converted to %%v, fractional value %%v",got,want)}`, f.decl.Name.Name, to.Name(), divisor, divisor)
	return &r
}
