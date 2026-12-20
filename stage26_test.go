package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"goproof/testdata/http26"
)

func TestState26(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	sampleModule(t, `package sample
import ("strings"; "strconv";"errors")
type Counter struct { Value int }
var Max int=10
// proof:ensures result == Max
func Current()int{return Max}
// proof:ensures result == 10
func Initial()int{return Max}
// proof:requires Max < 100
// proof:ensures Max==old(Max)+1
func Inc(){Max++}
// proof:requires c!=nil && c.Value<100
// proof:ensures c.Value==old(c.Value)+1
func(c *Counter)Next(){c.Value++}
// proof:ensures result==1
func Local()int{var c Counter;c.Next();return c.Value}
// proof:ensures result==c.Value
func(c Counter)Get()int{return c.Value}
// proof:ensures result==(err==nil)
func Check(err error)bool{return errors.Is(err,nil)}
// proof:ensures result!=nil
func Bad()error{return errors.New("bad")}
// proof:ensures result == (s=="ab")
func Text(s string)bool{return len(s)==2&&strings.HasPrefix(s,"a")&&strings.HasSuffix(s,"b")}
// proof:requires s=="-12"
// proof:ensures result == -12
func Parse(s string)int{n,e:=strconv.Atoi(s);if e!=nil{return 0};return n}
// proof:ensures result
func Overflow()bool{n,e:=strconv.ParseInt("9223372036854775808",10,64); return e!=nil&&n==9223372036854775807}
// proof:requires s=="-1"
// proof:ensures result
func Unsigned(s string)bool{n,e:=strconv.ParseUint(s,10,64);return e!=nil && n==0}
// proof:ensures result>=0
func Bound(s string)int{n,_:=strconv.Atoi(s);if n<0{return 0};return n}
// proof:ensures result
func Cast(err error)bool{_,ok:=err.(*Oops);return !ok}
type Oops struct{}
func(*Oops)Error()string{return ""}
`)
	for _, name := range strings.Fields("Current Inc Next Local Get Check Bad Text Parse Overflow Unsigned") {
		o.filter = name
		single(t, o, "VERIFIED")
	}
	o.filter = "Initial"
	if r := single(t, o, "FAILED"); r.Inputs["global.Max"] == "" {
		t.Fatal(r)
	}
	for _, name := range []string{"Bound", "Cast"} {
		o.filter = name
		single(t, o, "UNKNOWN")
	}
}

func TestHTTP26(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	o.http = true
	for fn, want := range map[string]string{"Page": "VERIFIED", "Export": "repeated final HTTP", "Status": "invalid HTTP status"} {
		o.filter = fn
		got := o.scan([]string{"./testdata/http26"})
		if len(got) != 1 || got[0].Auto == nil {
			t.Fatal(got)
		}
		r := got[0]
		if want == "VERIFIED" && r.Status != "VERIFIED" || want != "VERIFIED" && (r.Status != "FAILED" || !strings.Contains(r.Reason, want)) {
			t.Fatalf("%s: %+v", fn, r)
		}
	}
	w := &statusRecorder{ResponseRecorder: httptest.NewRecorder()}
	http26.Export(w, httptest.NewRequest("GET", "/?format=json", nil))
	if w.Code != 400 || w.writes != 2 {
		t.Fatal(w.Code)
	}
}

type statusRecorder struct {
	*httptest.ResponseRecorder
	writes int
}

func (w *statusRecorder) WriteHeader(code int) { w.writes++; w.ResponseRecorder.WriteHeader(code) }

func TestHTTPInvalidCode(t *testing.T) {
	defer func() {
		if p := recover(); p == nil || !strings.Contains(fmt.Sprint(p), "invalid WriteHeader code") {
			t.Fatalf("expected invalid status panic, got %v", p)
		}
	}()
	http26.Status(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/?code=4035503002", nil))
}

func TestDecimalOracle(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	var src strings.Builder
	src.WriteString("package sample\nimport \"strconv\"\n")
	inputs := []string{"", "-", "+1", "-00", " 3", "1a", "1_2", "\xff", "-9223372036854775808", "-9223372036854775809", "9223372036854775808", "18446744073709551615", "18446744073709551616", "9999999999999999999x"}
	for i, s := range inputs {
		signed, e := strconv.ParseInt(s, 10, 64)
		unsigned, u := strconv.ParseUint(s, 10, 64)
		fmt.Fprintf(&src, `// proof:requires s == %q
// proof:ensures result
func Case%d(s string)bool{
 a,e:=strconv.ParseInt(s,10,64)
 b,u:=strconv.ParseUint(s,10,64)
 return a==%d && (e==nil)==%t && b==%d && (u==nil)==%t
}
`, s, i, signed, e == nil, unsigned, u == nil)
	}
	sampleModule(t, src.String())
	rs := o.scan([]string{"."})
	if len(rs) != len(inputs) {
		t.Fatal(rs)
	}
	for _, r := range rs {
		if r.Status != "VERIFIED" {
			t.Error(r)
		}
	}
}
