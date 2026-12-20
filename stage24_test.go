package main

import (
	"strings"
	"testing"
)

func TestAutoContracts(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	const src = `package sample
func Min(x,y int)int{if x<y{return x};return y}
func Digit(c byte)bool{return c>='0'&&c<='9'}
func Never(x int)bool{return x<0 && x>0}
func Scale(x int)int{const n=10; return x*n}
func Must(x int32)uint32{if x<0 {panic("range")};return uint32(x)}
func Div(x int)int{return 5/x}
func Guard(x int)int{if x==0{return 0};return 5/x}
func SwitchValue(x int)int{switch x{case 0:return 1};return 0}
// proof:ensures result > x
func Authored(x int)int{return x}
// proof:ensures result == -1
func Narrow()int8{x:=255;return int8(x)}
// proof:ensures result == 255
func Negative()uint8{x:=-1;return uint8(x)}
`
	sampleModule(t, src)
	o.filter = "Min"
	single(t, o, "UNKNOWN")
	o.auto = true
	for _, tc := range []struct {
		name, status, scope string
		rules, rejected     int
	}{
		{"Min", "VERIFIED", "safety+postconditions", 3, 4},
		{"Digit", "VERIFIED", "safety+postconditions", 2, 0},
		{"Never", "UNKNOWN", "safety", 0, 0},
		{"Scale", "FAILED", "overflow-review", 0, 0},
		{"Must", "FAILED", "explicit-panic-review", 0, 0},
		{"Div", "FAILED", "safety", 0, 0},
		{"Guard", "VERIFIED", "safety", 0, 4},
		{"SwitchValue", "VERIFIED", "safety+postconditions", 1, 3},
		{"Authored", "FAILED", "", 0, 0},
		{"Narrow", "VERIFIED", "", 0, 0},
		{"Negative", "VERIFIED", "", 0, 0},
	} {
		o.filter = tc.name
		r := single(t, o, tc.status)
		if tc.scope == "" {
			if r.Auto != nil {
				t.Fatal(r)
			}
			continue
		}
		a := r.Auto
		if a == nil || a.Scope != tc.scope || len(a.Contracts) != tc.rules || a.Rejected != tc.rejected {
			t.Fatalf("%s: %+v", tc.name, a)
		}
		for _, c := range a.Contracts {
			if !strings.HasPrefix(c, "proof:ensures ") {
				t.Fatal(c)
			}
		}
		if tc.status == "FAILED" && len(r.Inputs) == 0 {
			t.Fatal(r)
		}
	}
	if string(read(t, "sample.go")) != src {
		t.Fatal("modified source")
	}
}
