package delivery

import (
	"context"
	"fmt"
	"time"

	"github.com/madskrogh/herald/internal/delivery/deliverydb"
	"github.com/madskrogh/herald/internal/retention"
)

// DeleteMessagesOlderThanRetention deletes up to limit of the Messages older
// than retention at now, oldest first, with their Deliveries and their
// Attempts, in one transaction (R-18), and returns how many of each it
// deleted. A Message counts from when herald-api accepted it, or from when it
// was stored if its Batch didn't say. A worker recording an Attempt for one
// of the Deliveries finds its lease lost.
func (s *Store) DeleteMessagesOlderThanRetention(ctx context.Context, now time.Time, limit int) (retention.Deleted, error) {
	row, err := s.q.DeleteMessagesAcceptedBefore(ctx, deliverydb.DeleteMessagesAcceptedBeforeParams{
		Before:      retention.Cutoff(now),
		MaxMessages: int32(limit),
	})
	if err != nil {
		return retention.Deleted{}, fmt.Errorf("delete messages older than retention: %w", err)
	}
	return retention.Deleted{
		Messages:   int(row.Messages),
		Deliveries: int(row.Deliveries),
		Attempts:   int(row.Attempts),
	}, nil
}
