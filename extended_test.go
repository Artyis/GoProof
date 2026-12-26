package main

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func TestExtendedScan(t *testing.T) {
	sampleModule(t, `package sample
type List []int
func (l List) Len()int{return len(l)}
func (l List) At(i int)int{return l[i]}
func Product(xs []int)int{p:=1;for _,v:=range xs{if v<1{panic("invalid")};p*=v};return p}
func Wrap(values []int)[]int{n:=Product(values);return make([]int,n)}
func Via(dst []int,idx int,xs []int)[]int{if idx<0||idx>=Product(xs){panic("bad")};return nil}
func Block(dst []int,idx int,xs []int)[]int{if idx<0||idx>=0||idx>=Product(xs){panic("bad")};return nil}
func Prefix(out []int,i int,a []int)int{if len(a)>1{return 0};p:=1;for _,v:=range a{p*=v};return p/a[0]}
func Guard(xs []int)[]int{if len(xs)>1{return nil};n:=Product(xs);return make([]int,n)}
func Transformed(xs []int)[]int{n:=Product(xs[:0]);return make([]int,n)}
func Earlier(xs []int)[]int{panic("early"); n:=Product(xs);return make([]int,n)}
type Box struct{A,B int}
func OtherTrap(xs []int)*Box{return &Box{A:Product(xs), B:xs[2]}}
func Safe(xs []int)int{p:=1;for range xs{p*=1};return p}
func Invalid(xs []int)int{p:=1;for _,v:=range xs{if v>1{panic("range")};p*=v};return p}
// proof:ensures result==0
func Explicit(xs []int)int{return 1}
`)
	var buf bytes.Buffer
	code := scanCLI([]string{"-extended", "-json", "."}, &buf, &buf)
	var s scanReport
	if err := json.Unmarshal(buf.Bytes(), &s); err != nil || !s.Extended || code != 2 || s.Skipped != 0 || s.Checked != 14 {
		t.Fatal(code, buf.String())
	}
	seen := map[string]bool{}
	for _, r := range s.Results {
		name := strings.TrimPrefix(r.Function, "sample.")
		if seen[name] {
			t.Fatal(name)
		}
		seen[name] = true
		switch name {
		case "Via":
			if r.Status != "FAILED" || r.Auto == nil || r.Auto.Via != "sample.Product" || r.Inputs["idx"] != "0" || r.Inputs["nil(dst)"] != "true" {
				t.Fatal(r)
			}
		case "Product", "Wrap":
			key := "xs"
			if name == "Wrap" {
				key = "values"
				if r.Auto == nil || r.Auto.Via != "sample.Product" {
					t.Fatal(r)
				}
			}
			if r.Status != "FAILED" || r.Inputs[key+"[0]"] != strconv.Itoa(int(^uint(0)>>1)) || r.Inputs[key+"[1]"] != "2" || r.Inputs["len("+key+")"] != "2" || r.Inputs["cap("+key+")"] != "2" {
				t.Fatal(r)
			}
		case "Transformed":
			// Product(xs[:0]) always returns one, so make is safe.
			if r.Status != "VERIFIED" || r.Auto == nil || r.Auto.Via != "" {
				t.Fatal(r)
			}
		case "(List).Len":
			if r.Status != "VERIFIED" || r.Auto == nil || len(r.Auto.Contracts) != 1 {
				t.Fatal(r)
			}
		case "Explicit":
			if r.Status != "FAILED" || r.Auto != nil {
				t.Fatal(r)
			}
		default:
			if r.Status != "UNKNOWN" || r.Reason == "" || len(r.Inputs) != 0 {
				t.Fatal(r)
			}
		}
	}
	if !seen["(List).Len"] || !seen["Wrap"] || !seen["Product"] {
		t.Fatal(seen)
	}
}

func TestExtendedBaseline(t *testing.T) {
	sampleModule(t, "package sample\nfunc Size(xs []int)int{return len(xs)}\nfunc Identity(x int)int{return x}")
	var buf bytes.Buffer
	for _, args := range [][]string{{"-extended", "-write-baseline", "base.json", "."}, {"-extended", "-baseline", "base.json", "."}} {
		if code := scanCLI(args, &buf, &buf); code != 0 {
			t.Fatal(code, buf.String())
		}
	}
	buf.Reset()
	if code := scanCLI([]string{"-baseline", "base.json", "."}, &buf, &buf); code != 2 || !strings.Contains(buf.String(), "selection differs") {
		t.Fatal(code, buf.String())
	}
}
