package main

import (
	"bufio"
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var modelEntry = regexp.MustCompile(`\((v[0-9]+|bad)\s+(true|false|[0-9]+|\(-\s+[0-9]+\))\)`)

func (v *engine) solve(path string, timeout time.Duration) (string, string, map[string]string) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-in", "-smt2")
	in, err := cmd.StdinPipe()
	if err != nil {
		reject("Z3: %v", err)
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		reject("Z3: %v", err)
	}
	defer out.Close()
	if err = cmd.Start(); err != nil {
		reject("Z3: %v", err)
	}
	defer func() { cancel(); cmd.Wait() }()
	scan := bufio.NewScanner(out)
	send := func(query string) {
		if _, err := fmt.Fprintln(in, query); err != nil {
			reject("Z3: %v", err)
		}
	}
	read := func() string {
		if !scan.Scan() {
			if ctx.Err() != nil {
				reject("Z3: %v", ctx.Err())
			}
			reject("Z3 stopped unexpectedly")
		}
		line := strings.TrimSpace(scan.Text())
		if strings.HasPrefix(line, "(error") {
			reject("Z3: %s", line)
		}
		return line
	}
	send(v.script.String())
	send("(check-sat)")
	switch answer := read(); answer {
	case "unsat":
		return "UNKNOWN", "inconsistent preconditions", nil
	case "sat":
	default:
		return "UNKNOWN", "Z3: " + answer, nil
	}
	// Report the first violation on the model's path before any later wraparound.
	var query strings.Builder
	query.WriteString("(define-fun bad () Int ")
	for i, c := range v.checks {
		fmt.Fprintf(&query, "(ite %s %d ", c.condition, i+1)
	}
	query.WriteString("0" + strings.Repeat(")", len(v.checks)) + ")\n")
	probe := v.plan != nil && v.plan.overflowOnly
	if probe {
		query.WriteString("(assert (or false")
		for i, c := range v.checks {
			if !c.uncertain && strings.Contains(c.reason, " overflow ") {
				fmt.Fprintf(&query, " (= bad %d)", i+1)
			}
		}
		query.WriteString("))\n")
	} else {
		query.WriteString("(assert (> bad 0))\n")
	}
	query.WriteString("(check-sat)")
	send(query.String())
	switch answer := read(); answer {
	case "unsat":
		if probe {
			return "UNKNOWN", "no overflow in probe", nil
		}
		return "VERIFIED", "", nil
	case "sat":
	default:
		return "UNKNOWN", "Z3: " + answer, nil
	}
	ids := []string{"bad"}
	for _, x := range v.witnesses {
		ids = append(ids, x.term)
	}
	for _, r := range v.reads {
		ids = append(ids, r.index, r.visible, r.initial)
	}
	send("(get-value (" + strings.Join(ids, " ") + "))\n(echo \"END\")")
	var model strings.Builder
	for line := read(); line != "END"; line = read() {
		model.WriteString(line + " ")
	}
	vals := parseModel(model.String())
	inputs := map[string]string{}
	for name, x := range v.witnesses {
		if vals[x.term] == "" {
			reject("incomplete model")
		}
		inputs[name] = vals[x.term]
	}
	for _, r := range v.reads {
		if vals[r.visible] == "true" {
			inputs[r.name+"["+vals[r.index]+"]"] = vals[r.initial]
		}
	}
	for i, c := range v.checks {
		if vals["bad"] == fmt.Sprint(i+1) {
			if c.uncertain {
				return "UNKNOWN", c.reason, nil
			}
			v.trace = v.traces[i]
			return "FAILED", c.reason, inputs
		}
	}
	reject("invalid violation index")
	return "UNKNOWN", "", nil
}

func parseModel(model string) map[string]string {
	vals := map[string]string{}
	for _, m := range modelEntry.FindAllStringSubmatch(model, -1) {
		vals[m[1]] = strings.NewReplacer("(", "", ")", "", " ", "", "\n", "").Replace(m[2])
	}
	return vals
}
