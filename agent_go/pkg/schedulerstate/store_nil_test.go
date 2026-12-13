package schedulerstate

import (
	"context"
	"testing"
)

func TestStoreNilAndClosedGuards(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		store *Store
	}{
		{name: "nil_receiver", store: nil},
		{name: "nil_db", store: &Store{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.store.GetRun(ctx, "run-1"); err == nil {
				t.Fatal("GetRun: expected error, got nil")
			}
			if err := tc.store.AssignRunFolder(ctx, "run-1", "iter-1"); err == nil {
				t.Fatal("AssignRunFolder: expected error, got nil")
			}
			if err := tc.store.Transition(ctx, Transition{RunID: "run-1", To: StateFailed}); err == nil {
				t.Fatal("Transition: expected error, got nil")
			}
		})
	}
}
