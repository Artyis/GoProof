package backend

import "goproof/models"

type Order struct{ State int }

// proof:requires o != nil && o.State == 0
// proof:transition o.State o.State 0->1 0->2
func Decide(o *Order, approve bool) {
	if approve {
		o.State = 1
	} else {
		o.State = 2
	}
}

// proof:requires row != nil && amount >= 0 && amount <= row.Balance
// proof:invariant row.Balance >= 0 && row.Version >= 0
// proof:requires row.Version < 9223372036854775807
// proof:ensures !commit || row.Balance == old(row.Balance)-amount
// proof:ensures commit || row.Balance == old(row.Balance)
func Debit(row *models.Row, amount int64, commit bool) {
	models.PGCommit(row, row.Version, row.Balance-amount, commit)
}

// proof:requires c != nil && c.Next >= 0 && c.Next < 9223372036854775807
// proof:requires c.Applied >= 0 && c.Applied < 9223372036854775807
// proof:ensures c.Applied == old(c.Applied)+1 && c.Next == old(c.Next)+1
func Retry(c *models.Consumer) {
	offset := c.Next
	models.KafkaApply(c, offset)
	models.KafkaApply(c, offset)
}

// proof:requires k != nil && now >= 0 && k.Expires <= now && expires > now
// proof:ensures k.Value == 1
func Compete(k *models.Key, now, expires int64) {
	models.RedisSetNX(k, now, expires, 1)
	models.RedisSetNX(k, now, expires, 2)
}
