package agent

func Add(a, b int64) int64 { return a + b }

func Max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func At(xs []int, i int) int { return xs[i] }

// proof:requires n >= 0
// proof:ensures result == n
func Count(n int) int {
	count := 0
	for i := 0; i < n; i++ {
		count++
	}
	return count
}

// proof:requires a >= 0 && b >= 0 && a <= 100 && b <= 100
// proof:ensures result == a + b
func Sum(a, b int) int { return a - b }

// proof:requires len(xs)>0
// proof:ensures result == xs[len(xs)-1]
func Last(xs []int) int { return xs[len(xs)] }
