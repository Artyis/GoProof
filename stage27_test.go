package main

import (
	"strings"
	"testing"
)

func TestPartialHTTP(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	o.http = true
	o.jobs = 4
	sampleModule(t, `package sample
import ("net/http";"strconv";"time")
type External interface { Read() int; Send(http.ResponseWriter) }
type API struct{ Bad External; Code int; Stop func() }
func gate(w http.ResponseWriter)bool {
 if time.Now().Unix()>0 {http.Error(w,"bad",400);return false}
 return true
}
func respond(w http.ResponseWriter){
 switch time.Now().Unix(){
 case 0: w.WriteHeader(404)
 default: w.WriteHeader(201)
 }
}
func(a *API) Good(w http.ResponseWriter,r *http.Request){
 if !gate(w){return}
 a.Bad.Read()
 respond(w)
}
func(a *API) Repeated(w http.ResponseWriter,r *http.Request){
 if gate(w){return}
 respond(w)
}
func(a *API) Dynamic(w http.ResponseWriter,r *http.Request){w.WriteHeader(a.Bad.Read())}
func(a *API) Escaped(w http.ResponseWriter,r *http.Request){a.Bad.Send(w);w.WriteHeader(200)}
func(a *API) Split(w http.ResponseWriter,r *http.Request){
 if a.Bad.Read()>0 {a.Bad.Send(w);return}
 w.WriteHeader(202)
}
func(a *API) Loop(w http.ResponseWriter,r *http.Request){
 for i:=0;i<a.Bad.Read();i++{w.WriteHeader(200)}
}
func(a *API) Field(w http.ResponseWriter,r *http.Request){
 if a.Stop==nil{w.WriteHeader(403);return}
 a.Bad.Read()
}
func(a *API) BadStatus(w http.ResponseWriter,r *http.Request){
 if a.Code==5{w.WriteHeader(a.Code);return}
 a.Bad.Read()
}
func(a *API) Deferred(w http.ResponseWriter,r *http.Request){
 code:=0
 defer func(){w.WriteHeader(code)}()
 code=a.Bad.Read()
}
func(a *API) Parse(w http.ResponseWriter,r *http.Request){
 q:=r.URL.Query().Get("id")
 n,_:=strconv.Atoi(q)
 if n>0 {a.Bad.Read()}
}
func(a *API) Prefix(w http.ResponseWriter,r *http.Request){
 q:=r.URL.Query().Get("id")
 if len(q)==0{return}
 _=q[0]
 a.Bad.Read()
}
func(a *API) DeadEnd(w http.ResponseWriter,r *http.Request){ a.Bad.Read() }
func(a *API) Alias(w http.ResponseWriter,r *http.Request){ a.Bad.Read();other:=w;other.WriteHeader(200) }
func(a *API) After(w http.ResponseWriter,r *http.Request){ a.Bad.Read();w.WriteHeader(2) }
func(a *API) Body(w http.ResponseWriter,r *http.Request){ a.Bad.Read();w.Write(nil);w.WriteHeader(200) }
func(a *API) Early(w http.ResponseWriter,r *http.Request){ w.WriteHeader(204);a.Bad.Send(w) }
func(a *API) Closure(w http.ResponseWriter,r *http.Request){ a.Bad.Read();f:=func(){w.WriteHeader(200)};f() }
func(a *API) Recursive(w http.ResponseWriter,r *http.Request){ a.Bad.Read();recursive(w) }
func recursive(w http.ResponseWriter){recursive(w)}
func gateNamed(w http.ResponseWriter)(ok bool){defer func(){ok=true}();w.WriteHeader(404);return false}
func(a *API) Named(w http.ResponseWriter,r *http.Request){a.Bad.Read();if gateNamed(w){w.WriteHeader(200)}}
func(a *API) Hints(w http.ResponseWriter,r *http.Request){a.Bad.Read();w.WriteHeader(103);w.WriteHeader(200)}
func Full(w http.ResponseWriter,r *http.Request){ w.WriteHeader(200) }
`)
	expected := map[string]string{
		"Good": "PARTIAL", "Repeated": "UNKNOWN", "Dynamic": "UNKNOWN", "Escaped": "UNKNOWN", "Split": "PARTIAL",
		"Loop": "UNKNOWN", "Field": "PARTIAL", "BadStatus": "FAILED", "Deferred": "UNKNOWN", "Parse": "FAILED",
		"Prefix": "PARTIAL", "DeadEnd": "UNKNOWN", "Alias": "UNKNOWN", "After": "UNKNOWN", "Body": "UNKNOWN",
		"Early": "PARTIAL", "Closure": "UNKNOWN", "Recursive": "UNKNOWN", "Full": "VERIFIED", "Named": "UNKNOWN", "Hints": "PARTIAL",
	}
	rs := o.scan([]string{"."})
	for _, r := range rs {
		fn := r.Function[strings.LastIndexByte(r.Function, '.')+1:]
		if expected[fn] != r.Status {
			t.Errorf("%s want %s: %+v %+v", fn, expected[fn], r, r.Partial)
			continue
		}
		delete(expected, fn)
		switch fn {
		case "Good":
			if len(r.Partial.Responses) != 3 || len(r.Partial.Boundaries) != 0 {
				t.Error(r.Partial)
			}
		case "Split", "Early":
			if len(r.Partial.Boundaries) != 1 || len(r.Partial.Responses) != 1 {
				t.Error(r.Partial)
			}
		case "Field", "Prefix":
			if r.Partial.PrefixLine == 0 {
				t.Error(r.Partial)
			}
		case "BadStatus":
			if r.Inputs["a.Code"] != "5" {
				t.Error(r)
			}
		case "Parse":
			if !strings.Contains(r.Reason, "discarded numeric") {
				t.Error(r)
			}
		}
	}
	if len(expected) != 0 {
		t.Error("missing", expected)
	}
}
