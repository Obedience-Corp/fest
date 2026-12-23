package workflow

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestResubmitRejection_WaitsOnThePersonAgain(t *testing.T) {
	ctx := t.Context()
	n, camp := campNavigator(t, []WorkflowStep{humanGate(1, "REVIEW"), {Number: 2, Name: "WRAP"}})
	if err := n.saveTransition(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if err := n.RejectWithDecision(ctx, "missing evidence", DecisionMetadata{Actor: "user"}); err != nil {
		t.Fatal(err)
	}

	if err := n.ResubmitRejection(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if pending := pendingIn(t, camp); len(pending) != 1 || pending[0].Step != 1 {
		t.Fatalf("pending after re-submit = %+v, want step 1", pending)
	}
	if step := n.workflowState.GetStepState(1); step.Status != StepStatusBlocked || step.Feedback != "missing evidence" {
		t.Fatalf("re-submitting must not clear the rejection: %+v", step)
	}

	// A second rejection takes it off the list until the next revision.
	if err := n.RejectWithDecision(ctx, "still missing", DecisionMetadata{Actor: "user"}); err != nil {
		t.Fatal(err)
	}
	if pending := pendingIn(t, camp); len(pending) != 0 {
		t.Fatalf("pending after second reject = %+v", pending)
	}
	if err := n.ResubmitRejection(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err := n.Approve(ctx); err != nil {
		t.Fatal(err)
	}
	if n.workflowState.CurrentStep != 2 {
		t.Fatalf("current step = %d, want 2", n.workflowState.CurrentStep)
	}
	want := "approval_requested,approval_rejected,approval_requested,approval_rejected,approval_requested,approval_approved"
	if got := ledgerKinds(t, camp); got != want {
		t.Fatalf("ledger = %s", got)
	}
}

func TestResubmitRejection_JudgeCannotTakeOverAPersonsRejection(t *testing.T) {
	ctx := t.Context()
	n, camp := campNavigator(t, []WorkflowStep{humanGate(1, "REVIEW")})
	n.notificationHooks = func(context.Context, string) (string, error) { return "judge", nil }
	n.steps[0].CheckpointClass = CheckpointClassArtifactReview
	if err := n.RejectWithDecision(ctx, "not good enough", DecisionMetadata{Actor: "user"}); err != nil {
		t.Fatal(err)
	}
	if err := n.ResubmitRejection(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if pending := pendingIn(t, camp); len(pending) != 1 {
		t.Fatalf("pending = %+v, want the revision to wait on the person", pending)
	}
	if err := n.ReopenJudgeRejection(ctx, 1); err == nil {
		t.Fatal("a judge reopened a step a person rejected")
	}
}

func TestResubmitRejection_LeavesJudgeRejectionToTheJudge(t *testing.T) {
	state := NewWorkflowState(1)
	state.StartCurrentStep()
	now := time.Now().UTC()
	state.BeginJudge(1, "judge", "run-1", 1, now)
	state.RecordJudgeOutcome(1, "run-1", JudgeRejected, "missing proof", now)
	state.RejectWithDecision("missing proof", DecisionMetadata{Actor: "agent", Summary: "missing proof"})
	if state.ResubmitRejection(1) {
		t.Fatal("a judge rejection was handed to a person")
	}
}

func TestStepText_RejectionAndResubmission(t *testing.T) {
	ctx := t.Context()
	n, _ := campNavigator(t, []WorkflowStep{humanGate(1, "REVIEW")})
	if err := n.RejectWithDecision(ctx, "missing evidence", DecisionMetadata{Actor: "user"}); err != nil {
		t.Fatal(err)
	}
	render := func() string {
		t.Helper()
		text, err := n.formatStep(ctx, n.steps[0], n.workflowState.GetStepState(1))
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	if text := render(); !strings.Contains(text, "missing evidence") || !strings.Contains(text, "fest workflow advance") {
		t.Fatalf("a rejected step must say how to re-submit it:\n%s", text)
	}
	if err := n.ResubmitRejection(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if text := render(); !strings.Contains(text, "waiting for the user's decision") || strings.Contains(text, "BLOCKED") {
		t.Fatalf("a re-submitted step must say who it is waiting on:\n%s", text)
	}
}
