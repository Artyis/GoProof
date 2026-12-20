package examples

// proof:requires amount > 0
// proof:requires balance >= amount
// proof:ensures result >= 0
// proof:ensures result == balance - amount
func Withdraw(balance, amount int64) int64 {
	return balance - amount
}

// proof:requires amount > 0
// proof:requires from >= amount
// proof:requires to >= 0
// proof:requires to <= 9223372036854775807 - amount
// proof:ensures newFrom >= 0
// proof:ensures newTo >= 0
// proof:ensures newFrom + newTo == old(from) + old(to)
func Transfer(from, to, amount int64) (newFrom, newTo int64) {
	return from - amount, to + amount
}
