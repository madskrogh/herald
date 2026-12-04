package ingest

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/madskrogh/herald/internal/ingest/ingestdb"
	"github.com/madskrogh/herald/internal/retention"
)

// DeleteMessagesOlderThanRetention deletes up to limit of the Messages older
// than retention at now, oldest first, with their Deliveries, in one
// transaction (R-18). It returns what it deleted, with the Messages it
// deleted before they were handed off in ID order. A Message a relay holds
// claimed is left for a later call.
func (s *Store) DeleteMessagesOlderThanRetention(ctx context.Context, now time.Time, limit int) (retention.Deleted, error) {
	rows, err := s.q.DeleteMessagesAcceptedBefore(ctx, ingestdb.DeleteMessagesAcceptedBeforeParams{
		Before:      retention.Cutoff(now),
		MaxMessages: int32(limit),
	})
	if err != nil {
		return retention.Deleted{}, fmt.Errorf("delete messages older than retention: %w", err)
	}
	slices.SortFunc(rows, func(a, b ingestdb.DeleteMessagesAcceptedBeforeRow) int {
		return bytes.Compare(a.ID[:], b.ID[:])
	})
	var d retention.Deleted
	for _, row := range rows {
		d.Messages++
		d.Deliveries += int(row.DeliveryCount)
		if row.HandedOff {
			continue
		}
		d.Unsent = append(d.Unsent, retention.UnsentMessage{
			ID:            row.ID,
			TenantID:      row.TenantID,
			ApplicationID: row.ApplicationID,
			Deliveries:    int(row.DeliveryCount),
			Parked:        row.Parked,
			ParkError:     row.ParkError,
		})
	}
	return d, nil
}
