package delivery

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/madskrogh/herald/internal/delivery/deliverydb"
	"github.com/madskrogh/herald/internal/retention"
)

// DeleteMessagesOlderThanRetention deletes up to limit of the Messages older
// than retention at now, oldest first, with their Deliveries and their
// Attempts, in one transaction (R-18), and returns how many of each it
// deleted. A Message counts from when herald-api accepted it, or from when it
// was stored if its Batch didn't say. A worker recording an Attempt for one
// of the Deliveries is waited for, and a worker that records one later finds
// its lease lost.
func (s *Store) DeleteMessagesOlderThanRetention(ctx context.Context, now time.Time, limit int) (retention.Deleted, error) {
	var d retention.Deleted
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		ids, err := q.LockMessagesAcceptedBefore(ctx, deliverydb.LockMessagesAcceptedBeforeParams{
			Before:      retention.Cutoff(now),
			MaxMessages: int32(limit),
		})
		if err != nil || len(ids) == 0 {
			return err
		}
		// A statement sees only what was committed when it started, so the
		// Deliveries are locked first, in a statement of their own: an
		// Attempt a worker commits meanwhile is then seen, and deleted, by
		// the statement that deletes them.
		if err := q.LockMessageDeliveries(ctx, ids); err != nil {
			return err
		}
		row, err := q.DeleteMessages(ctx, ids)
		if err != nil {
			return err
		}
		d = retention.Deleted{Messages: int(row.Messages), Deliveries: int(row.Deliveries), Attempts: int(row.Attempts)}
		return nil
	})
	if err != nil {
		return retention.Deleted{}, fmt.Errorf("delete messages older than retention: %w", err)
	}
	return d, nil
}
