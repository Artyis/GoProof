package audit

import (
	"fmt"
	"go/token"
	"go/types"
	"time"

	"golang.org/x/tools/go/ssa"
	_ "time/tzdata"
)

type occurrence struct {
	zone  string
	after time.Time
	clock string
	mask  int
	next  time.Time
}

// Enumerate local calendar labels that disappear at a forward transition.
// The reference scans actual instants, independently of time.Date's choice
// when given a nonexistent local wall time.
func gapCase(horizon int) (occurrence, bool) {
	for _, zone := range []string{"Europe/London", "America/New_York", "Australia/Sydney", "Europe/Berlin"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			continue
		}
		year := time.Now().UTC().Year()
		for cur := time.Date(year, 1, 1, 0, 0, 0, 0, loc); cur.Year() < year+3; {
			_, end := cur.ZoneBounds()
			if end.IsZero() || !end.After(cur) {
				break
			}
			_, before := cur.Zone()
			_, after := end.Zone()
			cur = end
			if after <= before {
				continue
			}
			// The midpoint of the missing interval, represented as an ordinary
			// wall-clock label in UTC so it cannot be normalized by the time zone.
			missing := end.UTC().Add(time.Duration(before+(after-before)/2) * time.Second)
			// Start just after the previous weekly appointment.
			previous := missing.AddDate(0, 0, -7)
			start := time.Date(previous.Year(), previous.Month(), previous.Day(), missing.Hour(), missing.Minute(), 0, 0, loc).Add(time.Minute)
			label := missing.Format("15:04")
			for at := start.Add(time.Minute); at.Before(start.AddDate(0, 0, 22)); at = at.Add(time.Minute) {
				if at.Weekday() != missing.Weekday() || at.Format("15:04") != label {
					continue
				}
				if !at.Before(time.Date(start.Year(), start.Month(), start.Day()+horizon+1, 0, 0, 0, 0, loc)) {
					return occurrence{zone, start, label, 1 << at.Weekday(), at}, true
				}
				break
			}
		}
	}
	return occurrence{}, false
}

func (f function) calendar(add *ssa.Call) *Finding {
	sig := f.fn.Signature
	if sig.Recv() != nil || sig.Params().Len() != 4 || sig.Results().Len() != 2 || len(add.Call.Args) != 4 {
		return nil
	}
	first := sig.Params().At(0).Type()
	if first.String() != "time.Time" || !types.Identical(first, sig.Results().At(0).Type()) || !types.Identical(sig.Results().At(1).Type(), types.Universe.Lookup("error").Type()) {
		return nil
	}
	for i, typ := range []types.BasicKind{types.String, types.String, types.Int} {
		if !types.Identical(sig.Params().At(i+1).Type(), types.Typ[typ]) {
			return nil
		}
	}
	counter, ok := add.Call.Args[3].(*ssa.Phi)
	if !ok {
		return nil
	}
	horizon := -1
	var weekly, wall, zone bool
	for _, b := range f.fn.Blocks {
		for _, instr := range b.Instrs {
			switch x := instr.(type) {
			case *ssa.BinOp:
				if x.X == counter && (x.Op == token.LEQ || x.Op == token.LSS) {
					if limit, ok := integer(x.Y); ok && limit >= 1 && limit <= 21 {
						horizon = int(limit)
						if x.Op == token.LSS {
							horizon--
						}
					}
				}
				if x.Op == token.AND && reaches(x, f.fn.Params[3]) && containsCall(x, "time.Weekday") != nil && reaches(x, add) {
					weekly = true
				}
				if x.Op == token.EQL && reaches(x, f.fn.Params[2]) && containsCall(x, "time.Format") != nil && reaches(x, add) {
					wall = true
				}
			case *ssa.Call:
				if callee(x) == "time.LoadLocation" && x.Call.Args[0] == f.fn.Params[1] {
					zone = true
				}
			}
		}
	}
	if horizon < 0 || !weekly || !wall || !zone {
		return nil
	}
	sample, ok := gapCase(horizon)
	if !ok {
		return nil
	}
	r := f.finding("weekly-gap", "function", "bounded weekly search may miss the next valid time after a clock change", add.Pos())
	r.Evidence = []string{fmt.Sprintf("AddDate → Format + Weekday, last day offset %d", horizon)}
	r.imports = "\"time\"\n _ \"time/tzdata\""
	r.body = fmt.Sprintf(`
 after:=time.Unix(%d,0).UTC()
 want:=time.Unix(%d,0).UTC()
 // First check the same schedule just before a known valid occurrence.
 control,err:=%s(want.Add(-time.Hour),%q,%q,%d)
 if err!=nil||!control.Equal(want){ t.Skip("calendar convention not supported") }
 got,err:=%s(after,%q,%q,%d)
 if err!=nil || !got.Equal(want){t.Errorf("GOPROOF_WITNESS zone=%s after=%%v time=%s mask=%d got=%%v err=%%v want=%%v",after,got,err,want)}
 `, sample.after.Unix(), sample.next.Unix(), f.decl.Name.Name, sample.zone, sample.clock, sample.mask, f.decl.Name.Name, sample.zone, sample.clock, sample.mask, sample.zone, sample.clock, sample.mask)
	return &r
}
