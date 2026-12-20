package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/tools/go/packages"
)

//go:embed routes_mux.go.txt
var muxSource string

//go:embed routes_test.go.txt
var routeTest string

type routeEntry struct {
	Bound    bool          `json:"bound,omitempty"`
	NilGuard string        `json:"nilGuard,omitempty"`
	Context  *routeContext `json:"context,omitempty"`
	Effects  []int         `json:"effectIndexes,omitempty"`
	ID       int           `json:"id"`
	Mux      int           `json:"mux"`
	Site     string        `json:"site"`
	Pattern  string        `json:"pattern"`
	Handler  string        `json:"handler"`
	Mount    bool          `json:"mount,omitempty"`
	Path     []int         `json:"dispatch,omitempty"`
}
type routeGraph struct {
	Handoffs []handoff      `json:"handoffs"`
	Effects  []effectResult `json:"effects,omitempty"`
	Schema   string         `json:"schema"`
	Version  string         `json:"version"`
	Profile  string         `json:"profile"`
	Target   string         `json:"target"`
	Sites    int            `json:"instrumentedSites"`
	Matched  int            `json:"matchedLeaves"`
	Leaves   int            `json:"leaves"`
	Routes   []routeEntry   `json:"registrations"`
	Gaps     []string       `json:"gaps,omitempty"`
}

// Decorate typed registration sites only in the temporary test build.
// Inactive branches do not create edges. A probe stops at a leaf and
// delegates through explicitly mounted child muxes.
func trackMux(p *packages.Package, patch reachOverlay, g *routeGraph) {
	for _, file := range p.Syntax {
		direct := map[*ast.SelectorExpr]bool{}
		ast.Inspect(file, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				if s, ok := ast.Unparen(c.Fun).(*ast.SelectorExpr); ok && len(c.Args) == 2 {
					sel := p.TypesInfo.Selections[s]
					if sel != nil && sel.Kind() == types.MethodVal && types.TypeString(sel.Recv(), nil) == "*net/http.ServeMux" && (s.Sel.Name == "Handle" || s.Sel.Name == "HandleFunc") {
						direct[s] = true
						through := false
						if child, ok := ast.Unparen(c.Args[1]).(*ast.CallExpr); ok && s.Sel.Name == "Handle" {
							for _, arg := range child.Args {
								if types.TypeString(p.TypesInfo.TypeOf(arg), nil) == "*net/http.ServeMux" {
									through = true
								}
							}
						}
						pos := p.Fset.PositionFor(s.Pos(), false)
						site := fmt.Sprintf("%s:%d:%d", filepath.Base(pos.Filename), pos.Line, pos.Column)
						patch.add(p, s.X.Pos(), "gpTracked(")
						suffix := fmt.Sprintf(",%q,%t)", site, through)
						if s.Sel.Name == "HandleFunc" {
							suffix += routeBinding(p, c)
						}
						patch.add(p, s.X.End(), suffix)
						g.Sites++
					}
				}
			}
			if s, ok := n.(*ast.SelectorExpr); ok && !direct[s] && (s.Sel.Name == "Handle" || s.Sel.Name == "HandleFunc") {
				if fn, ok := p.TypesInfo.ObjectOf(s.Sel).(*types.Func); ok && fn.Pkg() != nil && fn.Pkg().Path() == "net/http" {
					g.Gaps = append(g.Gaps, "unsupported registration "+render(s))
				}
			}
			return true
		})
	}
}

func routesCLI(args []string) int {
	fs := flag.NewFlagSet("routes", flag.ContinueOnError)
	verify := fs.Bool("verify", false, "check bound callback targets in the observed context")
	effects := fs.String("effects", "", "link observed paths to effect contracts")
	target := fs.String("target", "", "package registering ServeMux handlers")
	fixture := fs.String("profile", "", "TRUSTED gpProfile fixture, executes application code")
	hook := fs.String("capture", "", "optional function.variable server capture")
	if fs.Parse(args) != nil || fs.NArg() != 1 || *fixture == "" {
		fmt.Fprintln(os.Stderr, "usage: goproof routes [-verify] -profile fixture.go.txt [-target ./api] [-capture serve.server] ./cmd/app")
		return 2
	}
	if *target == "" {
		*target = fs.Arg(0)
	}
	g, err := collectRoutes(fs.Arg(0), *target, *fixture, *hook)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	var rules effectReport
	if *effects != "" {
		rep, err := checkEffects(*effects, []string{*target})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		rules = rep
		g.linkEffects(rep)
	}
	incomplete := false
	if *verify {
		g.verifyTargets(*target, rules)
		for _, r := range g.Routes {
			if !r.Mount && (r.Context == nil || r.Context.Status != "PROVED") {
				incomplete = true
			}
		}
	}
	if json.NewEncoder(os.Stdout).Encode(g) != nil || len(g.Gaps) > 0 || g.Leaves == 0 || incomplete {
		return 2
	}
	return 0
}

func collectRoutes(entry, target, fixture, hook string) (routeGraph, error) {
	g := routeGraph{Schema: "goproof.routes.v1", Version: version, Profile: filepath.Base(fixture)}
	loadOne := func(name string) (*packages.Package, error) {
		ps, err := packages.Load(&packages.Config{Mode: packages.LoadSyntax}, name)
		if err != nil || len(ps) != 1 || ps[0].IllTyped || len(ps[0].GoFiles) == 0 {
			return nil, fmt.Errorf("expected one typed package for %s: %v", name, err)
		}
		return ps[0], nil
	}
	root, err := loadOne(entry)
	if err != nil {
		return g, err
	}
	p, err := loadOne(target)
	if err != nil {
		return g, err
	}
	g.Target = p.PkgPath
	g.Handoffs, err = handoffProofs()
	if err != nil {
		return g, err
	}
	for _, c := range g.Handoffs {
		if c.Status != "PROVED" {
			g.Gaps = append(g.Gaps, "unproved handoff "+c.Function)
		}
	}
	patch := reachOverlay{}
	if hook != "" {
		if err := captureServer(root, hook, patch); err != nil {
			return g, err
		}
	}
	trackMux(p, patch, &g)
	if g.Sites == 0 {
		return g, fmt.Errorf("no supported ServeMux registration sites")
	}
	src, err := os.ReadFile(fixture)
	if err != nil {
		return g, err
	}
	tmp, err := os.MkdirTemp("", "goproof-routes-")
	if err != nil {
		return g, err
	}
	defer os.RemoveAll(tmp)
	files := map[string]string{}
	write := func(virtual string, data []byte) error {
		path := filepath.Join(tmp, fmt.Sprintf("overlay%d.go", len(files)))
		files[virtual] = path
		return os.WriteFile(path, data, 0600)
	}
	if err = patch.install(write); err != nil {
		return g, err
	}
	out := filepath.Join(tmp, "routes.json")
	dir := filepath.Dir(root.GoFiles[0])
	prefix := filepath.Base(tmp)
	pkgImport, qualifier := "gpapi "+strconv.Quote(p.PkgPath), "gpapi."
	if p.PkgPath == root.PkgPath {
		pkgImport, qualifier = "", ""
	}
	test := strings.NewReplacer("PACKAGE", root.Name, "IMPORT", pkgImport, "gpapi.", qualifier, "OUTPUT", strconv.Quote(out)).Replace(routeTest)
	for name, data := range map[string][]byte{
		filepath.Join(filepath.Dir(p.GoFiles[0]), prefix+".go"): []byte(strings.Replace(muxSource, "PACKAGE", p.Name, 1)),
		filepath.Join(dir, prefix+"_test.go"):                   []byte(test),
		filepath.Join(dir, prefix+"_fixture_test.go"):           src,
	} {
		if err = write(name, data); err != nil {
			return g, err
		}
	}
	overlay := filepath.Join(tmp, "overlay.json")
	b, _ := json.Marshal(map[string]any{"Replace": files})
	if err = os.WriteFile(overlay, b, 0600); err != nil {
		return g, err
	}
	var first []byte
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		cmd := exec.CommandContext(ctx, "go", "test", "-vet=off", "-overlay="+overlay, "-count=1", "-timeout=60s", "-run=^TestGoProofRoutes$", ".")
		cmd.Dir = dir
		logs, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			return g, fmt.Errorf("route profile failed: %w: %.1600s", err, logs)
		}
		data, err := os.ReadFile(out)
		if err != nil {
			return g, err
		}
		if err = os.Remove(out); err != nil {
			return g, err
		}
		if i == 1 && !bytes.Equal(first, data) {
			return g, fmt.Errorf("registration or dispatch differed between runs")
		}
		first = data
	}
	var observed struct {
		Routes []routeEntry
		Traces map[int][]int
	}
	if err = json.Unmarshal(first, &observed); err != nil {
		return g, err
	}
	g.Routes = observed.Routes
	reached := map[int]bool{}
	for i, r := range g.Routes {
		if r.Mount {
			continue
		}
		g.Leaves++
		path := observed.Traces[r.ID]
		if len(path) == 0 {
			continue
		}
		g.Matched++
		g.Routes[i].Path = path
		for _, id := range path {
			reached[id] = true
		}
	}
	for _, r := range g.Routes {
		if !reached[r.ID] {
			g.Gaps = append(g.Gaps, fmt.Sprintf("dispatch not observed for registration %d", r.ID))
		}
	}
	return g, nil
}

func (patch reachOverlay) install(write func(string, []byte) error) error {
	for filename, edits := range patch {
		data, err := os.ReadFile(filename)
		if err != nil {
			return err
		}
		slices.SortFunc(edits, func(a, b reachInsert) int { return b.pos - a.pos })
		for _, e := range edits {
			if e.pos < 0 || e.pos > len(data) {
				return fmt.Errorf("source changed")
			}
			data = slices.Insert(data, e.pos, []byte(e.text)...)
		}
		if err = write(filename, data); err != nil {
			return err
		}
	}
	return nil
}
