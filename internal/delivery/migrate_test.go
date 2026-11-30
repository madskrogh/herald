package delivery_test

import (
	"log/slog"
	"sync"
	"testing"

	"github.com/madskrogh/herald/internal/delivery"
	"github.com/madskrogh/herald/internal/pgtest"
)

// TestConcurrentMigrate runs the migrate step several times at once on the
// same database, as overlapping deploys or a retried Job would (R-102). The
// schema's migrations build an index concurrently, which waits for every
// other session's snapshot, so a run waiting for its turn must hold none.
func TestConcurrentMigrate(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	dbURL := pgtest.NewDatabase(t)

	const runs = 8
	errs := make([]error, runs)
	var wg sync.WaitGroup
	for i := range runs {
		wg.Go(func() {
			errs[i] = delivery.Migrate(t.Context(), dbURL, slog.New(slog.DiscardHandler))
		})
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("run %d: Migrate: %v", i, err)
		}
	}
}
