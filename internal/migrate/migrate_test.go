package migrate_test

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/madskrogh/herald/internal/migrate"
	"github.com/madskrogh/herald/internal/pgtest"
)

func TestMain(m *testing.M) {
	pgtest.Main(m)
}

// concurrentIndex is a schema's migrations whose second builds an index
// CONCURRENTLY, which waits for every other session's open statement to
// end.
var concurrentIndex = fstest.MapFS{
	"00001_create_table.sql": {Data: []byte(`-- +goose Up
CREATE TABLE probe.items (id bigint PRIMARY KEY, name text NOT NULL);

-- +goose Down
DROP TABLE probe.items;
`)},
	"00002_index_items.sql": {Data: []byte(`-- +goose NO TRANSACTION

-- +goose Up
CREATE INDEX CONCURRENTLY items_name ON probe.items (name);

-- +goose Down
DROP INDEX CONCURRENTLY probe.items_name;
`)},
}

// TestOverlappingRunsTakeTurns runs the migrations several times at once on
// one database, as overlapping deploys or a retried Job would (R-102). Runs
// waiting for their turn must not keep the run ahead of them from building
// its index (R-124): each must succeed.
func TestOverlappingRunsTakeTurns(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	dbURL := pgtest.NewDatabase(t)
	schema := migrate.Schema{Name: "probe", Create: "CREATE SCHEMA IF NOT EXISTS probe"}
	// Runs that wait for each other never finish, so a deadline turns that
	// into errors rather than a hung test. The runs take well under a
	// second when they take turns.
	ctx, cancel := context.WithTimeoutCause(t.Context(), 30*time.Second, errors.New("runs still waiting after 30s"))
	defer cancel()

	const runs = 8
	errs := make([]error, runs)
	var wg sync.WaitGroup
	for i := range runs {
		wg.Go(func() {
			errs[i] = migrate.Run(ctx, dbURL, schema, concurrentIndex, slog.New(slog.DiscardHandler))
		})
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("run %d: Run: %v", i, err)
		}
	}
}
