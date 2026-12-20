package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

func score(tasks []task, failed map[string][]int, rows []result) (report, error) {
	out := report{Categories: map[string]*counts{}}
	byName := map[string]result{}
	if len(rows) != len(tasks) {
		return out, fmt.Errorf("got %d results for %d tasks", len(rows), len(tasks))
	}
	for _, r := range rows {
		name, ok := strings.CutPrefix(r.Function, "bench.")
		if !ok || byName[name].Function != "" {
			return out, fmt.Errorf("unexpected or duplicate function %q", r.Function)
		}
		byName[name] = r
	}
	for _, t := range tasks {
		r := byName[t.Name]
		o := outcome{task: t, Actual: r.Status, Reason: r.Reason}
		if out.Categories[t.Category] == nil {
			out.Categories[t.Category] = &counts{}
		}
		xs := failed[t.Name]
		if len(xs) > 0 {
			o.Witness = &xs[0]
		}
		if r.Status == "FAILED" {
			x, err := strconv.Atoi(r.Inputs["x"])
			if err == nil {
				o.Solver = &x
			}
		}
		for _, c := range []*counts{&out.Totals, out.Categories[t.Category]} {
			switch r.Status {
			case "VERIFIED":
				if t.Want == "VERIFIED" {
					c.CorrectProofs++
				} else {
					c.FalseVerified++
				}
			case "FAILED":
				if t.Want == "VERIFIED" {
					c.FalseFailed++
				} else if o.Solver == nil || !slices.Contains(xs, *o.Solver) {
					c.BadWitness++
				} else {
					c.Detected++
				}
			case "UNKNOWN":
				if t.Want == "VERIFIED" {
					c.UnknownValid++
				} else {
					c.UnknownInvalid++
				}
			default:
				return out, fmt.Errorf("missing or invalid verdict for %s", t.Name)
			}
		}
		out.Cases = append(out.Cases, o)
	}
	return out, nil
}
