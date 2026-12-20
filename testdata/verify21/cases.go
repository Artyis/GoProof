// Package verify21 contains deliberately false contracts and positive controls.
package verify21

type Count int

// proof:requires p != nil && q != nil
// proof:ensures result == old(*q)
func Alias(p *Count, q *int) int { *p = 7; return *q }

// proof:ensures r == 2
func Capture() (r int) {
	for i := 0; i < 2; i++ {
		defer func() { r = i }()
	}
	return
}

// proof:ensures r == 1
func CaptureRange() (r int) {
	for i := range [2]int{} {
		defer func() { r = i }()
	}
	return
}

// proof:ensures r == 1
func LocalCapture() (r int) {
	for i := 0; i < 2; i++ {
		j := i
		defer func() { r = j }()
	}
	return
}

func ptr[T ~int]() bool           { var p *T; _, ok := any(p).(*int); return ok }
func ptrMatch[T ~int](x any) bool { _, ok := x.(*T); return ok }
func pick[T ~int](x any) bool     { _, ok := x.([]T); return ok }
func boxes[T ~int](x *T) bool     { _, ok := any(x).(*int); return ok }

// proof:ensures !result
func GenericPtr() bool { return ptr[int]() }

// proof:ensures !result
func GenericAssert() bool { var p *int; return ptrMatch[int](p) }

// proof:ensures !result
func GenericNew() bool { return ptrMatch[int](new(int)) }

// proof:ensures !result
func GenericSlice() bool { return pick[int]([]int{1}) }

// proof:ensures !result
func GenericValue() bool { x := 1; return boxes[int](&x) }

// proof:ensures !result
func DistinctType() bool { return ptr[Count]() }

// proof:ensures result
func SameType() bool { return ptrMatch[int](new(int)) }

// proof:ensures r == 6
func OuterCapture() (r int) {
	x := 0
	for i := 0; i < 2; i++ {
		x++
		defer func() { r += x }()
	}
	return 2
}

// proof:requires y != 0 && (x != -128 || y != -1)
// proof:ensures q*y+r == x && (r == 0 || (r < 0) == (x < 0))
// proof:ensures (y>0 && -y<r && r<y) || (y<0 && y<r && r< -y)
func DivRem(x, y int8) (q, r int8) { return x / y, x % y }

// proof:ensures result == (y != 0 && x > 0)
func Short(x, y int8) bool { return y != 0 && x > 0 && y/y == 1 }

// proof:ensures result >= x && result >= y
func Minimum(x, y int8) int8 {
	if x < y {
		return x
	}
	return y
}

// proof:requires i >= 0 && i < len(a)
// proof:ensures result == a[i]
func WrongIndex(a [2]int8, i int) int8 { return a[1-i] }
