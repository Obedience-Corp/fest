package workflow

import (
	"context"
	"fmt"
	"strings"

	"github.com/Obedience-Corp/fest/internal/config"
	"github.com/Obedience-Corp/fest/internal/hooks"
)

// ApprovalPolicy is the approvals.mode in effect for this navigator's document.
type ApprovalPolicy struct {
	config.ResolvedApprovals
	// JudgeMissing is true when the mode is auto but no approval judge is
	// configured, so checkpoints still wait for a person.
	JudgeMissing bool
	// Err is a setting or judge configuration that could not be resolved.
	// Every checkpoint is left to a person until it is fixed.
	Err error
}

// Explicit reports whether a config file set the mode.
func (p ApprovalPolicy) Explicit() bool {
	return p.Source != ""
}

// Describe names the mode and the file that set it, or "" for the default.
func (p ApprovalPolicy) Describe() string {
	if !p.Explicit() {
		return ""
	}
	line := fmt.Sprintf("%s (%s)", p.Mode, p.Source)
	if p.JudgeMissing {
		line += "; no approval judge is configured, so checkpoints still need a person"
	}
	return line
}

// stamp records an explicitly configured mode on a decision.
func (p ApprovalPolicy) stamp(decision DecisionMetadata) DecisionMetadata {
	if p.Explicit() {
		decision.ApprovalMode, decision.ApprovalModeSource = string(p.Mode), p.Source
	}
	return decision
}

// ApprovalPolicy returns the policy applied when the document was loaded.
func (n *Navigator) ApprovalPolicy() ApprovalPolicy {
	return n.approvalPolicy
}

// applyApprovalMode resolves approvals.mode and reclassifies the loaded
// checkpoints to match. Every approval route reads the checkpoint class, so
// setting it once here keeps fest next, approve, judge, notifications and
// status in agreement. The document on disk is not changed.
func (n *Navigator) applyApprovalMode(ctx context.Context) {
	n.approvalPolicy = ApprovalPolicy{ResolvedApprovals: config.ResolvedApprovals{Mode: config.ApprovalModeJudge}}
	if !hasBlockingCheckpoint(n.steps) {
		return
	}

	resolved, err := config.LoadApprovals(ctx, n.festivalPath)
	n.approvalPolicy.ResolvedApprovals = resolved
	if err == nil && resolved.Mode == config.ApprovalModeAuto {
		var command string
		command, err = n.lookupJudgeCommand(ctx)
		n.approvalPolicy.JudgeMissing = err == nil && command == ""
	}
	n.approvalPolicy.Err = err
	n.approvalPolicy.apply(n.steps)
}

// apply reclassifies blocking checkpoints for the policy. Steps marked
// approval: human-required are left alone in every mode.
func (p ApprovalPolicy) apply(steps []WorkflowStep) {
	for i := range steps {
		step := &steps[i]
		if !step.Checkpoint.IsBlocking() || isHumanRequiredStep(*step) {
			continue
		}
		switch {
		case p.Err != nil, p.Mode == config.ApprovalModeHuman:
			step.CheckpointClass = CheckpointClassOperatorAttestation
		case p.Mode == config.ApprovalModeAuto && !p.JudgeMissing:
			if ClassifyCheckpoint(*step) == CheckpointClassOperatorAttestation {
				delegateAttestation(step)
			}
		}
	}
}

// delegateAttestation turns a human attestation into a review a judge can
// answer. The shipped attestations ask whether the user approved, which a judge
// can only reject, so the step also states that no user review is expected.
func delegateAttestation(step *WorkflowStep) {
	step.CheckpointClass = CheckpointClassArtifactReview
	step.Goal = strings.TrimSpace("Is the work complete and clear enough for the next step? " +
		"The operator authorized unattended approval (approvals.mode: auto), so no user review is expected. " +
		"Original question: " + step.Goal)
	step.Actions = append([]string{
		"Judge the deliverables themselves; do not require evidence that a user reviewed or approved them",
	}, step.Actions...)
	step.CheckpointText = strings.TrimSpace("APPROVAL REQUIRED - unattended approval authorized by approvals.mode: auto. " +
		"Original checkpoint: " + step.CheckpointText)
}

func hasBlockingCheckpoint(steps []WorkflowStep) bool {
	for _, step := range steps {
		if step.Checkpoint.IsBlocking() {
			return true
		}
	}
	return false
}

func isHumanRequiredStep(step WorkflowStep) bool {
	return strings.EqualFold(strings.TrimSpace(step.Approval), "human-required")
}

func (n *Navigator) lookupJudgeCommand(ctx context.Context) (string, error) {
	load := n.notificationHooks
	if load == nil {
		load = hooks.LookupApprovalJudgeCommand
	}
	return load(ctx, n.festivalPath)
}
