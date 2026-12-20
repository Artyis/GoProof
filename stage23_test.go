package main

import (
	"strings"
	"testing"
)

func TestRealProjectSemantics(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	o.unroll = 2
	sampleModule(t, `package sample
// proof:ensures result==(b==9 || b==32)
func Space(b byte)bool{return b=='\t'||b==' '}
// proof:ensures result == 'é'
func Rune()rune{return '\u00e9'}
// proof:ensures result == 0
func Wrong()rune{return '\xff'}
// proof:requires n>=0 && n<=2
// proof:ensures result==n
func Fits(n int)int{r:=0;for i:=0;i<n;i++{r++};return r}
// proof:requires n>=0 && n<=3
// proof:ensures result==n
func Beyond(n int)int{r:=0;for i:=0;i<n;i++{r++;if i==2{r++}};return r}
// proof:ensures result==2
func Early()int{for i:=0;i<5;i++{if i==1{return i}};return 2}
`)
	for name, want := range map[string]string{"Space": "VERIFIED", "Rune": "VERIFIED", "Wrong": "FAILED", "Fits": "VERIFIED", "Beyond": "UNKNOWN", "Early": "FAILED"} {
		o.filter = name
		r := single(t, o, want)
		if name == "Beyond" && !strings.Contains(r.Reason, "beyond 2 iterations") {
			t.Fatal(r)
		}
	}
	o.unroll = 3
	o.filter = "Beyond"
	single(t, o, "FAILED")
}
