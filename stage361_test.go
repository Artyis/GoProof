package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"
)

func TestItoaDecimalBytes(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	var src strings.Builder
	src.WriteString("package sample\nimport \"strconv\"\n")
	for i, x := range []int{math.MinInt, -100, -9, 0, 9, 10, math.MaxInt} {
		fmt.Fprintf(&src, `// proof:requires x==%d
// proof:ensures result==%q
func Format%d(x int)string{return strconv.Itoa(x)+"!"}
`, x, strconv.Itoa(x)+"!", i)
	}
	src.WriteString(`// proof:requires x==-1
// proof:ensures result=="-01"
func Bad(x int)string{return strconv.Itoa(x)}
// proof:requires x == 100
// proof:ensures result
func Bytes(x int)bool{s:=strconv.Itoa(x)+"th";return len(s)==5 && s[0]=='1' && s[2]=='0' && s[3]=='t' && s[4]=='h'}
`)
	sampleModule(t, src.String())
	rows := o.scan([]string{"."})
	if len(rows) != 9 {
		t.Fatal(rows)
	}
	for _, r := range rows {
		if r.Function == "sample.Bad" {
			if r.Status != "FAILED" || r.Inputs["x"] != "-1" {
				t.Fatal(r)
			}
		} else if r.Status != "VERIFIED" {
			t.Fatal(r)
		}
	}
}

func TestSpreadSlice(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	o.unroll = 3
	sampleModule(t, `package sample
func pick(first byte,rest ...byte)byte{for _,v:=range rest{if v<first{first=v}};return first}
// proof:requires len(xs)==3
// proof:ensures result<=xs[1] && result<=xs[2] && (result==xs[1] || result==xs[2])
func View(xs []byte)byte{return pick(xs[1],xs[2:]...)}
// proof:requires len(xs)==1
// proof:ensures result==xs[0]
func EmptyTail(xs []byte)byte{return pick(xs[0],xs[1:]...)}
// proof:requires len(xs)==2
// proof:ensures result==xs[0]
func Wrong(xs []byte)byte{return pick(xs[0],xs[1:]...)}
// proof:requires len(xs)==0
// proof:ensures result==0
func Empty(xs []byte)byte{return pick(xs[0],xs[1:]...)}
// proof:ensures result<=a
func Packed(a,b byte)byte{return pick(a,b)}
`)
	for _, name := range []string{"View", "EmptyTail"} {
		o.filter = name
		single(t, o, "VERIFIED")
	}
	o.filter = "Wrong"
	r := single(t, o, "FAILED")
	a, e := strconv.Atoi(r.Inputs["xs[0]"])
	b, f := strconv.Atoi(r.Inputs["xs[1]"])
	if e != nil || f != nil || a <= b {
		t.Fatal(r)
	}
	o.filter = "Empty"
	if r := single(t, o, "FAILED"); !strings.Contains(r.Reason, "index out of bounds") {
		t.Fatal(r)
	}
	o.filter = "Packed"
	single(t, o, "UNKNOWN")
}

func TestProductProbeDoesNotProveSafety(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	o.auto = true
	o.unroll = 3
	sampleModule(t, `package sample
func Product(x int32)int32{
 if x<0{panic("negative")}
 p:=int32(1)
 for i:=0;i<2;i++{p=p*x}
 return p
}
func Guarded(x int32)int32{
 if x < -100 || x>100 {panic("range")}
 p:=int32(1)
 for i:=0;i<2;i++{p=p*x}
 return p
}
func Long(x int32)int32{
 p:=int32(0)
 for i:=int32(0);i<x;i++{p=p*2}
 return p
}
func Later(x int32)int32{
 p:=int32(1)
 for i:=0;i<3;i++{p=p*1000}
 return p+x
}
`)
	o.filter = "Product"
	r := single(t, o, "FAILED")
	x, e := strconv.ParseInt(r.Inputs["x"], 10, 32)
	if e != nil || x < 0 || x*x <= math.MaxInt32 || r.Auto.Scope != "overflow-review" {
		t.Fatal(r)
	}
	o.filter = "Guarded"
	if r := single(t, o, "FAILED"); r.Auto.Scope != "explicit-panic-review" {
		t.Fatal(r)
	}
	o.filter = "Long"
	single(t, o, "UNKNOWN")
	o.filter = "Later"
	r = single(t, o, "FAILED")
	x, e = strconv.ParseInt(r.Inputs["x"], 10, 32)
	if e != nil || 1000000000+x <= math.MaxInt32 {
		t.Fatal(r)
	}
}
