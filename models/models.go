// Package models provides small executable specifications. Each call models
// one atomic operation. No network, database or broker is accessed.
package models

// Row represents a single versioned PostgreSQL row.
type Row struct {
	Balance int64
	Version int64
}

// PGCommit models a conditional UPDATE and commit, or an abort without writes.
//
// proof:requires row != nil
// proof:invariant row.Balance >= 0 && row.Version >= 0
// proof:requires balance >= 0 && row.Version < 9223372036854775807
// proof:ensures !commit || expected != old(row.Version) || (row.Balance == balance && row.Version == old(row.Version)+1)
// proof:ensures (commit && expected == old(row.Version)) || (row.Balance == old(row.Balance) && row.Version == old(row.Version))
func PGCommit(row *Row, expected, balance int64, commit bool) {
	if commit && row.Version == expected {
		row.Balance = balance
		row.Version++
	}
}

// Consumer holds an application checkpoint and a business effect for one partition.
type Consumer struct {
	Next    int64
	Applied int64
}

// KafkaApply models an atomic checkpoint and effect, with ordered retries.
//
// proof:requires c != nil
// proof:invariant c.Next >= 0 && c.Applied >= 0
// proof:requires offset >= 0 && offset <= c.Next
// proof:requires offset < c.Next || (c.Next < 9223372036854775807 && c.Applied < 9223372036854775807)
// proof:ensures c.Applied-old(c.Applied) == c.Next-old(c.Next)
// proof:ensures offset != old(c.Next) || c.Next == old(c.Next)+1
// proof:ensures offset == old(c.Next) || c.Next == old(c.Next)
func KafkaApply(c *Consumer, offset int64) {
	if offset == c.Next {
		c.Applied++
		c.Next++
	}
}

// Key models one Redis key, with an absolute expiration time.
type Key struct {
	Expires int64
	Value   int64
}

// RedisSetNX models an atomic SET NX with a specified expiration.
//
// proof:requires key != nil && now >= 0 && expires > now
// proof:ensures old(key.Expires) > now || (key.Expires == expires && key.Value == value)
// proof:ensures old(key.Expires) <= now || (key.Expires == old(key.Expires) && key.Value == old(key.Value))
func RedisSetNX(key *Key, now, expires, value int64) {
	if key.Expires <= now {
		key.Value = value
		key.Expires = expires
	}
}
