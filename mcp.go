package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var tools = []struct{ name, desc, mode string }{
	{"verify", "Verify all or one contracted function", "verify"},
	{"verify_http", "Check HTTP handlers, retaining partial proof scopes and unknown boundaries", "http"},
	{"coverage", "Measure proof coverage across the selected packages", "coverage"},
	{"counterexample", "Get failing inputs and traces for a function", "verify"},
	{"explain", "Explain the verification result with contract clauses and evidence", "verify"},
	{"suggest_contract", "Suggest a checked contract for one unannotated function", "suggest"},
	{"suggest_fix", "Suggest a checked repair for one failing function", "fix"},
	{"infer", "Infer a loop invariant for one function", "infer"},
	{"verify_patch", "Verify a full replacement Go file in memory, retaining contracts and imports", "patch"},
	{"graph", "List module-local, external, dynamic and recursive calls", "graph"},
	{"analyze", "Analyze implicit safety properties and SSA findings", "audit"},
	{"generate_test", "Render audit regression tests without running them", "tests"},
}

func toolList() []object {
	var out []object
	for _, t := range tools {
		props := object{}
		required := []string{}
		switch t.mode {
		case "patch":
			required = []string{"path", "source"}
			for _, k := range required {
				props[k] = object{"type": "string"}
			}
		case "audit":
			props["entry"] = object{"type": "string", "description": "Optional fully qualified SSA entry for context analysis"}
		case "coverage", "tests", "graph":
		default:
			props["function"] = object{"type": "string"}
			if t.name != "verify" && t.name != "verify_http" {
				required = []string{"function"}
			}
		}
		out = append(out, object{"name": t.name, "description": t.desc, "inputSchema": object{"type": "object", "properties": props, "required": required, "additionalProperties": false}, "annotations": object{"readOnlyHint": true}})
	}
	return out
}
func (s *server) call(raw json.RawMessage) (object, error) {
	var q struct {
		Name      string
		Arguments map[string]string
	}
	if err := json.Unmarshal(raw, &q); err != nil {
		return nil, err
	}
	for i, t := range tools {
		if t.name != q.Name {
			continue
		}
		schema := toolList()[i]["inputSchema"].(object)
		for k := range q.Arguments {
			if schema["properties"].(object)[k] == nil {
				return nil, fmt.Errorf("unexpected argument %s", k)
			}
		}
		for _, k := range schema["required"].([]string) {
			if q.Arguments[k] == "" {
				return nil, fmt.Errorf("missing %s", k)
			}
		}
		value, err := s.invoke(t.name, t.mode, q.Arguments)
		b, e := json.Marshal(value)
		if e != nil {
			return nil, e
		}
		if err != nil {
			b = []byte(err.Error())
		}
		return object{"content": []object{{"type": "text", "text": string(b)}}, "isError": err != nil}, nil
	}
	return nil, fmt.Errorf("unknown tool")
}
func (s *server) invoke(name, mode string, args map[string]string) (any, error) {
	o := s.options
	o.mode = mode
	o.filter = args["function"]
	switch mode {
	case "audit", "tests", "graph":
		pkgs, err := loadOverlay(s.patterns, nil)
		if err != nil {
			return nil, err
		}
		if o.trusted != nil {
			if _, err := bind(pkgs, o.trusted); err != nil {
				return nil, err
			}
		}
		if mode == "graph" {
			return checkedGraph(pkgs)
		}
		r, err := analyzeFrom(pkgs, o, args["entry"])
		if err != nil {
			return nil, err
		}
		if mode == "tests" {
			return r.TestSources()
		}
		return r, nil
	case "http":
		if o.trusted != nil {
			return nil, fmt.Errorf("HTTP inference disabled under signed policy")
		}
		o.mode = "verify"
		o.http = true
		return reportFor(o.scan(s.patterns)), nil
	case "patch":
		return s.patch(args["path"], []byte(args["source"]))
	case "coverage":
		return coverage(o.scan(s.patterns)), nil
	case "infer":
		if o.trusted != nil {
			return nil, fmt.Errorf("use verify_patch for signed contracts")
		}
	}
	if name == "explain" {
		pkgs, err := loadOverlay(s.patterns, nil)
		if err != nil {
			return nil, err
		}
		specs, err := bind(pkgs, o.trusted)
		if err != nil {
			return nil, err
		}
		for key := range specs {
			if key != o.filter && !strings.HasSuffix(key, "."+o.filter) {
				delete(specs, key)
			}
		}
		return object{"contracts": specs, "results": o.scanLoaded(pkgs, &snapshot{})}, nil
	}
	rows := o.scan(s.patterns)
	if name == "counterexample" {
		rows = slices.DeleteFunc(rows, func(r result) bool { return r.Status == "VERIFIED" })
	}
	return rows, nil
}

func localFile(path string) (string, error) {
	if !filepath.IsLocal(path) || filepath.Ext(path) != ".go" {
		return "", fmt.Errorf("expected local Go file")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	// Normalize the workspace root (e.g. RUNNER~1 on Windows) once.
	// A link below that root must still fail closed.
	root, err := os.Getwd()
	if err != nil {
		return "", err
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil || real != filepath.Join(canonical, path) {
		return "", fmt.Errorf("missing file or symlink")
	}
	return abs, nil
}
func imports(src []byte) (string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), "", src, parser.ParseComments)
	if err != nil {
		return "", err
	}
	var paths []string
	for _, imp := range file.Imports {
		paths = append(paths, render(imp))
	}
	for _, c := range file.Comments {
		for _, line := range c.List {
			if strings.HasPrefix(line.Text, "//go:") || strings.HasPrefix(line.Text, "// +build") {
				paths = append(paths, line.Text)
			}
		}
	}
	return file.Name.Name + fmt.Sprint(paths), nil
}
func (s *server) patch(path string, src []byte) (any, error) {
	abs, err := localFile(path)
	if err != nil {
		return nil, err
	}
	pkgs, err := loadOverlay(s.patterns, nil)
	if err != nil {
		return nil, err
	}
	active := false
	for _, p := range pkgs {
		if slices.Contains(p.CompiledGoFiles, abs) {
			active = true
		}
	}
	if !active {
		return nil, fmt.Errorf("file outside active packages")
	}
	orig, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	a, err := imports(orig)
	if err != nil {
		return nil, err
	}
	b, err := imports(src)
	if err != nil || a != b || bytes.Contains(src, []byte("#cgo")) {
		return nil, fmt.Errorf("invalid source or changed package, directives or imports")
	}
	before, err := bind(pkgs, s.trusted)
	if err != nil {
		return nil, err
	}
	o := s.options
	o.overlay = map[string][]byte{abs: src}
	o.mode = "coverage"
	o.filter = ""
	changed, err := loadOverlay(s.patterns, o.overlay)
	if err != nil {
		return nil, err
	}
	after, err := bind(changed, s.trusted)
	if err != nil {
		return nil, err
	}
	for k, old := range before {
		newSpec, ok := after[k]
		if !ok || !slices.Equal(old.Loops, newSpec.Loops) || old.Signature != newSpec.Signature || !slices.Equal(old.Rules, newSpec.Rules) {
			return nil, fmt.Errorf("contract changed for %s", k)
		}
	}
	return coverage(o.scanLoaded(changed, &snapshot{})), nil
}
