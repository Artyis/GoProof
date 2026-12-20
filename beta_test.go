package main

import (
	"strings"
	"testing"
)

func TestBetaHTTP(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	o.http = true
	sampleModule(t, `package sample
import("net/http";"encoding/json";"time";"log/slog")
type D struct { X int; C chan int }
func (d *D) OK()bool{return d!=nil && d.X>0}
func (d *D) Bad()int{return d.X}
type S struct{D *D; B *D; C chan int}
func(s *S) Good(w http.ResponseWriter,r *http.Request){
 w.Header().Set("Content-Type","application/json")
 _ = json.NewEncoder(w).Encode(map[string]any{"ok":s.D!=nil && s.D.OK(),"utc":time.Now().UTC().Format(time.RFC3339Nano)})
}
func(s *S) Crash(w http.ResponseWriter,r *http.Request){_=s.D.Bad();_=time.Now()}
func(s *S) Guard(w http.ResponseWriter,r *http.Request){if s.D==nil{return};_=s.D.Bad();_=time.Now()}
func(s *S) Safe(w http.ResponseWriter,r *http.Request){_=s.D.OK();_=time.Now()}
func(s *S) Same(w http.ResponseWriter,r *http.Request){if s.D==s.B {w.WriteHeader(0)}}
func(s *S) Other(w http.ResponseWriter,r *http.Request){_=time.Now();w.WriteHeader(200)}
func(s *S) Boom(w http.ResponseWriter,r *http.Request){_=time.Now();panic("boom")}
type Payload map[string]string
func(Payload) MarshalJSON()([]byte,error){panic("custom")}
func Custom(w http.ResponseWriter,r *http.Request){var x Payload=map[string]string{};json.NewEncoder(w).Encode(x)}
func Repeat(w http.ResponseWriter,r *http.Request){json.NewEncoder(w).Encode([]string{"x"});w.WriteHeader(201)}
func Empty(w http.ResponseWriter,r *http.Request){}
func Logging(w http.ResponseWriter,r *http.Request){slog.Error("x")}
func Invalid(w http.ResponseWriter,r *http.Request){w.Header().Set("X","Y");w.WriteHeader(0)}
`)
	put(t, "cases.json", `[
 {"function":"sample.(*S).Good","target":"/","method":"GET","fields":{"D":"new"}},
 {"function":"sample.(*S).Other","target":"/","method":"GET"},
 {"function":"sample.(*S).Boom","target":"/","method":"GET"},
 {"function":"sample.(*S).Crash","target":"/","method":"GET"}
 ]`)
	o.probeFile = "cases.json"
	rows := o.scan([]string{"."})
	expected := map[string]string{"Empty": "VERIFIED", "Good": "VERIFIED", "Crash": "FAILED", "Repeat": "FAILED", "Invalid": "FAILED", "Other": "PARTIAL", "Boom": "FAILED"}
	if len(rows) != 12 {
		t.Errorf("%+v", rows)
	}
	for _, r := range rows {
		name := r.Function[strings.LastIndexByte(r.Function, '.')+1:]
		if status, ok := expected[name]; ok {
			if r.Status != status {
				t.Errorf("%s want %s: %+v", name, status, r)
			}
			delete(expected, name)
		} else if r.Status == "VERIFIED" || r.Status == "FAILED" {
			t.Errorf("unexpected result %+v", r)
		}
		if name == "Boom" && (r.Native == nil || r.Native.Static == "VERIFIED" || !strings.HasPrefix(r.Native.Panic, "boom at sample.go:") || r.Native.Runs != 2) {
			t.Error(r)
		}
		if name == "Crash" && (r.Native == nil || r.Native.Static != "FAILED" || r.Native.Panic == "") {
			t.Error(r)
		}
	}
	if len(expected) != 0 {
		t.Fatal(expected)
	}
}

func TestBetaInvalidCases(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	o.http = true
	sampleModule(t, `package sample
import "net/http"
type S struct{}
func(*S) Test(w http.ResponseWriter,r *http.Request){w.WriteHeader(200)}`)
	o.probeFile = "bad.json"
	for _, input := range []string{
		`[]`,
		`[{"function":"sample.(*S).Test","target":"/?x=123456789012345678901","method":"GET"}]`,
		`[{"function":"sample.(*S).Test","target":"/","method":"GET","fields":{"bad.name":"new"}}]`,
		`[{"function":"sample.(*S).Other","target":"/","method":"GET"}]`,
	} {
		put(t, o.probeFile, input)
		rows := o.scan([]string{"."})
		if reportFor(rows).ExitCode != 2 || rows[len(rows)-1].Function != "http-cases" {
			t.Fatal(rows)
		}
	}
}
