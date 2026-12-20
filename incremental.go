package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"sync"

	"golang.org/x/tools/go/packages"
)

// Capture exactly the bytes used by go/packages, not a second disk read.
type snapshot struct{ files sync.Map }

func (s *snapshot) parse(fs *token.FileSet, path string, src []byte) (*ast.File, error) {
	file, err := parser.ParseFile(fs, path, src, parser.ParseComments|parser.SkipObjectResolution|parser.AllErrors)
	if err == nil {
		s.files.Store(file, src)
	}
	return file, err
}

type dependency struct {
	body  string
	calls []*types.Func
}
type index struct {
	base      string
	functions map[*types.Func]dependency
}

// Hash active package declarations, but keep function bodies separate.
// For arbitrary imports fall back to the post-translation cache.
func (s *snapshot) index(p *packages.Package) *index {
	idx := &index{functions: map[*types.Func]dependency{}}
	h := sha256.New()
	enc := keyEncoder{encoder: json.NewEncoder(h)}
	pkgs := localPackages([]*packages.Package{p})
	for _, pkg := range pkgs {
		if pkg.IllTyped || len(pkg.Syntax) == 0 {
			return nil
		}
		// An interface call may dispatch to a method absent from the static call graph.
		for _, sel := range pkg.TypesInfo.Selections {
			if types.IsInterface(sel.Recv()) {
				return nil
			}
		}
		for path, dep := range pkg.Imports {
			if path != "sync" && len(dep.Syntax) == 0 {
				return nil
			}
		}
		enc.add([]any{pkg.PkgPath, pkg.TypesSizes.Sizeof(types.Typ[types.Int])})
		for _, file := range pkg.Syntax {
			data, ok := s.files.Load(file)
			if !ok {
				return nil
			}
			src := data.([]byte)
			tf := pkg.Fset.File(file.Pos())
			enc.add(tf.Name())
			pos := 0
			for _, d := range file.Decls {
				f, ok := d.(*ast.FuncDecl)
				if !ok || f.Body == nil {
					continue
				}
				start := f.Pos()
				if f.Doc != nil {
					start = f.Doc.Pos()
				}
				lo, hi := tf.Offset(start), tf.Offset(f.End())
				enc.add(digest(src[pos:lo]))
				pos = hi
				// Include all signatures, since they affect resolution and type checking.
				enc.add(digest(src[tf.Offset(f.Pos()):tf.Offset(f.Body.Pos())]))
				fn, ok := pkg.TypesInfo.Defs[f.Name].(*types.Func)
				if !ok {
					return nil
				}
				dep := dependency{body: digest(src[lo:hi])}
				ast.Inspect(f.Body, func(node ast.Node) bool {
					if id, ok := node.(*ast.Ident); ok {
						if callee, ok := pkg.TypesInfo.Uses[id].(*types.Func); ok {
							dep.calls = append(dep.calls, callee)
						}
					}
					return true
				})
				idx.functions[fn] = dep
			}
			enc.add(digest(src[pos:]))
		}
	}
	if enc.err != nil {
		return nil
	}
	idx.base = fmt.Sprintf("%x", h.Sum(nil))
	return idx
}

func (idx *index) path(c *cache, fn *types.Func, name string) string {
	h := sha256.New()
	enc := keyEncoder{encoder: json.NewEncoder(h)}
	enc.add([]string{idx.base, c.identity, name})
	seen := map[*types.Func]bool{}
	var walk func(*types.Func)
	walk = func(f *types.Func) {
		if seen[f] {
			return
		}
		seen[f] = true
		d, ok := idx.functions[f]
		if !ok {
			return
		}
		enc.add([]string{f.FullName(), d.body})
		for _, callee := range d.calls {
			walk(callee)
		}
	}
	walk(fn)
	if enc.err != nil {
		return ""
	}
	return filepath.Join(c.dir, fmt.Sprintf("source-%x.json", h.Sum(nil)))
}
