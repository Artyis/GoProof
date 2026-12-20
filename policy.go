package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/types"
	"os"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"
)

type specification struct {
	Loops     []string `json:"loopInvariants,omitempty"`
	Signature string   `json:"signature"`
	Rules     []string `json:"rules"`
}
type policy map[string]specification

func qualified(p *packages.Package, f *ast.FuncDecl) string {
	prefix := p.PkgPath + "."
	if f.Recv != nil && len(f.Recv.List) > 0 {
		prefix += "(" + render(f.Recv.List[0].Type) + ")."
	}
	return prefix + f.Name.Name
}
func rules(f *ast.FuncDecl) []string {
	var r []string
	if f.Doc != nil {
		for _, c := range f.Doc.List {
			s := strings.TrimSpace(strings.TrimPrefix(c.Text, "//"))
			if strings.HasPrefix(s, "proof:") {
				r = append(r, s)
			}
		}
	}
	return r
}
func signature(p *packages.Package, f *ast.FuncDecl) string {
	return render(f.Type) + " | " + types.TypeString(p.TypesInfo.Defs[f.Name].Type(), func(pkg *types.Package) string { return pkg.Path() })
}

// Associate each directive with the ordinal of its loop, independent of line edits.
func loopRules(p *packages.Package, file *ast.File, f *ast.FuncDecl) []string {
	var lines []string
	ordinal := 0
	ast.Inspect(f.Body, func(n ast.Node) bool {
		switch n.(type) {
		case *ast.ForStmt, *ast.RangeStmt:
			ordinal++
			line := p.Fset.PositionFor(n.Pos(), false).Line
			for _, g := range file.Comments {
				if g.Pos() < f.Body.Pos() || g.End() > n.Pos() || p.Fset.PositionFor(g.End(), false).Line+1 != line {
					continue
				}
				for _, r := range rules(&ast.FuncDecl{Doc: g}) {
					lines = append(lines, fmt.Sprintf("%d %s", ordinal, r))
				}
			}
		}
		return true
	})
	return lines
}

// Reattach external clauses before resolving calls. Never silently override
// a different inline contract, even if only one function was requested.
func bind(pkgs []*packages.Package, trusted policy) (policy, error) {
	found := policy{}
	for _, p := range localPackages(pkgs) {
		if len(p.Errors) > 0 {
			return nil, fmt.Errorf("%s", p.Errors[0])
		}
		if p.IllTyped {
			return nil, fmt.Errorf("ill-typed package %s", p.PkgPath)
		}
		for _, file := range p.Syntax {
			for _, d := range file.Decls {
				f, ok := d.(*ast.FuncDecl)
				if !ok {
					continue
				}
				name := qualified(p, f)
				lines := rules(f)
				spec, protected := trusted[name]
				if !protected && (len(lines) == 0 || !slices.Contains(pkgs, p)) {
					continue
				}
				if _, exists := found[name]; exists || f.Body == nil || f.Name.Name == "_" || f.Name.Name == "init" {
					return nil, fmt.Errorf("unsupported or ambiguous contract %s", name)
				}
				sig := signature(p, f)
				loops := loopRules(p, file, f)
				if protected {
					if !slices.Equal(loops, spec.Loops) || sig != spec.Signature || len(spec.Rules) == 0 || len(lines) > 0 && !slices.Equal(lines, spec.Rules) {
						return nil, fmt.Errorf("protected contract mismatch for %s", name)
					}
					if len(lines) == 0 {
						doc := &ast.CommentGroup{}
						for _, s := range spec.Rules {
							doc.List = append(doc.List, &ast.Comment{Text: "// " + s})
						}
						f.Doc = doc
						lines = rules(f)
						if !slices.Equal(lines, spec.Rules) {
							return nil, fmt.Errorf("invalid external rules for %s", name)
						}
					}
				}
				if _, err := contracts(f.Doc); err != nil {
					return nil, fmt.Errorf("%s: %w", name, err)
				}
				found[name] = specification{loops, sig, lines}
			}
		}
	}
	for name := range trusted {
		if _, ok := found[name]; !ok {
			return nil, fmt.Errorf("missing protected function %s", name)
		}
	}
	return found, nil
}

type policyFiles struct{ manifest, public, sig string }

func (a *policyFiles) flags(fs *flag.FlagSet) {
	fs.StringVar(&a.manifest, "contracts", "", "contract manifest")
	fs.StringVar(&a.public, "public", "", "trusted Ed25519 public key")
	fs.StringVar(&a.sig, "signature", "", "detached signature")
}
func decodeFile(path string, n int) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(data) != n {
		return nil, fmt.Errorf("invalid encoded file %s", path)
	}
	return data, nil
}
func (a policyFiles) read() (policy, error) {
	if a == (policyFiles{}) {
		return nil, nil
	}
	key, err := decodeFile(a.public, ed25519.PublicKeySize)
	if err != nil {
		return nil, err
	}
	sig, err := decodeFile(a.sig, ed25519.SignatureSize)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(a.manifest)
	if err != nil {
		return nil, err
	}
	if !ed25519.Verify(key, b, sig) {
		return nil, fmt.Errorf("invalid contract signature")
	}
	var p policy
	if err = json.Unmarshal(b, &p); err != nil || len(p) == 0 {
		return nil, fmt.Errorf("invalid or empty contract manifest")
	}
	return p, nil
}
func createEncoded(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, base64.StdEncoding.EncodeToString(b))
	if e := f.Close(); err == nil {
		err = e
	}
	return err
}
func contractCLI(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("expected export, keygen or sign")
	}
	fs := flag.NewFlagSet("contracts", flag.ContinueOnError)
	var a policyFiles
	a.flags(fs)
	priv := fs.String("private", "", "private seed file")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "keygen":
		if *priv == "" || a.public == "" || *priv == a.public {
			return fmt.Errorf("specify separate -private and -public paths")
		}
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		if err = createEncoded(*priv, key.Seed()); err != nil {
			return err
		}
		return createEncoded(a.public, pub)
	case "export":
		patterns := fs.Args()
		if len(patterns) == 0 {
			patterns = []string{"."}
		}
		pkgs, err := loadOverlay(patterns, nil)
		if err != nil {
			return err
		}
		p, err := bind(pkgs, nil)
		if err != nil {
			return err
		}
		if len(p) == 0 || a.manifest == "" {
			return fmt.Errorf("expected -contracts path and at least one contract")
		}
		return writeJSON(a.manifest, p)
	case "sign":
		seed, err := decodeFile(*priv, ed25519.SeedSize)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(a.manifest)
		if err != nil {
			return err
		}
		return createEncoded(a.sig, ed25519.Sign(ed25519.NewKeyFromSeed(seed), b))
	}
	return fmt.Errorf("unknown contracts operation")
}
