package advanced

// proof:requires n >= 0
// proof:ensures result == n
func Count(n int) int {
	count := 0
	// proof:invariant 0 <= i && i <= n
	// proof:invariant count == i
	for i := 0; i < n; i++ {
		count++
	}
	return count
}

// proof:ensures result == a[2]
func Last(a [3]int) int {
	return a[len(a)-1]
}

// proof:requires 0 <= i && i < len(a)
// proof:ensures a[i] == x
// proof:ensures result == old(a[i])
func Replace(a []int, i, x int) int {
	oldValue := a[i]
	alias := a
	alias[i] = x
	return oldValue
}

type Account struct{ Balance int64 }

// proof:requires a != nil
// proof:requires amount > 0 && a.Balance >= amount
// proof:ensures a.Balance == old(a.Balance) - amount
func Debit(a *Account, amount int64) {
	a.Balance = withdraw(a.Balance, amount)
}

// proof:requires balance >= amount && amount > 0
// proof:ensures result >= 0
func withdraw(balance, amount int64) int64 {
	return balance - amount
}
