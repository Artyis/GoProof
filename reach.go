package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/tools/go/packages"
)

//go:embed reach_test.go.txt
var reachTemplate string

type reachRow struct {
	Function    string   `json:"function"`
	Status      string   `json:"status"`
	Original    string   `json:"originalPanic,omitempty"`
	Panic       string   `json:"observedPanic,omitempty"`
	Code        int      `json:"httpStatus,omitempty"`
	Entered     bool     `json:"entered"`
	Changed     []string `json:"nilToNonNil,omitempty"`
	Site        string   `json:"site,omitempty"`
	Operand     string   `json:"operand,omitempty"`
	BaselineNil bool     `json:"baselineNil,omitempty"`
	Hits        int      `json:"siteHits,omitempty"`
	NilHits     int      `json:"nilHits,omitempty"`
}
type reachReport struct {
	Construction []constructionFact `json:"nonNilAtConstruction,omitempty"`
	Schema       string             `json:"schema"`
	Version      string             `json:"version"`
	Profile      string             `json:"profile"`
	Runs         int                `json:"runs"`
	Counts       map[string]int     `json:"counts"`
	Results      []reachRow         `json:"results"`
}

func reachCLI(args []string) int {
	fs := flag.NewFlagSet("reach", flag.ContinueOnError)
	base := fs.String("baseline", "", "verify -http-cases JSON report")
	fixture := fs.String("profile", "", "TRUSTED Go test fixture, executes code with user permissions")
	recheck := fs.Bool("recheck", false, "also execute original direct probes (trusted baseline only)")
	target := fs.String("target", "", "handler package")
	hook := fs.String("capture", "", "optional function.variable to observe an http.Server before serving")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *base == "" || *fixture == "" || fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: goproof reach -baseline report.json -profile profile.go.txt [-target ./api] [-capture serve.server] ./cmd/app")
		return 2
	}
	if *target == "" {
		*target = fs.Arg(0)
	}
	rep, err := runReach(*base, *fixture, *target, *hook, fs.Arg(0), *recheck)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if json.NewEncoder(os.Stdout).Encode(rep) != nil {
		return 2
	}
	if rep.Counts["UNKNOWN"] > 0 || rep.Counts["NOT_OBSERVED"] > 0 || rep.Counts["ENTRY_DIFFERS"] > 0 {
		return 2
	}
	if rep.Counts["REPRODUCED"] > 0 {
		return 1
	}
	return 0
}

type reachProbe struct {
	Code  int
	Panic string
}
type reachInsert struct {
	pos  int
	text string
}
type reachOverlay map[string][]reachInsert

func (patch reachOverlay) add(p *packages.Package, at token.Pos, src string) {
	pos := p.Fset.PositionFor(at, false)
	patch[pos.Filename] = append(patch[pos.Filename], reachInsert{pos.Offset, src})
}

// Observe only nilness. No field value or authorization header is logged.
// The direct probe starts from new(T), except fields explicitly initialized.
func reachMarkers(n *node, c httpCase, marker string) string {
	var code strings.Builder
	fmt.Fprintf(&code, "println(%q);", marker)
	recv := n.fn.Signature().Recv()
	if recv == nil || recv.Name() == "" || recv.Name() == "_" {
		return code.String()
	}
	typ := recv.Type()
	if ptr, ok := typ.(*types.Pointer); ok {
		typ = ptr.Elem()
		fmt.Fprintf(&code, "if %s!=nil{", recv.Name())
	}
	used := map[string]bool{}
	ast.Inspect(n.decl.Body, func(a ast.Node) bool {
		if sel, ok := a.(*ast.SelectorExpr); ok && directField(n.pkg, sel, recv) {
			used[sel.Sel.Name] = true
		}
		return true
	})
	var visit func(types.Type, string, int)
	visit = func(typ types.Type, prefix string, depth int) {
		st, ok := typ.Underlying().(*types.Struct)
		if !ok || depth > 2 {
			return
		}
		for f := range st.Fields() {
			if f.Embedded() || f.Name() == "_" || !f.Exported() && f.Pkg() != n.pkg.Types || depth == 0 && (!used[f.Name()] || c.Fields[f.Name()] != "") {
				continue
			}
			key := prefix + f.Name()
			switch f.Type().Underlying().(type) {
			case *types.Pointer, *types.Interface, *types.Signature:
				fmt.Fprintf(&code, "if %s.%s!=nil{println(%q)};", recv.Name(), key, marker+"="+key)
			case *types.Struct:
				visit(f.Type(), key+".", depth+1)
			}
		}
	}
	visit(typ, "", 0)
	if _, ok := recv.Type().(*types.Pointer); ok {
		code.WriteString("};")
	}
	return code.String()
}

func captureServer(p *packages.Package, hook string, patch reachOverlay) error {
	count := 0
	for _, file := range p.Syntax {
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Recv != nil {
				continue
			}
			for _, stmt := range fn.Body.List {
				a, ok := stmt.(*ast.AssignStmt)
				if !ok || a.Tok != token.DEFINE || len(a.Lhs) != 1 {
					continue
				}
				id, ok := a.Lhs[0].(*ast.Ident)
				if !ok || fn.Name.Name+"."+id.Name != hook || types.TypeString(p.TypesInfo.TypeOf(id), nil) != "net/http.Server" {
					continue
				}
				patch.add(p, a.End(), ";if gpCapture!=nil{gpCapture(&"+id.Name+");return nil}")
				patch.add(p, file.End(), "\nvar gpCapture func(*http.Server)\n")
				count++
			}
		}
	}
	if count != 1 {
		return fmt.Errorf("expected exactly one http.Server capture, found %d", count)
	}
	return nil
}

func runReach(base, fixture, target, hook, entry string, recheck bool) (reachReport, error) {
	rep := reachReport{Schema: "goproof.reach.v1", Version: version, Profile: filepath.Base(fixture), Counts: map[string]int{}}
	raw, err := os.ReadFile(base)
	if err != nil {
		return rep, err
	}
	var old verificationReport
	if err = json.Unmarshal(raw, &old); err != nil || old.Schema != "goproof.verify.v1" {
		return rep, fmt.Errorf("invalid baseline")
	}
	src, err := os.ReadFile(fixture)
	if err != nil {
		return rep, err
	}
	pkgs, err := load([]string{target}, &packages.Config{Mode: packages.LoadSyntax})
	if err != nil || len(pkgs) != 1 || pkgs[0].IllTyped {
		return rep, fmt.Errorf("invalid handler package %s: %v", target, err)
	}
	graph := buildGraph(pkgs)
	roots, err := load([]string{entry}, &packages.Config{Mode: packages.LoadSyntax})
	if err != nil || len(roots) != 1 || roots[0].IllTyped || len(roots[0].GoFiles) == 0 {
		return rep, fmt.Errorf("invalid profile package %s: %v", entry, err)
	}
	root := roots[0]
	patch := reachOverlay{}
	if hook != "" {
		rep.Construction = constructionFacts(root, hook, pkgs[0])
		if err := captureServer(root, hook, patch); err != nil {
			return rep, err
		}
	}
	methods := map[string]*node{}
	for _, n := range graph.Nodes {
		if n.Root && httpHandler(n.pkg, n.decl) {
			methods[n.Name] = n
		}
	}
	dir, err := os.MkdirTemp("", "goproof-reach-")
	if err != nil {
		return rep, err
	}
	defer os.RemoveAll(dir)
	marker := filepath.Base(dir) + ":"
	var cases []httpCase
	for _, row := range old.Results {
		e := row.Native
		if e == nil {
			continue
		}
		n := methods[row.Function]
		if n == nil || e.Runs != 2 || e.Unstable || e.Case.Function != row.Function || (e.Panic != "" && row.Status != "FAILED") {
			return rep, fmt.Errorf("inconsistent evidence for %s", row.Function)
		}
		delete(methods, row.Function)
		patch.add(n.pkg, n.decl.Body.Lbrace+1, reachMarkers(n, e.Case, fmt.Sprintf("%s%d", marker, len(cases))))
		cases = append(cases, e.Case)
		rep.Results = append(rep.Results, reachRow{Function: row.Function, Original: e.Panic})
	}
	if !slices.ContainsFunc(rep.Results, func(r reachRow) bool { return r.Original != "" }) {
		return rep, fmt.Errorf("no stable panic witnesses")
	}
	data, err := json.Marshal(cases)
	if err != nil {
		return rep, err
	}
	pkgDir := filepath.Dir(root.GoFiles[0])
	files := map[string]string{}
	write := func(virtual string, data []byte) error {
		real := filepath.Join(dir, fmt.Sprintf("overlay%d.go", len(files)))
		files[virtual] = real
		return os.WriteFile(real, data, 0600)
	}
	sitePkgs := localPackages(pkgs)
	// External dependencies are normally loaded without syntax. Only load
	// source packages owning a matching file and directly imported by target.
	for path, dep := range pkgs[0].Imports {
		if len(dep.Syntax) > 0 {
			continue
		}
		matched := false
		for _, file := range dep.GoFiles {
			for _, row := range rep.Results {
				if strings.Contains(row.Original, " at "+filepath.Base(file)+":") {
					matched = true
				}
			}
		}
		if matched {
			if extra, err := packages.Load(&packages.Config{Mode: packages.LoadSyntax}, path); err == nil {
				sitePkgs = append(sitePkgs, extra...)
			}
		}
	}
	addSiteProbes(sitePkgs, rep.Results, marker, patch)
	if err = patch.install(write); err != nil {
		return rep, err
	}
	tr := &replayTrace{marker: marker, files: files}
	if recheck {
		manifest := filepath.Join(dir, "cases.json")
		if err = os.WriteFile(manifest, data, 0600); err != nil {
			return rep, err
		}
		direct := make([]result, len(cases))
		for i, c := range cases {
			direct[i] = result{Function: c.Function, Auto: &automaticReport{}}
		}
		opts := options{mode: "verify", http: true, probeFile: manifest}
		if err = opts.replayHTTP(pkgs, direct, tr); err != nil {
			return rep, err
		}
		for i, r := range direct {
			expected := &rep.Results[i]
			if r.Native.Unstable || r.Native.Panic != expected.Original {
				return rep, fmt.Errorf("stale or unstable baseline for %s", r.Function)
			}
			if expected.Site == "" {
				continue
			}
			expected.BaselineNil = true
			for _, log := range tr.logs {
				body, err := tr.segment(log, i)
				if err != nil {
					return rep, err
				}
				if !strings.Contains(body, marker+"site:"+expected.Site+"=nil\n") || !strings.Contains(body, fmt.Sprintf("%s%d\n", marker, i)) {
					expected.BaselineNil = false
				}
			}
		}
	}
	output := filepath.Join(dir, "results")
	tmpl, imp := reachTemplate, `gphttp "net/http"`
	if root.PkgPath == "net/http" {
		tmpl, imp = strings.ReplaceAll(tmpl, "gphttp.", ""), ""
	}
	test := fmt.Sprintf(tmpl, root.Name, imp, string(data), marker, output)
	if err = write(filepath.Join(pkgDir, filepath.Base(dir)+"_test.go"), []byte(test)); err != nil {
		return rep, err
	}
	if err = write(filepath.Join(pkgDir, filepath.Base(dir)+"_fixture_test.go"), src); err != nil {
		return rep, err
	}
	overlay := filepath.Join(dir, "overlay.json")
	b, _ := json.Marshal(map[string]any{"Replace": files})
	if err = os.WriteFile(overlay, b, 0600); err != nil {
		return rep, err
	}
	var prev []reachRow
	for run := 0; run < 2; run++ {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		cmd := exec.CommandContext(ctx, "go", "test", "-v", "-vet=off", "-overlay="+overlay, "-count=1", "-timeout=60s", "-run=^TestGoProofReach$", ".")
		cmd.Dir = pkgDir
		log, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			return rep, fmt.Errorf("profile failed: %w: %.1800s", err, bytes.TrimSpace(log))
		}
		data, err := os.ReadFile(output)
		if err != nil {
			return rep, err
		}
		if err = os.Remove(output); err != nil {
			return rep, err
		}
		var probes []reachProbe
		if json.Unmarshal(data, &probes) != nil || len(probes) != len(cases) {
			return rep, fmt.Errorf("incomplete observations")
		}
		rows := slices.Clone(rep.Results)
		for i, p := range probes {
			r := &rows[i]
			r.Code, r.Panic = p.Code, p.Panic
			tag := fmt.Sprintf("%s%d", marker, i)
			body, err := tr.segment(string(log), i)
			if err != nil {
				return rep, err
			}
			if r.Site != "" {
				prefix := marker + "site:" + r.Site
				r.NilHits = strings.Count(body, prefix+"=nil\n")
				r.Hits = strings.Count(body, prefix+"=set\n") + r.NilHits
			}
			for _, line := range strings.Split(body, "\n") {
				if line == tag {
					r.Entered = true
				}
				if key, ok := strings.CutPrefix(line, tag+"="); ok {
					r.Changed = append(r.Changed, key)
				}
			}
			if run == 1 {
				r.Status = classifyReach(prev[i], *r)
				rep.Counts[r.Status]++
			}
		}
		prev = rows
		rep.Runs++
	}
	rep.Results = prev
	return rep, nil
}

func classifyReach(a, b reachRow) string {
	if !a.Entered || !b.Entered || a.Hits != b.Hits || a.NilHits != b.NilHits || a.Code != b.Code || a.Panic != b.Panic || !slices.Equal(a.Changed, b.Changed) {
		return "UNKNOWN"
	}
	if b.Panic != "" {
		if b.Panic == b.Original {
			return "REPRODUCED"
		}
		return "UNKNOWN"
	}
	if b.Original == "" {
		return "OBSERVED"
	}
	if a.BaselineNil && b.BaselineNil && b.Hits > 0 && b.NilHits == 0 {
		return "NONNIL_AT_SITE"
	}
	if b.NilHits > 0 {
		return "UNKNOWN"
	}
	if len(b.Changed) > 0 {
		return "ENTRY_DIFFERS"
	}
	return "NOT_OBSERVED"
}
