package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
)

// A transition lists all permitted edges. Never splice unchecked directive
// text into the generated relation.
func transition(parts []string) (ast.Expr, error) {
	if len(parts) < 4 {
		return nil, fmt.Errorf("expected source, destination and at least one edge")
	}
	for _, path := range parts[1:3] {
		for _, part := range strings.Split(path, ".") {
			if !token.IsIdentifier(part) {
				return nil, fmt.Errorf("invalid state path %q", path)
			}
		}
	}
	var terms []string
	for _, edge := range parts[3:] {
		a, b, ok := strings.Cut(edge, "->")
		if !ok {
			return nil, fmt.Errorf("invalid transition %q", edge)
		}
		from, e1 := strconv.ParseInt(a, 10, 64)
		to, e2 := strconv.ParseInt(b, 10, 64)
		if e1 != nil || e2 != nil {
			return nil, fmt.Errorf("invalid transition %q", edge)
		}
		terms = append(terms, fmt.Sprintf("(old(%s) == %d && %s == %d)", parts[1], from, parts[2], to))
	}
	return parser.ParseExpr(strings.Join(terms, " || "))
}
