package main

import (
	"os"
	"slices"
	"testing"

	"goproof/internal/audit"
)

func contextSample(t *testing.T, src, entry string) *audit.ContextReport {
	t.Helper()
	sampleModule(t, src)
	pkgs, err := loadOverlay([]string{"."}, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := analyzeFrom(pkgs, agentOptions(t), entry)
	if err != nil || report.Context == nil {
		t.Fatal(err, report)
	}
	if report.Unknown != report.Context.Remaining+len(report.Context.Discharged) {
		t.Fatal(report)
	}
	return report.Context
}

func TestEntryReachability(t *testing.T) {
	c := contextSample(t, `package main
 type S struct{ X int }
 func bad(p *S)int{return p.X}
 func unused(p *S)int{return p.X}
 func forward(p *S){if p==nil{bad(p)}}
 func main(){forward(nil)}`, "")
	if len(c.Sites) != 2 || c.Counts["NO_PATH"] != 1 || c.Sites[0].Status != "REACHABLE" || !slices.Equal(c.Sites[0].Path, []string{"sample.main", "sample.forward", "sample.bad"}) {
		t.Fatal(c)
	}
}

func TestCallingContexts(t *testing.T) {
	c := contextSample(t, `package sample
 type S struct{ X int }
 func (p *S) read()int{return p.X}
 func guarded(p *S)int{return p.X}
 func mixed(p *S)int{return p.X}
 func dead(p *S)int{return p.X}
 func recur(p *S){if p==nil{dead(nil);return};guarded(p);recur(p)}
 func Start(p *S){
 q:=new(S)
 if p!=nil {guarded(p)}
 go func(x *S){x.read()}(q)
 defer mixed(q)
 mixed(p)
 recur(q)
 }`, "sample.Start")
	want := map[string]string{"(*sample.S).read": "GUARDED", "sample.guarded": "GUARDED", "sample.dead": "NO_PATH", "sample.mixed": "UNKNOWN"}
	for _, s := range c.Sites {
		if want[s.Function] != s.Status || s.Function == "sample.mixed" && s.Contexts != 2 {
			t.Fatal(s)
		}
		delete(want, s.Function)
	}
	if len(want) != 0 {
		t.Fatal(want, c)
	}
}

func TestOpaquePrefixAndTypedNil(t *testing.T) {
	for _, test := range []struct{ prefix, want string }{{"", "REACHABLE"}, {"println(1);", "UNKNOWN"}} {
		t.Run(test.want, func(t *testing.T) {
			c := contextSample(t, `package main
 type S struct{ X int }
 func bad(x any)int{p,ok:=x.(*S);if ok{return p.X};return 0}
 func main(){`+test.prefix+`bad((*S)(nil))}`, "")
			if c.Counts[test.want] != 1 {
				t.Fatal(c)
			}
		})
	}
}

func TestContextDischarge(t *testing.T) {
	for _, tc := range []struct {
		arg   string
		count int
	}{{"new(S)", 1}, {"p", 0}} {
		t.Run(tc.arg, func(t *testing.T) {
			c := contextSample(t, `package sample
 type S struct{ X int }
 func (s *S) set(x int){if x>0{s.X=x}}
 func Start(p *S){(`+tc.arg+`).set(1)}`, "sample.Start")
			if len(c.Discharged) != tc.count {
				t.Fatal(c)
			}
		})
	}
}

func TestWitnessExclusionIsNotSafety(t *testing.T) {
	c := contextSample(t, `package main
 type S struct{ X int }
 func bad(p,other *S)int{return p.X}
 func main(){bad(nil,new(S))}`, "")
	if len(c.Sites) != 1 || !c.Sites[0].InputExcluded || c.Sites[0].Status != "REACHABLE" {
		t.Fatal(c)
	}
}

func TestCrossPackageEntry(t *testing.T) {
	sampleModule(t, `package main
 import "sample/leaf"
 func main(){leaf.Read(nil)}`)
	if err := os.Mkdir("leaf", 0700); err != nil {
		t.Fatal(err)
	}
	put(t, "leaf/leaf.go", `package leaf
 type S struct{ X int }
 func Read(p *S)int{return p.X}`)
	pkgs, err := loadOverlay([]string{"./..."}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := analyze(pkgs, agentOptions(t))
	if err != nil || r.Context == nil || r.Context.Counts["REACHABLE"] != 1 {
		t.Fatal(err, r.Context)
	}
	if _, err := analyzeFrom(pkgs, agentOptions(t), "missing.Func"); err == nil {
		t.Fatal("missing entry accepted")
	}
}
