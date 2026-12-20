package backend

import (
	"testing"

	"goproof/models"
)

func TestSynchronization(t *testing.T) {
	for i := 0; i < 32; i++ {
		if Counter() != 2 || Joined() != 2 || Relay(i) != i {
			t.Fatal("unexpected concurrent result")
		}
		Publish()
	}
}

func TestTransactionsAndRetries(t *testing.T) {
	row := models.Row{Balance: 100}
	Debit(&row, 25, false)
	if row != (models.Row{Balance: 100}) {
		t.Fatal("aborted update", row)
	}
	Debit(&row, 25, true)
	models.PGCommit(&row, 0, 500, true)
	if row != (models.Row{Balance: 75, Version: 1}) {
		t.Fatal("stale update", row)
	}
	c := models.Consumer{Next: 5}
	Retry(&c)
	if c != (models.Consumer{Next: 6, Applied: 1}) {
		t.Fatal("duplicate", c)
	}
	key := models.Key{Expires: 10, Value: 3}
	Compete(&key, 10, 20)
	if key != (models.Key{Expires: 20, Value: 1}) {
		t.Fatal("expiry or NX", key)
	}
	for _, ok := range []bool{false, true} {
		o := Order{}
		Decide(&o, ok)
		if (ok && o.State != 1) || (!ok && o.State != 2) {
			t.Fatal(o)
		}
	}
}
