package scenario_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/google/go-cmp/cmp"

	"github.com/madskrogh/herald/internal/e2e"
	"github.com/madskrogh/herald/internal/scenario"
)

// fakeAPI answers each list call with the next result it has, and the last
// one again after that.
type fakeAPI struct {
	deliveries []result[[]e2e.Delivery]
	attempts   []result[[]e2e.RecordedAttempt]
	calls      int
}

type result[T any] struct {
	val T
	err error
}

func next[T any](rs []result[T], calls *int) (T, error) {
	r := rs[min(*calls, len(rs)-1)]
	*calls++
	return r.val, r.err
}

func (f *fakeAPI) ListDeliveries(context.Context, uuid.UUID) ([]e2e.Delivery, error) {
	return next(f.deliveries, &f.calls)
}

func (f *fakeAPI) ListAttempts(context.Context, uuid.UUID) ([]e2e.RecordedAttempt, error) {
	return next(f.attempts, &f.calls)
}

// unavailable is what the Tenant API's client returns for the 503 that R-129
// gives a call no dispatcher answers.
func unavailable() error {
	return fmt.Errorf("GET /v1/messages/x/deliveries: %w", &e2e.StatusError{Code: http.StatusServiceUnavailable})
}

func TestWaitFinishedReadsThroughTheTenantAPI(t *testing.T) {
	t.Parallel()
	pending := []e2e.Delivery{{ID: edgeD11, State: e2e.StatePending}}
	done := []e2e.Delivery{{ID: edgeD11, State: e2e.StateSucceeded}}
	tests := []struct {
		name    string
		api     *fakeAPI
		want    []e2e.Delivery
		wantErr bool
	}{
		{
			name: "none listed yet, then pending, then finished",
			api: &fakeAPI{deliveries: []result[[]e2e.Delivery]{
				{val: nil}, {val: pending}, {val: done},
			}},
			want: done,
		},
		{
			name: "a call no dispatcher answers, then finished",
			api: &fakeAPI{deliveries: []result[[]e2e.Delivery]{
				{err: unavailable()}, {err: unavailable()}, {val: done},
			}},
			want: done,
		},
		{
			name:    "another error",
			api:     &fakeAPI{deliveries: []result[[]e2e.Delivery]{{err: &e2e.StatusError{Code: http.StatusInternalServerError}}}},
			wantErr: true,
		},
		{
			name:    "never finished",
			api:     &fakeAPI{deliveries: []result[[]e2e.Delivery]{{val: pending}}},
			wantErr: true,
		},
		{
			name:    "never answered",
			api:     &fakeAPI{deliveries: []result[[]e2e.Delivery]{{err: unavailable()}}},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				got, err := scenario.WaitFinished(ctx, tt.api, edgeM1)
				if (err != nil) != tt.wantErr {
					t.Fatalf("WaitFinished error = %v, want error: %v", err, tt.wantErr)
				}
				if !tt.wantErr {
					if diff := cmp.Diff(tt.want, got); diff != "" {
						t.Errorf("Deliveries (-want +got):\n%s", diff)
					}
				}
			})
		})
	}
}

func TestCountRecordedReadsThroughTheTenantAPI(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		three := make([]e2e.RecordedAttempt, 3)
		api := &fakeAPI{attempts: []result[[]e2e.RecordedAttempt]{{err: unavailable()}, {val: three}}}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		got, err := scenario.CountRecorded(ctx, api, edgeD22)
		if err != nil || got != 3 {
			t.Errorf("CountRecorded = %d, %v, want 3, nil", got, err)
		}
		api = &fakeAPI{attempts: []result[[]e2e.RecordedAttempt]{{err: &e2e.StatusError{Code: http.StatusNotFound}}}}
		if _, err := scenario.CountRecorded(ctx, api, edgeD22); err == nil {
			t.Errorf("CountRecorded of a Delivery the API doesn't know: no error")
		}
	})
}
