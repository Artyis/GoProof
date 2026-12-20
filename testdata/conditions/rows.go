// Package conditions shows how identical code can have different safety
// obligations depending on the selected entry point.
package conditions

type Row struct{ ID int }

func Pick(rows []Row, i int) Row {
	return rows[i]
}

func Lookup(index int, data []Row) Row {
	return Pick(data, index)
}

func Checked(rows []Row, i int) (Row, bool) {
	if i < 0 || i >= len(rows) {
		return Row{}, false
	}
	return Lookup(i, rows), true
}

func Mixed(rows []Row, i int, skipCheck bool) (Row, bool) {
	if skipCheck {
		return Lookup(i, rows), true
	}
	return Checked(rows, i)
}
