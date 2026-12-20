package main

import (
	"encoding/json"
	"testing"
)

func TestCompletionAudit(t *testing.T) {
	sampleModule(t, `package sample
func prepare(){}
func store()error{return nil}
func record(event string)error{return nil}
func Good(){prepare();if err:=store();err!=nil{return};_ = record("done")}
func Inverted(){prepare();if store()!=nil{record("done")}}
func Missing(skip bool){prepare();err:=store();if skip{return};if err==nil{record("done")}}
func Bypass(skip bool){prepare();if store()==nil{if skip{return};record("done")}}
func Duplicate(){prepare();if store()==nil{record("done");record("done")}}
func Wrong(){prepare();if store()==nil{record("other")}}
func Async(){prepare();if store()==nil{go record("done")}}
func Alias(){prepare();if store()==nil{record("done");f:=record;f("done")}}
func Conditional(s string){prepare();if store()==nil{record("done");record(s)}}
func Unrelated(){prepare();_=store();if record("start")==nil{record("done")}}
func Hidden(){prepare();if store()==nil{record("done");go func(){record("done")}()}}
func Loop(b bool){prepare();if store()==nil{for b{};record("done")}}
`)
	var rules []effectRule
	for _, f := range []string{"Good", "Inverted", "Missing", "Bypass", "Duplicate", "Wrong", "Async", "Alias", "Conditional", "Unrelated", "Hidden", "Loop"} {
		rules = append(rules, effectRule{Function: "sample." + f, Effect: "sample.store", Before: []effectStep{{Call: "sample.prepare", Check: "called"}}, CommitAudit: &auditEvent{Call: "sample.record", Strings: map[int]string{0: "done"}}})
	}
	raw, _ := json.Marshal(rules)
	put(t, "rules.json", string(raw))
	rep, err := checkEffects("rules.json", []string{"."})
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range rep.Results {
		if (i == 0) != (r.Status == "PROVED") {
			t.Errorf("%+v", r)
		}
	}
}

func TestBoundReceiverGuard(t *testing.T) {
	sampleModule(t, `package sample
import "net/http"
type API struct{ Client *int; signal chan int }
func(a *API) Show(w http.ResponseWriter,r *http.Request){
 if a.Client==nil{http.Error(w,"disabled",403);return}
 <-a.signal
}
func Build()http.Handler{
 mux:=http.NewServeMux()
 a:=new(API)
 mux.HandleFunc("GET /disabled",a.Show)
 a=&API{Client:new(int)}
 mux.HandleFunc("GET /enabled",a.Show)
 mux.HandleFunc("GET /callback",func(w http.ResponseWriter,r *http.Request){a.Show(w,r)})
 return mux
}
`)
	put(t, "profile.txt", `package sample
import("net/http";"testing")
func gpProfile(t *testing.T, run func(func(string)http.Handler,string)){
 m:=Build()
 run(func(string)http.Handler{return m},"")
}`)
	g, err := collectRoutes(".", ".", "profile.txt", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Routes) != 3 || g.Routes[0].NilGuard != "a.Client == nil" || g.Routes[1].NilGuard != "" || g.Routes[2].Bound {
		t.Fatal(g.Routes)
	}
	g.verifyTargets(".", effectReport{})
	for i, r := range g.Routes {
		if (i == 0) != (r.Context.Status == "PROVED") {
			t.Errorf("%s %+v", r.Pattern, r.Context)
		}
	}
}
