package retention_test

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/madskrogh/herald/internal/retention"
)

// recordingStore records the time of each round, and fails as told. It
// stands in for a store in tests of Run's pacing, which touches no Postgres;
// the stores' SQL is tested against Postgres.
type recordingStore struct {
	mu     sync.Mutex
	rounds []time.Time
	err    error
}

func (s *recordingStore) DeleteMessagesOlderThanRetention(_ context.Context, now time.Time, _ int) (retention.Deleted, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rounds = append(s.rounds, now)
	return retention.Deleted{}, s.err
}

func (s *recordingStore) times() []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Time(nil), s.rounds...)
}

// TestRunRoundsAtStartAndHourly checks that Run starts a round at once, and
// one an hour after each, failed or not, so that a Message is deleted well
// within `retention-lag` (R-18), and that it stops when told to.
func TestRunRoundsAtStartAndHourly(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		err  error
	}{
		{"rounds succeed", nil},
		{"rounds fail", errors.New("connection refused")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				store := &recordingStore{err: tt.err}
				round := retention.NewIngestRound(store, retention.Config{}, slog.New(slog.DiscardHandler))
				ctx, cancel := context.WithCancel(t.Context())
				start := time.Now()
				done := make(chan struct{})
				go func() {
					round.Run(ctx)
					close(done)
				}()
				synctest.Wait()
				time.Sleep(150 * time.Minute) // Fake time, inside the bubble.
				synctest.Wait()
				cancel()
				<-done

				want := []time.Time{start, start.Add(time.Hour), start.Add(2 * time.Hour)}
				if diff := cmp.Diff(want, store.times()); diff != "" {
					t.Errorf("rounds (-want +got):\n%s", diff)
				}
			})
		})
	}
}
