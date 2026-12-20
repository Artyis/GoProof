package advanced

// proof:requires len(a) > 0
// proof:ensures result == a[len(a)-1]
func OffByOne(a []int) int { return a[len(a)] }

// proof:ensures true
func Dereference(p *int) int { return *p }

// proof:ensures result == 3
func BadInvariant() int {
	i := 0
	// proof:invariant i == 0
	for i < 3 {
		i++
	}
	return i
}

// proof:ensures true
func Caller(x int) int { return positive(x) }

// proof:requires x > 0
// proof:ensures result > 0
func positive(x int) int { return x }

// proof:ensures result == 5
func WeakInvariant() int {
	i := 0
	// proof:invariant i >= 0
	for i < 5 {
		i++
	}
	return i
}
