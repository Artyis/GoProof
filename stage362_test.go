package main

import (
	"strconv"
	"strings"
	"testing"
)

func TestBoundedProductSearch(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	o.auto = true
	sampleModule(t, `package sample
func Product(n int64)int64{p:=int64(1);for i:=int64(2);i<=n;i++{p*=i};return p}
func Safe(n int64)int64{p:=int64(1);for i:=int64(2);i<=n;i++{p*=1};return p}
func Guard(n int64)int64{if n>20 {panic("range")};p:=int64(1);for i:=int64(2);i<=n;i++{p*=i};return p}
`)
	o.filter = "Product"
	o.unroll = 3
	single(t, o, "UNKNOWN")
	o.unroll = 16
	r := single(t, o, "FAILED")
	n, e := strconv.Atoi(r.Inputs["n"])
	if e != nil || n < 21 || n > 32 || r.Auto == nil || r.Auto.Scope != "overflow-review" {
		t.Fatal(r)
	}
	o.filter = "Safe"
	single(t, o, "UNKNOWN")
	o.filter = "Guard"
	r = single(t, o, "FAILED")
	if r.Reason != "unrecovered panic" {
		t.Fatal(r)
	}
}

func TestStage362Boundaries(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	sampleModule(t, `package sample
import ("math";"strings")
// proof:ensures r==1
func Snapshot()(r int){for i:=0;i<3;i++{i++;defer func(){r=i}()};return}
// proof:ensures r==0
func LaterWrite()(r int){for i:=0;i<3;i++{defer func(){r=i}();i++};return}
// proof:ensures r==1
func Mutate()(r int){for i:=0;i<2;i++{defer func(){i=1;r=i}()};return}
// proof:ensures result==3
func Select()int{ch:=make(chan int,1);ch<-3;close(ch);select{case y,ok:=<-ch:if ok{return y};return 0;default:return 1}}
// proof:ensures result==3
func TwoReady()int{a:=make(chan int,1);b:=make(chan int,1);a<-3;b<-4;select{case x:=<-a:return x;case y:=<-b:return y}}
// proof:ensures result
func Text()bool{return strings.Trim("é猫é","é")=="猫" && strings.IndexByte("é猫",0xff)==-1 && strings.Compare("a","b")==-1}
// proof:ensures result>=0
func Dynamic(s string)int{return strings.IndexByte(s,'a')}
// proof:ensures result
func NaN(x float64)bool{return math.Abs(x)>=0}
type count int
func write(p *count,q *int)int{*p=8;return *q}
// proof:ensures result==8
func Same()int{var p count;return write(&p,(*int)(&p))}
// proof:ensures result==8
func Different()int{var p count;var q int;return write(&p,&q)}
// proof:ensures result==0
func Observable()int{var p count;_=write(&p,(*int)(&p));return int(p)}
// proof:ensures result==0
func Limit()int{for i:=uint8(255);i<=255;i++{};return 0}
`)
	want := map[string]string{
		"Snapshot": "VERIFIED", "LaterWrite": "UNKNOWN", "Mutate": "UNKNOWN",
		"Select": "VERIFIED", "TwoReady": "FAILED", "Text": "VERIFIED", "Dynamic": "UNKNOWN", "NaN": "FAILED",
		"Same": "VERIFIED", "Different": "FAILED", "Observable": "UNKNOWN", "Limit": "FAILED",
	}
	for _, r := range o.scan([]string{"."}) {
		name := strings.TrimPrefix(r.Function, "sample.")
		if r.Status != want[name] {
			t.Errorf("%s want %s, got %s %s", name, want[name], r.Status, r.Reason)
		}
		delete(want, name)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
}
