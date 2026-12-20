package audit

import (
	"slices"
	"sort"
	"strings"
)

// Group each standalone UNKNOWN once by following its first failed
// dependency. Counts measure impact, not predicted new proofs.
type Blocker struct {
	Reason  string   `json:"reason"`
	Count   int      `json:"functions"`
	Example []string `json:"example_chain"`
}

func blockers(rows []Unresolved, memo summaries) []Blocker {
	why := map[string]string{}
	for fn, p := range memo.proofs {
		if p.reason != "" {
			why[fn.String()] = p.reason
		}
	}
	groups := map[string]*Blocker{}
	for _, row := range rows {
		chain := []string{row.Function}
		reason := row.Reason
		for {
			child, ok := strings.CutPrefix(reason, "unproved call ")
			if !ok || why[child] == "" {
				break
			}
			if slices.Contains(chain, child) {
				reason = "recursive call"
				break
			}
			chain = append(chain, child)
			reason = why[child]
		}
		g := groups[reason]
		if g == nil {
			g = &Blocker{Reason: reason}
			groups[reason] = g
		}
		g.Count++
		if len(chain) > len(g.Example) || len(chain) == len(g.Example) && slices.Compare(chain, g.Example) < 0 {
			g.Example = chain
		}
	}
	var out []Blocker
	for _, g := range groups {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Reason < out[j].Reason
	})
	return out
}
