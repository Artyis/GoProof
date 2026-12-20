package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestVerifiedExternalContracts(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	o.http = true
	sampleModule(t, `package sample
import("net/http";dep "example.org/ext";"time")
func Good(w http.ResponseWriter,r *http.Request){w.WriteHeader(dep.Status(3))}
func Weak(w http.ResponseWriter,r *http.Request){w.WriteHeader(dep.Loose(0))}
func Misuse(w http.ResponseWriter,r *http.Request){w.WriteHeader(dep.Status(-1))}
func Impossible(w http.ResponseWriter,r *http.Request){w.WriteHeader(dep.Empty(1))}
func Effect(w http.ResponseWriter,r *http.Request){w.WriteHeader(dep.Change(1))}
func Chain(w http.ResponseWriter,r *http.Request){w.WriteHeader(dep.Wrap(2))}
func Partial(w http.ResponseWriter,r *http.Request){_=time.Now();dep.Send(w)}
func Multiple(w http.ResponseWriter,r *http.Request){dep.Send(w);w.WriteHeader(201)}
`)
	put(t, "go.mod", "module sample\n\ngo 1.26.0\nrequire example.org/ext v0.0.0\nreplace example.org/ext => ./ext\n")
	if err := os.Mkdir("ext", 0700); err != nil {
		t.Fatal(err)
	}
	put(t, "ext/go.mod", "module example.org/ext\n\ngo 1.26.0\n")
	src := `package ext
import "net/http"
// proof:requires x >= 0
// proof:ensures result >= 200 && result <= 299
func Status(x int)int{if x>2{return 201};return 200}
// proof:ensures result>=0
func Loose(x int)int{return 200}
// proof:requires x < 0 && x > 0
// proof:ensures result == 0
func Empty(x int)int{return 200}
var count int
// proof:ensures result == 201
func Change(x int)int{count=1;return 201}
// proof:requires x >= 0
// proof:ensures result >= 200 && result < 300
func Wrap(x int)int{return Status(x)}
func Send(w http.ResponseWriter){w.WriteHeader(204)}
`
	put(t, "ext/helper.go", src)
	o.filter = "Good"
	single(t, o, "UNKNOWN")
	o.deps = "example.org/missing"
	if r := single(t, o, "UNKNOWN"); r.Function != "packages" {
		t.Fatal(r)
	}
	o.deps = "example.org/ext"
	o.filter = ""
	rows := o.scan([]string{"."})
	if len(rows) != 8 {
		t.Fatalf("%+v", rows)
	}
	for _, r := range rows {
		switch r.Function {
		case "sample.Good", "sample.Chain":
			if r.Status != "VERIFIED" || len(r.Reused) != 1 {
				t.Errorf("%+v", r)
			}
		case "sample.Weak":
			if r.Status != "VERIFIED" || len(r.Reused) != 0 {
				t.Errorf("%+v", r)
			}
		case "sample.Misuse", "sample.Impossible":
			if r.Status != "FAILED" || !strings.Contains(r.Reason, "callee proof:requires") {
				t.Errorf("%+v", r)
			}
		case "sample.Effect":
			if r.Status == "VERIFIED" || len(r.Reused) != 0 {
				t.Error(r)
			}
		case "sample.Partial":
			if r.Status != "PARTIAL" || r.Partial == nil || len(r.Partial.Responses) != 1 || !strings.Contains(r.Partial.Responses[0], "ext/helper.go") {
				t.Errorf("%+v %+v", r, r.Partial)
			}
		case "sample.Multiple":
			if r.Status != "FAILED" {
				t.Error(r)
			}
		default:
			t.Fatal(r)
		}
	}
	o.filter = "Good"
	path, _ := filepath.Abs("ext/helper.go")
	o.overlay = map[string][]byte{path: []byte(strings.Replace(src, "return 201", "return 0", 1))}
	if r := single(t, o, "FAILED"); len(r.Reused) > 0 {
		t.Error(r)
	}
}

func TestReaderContractMutations(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	o.http = true
	o.filter = "Download"
	sampleModule(t, `package sample
import("net/http";"sample/files";"errors";"os")
type S struct{D *files.Store}
func(s *S)Download(w http.ResponseWriter,r *http.Request){
 if s.D==nil{w.WriteHeader(403);return}
 b,e:=s.D.Read(r.PathValue("name"))
 if errors.Is(e,os.ErrNotExist){http.NotFound(w,r);return}
 if e!=nil{w.WriteHeader(500);return}
 _,_=w.Write(b)
}
`)
	if err := os.Mkdir("files", 0700); err != nil {
		t.Fatal(err)
	}
	src := `package files
import("os";"io";"regexp";"errors")
type Store struct{Root string}
var pattern=regexp.MustCompile("^[a-z]{3}$")
func(s *Store)Read(name string)([]byte,error){
 if !pattern.MatchString(name){return nil,errors.New("bad")}
 b,e:=Load(name+".txt")
 if e!=nil{return nil,e}
 return b,nil
}
func Load(path string)([]byte,error){
 f,e:=os.Open(path)
 if e!=nil{return nil,e}
 defer f.Close()
 b,e:=io.ReadAll(io.LimitReader(f,4096))
 if e!=nil{return nil,e}
 return b,nil
}
`
	put(t, "files/store.go", src)
	r := single(t, o, "VERIFIED")
	if !slices.Contains(r.Reused, "sample/files.Load") || !slices.Contains(r.Reused, "sample/files.(*Store).Read") {
		t.Fatal(r)
	}
	path, _ := filepath.Abs("files/store.go")
	for _, m := range [][2]string{
		{"defer f.Close()", `panic("failure")`},
		{"defer f.Close()", "defer f.Close();_=path[999]"},
		{"io.LimitReader(f,4096)", "f"},
		{"^[a-z]{3}$", "^[a-z]+$"},
		{"if !pattern", "pattern=nil; if !pattern"},
		{"if e!=nil{return nil,e}\n defer", "if e==nil{return nil,e}\n defer"},
		{"return b,nil", "return b[:42],nil"},
	} {
		o.overlay = map[string][]byte{path: []byte(strings.Replace(src, m[0], m[1], 1))}
		rows := o.scan([]string{"."})
		if len(rows) != 1 || rows[0].Function != r.Function || rows[0].Status == "VERIFIED" || rows[0].Status == "FAILED" {
			b, _ := json.Marshal(rows)
			t.Errorf("%v: %s", m, b)
		}
	}
}

func TestRelationalOrdinary(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	o.deps = "sample/status"
	sampleModule(t, `package sample
import "sample/status"
// proof:requires x >= 0
// proof:ensures result > 0
func Check(x int)int{return status.Code(x)}
// proof:ensures result == 200
func Precise()int{return status.Code(1)}
// proof:ensures result == 200
func Wrong()int{return status.Code(2)}
// proof:ensures result >= 0
func Pre()int{return status.Code(-1)}
`)
	if err := os.Mkdir("status", 0700); err != nil {
		t.Fatal(err)
	}
	put(t, "status/code.go", `package status
// proof:requires x >= 0
// proof:ensures result >= 200 && result <= 299
func Code(x int)int{if x>1{return 201};return 200}`)
	rows := o.scan([]string{"."})
	if len(rows) != 4 || rows[0].Status != "VERIFIED" || len(rows[0].Reused) != 1 || rows[1].Status != "VERIFIED" || len(rows[1].Reused) != 0 || rows[2].Status != "FAILED" || rows[3].Status != "FAILED" {
		t.Fatalf("%+v", rows)
	}
}
