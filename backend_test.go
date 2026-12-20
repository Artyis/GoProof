package main

import (
	"strings"
	"testing"
	"time"
)

func TestBackendPackages(t *testing.T) {
	solver := testSolver(t)
	for _, tc := range []struct {
		pattern string
		count   int
	}{{"./examples/backend", 8}, {"./models", 3}} {
		results := scan([]string{tc.pattern}, solver, 5*time.Second)
		if len(results) != tc.count {
			t.Fatalf("%s: %+v", tc.pattern, results)
		}
		for _, r := range results {
			if r.Status != "VERIFIED" {
				t.Errorf("%+v", r)
			}
		}
	}
	expected := map[string]string{
		"Skip": "proof:transition", "Overdraw": "proof:invariant", "Stale": "proof:ensures", "Duplicate": "proof:ensures", "Expired": "proof:ensures",
		"Race": "data race on x", "Deadlock": "deadlock", "DoubleLock": "deadlock", "Unbalanced": "unlock of unlocked", "Closed": "send on closed",
		"ExtraDone": "negative WaitGroup", "MissingDone": "deadlock", "Leaked": "mutex left locked",
	}
	for _, r := range scan([]string{"./testdata/backend"}, solver, 5*time.Second) {
		name := strings.TrimPrefix(r.Function, "goproof/testdata/backend.")
		reason, ok := expected[name]
		if !ok || r.Status != "FAILED" || !strings.Contains(r.Reason, reason) {
			t.Errorf("%+v", r)
		}
		if name == "Race" && !strings.Contains(strings.Join(r.Trace, " "), "g1:") {
			t.Error("missing schedule")
		}
		delete(expected, name)
	}
	if len(expected) != 0 {
		t.Fatal("missing", expected)
	}
}

func TestSchedules(t *testing.T) {
	solver := testSolver(t)
	for _, tc := range []struct{ name, want, reason, src string }{
		{"receive ok", "VERIFIED", "", `// proof:ensures result
func F()bool{c:=make(chan int,1);c<-1;close(c);a,ok:=<-c;b,more:=<-c;return ok && a==1 && !more && b==0}`},
		{"spawn capture", "VERIFIED", "", `// proof:ensures result == n
func F(n int)int{c:=make(chan int);go func(x int){c<-x}(n);n=0;return <-c}`},
		{"unbuffered", "VERIFIED", "", `// proof:ensures result == n
func F(n int)int{ ch:=make(chan int);go func(){ch<-n}();return <-ch }`},
		{"buffer fifo", "VERIFIED", "", `// proof:ensures result == 2
func F()int{ch:=make(chan int,2);ch<-1;ch<-2;close(ch);<-ch;return <-ch}`},
		{"closed zero", "VERIFIED", "", `// proof:ensures result == 0
func F()int{ch:=make(chan int);close(ch);return <-ch}`},
		{"handoff", "VERIFIED", "", `// proof:ensures result == 1
func F()int{x:=0;c:=make(chan int);go func(){x=1;<-c}();c<-1;return x}`},
		{"independent buffered", "FAILED", "data race", `// proof:concurrent
func F(){x:=0;c:=make(chan int,1);go func(){x=1;<-c}();c<-1;_=x}`},
		{"buffer reuse", "VERIFIED", "", `// proof:ensures result == 1
func F()int{x:=0;c:=make(chan int,1);go func(){x=1;<-c}();c<-1;c<-2;return x}`},
		{"publish close", "VERIFIED", "", `// proof:ensures result == n
func F(n int)int{x:=0;c:=make(chan int);go func(){x=n;close(c)}();<-c;return x}`},
		{"evaluate before synchronization", "FAILED", "data race", `// proof:concurrent
func F(){x:=0;c:=make(chan int);go func(){x=1;<-c}();c<-x}`},
		{"non deterministic result", "FAILED", "ensures", `// proof:ensures result == 1
func F()int{c:=make(chan int,2);go func(){c<-1}();go func(){c<-2}();return <-c}`},
		{"conditional race", "FAILED", "data race", `// proof:concurrent
func F(flag bool){x:=0;go func(){if flag{x++}}();x++}`},
		{"infeasible race", "VERIFIED", "", `// proof:requires !flag
func F(flag bool){x:=0;go func(){if flag{x++}}();x++}`},
		{"conditional deadlock", "FAILED", "deadlock", `// proof:concurrent
func F(flag bool){c:=make(chan bool);if flag{go func(){c<-true}()};<-c}`},
		{"unsynchronized close", "FAILED", "close", `// proof:concurrent
func F(){c:=make(chan int,1);go func(){c<-1}();close(c)}`},
		{"nil", "FAILED", "deadlock", `// proof:concurrent
func F(){var c chan int; <-c}`},
		{"close twice", "FAILED", "close", `// proof:concurrent
func F(){c:=make(chan int);close(c);close(c)}`},
		{"empty select", "FAILED", "deadlock", `// proof:concurrent
func F(){select{}}`},
		{"compound receive", "UNKNOWN", "unsupported", `// proof:concurrent
func F(){c:=make(chan int,1);c<-1;x:=0;x+= <-c}`},
		{"exploration cutoff", "UNKNOWN", "budget", `// proof:concurrent
func F(){x:=0;` + strings.Repeat("x++;", 129) + `}`},
		{"transition", "VERIFIED", "", `// proof:requires state == 0 || state == 1
// proof:transition state result 0->1 1->2
func F(state int)int{return state+1}`},
		{"invariant", "FAILED", "invariant", `// proof:invariant x >= 0
func F(x int){x--}`},
		{"invariant caller", "FAILED", "callee", `// proof:ensures true
func F(x int){check(x)}
// proof:invariant y >= 0
func check(y int){}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := checkSource(t, tc.src, solver, 5*time.Second)
			if r.Status != tc.want || !strings.Contains(r.Reason, tc.reason) {
				t.Fatalf("%+v", r)
			}
			if tc.name == "conditional race" && r.Inputs["flag"] != "true" {
				t.Fatal(r)
			}
			if tc.name == "conditional deadlock" && r.Inputs["flag"] != "false" {
				t.Fatal(r)
			}
		})
	}
}

func TestInvalidTransition(t *testing.T) {
	for _, s := range []string{"x y", "x y 1=>2", "x y 0->invalid", "x() y 0->1", "x y 0->1 || true"} {
		if _, err := transition(strings.Fields("proof:transition " + s)); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}
