package main

import (
	"strings"
	"testing"
)

func TestSwitchAndBits(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	sampleModule(t, `package sample
import b "math/bits"
// proof:ensures (x==1 || x==2) && result==3 || x==3 && result==2 || (x!=1 && x!=2 && x!=3) && result==4
func Cases(x int)int{
 r:=0
 switch y:=x;y {
 default:r=4
 case 1,2:r=1;fallthrough
 case 3: r+=2;break
 }
 return r
}
// proof:ensures result == (x>=0)
func Ordered(x int)bool{
 switch {case x==0,10/x>0:return true;case x>0:return true;default:return false}
}
// proof:ensures result == 0
func Miss(x int)int{switch x{case 3:return 1};return 0}
// proof:ensures result == 0
func Dead(x int)int{switch x{case x,1/x:return 0};return 1}
// proof:ensures result == 0
func Reach(x int)int{switch x{case 1,1/x:return 0};return 0}
// proof:ensures result == -1
func Signed(x int8)int8{if x>=0{return -1};return x>>256}
// proof:ensures result == 0
func Wide(x uint8)uint8{x<<=256;return x}
// proof:ensures result == 0
func Negative(x int)int{return 0<<x}
// proof:ensures result == -128
func SignBit(x int8)int8{x|=127;x&^=127;x^=x;return x | -128}
// proof:ensures result == 255-x
func Not(x byte)byte{return ^x}
// proof:ensures result == 1
func Shift(x uint8)uint8{x=129;x<<=1;x>>=1;return x}
// proof:ensures result == 127
func Mask(x uint8)uint8{x=255;x&=127;return x}
// proof:ensures result == 0
func Wrong(x uint8)uint8{return (x&1)^1}
// proof:ensures result == 0 && x==0 || result>=1 && result<=8 && x>0
func Length(x byte)int{return b.Len8(x)}
// proof:ensures result == 112
func Width(x uint64)int{return b.Len64(x|1<<63)+b.Len16(65535)+b.Len32(1<<31)}
`)
	for _, name := range strings.Fields("Cases Ordered Dead Signed Wide SignBit Not Shift Mask Length Width") {
		o.filter = name
		single(t, o, "VERIFIED")
	}
	for _, name := range strings.Fields("Miss Reach Negative Wrong") {
		o.filter = name
		r := single(t, o, "FAILED")
		if name == "Negative" && !strings.Contains(r.Reason, "negative shift count") {
			t.Fatal(r)
		}
	}
}
