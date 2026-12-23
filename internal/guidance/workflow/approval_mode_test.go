package workflow

import (
	"errors"
	"strings"
	"testing"

	"github.com/Obedience-Corp/fest/internal/config"
)

func TestApprovalPolicyApply(t *testing.T) {
	const review, attest = CheckpointClassArtifactReview, CheckpointClassOperatorAttestation
	policy := func(mode config.ApprovalMode) ApprovalPolicy {
		return ApprovalPolicy{ResolvedApprovals: config.ResolvedApprovals{Mode: mode}}
	}
	autoNoJudge := policy(config.ApprovalModeAuto)
	autoNoJudge.JudgeMissing = true
	broken := policy(config.ApprovalModeAuto)
	broken.Err = errors.New("bad config")

	tests := []struct {
		name                   string
		policy                 ApprovalPolicy
		wantReview, wantAttest CheckpointClass
	}{
		{"judge keeps declared classes", policy(config.ApprovalModeJudge), review, attest},
		{"auto delegates attestations", policy(config.ApprovalModeAuto), review, review},
		{"auto without a judge changes nothing", autoNoJudge, review, attest},
		{"human claims every checkpoint", policy(config.ApprovalModeHuman), attest, attest},
		{"unresolved config fails closed", broken, attest, attest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			steps := []WorkflowStep{
				{Name: "GOAL", Checkpoint: CheckpointUserApproval, CheckpointClass: review},
				{Name: "APPROVAL", Checkpoint: CheckpointUserApproval, CheckpointClass: attest},
				{Name: "DEPLOY", Checkpoint: CheckpointUserApproval, CheckpointClass: attest, Approval: "human-required"},
				{Name: "WORK"},
			}
			tt.policy.apply(steps)
			if got := steps[0].CheckpointClass; got != tt.wantReview {
				t.Errorf("artifact_review became %q, want %q", got, tt.wantReview)
			}
			if got := steps[1].CheckpointClass; got != tt.wantAttest {
				t.Errorf("operator_attestation became %q, want %q", got, tt.wantAttest)
			}
			if got := steps[2]; got.CheckpointClass != attest || got.CheckpointText != "" {
				t.Errorf("human-required step changed: %+v", got)
			}
			if got := steps[3].CheckpointClass; got != "" {
				t.Errorf("non-blocking step changed to %q", got)
			}
		})
	}
}

func TestDelegateAttestationKeepsQuestionAndGainsEvidence(t *testing.T) {
	step := WorkflowStep{
		Name:            "APPROVAL",
		Goal:            "Did the user explicitly approve the plan?",
		Actions:         []string{"Check task scope"},
		Checkpoint:      CheckpointUserApproval,
		CheckpointText:  "APPROVAL REQUIRED - Confirm user approved the plan",
		CheckpointClass: CheckpointClassOperatorAttestation,
	}
	delegateAttestation(&step)

	if !strings.Contains(step.Goal, "no user review is expected") ||
		!strings.Contains(step.Goal, "Did the user explicitly approve the plan?") {
		t.Errorf("goal lost the authorization or the question: %q", step.Goal)
	}
	if len(step.Actions) != 2 || step.Actions[1] != "Check task scope" {
		t.Errorf("original actions lost: %q", step.Actions)
	}
	if IsPresentationStep(step) {
		t.Error("the added text must not make the step require PRESENTATION.md")
	}
	if len(DefaultEvidencePaths(step)) == 0 {
		t.Error("a delegated attestation must offer the judge evidence")
	}
}
