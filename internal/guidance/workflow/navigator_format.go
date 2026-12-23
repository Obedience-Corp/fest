package workflow

import (
	"context"
	"strings"

	"github.com/Obedience-Corp/fest/embedded/templates/agent"
	"github.com/Obedience-Corp/fest/internal/config"
	"github.com/Obedience-Corp/fest/internal/guidance"
	"github.com/Obedience-Corp/fest/internal/hooks"
	"github.com/Obedience-Corp/fest/internal/scope"
	"github.com/Obedience-Corp/fest/internal/workspace"
)

// FormatInstructions generates agent-friendly workflow instructions using templates.
func (n *Navigator) FormatInstructions(ctx context.Context) (string, error) {
	if err := n.EnsureInitialized(); err != nil {
		return "", err
	}

	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}

	// Check if complete
	if n.workflowState.IsComplete() {
		return n.formatComplete(), nil
	}

	// No steps
	if len(n.steps) == 0 {
		return "No workflow steps defined.\n", nil
	}

	currentStepNum := n.workflowState.CurrentStep
	if currentStepNum < 1 || currentStepNum > len(n.steps) {
		return "Invalid workflow state.\n", nil
	}

	step := n.steps[currentStepNum-1]
	stepState := n.workflowState.GetStepState(currentStepNum)

	// Check if this is a blocking step that's currently in progress (awaiting user action)
	// A blocking checkpoint means the user needs to approve before advancing
	if step.Checkpoint.IsBlocking() && stepState.Status == StepStatusInProgress {
		return n.formatCheckpoint(ctx, step)
	}

	return n.formatStep(ctx, step, stepState)
}

// displayPhaseType returns the uppercased phase type for use in rendered headers.
// It prefers the context's PhaseType (e.g. "ingest", "planning") over the mode
// string, which is always "workflow" for workflow-based phases and gives no
// useful identity when multiple workflow phases appear in sequence.
func (n *Navigator) displayPhaseType() string {
	if n.Ctx != nil && n.Ctx.PhaseType != "" {
		return strings.ToUpper(n.Ctx.PhaseType)
	}
	return strings.ToUpper(string(n.mode))
}

// formatComplete renders the completion message using templates.
func (n *Navigator) formatComplete() string {
	type stepSummary struct {
		Number int
		Name   string
	}

	steps := make([]stepSummary, len(n.steps))
	for i, step := range n.steps {
		steps[i] = stepSummary{
			Number: step.Number,
			Name:   step.Name,
		}
	}

	data := map[string]any{
		"PhaseType":  n.displayPhaseType(),
		"TotalSteps": n.workflowState.TotalSteps,
		"Steps":      steps,
	}

	output, err := agent.Render("workflow/complete", data)
	if err != nil {
		// Fallback to simple message on error
		return "# Workflow Complete\n\nAll steps completed. Run `fest status` to view progress.\n"
	}
	return output
}

// formatCheckpoint renders the checkpoint template for blocking steps.
func (n *Navigator) formatCheckpoint(ctx context.Context, step WorkflowStep) (string, error) {
	judgeWaiting, judgeFailed := false, false
	judgeFailedDetail, judgeCommand := "", ""
	if n.workflowState != nil {
		if ss := n.workflowState.GetStepState(step.Number); ss != nil && ss.Judge != nil {
			judgeWaiting = ss.Judge.Status == JudgeRunning
			judgeFailed = ss.Judge.Status == JudgeFailed
			judgeFailedDetail = DisplayFeedback(ss.Judge.Detail)
			judgeCommand = ss.Judge.Command
		}
	}
	data := map[string]any{
		"InstructionHeader":      guidance.InstructionHeader,
		"StepNumber":             step.Number,
		"StepName":               step.Name,
		"Goal":                   step.Goal,
		"Actions":                step.Actions,
		"JudgeConfigured":        n.approvalJudgeConfigured(ctx),
		"JudgeWaiting":           judgeWaiting,
		"JudgeFailed":            judgeFailed,
		"JudgeFailedDetail":      judgeFailedDetail,
		"JudgeCommand":           judgeCommand,
		"OperatorAttestation":    ClassifyCheckpoint(step) == CheckpointClassOperatorAttestation,
		"SkippedHooksUndeclared": n.skippedUndeclaredLine(ctx, step),
		"HumanApprovalRequired":  isHumanRequiredStep(step),
		"PhaseBlockers":          n.gateBlockersBlock(),
		"ApprovalMode":           n.approvalPolicy.Describe(),
	}

	return agent.Render("workflow/checkpoint", data)
}

// gateBlockersBlock returns the blocked-task block for a phase gate, or "" for
// a WORKFLOW.md step or a phase with nothing blocked.
func (n *Navigator) gateBlockersBlock() string {
	if !n.IsGate() || n.phaseTasks == nil {
		return ""
	}
	return FormatPhaseBlockers(n.phaseTasks.Blocked)
}

// approvalJudgeConfigured reports whether the operator has delegated blocking
// checkpoints to an approval judge via hooks.definitions.approval_judge.
//
// Detection must not depend solely on scope.WorkspaceFrom(ctx): fest next uses
// scope.Global and never injects workspace into context, so WorkspaceFrom is
// empty even when .festival/config.yaml configures the judge. Fall back to
// resolving the festivals root from the navigator's festival path.
func (n *Navigator) approvalJudgeConfigured(ctx context.Context) bool {
	return strings.TrimSpace(n.ApprovalJudgeCommand(ctx)) != ""
}

// ApprovalJudgeCommand returns the resolved approval_judge hook command when
// configured (definitions.approval_judge across layers, or the legacy flat
// hooks.definitions.approval_judge alias). Empty means manual approval path.
func (n *Navigator) ApprovalJudgeCommand(ctx context.Context) string {
	festivalPath := ""
	if n != nil && n.BaseNavigator != nil && n.Ctx != nil {
		festivalPath = strings.TrimSpace(n.Ctx.FestivalPath)
	}
	if festivalPath != "" {
		if eff, err := hooks.LoadAndResolve(ctx, festivalPath); err == nil && eff != nil {
			if h, ok := eff.Hooks[hooks.ApprovalJudgeName]; ok && h.Enabled {
				if cmd := strings.TrimSpace(h.Command); cmd != "" {
					return cmd
				}
			}
		}
	}

	festivalsRoot := n.festivalsRoot(ctx)
	if festivalsRoot == "" {
		return ""
	}
	cfg, err := config.LoadWorkspaceConfig(festivalsRoot)
	if err != nil || cfg == nil {
		return ""
	}
	festivals := cfg.Hooks
	if eff, err := hooks.Resolve(nil, &festivals, nil); err == nil && eff != nil {
		if h, ok := eff.Hooks[hooks.ApprovalJudgeName]; ok && h.Enabled {
			if cmd := strings.TrimSpace(h.Command); cmd != "" {
				return cmd
			}
		}
	}
	return ""
}

// festivalsRoot resolves the campaigns festivals/ directory used for
// .festival/config.yaml lookup.
func (n *Navigator) festivalsRoot(ctx context.Context) string {
	if ctx != nil {
		if ws, ok := scope.WorkspaceFrom(ctx); ok && ws != nil && ws.FestivalsPath != "" {
			return ws.FestivalsPath
		}
	}
	// fest next is scope.Global and does not inject workspace; recover from
	// the festival path the navigator already resolved.
	start := ""
	if n != nil && n.BaseNavigator != nil && n.Ctx != nil {
		if n.Ctx.FestivalPath != "" {
			start = n.Ctx.FestivalPath
		} else if n.Ctx.PhasePath != "" {
			start = n.Ctx.PhasePath
		}
	}
	if start == "" {
		return ""
	}
	lookupCtx := ctx
	if lookupCtx == nil {
		lookupCtx = context.Background()
	}
	ws, err := workspace.FindWorkspace(lookupCtx, start)
	if err != nil {
		return ""
	}
	return ws.FestivalsPath
}

// formatStep renders the step template for the current workflow step.
func (n *Navigator) formatStep(ctx context.Context, step WorkflowStep, stepState *StepState) (string, error) {
	status := string(stepState.Status)
	feedback := DisplayFeedback(stepState.Feedback)

	isGate := n.docFilename == "GATES.md"
	phaseType := n.displayPhaseType()
	if isGate {
		phaseType = phaseType + " PHASE GATE"
	}

	data := map[string]any{
		"InstructionHeader":   guidance.InstructionHeader,
		"PhaseType":           phaseType,
		"PhaseName":           n.Ctx.PhaseName,
		"StepNumber":          step.Number,
		"TotalSteps":          n.workflowState.TotalSteps,
		"StepName":            step.Name,
		"Goal":                step.Goal,
		"Actions":             step.Actions,
		"Output":              step.Output,
		"IsBlocking":          step.Checkpoint.IsBlocking(),
		"Status":              status,
		"Feedback":            feedback,
		"Followups":           stepState.Followups,
		"CurrentStep":         n.workflowState.CurrentStep,
		"IsGate":              isGate,
		"JudgeConfigured":     n.approvalJudgeConfigured(ctx),
		"OperatorAttestation": ClassifyCheckpoint(step) == CheckpointClassOperatorAttestation,
		"JudgeRetryAvailable": stepState.Status == StepStatusBlocked &&
			ClassifyCheckpoint(step) != CheckpointClassOperatorAttestation &&
			IsJudgeRejection(stepState) && n.approvalJudgeConfigured(ctx),
		"Resubmitted": stepState.AwaitingReview(),
		"CanResubmit": stepState.Status == StepStatusBlocked && step.Checkpoint.IsBlocking() &&
			!IsJudgeRejection(stepState),
		"SkippedHooksUndeclared": n.skippedUndeclaredLine(ctx, step),
		"HumanApprovalRequired":  strings.EqualFold(strings.TrimSpace(step.Approval), "human-required"),
		"PhaseBlockers":          n.gateBlockersBlock(),
		"ApprovalMode":           n.approvalPolicy.Describe(),
	}

	return agent.Render("workflow/step", data)
}

// skippedUndeclaredLine returns fest next guidance for bound names not declared.
func (n *Navigator) skippedUndeclaredLine(ctx context.Context, step WorkflowStep) string {
	festivalPath := ""
	if n != nil && n.BaseNavigator != nil && n.Ctx != nil {
		festivalPath = n.Ctx.FestivalPath
	}
	level := hooks.LevelGate
	if n == nil || n.docFilename != "GATES.md" {
		level = hooks.LevelPhase
	}
	var eff *hooks.Effective
	if festivalPath != "" {
		if resolved, err := hooks.LoadAndResolve(ctx, festivalPath); err == nil {
			eff = resolved
		}
	}
	if eff == nil {
		eff, _ = hooks.Resolve(nil, nil, nil)
	}
	plan := eff.PlanBindings(level, step.Hooks.Pre, step.Hooks.Post)
	return hooks.FormatSkippedUndeclaredLine(plan)
}

// FormatProgress renders the progress template showing workflow status.
func (n *Navigator) FormatProgress(ctx context.Context) (string, error) {
	if err := n.EnsureInitialized(); err != nil {
		return "", err
	}

	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}

	type stepInfo struct {
		Number     int
		Name       string
		Status     string
		IsBlocking bool
	}

	steps := make([]stepInfo, len(n.steps))
	for i, step := range n.steps {
		state := n.workflowState.GetStepState(step.Number)
		steps[i] = stepInfo{
			Number:     step.Number,
			Name:       step.Name,
			Status:     string(state.Status),
			IsBlocking: step.Checkpoint.IsBlocking(),
		}
	}

	currentStatus := ""
	if n.workflowState.CurrentStep >= 1 && n.workflowState.CurrentStep <= len(n.steps) {
		state := n.workflowState.GetStepState(n.workflowState.CurrentStep)
		currentStatus = string(state.Status)
	}

	data := map[string]any{
		"PhaseName":     n.Ctx.PhaseName,
		"PhaseType":     n.displayPhaseType(),
		"Completed":     n.workflowState.CompletedCount(),
		"Total":         n.workflowState.TotalSteps,
		"CurrentStep":   n.workflowState.CurrentStep,
		"CurrentStatus": currentStatus,
		"Steps":         steps,
	}

	return agent.Render("workflow/progress", data)
}
