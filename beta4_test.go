package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRouteRegistry(t *testing.T) {
	sampleModule(t, `package sample
import "net/http"
type API struct{}
func(*API) Show(http.ResponseWriter,*http.Request){panic("leaf must not run")}
func Guard(next http.Handler)http.Handler{return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){if r.Header.Get("Authorization")=="token"{next.ServeHTTP(w,r)}})}
func Build(on bool)http.Handler{
 m,child:=http.NewServeMux(),http.NewServeMux()
 a:=new(API)
 for _,p:=range []string{"GET /api/x/{id}","POST /api/x"}{child.HandleFunc(p,a.Show)}
 if on{child.HandleFunc("DELETE /api/x",a.Show)}
 m.Handle("/api/",Guard(child))
 m.HandleFunc("GET /{$}",func(w http.ResponseWriter,r *http.Request){panic("root")})
 return m
}
`)
	profile := `package sample
import("net/http";"testing")
func gpProfile(t *testing.T, run func(func(string)http.Handler,string)){
 m:=Build(false)
 run(func(string)http.Handler{return m},"token")
}`
	put(t, "profile.txt", profile)
	g, err := collectRoutes(".", ".", "profile.txt", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Gaps) > 0 || g.Matched != 3 || len(g.Routes) != 4 || g.Routes[0].Handler != "sample.(*API).Show" || len(g.Routes[0].Path) != 2 || g.Routes[0].Path[0] != 3 {
		t.Fatalf("%+v", g)
	}
	put(t, "profile.txt", strings.Replace(profile, `"token"`, `"wrong"`, 1))
	g, err = collectRoutes(".", ".", "profile.txt", "")
	if err != nil || len(g.Gaps) != 3 || g.Matched != 1 {
		t.Fatalf("%+v %v", g, err)
	}
}

func TestEffectContracts(t *testing.T) {
	sampleModule(t, `package sample
import("errors";"sync")
func sink(){}
func audit(kind string)error{return nil}
func Guard(a bool) {if err:=audit("start");err!=nil{return};sink()}
func Bypass(a bool){if a {if err:=audit("start");err!=nil{return}};sink()}
func WrongTag(){if err:=audit("end");err!=nil{return};sink()}
func Inverted(){if err:=audit("start");err==nil{return};sink()}
func Unchecked(){_=audit("start");sink()}
func Alias(){if err:=audit("start");err!=nil{return};f:=sink;f()}
func Multi(a bool){if a{sink()};if err:=audit("start");err!=nil{return};sink()}
func Goroutine(){if err:=audit("start");err!=nil{return};go sink()}
func Closure(){if err:=audit("start");err!=nil{return};f:=func(){sink()};f()}
func Joined(){err:=audit("start");if errors.Join(err,audit("extra"))!=nil{return};sink()}
func Overwritten(){err:=audit("start");es:=[]error{err};es[0]=nil;if errors.Join(es...)!=nil{return};sink()}
func Loop(a bool){for a{if audit("start")!=nil{return};sink()}}
type S struct{a,b sync.Mutex}
func(s *S)Good(){if !s.a.TryLock(){return};defer s.a.Unlock();sink()}
func(s *S)Other(){if !s.a.TryLock(){return};defer s.b.Unlock();sink()}
func(s *S)Early(){if !s.a.TryLock(){return};s.a.Unlock();sink()}
`)
	var rules []effectRule
	for _, fn := range []string{"Guard", "Bypass", "WrongTag", "Inverted", "Unchecked", "Alias", "Multi", "Goroutine", "Closure", "Joined", "Overwritten", "Loop"} {
		rules = append(rules, effectRule{Function: "sample." + fn, Effect: "sample.sink", Before: []effectStep{{Call: "sample.audit", Check: "nil", Strings: map[int]string{0: "start"}}}})
	}
	for _, fn := range []string{"Good", "Other", "Early"} {
		rules = append(rules, effectRule{Function: "sample.(*S)." + fn, Effect: "sample.sink", Before: []effectStep{{Call: "(*sync.Mutex).TryLock", Check: "true", Receiver: "m"}, {Call: "(*sync.Mutex).Unlock", Check: "deferred", Receiver: "m"}}})
	}
	raw, _ := json.Marshal(rules)
	put(t, "effects.json", string(raw))
	rep, err := checkEffects("effects.json", []string{"."})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Results) != len(rules) {
		t.Fatal(rep)
	}
	for i, r := range rep.Results {
		want := "UNKNOWN"
		switch r.Rule.Function {
		case "sample.Guard", "sample.Joined", "sample.(*S).Good":
			want = "PROVED"
		}
		if r.Status != want {
			t.Errorf("%d %+v", i, r)
		}
	}
}

func TestEffectLinks(t *testing.T) {
	rep := effectReport{Results: []effectResult{
		{Rule: effectRule{Function: "api.write"}, Status: "PROVED", Callee: "files.save"},
		{Rule: effectRule{Function: "files.save"}, Status: "UNKNOWN", Reason: "unchecked sync"},
	}}
	rows := rep.attach([]result{{Function: "api.write", Status: "VERIFIED"}})
	if len(rows) != 1 || len(rows[0].Effects) != 2 || rows[0].Status != "UNKNOWN" {
		t.Fatal(rows)
	}
	rows = rep.attach([]result{{Function: "api.write", Status: "FAILED"}})
	if rows[0].Status != "FAILED" {
		t.Fatal(rows)
	}
	g := routeGraph{Routes: []routeEntry{{Handler: "api.write", Path: []int{1}}}}
	g.linkEffects(rep)
	if len(g.Gaps) != 1 || len(g.Routes[0].Effects) != 2 {
		t.Fatal(g)
	}
}
