package workflow

import (
	"testing"

	"github.com/Obedience-Corp/fest/internal/progress"
	"github.com/Obedience-Corp/fest/internal/scope"
)

// The whole loop on disk: every command reloads the state the last one saved.
func TestRunAdvance_ResubmitsAPersonsRejection(t *testing.T) {
	festDir := setupWorkflowCheckpointFestival(t)
	ctx := scope.WithFestival(t.Context(), festDir)
	t.Chdir(festDir)
	awaiting := func() bool {
		t.Helper()
		store := progress.NewStore(festDir)
		if err := store.Load(ctx); err != nil {
			t.Fatal(err)
		}
		state, ok := store.WorkflowPhaseState("001_PLAN")
		if !ok {
			t.Fatal("workflow state missing")
		}
		return state.GetStepState(1).AwaitingReview()
	}

	for _, reason := range []string{"needs revision", "still not right"} {
		if err := runReject(ctx, reason); err != nil {
			t.Fatalf("reject: %v", err)
		}
		if awaiting() {
			t.Fatal("a fresh rejection must wait on the revision")
		}
		// Advancing twice is harmless: the step still waits on the person.
		for range 2 {
			if err := runAdvance(ctx); err != nil {
				t.Fatalf("advance after rejection: %v", err)
			}
			if !awaiting() {
				t.Fatal("the revision is not waiting on the person")
			}
		}
	}
}
