package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/tools/go/packages"
)

type httpCase struct {
	Fields     map[string]string `json:"fields,omitempty"`
	Function   string            `json:"function"`
	Method     string            `json:"method"`
	Target     string            `json:"target"`
	Body       string            `json:"body,omitempty"`
	PathValues map[string]string `json:"pathValues,omitempty"`
}
type nativeEvidence struct {
	Case         httpCase `json:"case"`
	Static       string   `json:"staticStatus"`
	Unstable     bool     `json:"unstable,omitempty"`
	StaticReason string   `json:"staticReason,omitempty"`
	Panic        string   `json:"panic,omitempty"`
	Runs         int      `json:"runs"`
}

// Only the CLI can enable execution. Generate method expressions from type
// information, never from manifest text. Test setup is outside recover.
func (o options) replayHTTP(pkgs []*packages.Package, rows []result, traces ...*replayTrace) error {
	if !o.http || o.mode != "verify" || o.auto || o.overlay != nil || o.trusted != nil || len(pkgs) != 1 || pkgs[0].IllTyped || len(pkgs[0].GoFiles) == 0 {
		return fmt.Errorf("require verify -http on one trusted, well-typed package")
	}
	p := pkgs[0]
	f, err := os.Open(o.probeFile)
	if err != nil {
		return err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	var cases []httpCase
	if err := dec.Decode(&cases); err != nil {
		return err
	}
	if len(cases) == 0 || dec.Decode(new(any)) != io.EOF {
		return fmt.Errorf("expected one nonempty JSON array")
	}
	type method struct{ recv, name string }
	methods := map[string]method{}
	for _, file := range p.Syntax {
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || !httpHandler(p, fn) {
				continue
			}
			sig := p.TypesInfo.Defs[fn.Name].Type().(*types.Signature)
			t := sig.Recv().Type()
			if ptr, ok := t.(*types.Pointer); ok {
				t = ptr.Elem()
			}
			named, ok := t.(*types.Named)
			if !ok || named.TypeParams().Len() != 0 {
				continue
			}
			if _, ok := named.Underlying().(*types.Struct); !ok {
				continue
			}
			methods[qualified(p, fn)] = method{named.Obj().Name(), fn.Name.Name}
		}
	}
	selected := map[string]*result{}
	for i := range rows {
		if rows[i].Auto != nil {
			selected[rows[i].Function] = &rows[i]
		}
	}
	imp, prefix, tmpl := `gphttp "net/http"`, "gphttp.", replayTemplate
	if p.PkgPath == "net/http" {
		imp, prefix, tmpl = "", "", strings.ReplaceAll(tmpl, "gphttp.", "")
	}
	var calls strings.Builder
	seen := map[string]bool{}
	for i, c := range cases {
		name := c.Function
		if methods[name].recv == "" || selected[name] == nil || seen[name] {
			return fmt.Errorf("unknown or duplicate HTTP struct method %q", name)
		}
		seen[name] = true
		u, err := url.ParseRequestURI(c.Target)
		if err != nil || !strings.HasPrefix(c.Target, "/") || c.Method == "" {
			return fmt.Errorf("invalid HTTP case %d", i)
		}
		values, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return err
		}
		for _, vs := range values {
			for _, v := range vs {
				if len(v) > 20 {
					return fmt.Errorf("case %d exceeds query bound", i)
				}
			}
		}
		if len(traces) > 0 {
			fmt.Fprintf(&calls, "println(%q)\n", fmt.Sprintf("%s%d-start", traces[0].marker, i))
		}
		fmt.Fprintf(&calls, "{ r,err:=%sNewRequest(%q,%q,strings.NewReader(%q));if err!=nil{t.Fatal(err)};r.RequestURI=%q;r.RemoteAddr=\"192.0.2.1:1234\";r.Header.Set(\"Content-Type\",\"application/json\")\n", prefix, c.Method, c.Target, c.Body, c.Target)
		for key, value := range c.PathValues {
			fmt.Fprintf(&calls, "r.SetPathValue(%q,%q)\n", key, value)
		}
		fmt.Fprintf(&calls, "receiver:=new(%s)\n", methods[name].recv)
		for field, init := range c.Fields {
			if !token.IsIdentifier(field) || field == "_" {
				return fmt.Errorf("invalid receiver field %q", field)
			}
			lhs := "receiver." + field
			switch init {
			case "new":
				fmt.Fprintf(&calls, "gpAllocate(&%s)\n", lhs)
			case "buffer":
				fmt.Fprintf(&calls, "gpBuffer(&%s)\n", lhs)
			case "true", "tempDir", "noop", "second":
				expr := map[string]string{"true": "true", "tempDir": "t.TempDir()", "noop": "func(){}", "second": "1000000000"}[init]
				fmt.Fprintf(&calls, "%s=%s\n", lhs, expr)
			default:
				return fmt.Errorf("unsupported field initializer %q", init)
			}
		}
		fmt.Fprintf(&calls, "w:=&gpReplayWriter{h:make(%sHeader)}; invoke:=receiver.%s;out[%d]=catch(func(){invoke(w,r)}) }\n", prefix, methods[name].name, i)
		if len(traces) > 0 {
			fmt.Fprintf(&calls, "println(%q)\n", fmt.Sprintf("%s%d-finish", traces[0].marker, i))
		}
	}
	dir, err := os.MkdirTemp("", "goproof-http-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	output := filepath.Join(dir, "results.json")
	source := fmt.Sprintf(tmpl, p.Name, imp, len(cases), calls.String(), output)
	real := filepath.Join(dir, "test.go")
	pkgDir := filepath.Dir(p.GoFiles[0])
	virtual := filepath.Join(pkgDir, filepath.Base(dir)+"_test.go")
	overlay := filepath.Join(dir, "overlay.json")
	files := map[string]string{virtual: real}
	if len(traces) > 0 {
		for k, v := range traces[0].files {
			files[k] = v
		}
	}
	b, err := json.Marshal(map[string]any{"Replace": files})
	if err != nil {
		return err
	}
	if err = os.WriteFile(real, []byte(source), 0600); err != nil {
		return err
	}
	if err = os.WriteFile(overlay, b, 0600); err != nil {
		return err
	}
	var first []string
	unstable := make([]bool, len(cases))
	for run := 0; run < 2; run++ {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		cmd := exec.CommandContext(ctx, "go", "test", "-v", "-vet=off", "-overlay="+overlay, "-count=1", "-timeout=30s", "-run=^TestGoProofNativeHTTP$", ".")
		cmd.Dir = pkgDir
		log, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			return fmt.Errorf("native replay: %w: %.1500s", err, bytes.TrimSpace(log))
		}
		if len(traces) > 0 {
			traces[0].logs = append(traces[0].logs, string(log))
		}
		data, err := os.ReadFile(output)
		if err != nil {
			return err
		}
		if err = os.Remove(output); err != nil {
			return err
		}
		var got []string
		if json.Unmarshal(data, &got) != nil || len(got) != len(cases) {
			return fmt.Errorf("incomplete replay")
		}
		if run == 0 {
			first = got
			continue
		}
		for i, s := range got {
			if first[i] != s {
				unstable[i] = true
			}
		}
	}
	for i, c := range cases {
		r := selected[c.Function]
		r.Native = &nativeEvidence{Case: c, Static: r.Status, StaticReason: r.Reason, Panic: first[i], Runs: 2}
		if unstable[i] {
			r.Native.Panic = ""
			r.Native.Unstable = true
			if r.Status != "FAILED" {
				r.Status = "UNKNOWN"
				r.Reason = "native runs disagree"
			}
			continue
		}
		if first[i] != "" && r.Status != "FAILED" {
			r.Status = "FAILED"
			r.Auto.Scope = "http-native"
			r.Reason = "reproduced HTTP panic: " + first[i]
			r.Inputs = map[string]string{"method": c.Method, "target": c.Target, "receiver": "see native.case.fields (others zero)"}
		}
	}
	return nil
}

const replayTemplate = `package %s
import ("testing";"os";"strings";"fmt";"encoding/json";"runtime";"path/filepath";%s)
func gpAllocate[T any](p **T){*p=new(T)}
func gpBuffer[T any](p *chan T){*p=make(chan T,1)}
type gpReplayWriter struct { h gphttp.Header }
func(w *gpReplayWriter)Header() gphttp.Header{return w.h}
func(w *gpReplayWriter)Write(p []byte)(int,error){return len(p),nil}
func(w *gpReplayWriter)WriteHeader(code int){if code<100||code>999{panic("invalid HTTP status")}}
func TestGoProofNativeHTTP(t *testing.T){
 t.Chdir(t.TempDir())
 catch:=func(fn func())(msg string){
  defer func(){
   if x:=recover();x!=nil{
    msg=fmt.Sprint(x)
    if msg==""{msg="empty panic"}
    var pcs [32]uintptr
    frames:=runtime.CallersFrames(pcs[:runtime.Callers(2,pcs[:])])
    for {
     frame,more:=frames.Next()
     if frame.File!="" && !strings.HasPrefix(frame.Function,"runtime."){
      msg+=fmt.Sprintf(" at %%s:%%d",filepath.Base(frame.File),frame.Line)
      break
     }
     if !more{break}
    }
   }
  }()
  fn()
  return
 }
 out:=make([]string,%d)
 %s
 b,err:=json.Marshal(out);if err!=nil{t.Fatal(err)}
 if err=os.WriteFile(%q,b,0600);err!=nil{t.Fatal(err)}
}
`
