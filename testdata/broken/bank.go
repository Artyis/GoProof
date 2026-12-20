package broken

// proof:requires amount > 0
// proof:requires from >= amount
// proof:requires to >= 0
// proof:ensures newFrom >= 0
// proof:ensures newTo >= 0
// proof:ensures newFrom + newTo == old(from) + old(to)
func Transfer(from, to, amount int64) (newFrom, newTo int64) {
	return from - amount, to + amount
}
