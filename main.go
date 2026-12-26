package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/types"
	"math"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/tools/go/packages"
)

type options struct {
	skipped    *int
	effectFile string
	deps       string
	probeFile  string
	http       bool
	auto       bool
	extended   bool
	unroll     int
	plan       *proofPlan
	jobs       int
	trusted    policy
	overlay    map[string][]byte

	cross                     string
	mode, solver, dir, filter string
	timeout                   time.Duration
	cache                     *cache
	write, infer              bool
}
type result struct {
	invalidContract bool
	Handoff         *handoff         `json:"handoff,omitempty"`
	Effects         []effectResult   `json:"effects,omitempty"`
	Conditions      []httpCondition  `json:"conditions,omitempty"`
	Native          *nativeEvidence  `json:"native,omitempty"`
	Partial         *httpProof       `json:"partial,omitempty"`
	Auto            *automaticReport `json:"auto,omitempty"`
	Reused          []string         `json:"reused,omitempty"`
	location        *location
	Properties      int `json:"properties,omitempty"`

	Cached   bool              `json:"cached,omitempty"`
	Edit     *edit             `json:"edit,omitempty"`
	Trace    []string          `json:"trace,omitempty"`
	Function string            `json:"function"`
	Status   string            `json:"status"`
	Reason   string            `json:"reason,omitempty"`
	Inputs   map[string]string `json:"inputs,omitempty"`
}

type clause struct {
	expr     ast.Expr
	text     string
	requires bool
}

func contracts(doc *ast.CommentGroup) ([]clause, error) {
	if doc == nil {
		return nil, nil
	}
	var out []clause
	for _, c := range doc.List {
		s := strings.TrimSpace(strings.TrimPrefix(c.Text, "//"))
		if !strings.HasPrefix(s, "proof:") {
			continue
		}
		parts := strings.Fields(s)
		var e ast.Expr
		var err error
		switch parts[0] {
		case "proof:concurrent":
			if len(parts) != 1 {
				return nil, fmt.Errorf("invalid directive %s", s)
			}
			e = ast.NewIdent("true")
		case "proof:transition":
			e, err = transition(parts)
		case "proof:requires", "proof:ensures", "proof:invariant":
			e, err = parser.ParseExpr(strings.TrimSpace(s[len(parts[0]):]))
		default:
			return nil, fmt.Errorf("invalid directive %s", s)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s, err)
		}
		if _, literal := ast.Unparen(e).(*ast.BasicLit); literal {
			return nil, fmt.Errorf("%s: expected boolean expression", s)
		}
		if parts[0] == "proof:invariant" {
			out = append(out, clause{e, s, true})
		}
		out = append(out, clause{e, s, parts[0] == "proof:requires"})
	}
	return out, nil
}

const modelPath = "goproof/models"

func loadOverlay(patterns []string, overlay map[string][]byte) ([]*packages.Package, error) {
	return load(patterns, &packages.Config{Mode: packages.LoadSyntax, Overlay: overlay})
}
func scan(patterns []string, solver string, timeout time.Duration) []result {
	return options{mode: "verify", solver: solver, timeout: timeout}.scan(patterns)
}
func (o options) scan(patterns []string) []result {
	cfg := &packages.Config{Mode: packages.LoadSyntax, Overlay: o.overlay}
	if o.trusted != nil {
		o.cache = nil
	}
	var sources snapshot
	if o.cache != nil || o.write {
		cfg.ParseFile = sources.parse
	}
	var deps []string
	if o.deps != "" {
		if o.trusted != nil {
			return []result{{Function: "packages", Status: "UNKNOWN", Reason: "cannot extend the scope of a signed policy"}}
		}
		deps = strings.Split(o.deps, ",")
		o.cache = nil
	}
	pkgs, err := load(patterns, cfg, deps...)
	if err != nil {
		return []result{{Function: "packages", Status: "UNKNOWN", Reason: err.Error()}}
	}
	if o.trusted != nil {
		if _, err := bind(pkgs, o.trusted); err != nil {
			return []result{{Function: "contracts", Status: "UNKNOWN", Reason: err.Error()}}
		}
	}
	rows := o.scanLoaded(pkgs, &sources)
	if o.effectFile != "" {
		if !o.http || o.trusted != nil {
			return []result{{Function: "effects", Status: "UNKNOWN", Reason: "effect contracts require verify -http without signed policy"}}
		}
		rep, err := effectsLoaded(o.effectFile, pkgs)
		if err != nil {
			return []result{{Function: "effects", Status: "UNKNOWN", Reason: err.Error()}}
		}
		rows = rep.attach(rows)
	}
	if o.probeFile != "" {
		if err := o.replayHTTP(pkgs, rows); err != nil {
			return append(rows, result{Function: "http-cases", Status: "UNKNOWN", Reason: err.Error()})
		}
	}
	return rows
}
func (o options) scanLoaded(pkgs []*packages.Package, sources *snapshot) []result {
	if o.write {
		count := 0
		for _, p := range pkgs {
			for _, file := range p.Syntax {
				for _, d := range file.Decls {
					if f, ok := d.(*ast.FuncDecl); ok && o.matches(p, f) {
						count++
					}
				}
			}
		}
		if o.filter == "" || count != 1 {
			return []result{{Function: "packages", Status: "UNKNOWN", Reason: "-write requires -func matching exactly one function"}}
		}
	}
	if o.mode == "verify" || o.mode == "coverage" {
		o.plan = o.prepare(pkgs)
	}
	var out []result
	var tasks []func()
	for _, p := range pkgs {
		if len(p.Errors) > 0 || p.IllTyped {
			msg := "ill-typed package"
			if len(p.Errors) > 0 {
				msg = p.Errors[0].Error()
			}
			out = append(out, result{Function: p.PkgPath, Status: "UNKNOWN", Reason: msg})
			continue
		}
		var idx *index
		if o.cache != nil {
			idx = sources.index(p)
		}
		for _, file := range p.Syntax {
			for _, d := range file.Decls {
				f, ok := d.(*ast.FuncDecl)
				if !ok {
					continue
				}
				if !o.matches(p, f) {
					continue
				}
				cs, err := contracts(f.Doc)
				name := qualified(p, f)
				loc := locate(p, f)
				if o.mode == "coverage" && f.Body == nil {
					continue
				}
				if err != nil {
					out = append(out, result{invalidContract: true, location: loc, Function: name, Status: "UNKNOWN", Reason: err.Error()})
					continue
				}
				if o.http && len(cs) == 0 && httpHandler(p, f) {
					slot := len(out)
					out = append(out, result{})
					tasks = append(tasks, func() {
						r := o.verifyHTTP(p, f, name)
						r.location = loc
						out[slot] = r
					})
					continue
				}
				if o.auto && len(cs) == 0 && (autoEligible(p, f) || o.extended && f.Body != nil && f.Name.Name != "_" && f.Name.Name != "init") {
					slot := len(out)
					out = append(out, result{})
					tasks = append(tasks, func() {
						r := o.autoVerify(p, f, name)
						r.location = loc
						out[slot] = r
					})
					continue
				}
				if len(cs) == 0 && o.mode != "suggest" {
					if o.skipped != nil {
						(*o.skipped)++
					}
					if o.mode == "coverage" {
						out = append(out, result{location: loc, Function: name, Status: "UNCOVERED"})
					}
					continue
				}
				switch o.mode {
				case "certify", "check":
					out = append(out, o.certificate(p, f, cs, name))
				case "suggest", "infer", "fix":
					if o.mode == "suggest" && len(cs) > 0 {
						continue
					}
					if o.write {
						raw, ok := sources.files.Load(file)
						now, err := os.ReadFile(p.Fset.PositionFor(f.Pos(), false).Filename)
						if !ok || err != nil || !bytes.Equal(raw.([]byte), now) {
							return []result{{Function: name, Status: "UNKNOWN", Reason: "source changed during analysis"}}
						}
					}
					r := o.propose(p, f, cs, name)
					if r.Status != "" {
						out = append(out, r)
					}
				default:
					slot := len(out)
					out = append(out, result{})
					props := 0
					if o.mode == "coverage" {
						props = len(loopRules(p, file, f))
						for _, c := range cs {
							if !c.requires {
								props++
							}
						}
					}
					tasks = append(tasks, func() {
						r := o.verifyFunction(p, f, name, cs, idx)
						r.location = loc
						r.Properties = props
						out[slot] = r
					})
				}
			}
		}
	}
	parallel(tasks, o.jobs)
	if len(out) == 0 {
		return []result{{Function: "packages", Status: "UNKNOWN", Reason: "no matching functions or contracts"}}
	}
	return out
}

func (o options) verifyFunction(p *packages.Package, f *ast.FuncDecl, name string, cs []clause, idx *index) result {
	path := ""
	if idx != nil {
		if fn, ok := p.TypesInfo.Defs[f.Name].(*types.Func); ok {
			path = idx.path(o.cache, fn, name)
			if hit, ok := cached(path, name); ok {
				return hit
			}
		}
	}
	if o.plan != nil {
		fn, _ := p.TypesInfo.Defs[f.Name].(*types.Func)
		if r, ok := o.plan.checked[fn]; ok {
			return r
		}
	}
	if o.deps != "" && o.plan != nil && len(o.plan.relations) > 0 {
		modular := *o.plan
		modular.useRelations = true
		r := verifyMode(p, f, name, cs, o.solver, o.timeout, nil, o.cross, false, &modular)
		if r.Status == "VERIFIED" {
			return r
		}
	}
	r := verifyMode(p, f, name, cs, o.solver, o.timeout, o.cache, o.cross, false, o.plan)
	if o.infer && r.Status == "UNKNOWN" {
		search := o
		search.mode = "infer"
		if candidate := search.propose(p, f, cs, name); candidate.Status == "PROPOSED" {
			r.Status = "VERIFIED"
			r.Reason = "proved with inferred invariant"
			r.Edit = candidate.Edit
		}
	}
	// Only successes are location independent. Failed traces and diagnostic
	// lines are regenerated from the current source, even on a VC cache hit.
	if path != "" && r.Status == "VERIFIED" && r.Edit == nil {
		saved := r
		saved.Cached = false
		if err := writeJSON(path, record{saved, checksum(path, saved)}); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	return r
}

func (o options) matches(p *packages.Package, f *ast.FuncDecl) bool {
	return o.filter == "" || o.filter == f.Name.Name || o.filter == qualified(p, f)
}
func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-version":
			fmt.Println("goproof", version)
			return
		case "help", "--help", "-h":
			fmt.Println(usage)
			return
		case "scan":
			os.Exit(scanCLI(os.Args[2:], os.Stdout, os.Stderr))
		case "effects":
			os.Exit(effectsCLI(os.Args[2:]))
		case "routes":
			os.Exit(routesCLI(os.Args[2:]))
		case "doctor":
			os.Exit(doctor(os.Args[2:]))
		}
	}
	if len(os.Args) > 1 && os.Args[1] == "reach" {
		os.Exit(reachCLI(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "graph" {
		if err := graphCLI(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "contracts" {
		if err := contractCLI(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "audit" {
		os.Exit(auditCLI(os.Args[2:]))
	}
	if len(os.Args) < 2 || !slices.Contains([]string{"mcp", "lsp", "coverage", "verify", "suggest", "infer", "fix", "certify", "check"}, os.Args[1]) {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	o := options{mode: os.Args[1]}
	fs := flag.NewFlagSet(o.mode, flag.ExitOnError)
	fs.StringVar(&o.filter, "func", "", "function name, optionally package-qualified")
	var cacheDir string
	var files policyFiles
	var threshold float64
	var reportMode bool
	if o.mode == "verify" {
		fs.BoolVar(&reportMode, "report", false, "emit versioned JSON with counts, exit code and results")
		fs.StringVar(&o.effectFile, "effects", "", "check JSON order contracts with -http")
		fs.StringVar(&o.deps, "deps", "", "comma-separated import paths of additional dependencies to type-check from source")
		fs.BoolVar(&o.http, "http", false, "check net/http handlers with query values up to 20 bytes")
		fs.StringVar(&o.probeFile, "http-cases", "", "execute trusted package tests for JSON cases with -http (runs project code)")
		fs.BoolVar(&o.extended, "extended", false, "include additional signatures in automatic safety analysis (implies -auto)")
		fs.BoolVar(&o.auto, "auto", false, "check unannotated scalar helpers and infer proved postconditions without assumptions")
		fs.IntVar(&o.unroll, "unroll", 16, "loop unfolding limit without an invariant (1..16, shorter limits bypass cache)")
	}
	if o.mode == "coverage" {
		fs.Float64Var(&threshold, "min", 0, "minimum verified function percentage")
	}
	fs.IntVar(&o.jobs, "j", min(4, runtime.GOMAXPROCS(0)), "parallel verification workers")
	switch o.mode {
	case "mcp", "lsp":
		files.flags(fs)
		if o.mode == "lsp" {
			fs.StringVar(&cacheDir, "cache", "", "trusted incremental cache")
		}
	case "verify", "coverage":
		files.flags(fs)
		fs.StringVar(&o.cross, "cvc5", "", "require a second solver (bypasses cache)")
		fs.BoolVar(&o.infer, "infer", false, "try induction templates for unresolved loops without editing source")
		fs.StringVar(&cacheDir, "cache", "", "trusted directory for incremental verification")
	case "certify", "check":
		fs.StringVar(&o.dir, "dir", ".goproof/proofs", "certificate directory")
	default:
		fs.BoolVar(&o.write, "write", false, "apply one verified edit selected by -func")
	}
	jsonMode := fs.Bool("json", false, "emit JSON")
	solver := fs.String("z3", defaultZ3(), "Z3 executable")
	timeout := fs.Duration("timeout", 5*time.Second, "solver deadline per function")
	if err := fs.Parse(os.Args[2:]); err != nil {
		os.Exit(2)
	}
	o.auto = o.auto || o.extended
	if o.mode == "verify" && (o.unroll < 1 || o.unroll > 16) {
		fmt.Fprintln(os.Stderr, "-unroll must be between 1 and 16")
		os.Exit(2)
	}
	patterns := fs.Args()
	if len(patterns) == 0 {
		patterns = []string{"."}
	}
	o.solver, o.timeout = *solver, *timeout
	if o.jobs < 1 || *timeout <= 0 || math.IsNaN(threshold) || threshold < 0 || threshold > 100 {
		fmt.Fprintln(os.Stderr, "invalid worker count, deadline or coverage threshold")
		os.Exit(2)
	}
	var err error
	o.trusted, err = files.read()
	if err != nil || o.trusted != nil && (o.infer || o.auto || o.http) {
		if err == nil {
			err = fmt.Errorf("inference disabled under signed policy")
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if cacheDir != "" && o.cross == "" && o.trusted == nil && (o.unroll == 0 || o.unroll == 16) {
		var err error
		o.cache, err = newCache(cacheDir, o.solver)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	if o.mode == "mcp" || o.mode == "lsp" {
		if err := serve(o, patterns, os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return
	}
	results := o.scan(patterns)
	var output any = results
	code := 0
	if o.mode == "verify" {
		summary := reportFor(results)
		code = summary.ExitCode
		if reportMode {
			output = summary
			*jsonMode = true
		}
	}
	if o.mode == "coverage" {
		c := coverage(results)
		output = c
		if !*jsonMode {
			fmt.Printf("%d/%d verified (%.2f%%), %d annotated, %d/%d properties proved, %d failed, %d unknown\n", c.Verified, c.Functions, c.Percent, c.Annotated, c.Proved, c.Properties, c.Failed, c.Unknown)
		}
		if c.Percent < threshold {
			code = 1
		}
	}
	if *jsonMode {
		if err := json.NewEncoder(os.Stdout).Encode(output); err != nil {
			os.Exit(2)
		}
	}

	for _, r := range results {
		if !*jsonMode {
			fmt.Print(r.Status, " ", r.Function)
			if r.Auto != nil {
				fmt.Printf(" [auto: %s, %d rejected]", r.Auto.Scope, r.Auto.Rejected)
			}
			for _, c := range r.Conditions {
				fmt.Printf(" [proved if %s]", c.When)
			}
			if r.Cached {
				fmt.Print(" (cached)")
			}
			if len(r.Reused) > 0 {
				fmt.Print(" (reused ", strings.Join(r.Reused, ", "), ")")
			}
			if r.Reason != "" {
				fmt.Print(" — ", r.Reason)
			}
			if len(r.Inputs) > 0 {
				fmt.Print(" ", r.Inputs)
			}
			if len(r.Trace) > 0 {
				fmt.Print("\n  ", strings.Join(r.Trace, " → "))
			}
			fmt.Println()
			if r.Auto != nil {
				for _, rule := range r.Auto.Contracts {
					fmt.Println("  //", rule)
				}
			}
			if h := r.Handoff; h != nil {
				fmt.Println("  handoff", h.Status, h.Property)
			}
			for _, e := range r.Effects {
				fmt.Println("  effect", e.Status, e.Rule.Function, "->", e.Rule.Effect, e.Reason)
			}
			if r.Partial != nil {
				if r.Partial.PrefixLine != 0 {
					fmt.Printf("  checked entry through line %d\n", r.Partial.PrefixLine)
				}
				for _, helper := range r.Partial.Helpers {
					fmt.Printf("  writer %s arg %d: %s -> %s\n", helper.Function, helper.WriterArg, helper.In, helper.Out)
				}
				for _, site := range r.Partial.Responses {
					fmt.Println("  checked response", site)
				}
				for _, limit := range r.Partial.Boundaries {
					fmt.Println("  stopped at", limit)
				}
			}
			if r.Edit != nil {
				fmt.Printf("  %s:%d %q -> %q\n", r.Edit.File, r.Edit.Offset, r.Edit.Before, r.Edit.After)
			}
		}
		if o.mode == "verify" {
			continue
		}
		if r.Status == "UNKNOWN" || r.Status == "PARTIAL" {
			code = 2
		} else if r.Status == "FAILED" && code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}
