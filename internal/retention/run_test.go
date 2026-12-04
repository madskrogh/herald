package retention_test

import (
	"bytes"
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
	// takes is how long each round takes, in the bubble's fake time.
	takes time.Duration
}

func (s *recordingStore) DeleteMessagesOlderThanRetention(_ context.Context, now time.Time, _ int) (retention.Deleted, error) {
	s.mu.Lock()
	s.rounds = append(s.rounds, now)
	s.mu.Unlock()
	time.Sleep(s.takes) // Fake time, inside the bubble.
	return retention.Deleted{}, s.err
}

func (s *recordingStore) times() []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Time(nil), s.rounds...)
}

// TestRunRoundsAtStartAndHourly checks that Run starts a round at once, and
// one `retention-interval` (an hour) after the start of each, failed or not,
// however long each takes (R-138), and that it stops when told to.
func TestRunRoundsAtStartAndHourly(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		err   error
		takes time.Duration
	}{
		{"rounds succeed", nil, 0},
		{"rounds fail", errors.New("connection refused"), 0},
		{"rounds take 40 minutes", nil, 40 * time.Minute},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				store := &recordingStore{err: tt.err, takes: tt.takes}
				round := retention.NewIngestRounds(store, retention.Config{}, slog.New(slog.DiscardHandler))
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

// TestRunLogsARoundCutOffByShutdown checks R-138: a round cut off by
// shutdown has a failed span, and so a warning line too.
func TestRunLogsARoundCutOffByShutdown(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		store := &recordingStore{err: context.Canceled, takes: time.Minute}
		round := retention.NewIngestRounds(store, retention.Config{}, slog.New(slog.NewJSONHandler(&logs, nil)))
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			round.Run(ctx)
			close(done)
		}()
		synctest.Wait() // The round is under way.
		cancel()
		<-done

		if got := len(logLines(t, &logs, "retention round failed")); got != 1 {
			t.Errorf("%d \"retention round failed\" lines, want 1", got)
		}
	})
}
