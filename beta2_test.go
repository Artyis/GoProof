package main

import (
	"encoding/json"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

func TestReachPaired(t *testing.T) {
	sampleModule(t, `package sample
import "net/http"
type API struct{ D *D }
type D struct { X int }
func (d *D) read()int{
 return d.X
}
func(a *API) Good(w http.ResponseWriter,r *http.Request){
 _=a.D.read()
}
func(a *API) Bad(w http.ResponseWriter,r *http.Request){
 _=a.D.read()
}
func(a *API) Skip(w http.ResponseWriter,r *http.Request){
 _=a.D.read()
}
func(a *API) Gate(w http.ResponseWriter,r *http.Request){
 if a.D!=nil{return}
 _=a.D.read()
}
`)
	put(t, "cases.json", `[
 {"function":"sample.(*API).Good","method":"GET","target":"/"},
 {"function":"sample.(*API).Bad","method":"GET","target":"/"},
 {"function":"sample.(*API).Skip","method":"GET","target":"/"},
 {"function":"sample.(*API).Gate","method":"GET","target":"/"}
 ]`)
	o := agentOptions(t)
	o.mode = "verify"
	o.http = true
	o.probeFile = "cases.json"
	baseline := reportFor(o.scan([]string{"."}))
	data, _ := json.Marshal(baseline)
	put(t, "report.json", string(data))
	put(t, "fixture.txt", `package sample
import ("testing";"net/http")
func gpProfile(t *testing.T, run func(func(string) http.Handler,string)){
 a:=&API{D:new(D)}
 run(func(name string)http.Handler{
 switch name{
 case "sample.(*API).Good":return http.HandlerFunc(a.Good)
 case "sample.(*API).Bad":return http.HandlerFunc(new(API).Bad)
 case "sample.(*API).Gate":return http.HandlerFunc(a.Gate)
 }
 return http.NotFoundHandler()
 },"")
}
`)
	rep, err := runReach("report.json", "fixture.txt", ".", "", ".", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"NONNIL_AT_SITE", "UNKNOWN", "ENTRY_DIFFERS", "REPRODUCED"} {
		if rep.Counts[s] != 1 {
			t.Fatalf("%s: %+v", s, rep)
		}
	}
}

func TestReachConditions(t *testing.T) {
	sampleModule(t, `package sample
import("io";"net/http";"time")
type S struct{D *int; Other chan struct{}}
func(s *S) Gate(w http.ResponseWriter,r *http.Request){if s.D==nil||*s.D>0{w.WriteHeader(403);return};_=time.Now()}
func(s *S) Broken(w http.ResponseWriter,r *http.Request){if s.D==nil{w.WriteHeader(0);return};_=time.Now()}
func(s *S) Continue(w http.ResponseWriter,r *http.Request){if s.D==nil{w.WriteHeader(200)};_=time.Now()}
type H func(http.ResponseWriter,*http.Request)
func(h H) ServeHTTP(w http.ResponseWriter,r *http.Request){h(w,r)}
func Accept(w http.ResponseWriter,r *http.Request){w.WriteHeader(201)}
func Bad(w http.ResponseWriter,r *http.Request){w.WriteHeader(2)}
var targets=[]H{H(Accept),H(Bad)}
func Drain(w http.ResponseWriter,r *http.Request){if r.ContentLength!=0{mb:=http.MaxBytesReader(w,r.Body,4096);io.Copy(io.Discard,mb)}}
func DrainBad(w http.ResponseWriter,r *http.Request){mb:=http.MaxBytesReader(w,r.Body,4096);io.Copy(io.Discard,mb);w.WriteHeader(2)}
func Reuse(w http.ResponseWriter,r *http.Request){mb:=http.MaxBytesReader(w,r.Body,4096);io.Copy(io.Discard,mb);mb.Close()}
func Other(w http.ResponseWriter,r *http.Request){mb:=http.MaxBytesReader(w,r.Body,4096);io.Copy(w,mb)}
func Impossible(w http.ResponseWriter,r *http.Request){if r.ContentLength < -1{w.WriteHeader(2)}}
`)
	o := agentOptions(t)
	o.mode = "verify"
	o.http = true
	rows := o.scan([]string{"."})
	if len(rows) != 11 {
		t.Fatalf("%+v", rows)
	}
	for _, r := range rows {
		name := r.Function[strings.LastIndexByte(r.Function, '.')+1:]
		switch name {
		case "Gate", "ServeHTTP":
			if r.Status == "VERIFIED" || len(r.Conditions) != 1 || strings.Contains(r.Conditions[0].When, "Bad") {
				t.Errorf("%+v", r)
			}
		case "Drain", "Accept":
			if r.Status != "VERIFIED" {
				t.Error(r)
			}
		case "DrainBad", "Bad":
			if r.Status != "FAILED" {
				t.Error(r)
			}
		default:
			if r.Status == "VERIFIED" || len(r.Conditions) != 0 || name == "Impossible" && r.Status == "FAILED" {
				t.Error(r)
			}
		}
	}
}

func TestReachConstructor(t *testing.T) {
	sampleModule(t, `package sample
import "errors"
type T struct{}
func Good(b bool)(*T,error){if b{return nil,errors.New("no")};x:=&T{};return x,nil}
func Simple()*T{return &T{}}
func Nil()(*T,error){return nil,nil}
func Reassign()*T{x:=&T{};x=nil;return x}
func Unknown(err error)(*T,error){return nil,err}
func Escaped()*T{x:=&T{};p:=&x;*p=nil;return x}
`)
	pkgs, err := load([]string{"."}, &packages.Config{Mode: packages.LoadSyntax})
	if err != nil {
		t.Fatal(err)
	}
	graph := buildGraph(pkgs)
	if len(graph.Nodes) != 6 {
		t.Fatal(graph.Nodes)
	}
	for _, fn := range graph.Nodes {
		want := fn.fn.Name() == "Good" || fn.fn.Name() == "Simple"
		if nonNilOnSuccess(fn) != want {
			t.Fatal(fn.Name)
		}
	}
}

func TestReachDisagreement(t *testing.T) {
	x := reachRow{Entered: true, Original: "panic", BaselineNil: true, Hits: 1}
	for _, y := range []reachRow{
		{Entered: true, Original: "panic", BaselineNil: true, Hits: 1, Panic: "other"},
		{Entered: true, Original: "panic", BaselineNil: true, Hits: 2},
		{Entered: true, Original: "panic", BaselineNil: true, Hits: 1, NilHits: 1},
		{Original: "panic", BaselineNil: true, Hits: 1},
	} {
		if classifyReach(x, y) != "UNKNOWN" {
			t.Fatal(y)
		}
	}
}
