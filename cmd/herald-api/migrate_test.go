package main

import (
	"bytes"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/goleak"

	"github.com/madskrogh/herald/internal/ingest/ingesttest"
	"github.com/madskrogh/herald/internal/natstest"
	"github.com/madskrogh/herald/internal/pgtest"
	"github.com/madskrogh/herald/internal/testmain"
)

func TestMain(m *testing.M) {
	// run starts its servers' goroutines, pprof's among them, and must stop
	// them all before it returns. The leak check runs once the containers
	// are gone, so their clients' goroutines have stopped.
	goleak.VerifyTestMain(testRun(func() int {
		return testmain.RunCode(m, pgtest.Start, natstest.Start)
	}))
}

// testRun is a function that runs the tests and returns the exit code, as
// goleak.VerifyTestMain takes them.
type testRun func() int

func (f testRun) Run() int { return f() }

func TestMigrate(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	dbURL := pgtest.NewDatabase(t)
	env := map[string]string{"HERALD_DATABASE_URL": dbURL}

	// The second run finds nothing to apply, as when the migrate step runs
	// before every start of the stack.
	wantLogs := [][]logRecord{
		{
			{Level: "INFO", Msg: "applied migration", Service: "herald-api", Version: 1},
			{Level: "INFO", Msg: "applied migration", Service: "herald-api", Version: 2},
			{Level: "INFO", Msg: "applied migration", Service: "herald-api", Version: 3},
			{Level: "INFO", Msg: "applied migration", Service: "herald-api", Version: 4},
			{Level: "INFO", Msg: "applied migration", Service: "herald-api", Version: 5},
			{Level: "INFO", Msg: "applied migration", Service: "herald-api", Version: 6},
			{Level: "INFO", Msg: "applied migration", Service: "herald-api", Version: 7},
			{Level: "INFO", Msg: "schema up to date", Service: "herald-api", Version: 7},
		},
		{
			{Level: "INFO", Msg: "schema up to date", Service: "herald-api", Version: 7},
		},
	}
	for i, want := range wantLogs {
		var stdout bytes.Buffer
		if err := run(t.Context(), []string{"migrate"}, mapEnv(env), &stdout); err != nil {
			t.Fatalf("run migrate: %v\nlog:\n%s", err, &stdout)
		}
		if diff := cmp.Diff(want, decodeLog(t, &stdout)); diff != "" {
			t.Errorf("run %d: log (-want +got):\n%s", i+1, diff)
		}
	}

	store, _ := ingesttest.NewStore(t, dbURL)
	if _, err := store.CreateTenant(t.Context(), "Acme"); err != nil {
		t.Errorf("CreateTenant after migrate: %v", err)
	}
}

func TestRunUsageErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		args    []string
		env     map[string]string
		wantErr string
	}{
		{
			name:    "migrate without a database URL",
			args:    []string{"migrate"},
			wantErr: "HERALD_DATABASE_URL is not set",
		},
		{
			name:    "migrate with extra arguments",
			args:    []string{"migrate", "down"},
			env:     map[string]string{"HERALD_DATABASE_URL": "postgres://unused"},
			wantErr: `migrate: unexpected argument "down"`,
		},
		{
			// The shared settings are checked in internal/config; this case
			// checks that serving reads them.
			name:    "serve without a NATS URL",
			env:     map[string]string{"HERALD_DATABASE_URL": "postgres://unused", "HERALD_KEYRING": testKeyring},
			wantErr: "HERALD_NATS_URL is not set",
		},
		{
			name:    "unknown command",
			args:    []string{"frobnicate"},
			wantErr: `unknown command "frobnicate"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var stdout bytes.Buffer
			err := run(t.Context(), tt.args, mapEnv(tt.env), &stdout)
			if err == nil {
				t.Fatalf("run(%q) succeeded, want error %q", tt.args, tt.wantErr)
			}
			if diff := cmp.Diff(tt.wantErr, err.Error()); diff != "" {
				t.Errorf("run(%q) error (-want +got):\n%s", tt.args, diff)
			}
		})
	}
}

// mapEnv returns a getenv function that looks names up in env.
func mapEnv(env map[string]string) func(string) string {
	return func(name string) string { return env[name] }
}
