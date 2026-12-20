package main

import (
	"slices"
	"testing"
)

func TestAuditCallSpecialization(t *testing.T) {
	r := inspectRequirements(t, `package sample
 type S struct{ N int; P, Other *S; F func(*S)int }
 type I interface{Read() int}
 func(s *S)Read()int{return s.N}
 func read(p *S)int{return p.N}
 func use(f func(*S)int,x *S)int{return f(x)}
 func Via(s S)int{return use(read,&s)}
 func Bad(s S)int{return use(read,nil)}
 func invoke(i I) int{return i.Read()}
 func Box(s S)int{return invoke(&s)}
 func Typed(s S)int{return invoke((*S)(nil))}
 func Need(s *S)int{return s.P.N}
 func Start(s *S)int{if s==nil||s.P==nil{return 0};return Need(s)}
 func Alias(s,t *S)int{if s==nil||s.P==nil||t==nil{return 0};t.P=nil;return Need(s)}
 func Fields(s S)int{p:=&S{P:new(S),Other:new(S)};return Need(p)}
 func Local(s S)int{p:=new(S); f:=func()int{return p.N};return f()}
 func Reset(s S)int{p:=new(S); f:=func()int{return p.N};p=nil;return f()}
 func Stored(s S)int{var b S;b.F=read;return b.F(new(S))}
 func Changed(s *S,t *S)int{s.F=read;t.F=nil;return s.F(new(S))}
 func Bound(s S)int{p:=new(S);f:=p.Read;return f()}
 func After(p *S,x []int)int{if len(x)>0{return 0};return p.N}
 func Array(p *S,x [1]int)int{if len(x)>0{return 0};return p.N}
 `)
	for _, name := range []string{"Via", "Box", "Start", "Fields", "Local", "Stored", "Bound"} {
		if !slices.Contains(r.Proved, "sample."+name) {
			t.Errorf("missing %s: %v, %v", name, r.Unresolved, r.Inferred)
		}
	}
	for _, name := range []string{"use", "invoke", "Typed", "Bad", "Alias", "Reset", "Changed", "Need"} {
		if slices.Contains(r.Proved, "sample."+name) {
			t.Errorf("unsafe proof %s", name)
		}
	}
	sources := map[string]string{}
	for _, f := range r.Findings {
		sources[f.Function] = f.NilSource
	}
	if sources["sample.invoke"] != "nil-interface" || sources["sample.use"] != "nil-function" || sources["sample.After"] != "argument" || sources["sample.Array"] != "" || sources["sample.Typed"] != "" {
		t.Errorf("unexpected witnesses %v", sources)
	}
	for _, c := range r.Inferred {
		if c.Function == "sample.Need" && slices.Equal(c.Requires, []string{"s != nil", "s.P != nil"}) {
			return
		}
	}
	t.Fatalf("missing field requirements %v", r.Inferred)
}
