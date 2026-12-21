package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/tools/go/packages"
	"goproof/internal/proof"
)

// Z3 only searches for witnesses and multipliers. The checker never accepts
// an SMT status as evidence and reconstructs every goal from the Go source.
func generate(problem proof.Problem, key, solver string, timeout time.Duration) (proof.Certificate, error) {
	cert := proof.Certificate{Version: 1, Digest: key}
	var b strings.Builder
	var ids []string
	fresh := func() string {
		id := fmt.Sprintf("v%d", len(ids))
		ids = append(ids, id)
		fmt.Fprintf(&b, "(declare-const %s Int)\n", id)
		return id
	}
	for i := 0; i < problem.Variables; i++ {
		cert.Witness = append(cert.Witness, fresh())
	}
	for _, a := range problem.Assumptions {
		fmt.Fprintf(&b, "(assert (<= (+ %s", numeral(a[problem.Variables].String()))
		for j, id := range cert.Witness {
			fmt.Fprintf(&b, " (* %s %s)", numeral(a[j].String()), id)
		}
		b.WriteString(") 0))\n")
	}
	for _, g := range problem.Goals {
		step := []string{fresh()}
		fmt.Fprintf(&b, "(assert (> %s 0))\n", step[0])
		for range problem.Assumptions {
			id := fresh()
			step = append(step, id)
			fmt.Fprintf(&b, "(assert (>= %s 0))\n", id)
		}
		for j, c := range g {
			cmp := "="
			if j == problem.Variables {
				cmp = ">="
			}
			fmt.Fprintf(&b, "(assert (%s (+ 0", cmp)
			for k, a := range problem.Assumptions {
				if a[j].Sign() != 0 {
					fmt.Fprintf(&b, " (* %s %s)", step[k+1], numeral(a[j].String()))
				}
			}
			fmt.Fprintf(&b, ") (* %s %s)))\n", step[0], numeral(c.String()))
		}
		cert.Steps = append(cert.Steps, step)
	}
	fmt.Fprintf(&b, "(check-sat)\n(get-value (%s))\n", strings.Join(ids, " "))
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, solver, "-in", "-smt2")
	cmd.Stdin = strings.NewReader(b.String())
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return cert, ctx.Err()
	}
	if bytes.HasPrefix(out, []byte("unsat")) {
		return cert, fmt.Errorf("no linear certificate found")
	}
	if err != nil {
		return cert, err
	}
	if !bytes.HasPrefix(out, []byte("sat\n")) && !bytes.HasPrefix(out, []byte("sat\r\n")) {
		return cert, fmt.Errorf("certificate search inconclusive")
	}
	vals := parseModel(string(out))
	fill := func(row []string) {
		for i, id := range row {
			row[i] = vals[id]
		}
	}
	fill(cert.Witness)
	for _, s := range cert.Steps {
		fill(s)
	}
	return cert, nil
}

func (o options) certificate(p *packages.Package, f *ast.FuncDecl, cs []clause, name string) (r result) {
	r = result{Function: name, Status: "UNKNOWN"}
	defer recoverUnsupported(&r)
	problem := obligations(p, f, cs)
	var src bytes.Buffer
	if err := format.Node(&src, p.Fset, f); err != nil {
		reject("%v", err)
	}
	data, err := json.Marshal(problem)
	if err != nil {
		reject("%v", err)
	}
	key := digest([]byte(name + "\n" + src.String() + "\n" + string(data)))
	path := filepath.Join(o.dir, f.Name.Name+"-"+digest([]byte(name))[:16]+".json")
	var c proof.Certificate
	if o.mode == "certify" {
		original := verify(p, f, name, cs, o.solver, o.timeout)
		if original.Status != "VERIFIED" {
			return original
		}
		c, err = generate(problem, key, o.solver, o.timeout)
	} else {
		var b []byte
		b, err = os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(b, &c)
		}
	}
	if err != nil {
		reject("%v", err)
	}
	if err = proof.Check(problem, key, c); err != nil {
		reject("invalid certificate: %v", err)
	}
	if o.mode == "certify" {
		if err = writeJSON(path, c); err != nil {
			reject("%v", err)
		}
	}
	r.Status = "VERIFIED"
	r.Reason = path
	return r
}
