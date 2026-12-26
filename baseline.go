package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const baselineSchema = "goproof.baseline.v2"

type baselineEntry struct {
	Function string `json:"function"`
	ID       string `json:"id"`
}
type baselineFile struct {
	Schema   string          `json:"schema"`
	Patterns []string        `json:"patterns"`
	Failures []baselineEntry `json:"failures"`
}
type comparison struct {
	Mode   string `json:"mode"`
	New    int    `json:"new"`
	Known  int    `json:"known"`
	Absent int    `json:"absent"`
}

var sitePrefix = regexp.MustCompile(`^(.+?\.go):([0-9]+):([0-9]+) (.*)$`)

// A witness can change between solver runs. For positioned failures bind
// the diagnostic to the source expression, not to an absolute checkout path.
func failureKey(f finding, files map[string]*ast.File, fs *token.FileSet) (baselineEntry, error) {
	reason, scope, site := f.Reason, "", ""
	if f.Auto != nil {
		scope = f.Auto.Scope
		if f.Auto.Via != "" {
			scope += " via " + f.Auto.Via
		}
	}
	if m := sitePrefix.FindStringSubmatch(reason); m != nil {
		reason = m[4]
		site = filepath.Base(m[1])
		if filepath.Clean(m[1]) == filepath.Clean(f.location.path) {
			file := files[f.File]
			if file == nil {
				var err error
				file, err = parser.ParseFile(fs, f.location.path, nil, parser.SkipObjectResolution)
				if err != nil {
					return baselineEntry{}, err
				}
				files[f.File] = file
			}
			ast.PreorderStack(file, nil, func(n ast.Node, stack []ast.Node) bool {
				expr, ok := n.(ast.Expr)
				if !ok || fs.Position(n.Pos()).String() != m[1]+":"+m[2]+":"+m[3] {
					return true
				}
				site = branchSite(expr, stack)
				return false
			})
		}
	}
	key := strings.Join([]string{filepath.ToSlash(f.File), f.Function, scope, reason, site}, "\x00")
	return baselineEntry{f.Function, fmt.Sprintf("%x", sha256.Sum256([]byte(key)))}, nil
}

// Use structural control flow rather than line numbers or a solver witness.
// A return after an if is distinct from a return in its then/else arm.
func branchSite(expr ast.Expr, stack []ast.Node) string {
	parts := []string{render(expr)}
	child := ast.Node(expr)
	for i := len(stack) - 1; i >= 0; i-- {
		switch p := stack[i].(type) {
		case *ast.IfStmt:
			arm := "condition"
			if child == p.Body {
				arm = "then"
			} else if child == p.Else {
				arm = "else"
			}
			parts = append(parts, arm, render(p.Cond))
			if p.Init != nil {
				parts = append(parts, render(p.Init))
			}
		case *ast.SwitchStmt:
			if p.Tag != nil {
				parts = append(parts, "switch", render(p.Tag))
			}
		case *ast.CaseClause:
			parts = append(parts, "case")
			for _, e := range p.List {
				parts = append(parts, render(e))
			}
		case *ast.ForStmt:
			parts = append(parts, "for")
			if p.Cond != nil {
				parts = append(parts, render(p.Cond))
			}
		case *ast.RangeStmt:
			parts = append(parts, "range", render(p.X))
		case *ast.BinaryExpr:
			if child == p.Y && (p.Op == token.LAND || p.Op == token.LOR) {
				parts = append(parts, p.Op.String(), render(p.X))
			}
		case *ast.BlockStmt:
			for _, s := range p.List {
				if s == child {
					break
				}
				if guard, ok := s.(*ast.IfStmt); ok && len(guard.Body.List) > 0 {
					if _, ok := guard.Body.List[len(guard.Body.List)-1].(*ast.ReturnStmt); ok {
						parts = append(parts, "after", render(guard.Cond))
					}
				}
			}
		}
		child = stack[i]
	}
	return strings.Join(parts, "\x00")
}

func readBaseline(path string, patterns []string) (map[baselineEntry]bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var b baselineFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&b); err != nil {
		return nil, err
	}
	if dec.Decode(new(any)) != io.EOF || b.Schema != baselineSchema || b.Failures == nil {
		return nil, fmt.Errorf("invalid baseline format: expected %s, record and review a new baseline", baselineSchema)
	}
	if !slices.Equal(b.Patterns, patterns) {
		return nil, fmt.Errorf("baseline package selection differs: expected %q", b.Patterns)
	}
	known := map[baselineEntry]bool{}
	validID := regexp.MustCompile("^[0-9a-f]{64}$")
	for _, e := range b.Failures {
		if e.Function == "" || !validID.MatchString(e.ID) || known[e] {
			return nil, fmt.Errorf("invalid or duplicate baseline entry")
		}
		known[e] = true
	}
	return known, nil
}

func (s *scanReport) gate(patterns []string, readPath, writePath string) error {
	for _, r := range s.Results {
		if r.location == nil || r.invalidContract || r.Status == "UNKNOWN" && (strings.HasPrefix(r.Reason, "Z3") || r.Reason == "incomplete model" || r.Reason == "invalid violation index") {
			return fmt.Errorf("cannot evaluate baseline: %s: %s", r.Function, r.Reason)
		}
	}
	if s.Checked == 0 {
		return fmt.Errorf("no functions selected")
	}
	b := baselineFile{baselineSchema, patterns, []baselineEntry{}}
	diff := comparison{Mode: "compare"}
	var known map[baselineEntry]bool
	if readPath != "" {
		var err error
		known, err = readBaseline(readPath, patterns)
		if err != nil {
			return err
		}
	} else {
		diff.Mode = "record"
	}
	files := map[string]*ast.File{}
	fs := token.NewFileSet()
	for i, r := range s.Results {
		if r.Status != "FAILED" {
			continue
		}
		e, err := failureKey(r, files, fs)
		if err != nil {
			return err
		}
		b.Failures = append(b.Failures, e)
		if writePath != "" || known[e] {
			delete(known, e)
			s.Results[i].Baseline = "known"
			diff.Known++
		} else {
			s.Results[i].Baseline = "new"
			diff.New++
		}
	}
	if writePath != "" {
		slices.SortFunc(b.Failures, func(a, b baselineEntry) int { return strings.Compare(a.Function, b.Function) })
		f, err := os.OpenFile(writePath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(f)
		enc.SetIndent("", "  ")
		err = enc.Encode(b)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	diff.Absent = len(known)
	s.Baseline = &diff
	s.ExitCode = 0
	if diff.New > 0 {
		s.ExitCode = 1
	}
	return nil
}
