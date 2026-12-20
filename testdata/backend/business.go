package backend

import "goproof/models"

// proof:requires state == 0
// proof:transition state result 0->1 1->2
func Skip(state int) int { return 2 }

// proof:requires row != nil
// proof:invariant row.Balance >= 0
func Overdraw(row *models.Row) { row.Balance-- }

// proof:requires row != nil && row.Version >= 0 && row.Version < 9223372036854775807 && row.Balance >= 0
// proof:ensures row.Balance == 100
func Stale(row *models.Row) { models.PGCommit(row, row.Version+1, 100, true) }

// proof:requires c != nil && c.Next >= 0 && c.Next < 100 && c.Applied >= 0 && c.Applied < 100
// proof:ensures c.Applied == old(c.Applied)+1
func Duplicate(c *models.Consumer) {
	offset := c.Next
	models.KafkaApply(c, offset)
	c.Next = offset
	models.KafkaApply(c, offset)
}

// proof:requires k != nil && k.Expires == 5
// proof:ensures k.Value == old(k.Value)
func Expired(k *models.Key) { models.RedisSetNX(k, 5, 10, 1) }
