package audit

import (
	"fmt"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/ssa"
)

// Only exact error results are considered. No inference about APIs whose
// return values merely have an Error method or escape into another function.
func (f function) lostError(c *ssa.Call) *Finding {
	if routineOutput(c) {
		return nil
	}
	results := c.Common().Signature().Results()
	for i := range results.Len() {
		r := results.At(i)
		if !types.Identical(r.Type(), types.Universe.Lookup("error").Type()) {
			continue
		}
		name := callee(c)
		if name == "" {
			name = c.Common().Description()
		}
		rule := "error-lost"
		if name == "database/sql.Commit" {
			rule = "commit-error-lost"
		}
		why := fmt.Sprintf("%s result %d (error) discarded", name, i+1)
		if results.Len() > 1 {
			return f.discarded(c, i, rule, why)
		}
		if len(*c.Referrers()) == 0 {
			row := f.finding(rule, "call", why, c.Pos())
			row.Evidence = []string{name}
			return &row
		}
	}
	return nil
}

// Follow successful acquisitions through the local CFG. A return reachable
// without cleanup is a candidate: other path predicates may be infeasible.
func (f function) lifetime(c *ssa.Call) *Finding {
	var rule, cleanup string
	switch callee(c) {
	case "database/sql.Begin", "database/sql.BeginTx":
		rule, cleanup = "tx-unfinished", "Commit or Rollback"
	case "database/sql.Query", "database/sql.QueryContext":
		rule, cleanup = "rows-unclosed", "Close"
	case "os.Open", "os.OpenFile", "os.Create", "os.CreateTemp":
		rule, cleanup = "file-unclosed", "Close"
	default:
		return nil
	}
	var handle, errValue *ssa.Extract
	for _, ref := range *c.Referrers() {
		e, ok := ref.(*ssa.Extract)
		if !ok {
			return nil
		}
		if e.Index == 0 {
			handle = e
		} else if e.Index == 1 {
			errValue = e
		}
	}
	if handle == nil || len(*handle.Referrers()) == 0 {
		if rule == "file-unclosed" {
			return f.discarded(c, 0, "file-handle-lost", "file handle discarded")
		}
		return nil
	}
	ends := map[ssa.Instruction]bool{}
	for _, ref := range *handle.Referrers() {
		switch x := ref.(type) {
		case *ssa.BinOp:
			if x.Op != token.EQL && x.Op != token.NEQ {
				return nil
			}
		case *ssa.Call, *ssa.Defer:
			call := ref.(ssa.CallInstruction).Common()
			fn := call.StaticCallee()
			if fn == nil || fn.Signature.Recv() == nil || len(call.Args) == 0 || call.Args[0] != handle {
				return nil
			}
			switch fn.Name() {
			case "Close", "Commit", "Rollback":
				ends[ref] = true
			case "Next":
				if rule == "rows-unclosed" {
					return nil
				} // exhaustion may close Rows
			}
		default:
			return nil // alias, return, closure, transfer of ownership
		}
	}
	seen := map[*ssa.BasicBlock]bool{}
	var visit func(*ssa.BasicBlock, int) token.Pos
	visit = func(b *ssa.BasicBlock, start int) token.Pos {
		if seen[b] {
			return token.NoPos
		}
		seen[b] = true
		for _, op := range b.Instrs[start:] {
			if op == c || ends[op] {
				return token.NoPos
			}
			switch x := op.(type) {
			case *ssa.Return:
				if x.Pos().IsValid() {
					return x.Pos()
				}
				return f.decl.End() - 1
			case *ssa.If:
				if cmp, ok := x.Cond.(*ssa.BinOp); ok && (cmp.Op == token.EQL || cmp.Op == token.NEQ) {
					lhs, rhs := cmp.X, cmp.Y
					if _, ok := lhs.(*ssa.Const); ok {
						lhs, rhs = rhs, lhs
					}
					if z, ok := rhs.(*ssa.Const); ok && z.IsNil() && (lhs == handle || lhs == errValue) {
						branch := 0
						if (lhs == handle) == (cmp.Op == token.EQL) {
							branch = 1
						}
						return visit(b.Succs[branch], 0)
					}
				}
			}
		}
		for _, succ := range b.Succs {
			if pos := visit(succ, 0); pos.IsValid() {
				return pos
			}
		}
		return token.NoPos
	}
	for i, op := range c.Block().Instrs {
		if op != c {
			continue
		}
		if pos := visit(c.Block(), i+1); pos.IsValid() {
			row := f.finding(rule, "control-flow", "possible return without "+cleanup, c.Pos())
			row.Evidence = []string{callee(c), "return at " + f.p.Fset.Position(pos).String()}
			return &row
		}
	}
	return nil
}

// Keep diagnostic output and in-memory formatting out of the default
// findings. Preserve errors from file, socket and unknown io.Writer calls.
func routineOutput(c *ssa.Call) bool {
	switch callee(c) {
	case "fmt.Print", "fmt.Println", "fmt.Printf", "strings.WriteString", "strings.WriteByte", "strings.WriteRune", "strings.Write", "bytes.WriteString", "bytes.WriteByte", "bytes.WriteRune", "bytes.Write":
		return true
	case "fmt.Fprint", "fmt.Fprintln", "fmt.Fprintf":
		args := c.Common().Args
		if len(args) == 0 {
			return false
		}
		boxed, ok := args[0].(*ssa.MakeInterface)
		if !ok {
			return false
		}
		switch boxed.X.Type().String() {
		case "*strings.Builder", "*bytes.Buffer":
			return true
		}
		if load, ok := boxed.X.(*ssa.UnOp); ok && load.Op == token.MUL {
			if g, ok := load.X.(*ssa.Global); ok && g.Pkg != nil && g.Pkg.Pkg.Path() == "os" && (g.Name() == "Stderr" || g.Name() == "Stdout") {
				return true
			}
		}
	}
	return false
}
