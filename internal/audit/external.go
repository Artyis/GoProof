package audit

import (
	"go/types"

	"golang.org/x/tools/go/ssa"
)

// These are no-panic contracts, not implementations. Resource exhaustion
// and concurrent mutation are outside the sequential summary model. Never
// assume freshness, alias separation, or purity from membership in this list.
type externalModel struct {
	name         string
	needsFirst   bool // sufficient non-nil precondition on argument zero
	derefsFirst  bool // every normal return implies that argument was non-nil
	nonNilResult bool
	readOnly     bool
}

func externalName(fn *ssa.Function) string {
	if fn == nil {
		return ""
	}
	if origin := fn.Origin(); origin != nil {
		fn = origin
	}
	obj, ok := fn.Object().(*types.Func)
	if !ok || obj.Pkg() == nil {
		return ""
	}
	if recv := obj.Signature().Recv(); recv != nil && (fn.Signature.Recv() == nil || !types.Identical(recv.Type(), fn.Signature.Recv().Type())) {
		return ""
	}
	// FullName uses the import path and receiver, including pointer indirection.
	return obj.FullName()
}
func external(fn *ssa.Function) (externalModel, bool) {
	model := externalModel{name: externalName(fn)}
	switch model.name {
	case "math/big.NewInt":
		model.readOnly, model.nonNilResult = true, true
	case "maps.Copy":
		// The destination may be written. Keys already exist in a typed map.
		model.needsFirst = true
	case "strings.Trim", "strings.TrimLeft", "strings.TrimRight", "strings.Compare",
		"strings.EqualFold", "strings.ContainsRune", "strings.ContainsAny", "strings.IndexRune",
		"strings.IndexAny", "strings.LastIndexByte", "strings.LastIndexAny", "go/token.IsIdentifier",
		"math.Float32bits", "math.Float64bits", "math.Float32frombits", "math.Float64frombits",
		"crypto/sha256.Sum256", "maps.Clone", "slices.Clip", "slices.Clone",
		"context.Background", "context.TODO", "go/constant.MakeInt64",
		"path/filepath.Dir", "path/filepath.IsLocal", "path/filepath.Base", "path/filepath.Ext",
		"strings.HasPrefix", "strings.HasSuffix", "strings.TrimPrefix", "strings.TrimSuffix",
		"strings.Cut", "strings.CutPrefix", "strings.CutSuffix", "strings.TrimSpace",
		"strings.Contains", "strings.Index", "strings.IndexByte", "strings.LastIndex",
		"strconv.Itoa", "strconv.Atoi", "strconv.ParseInt", "strconv.ParseUint",
		"(*go/types.Tuple).Len", "(*go/types.TypeParamList).Len", "(*go/types.TypeList).Len":
		model.readOnly = true
	case "go/ast.IsExported", "(*go/ast.Ident).String", "(go/types.TypeAndValue).IsType",
		"(*go/types.Array).Underlying", "(*go/types.Basic).Underlying", "(*go/types.Chan).Underlying",
		"(*go/types.Interface).Underlying", "(*go/types.Map).Underlying", "(*go/types.Pointer).Underlying",
		"(*go/types.Signature).Underlying", "(*go/types.Slice).Underlying", "(*go/types.Struct).Underlying",
		"(*go/types.Tuple).Underlying":
	case "go/token.NewFileSet", "flag.NewFlagSet", "go/ast.NewIdent", "go/types.NewPointer", "go/types.NewVar":
		model.nonNilResult = true
	case "(*go/ast.Ident).Pos", "(*go/ast.Ident).IsExported", "(*go/ast.BlockStmt).Pos",
		"(*go/ast.BasicLit).Pos", "(*go/ast.File).Pos", "(*go/ast.ParenExpr).Pos", "(*go/ast.RangeStmt).Pos",
		"(*go/types.Info).ObjectOf", "(*go/types.Array).Len", "(*go/types.Chan).Elem",
		"(*go/types.Const).Val", "(*go/types.Func).Origin", "(*go/types.PkgName).Imported",
		"(*go/types.Selection).Kind", "(*go/types.Selection).Recv", "(*go/types.Struct).NumFields",
		"(*go/types.Var).IsField", "(*go/types.Var).Embedded", "(*go/types.object).Exported",
		"(*go/types.Signature).RecvTypeParams", "(*go/types.Signature).Variadic",
		"(*go/types.Signature).Recv", "(*go/types.Signature).TypeParams",
		"(*go/types.Signature).Params", "(*go/types.Signature).Results",
		"(*go/types.Basic).Name", "(*go/types.Basic).Info", "(*go/types.Basic).Kind",
		"(*go/types.Pointer).Elem", "(*go/types.Slice).Elem", "(*go/types.Array).Elem",
		"(*go/types.Map).Key", "(*go/types.Map).Elem", "(*go/types.Package).Path",
		"(*go/types.Package).Name", "(*go/types.Func).Pkg", "(*go/types.object).Pkg",
		"(*go/types.object).Name", "(*go/types.object).Type":
		model.needsFirst, model.derefsFirst = true, true
	default:
		return externalModel{}, false
	}
	return model, true
}
