package workflow

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Obedience-Corp/camp/pkg/approvalkit"

	"github.com/Obedience-Corp/fest/internal/chaining"
	festerrors "github.com/Obedience-Corp/fest/internal/errors"
	wf "github.com/Obedience-Corp/fest/internal/guidance/workflow"
	"github.com/Obedience-Corp/fest/internal/lifecycle"
	"github.com/Obedience-Corp/fest/internal/progress"
	"github.com/Obedience-Corp/fest/internal/scope"
	"github.com/Obedience-Corp/fest/internal/ui"
	"github.com/Obedience-Corp/fest/internal/workflow/localstore"
	"github.com/Obedience-Corp/fest/internal/workflow/standalone"
	"github.com/spf13/cobra"
)

// runAdvanceBootstrap converts an anonymous WORKFLOW.md into tracked mode
// (D007 — fest writes only .workflow/, never .workitem). After bootstrap it
// appends a start+done pair so step 1 reads as completed.
//
// Step 1's checkpoint is honored with the same semantics as runAdvanceTracked:
// a blocking checkpoint on step 1 is never auto-approved by bootstrap. The run
// is created, step 1 is recorded as done-and-waiting, and it stays there until
// 'fest workflow approve'.
func runAdvanceBootstrap(ctx context.Context, res *standalone.Result) error {
	steps, parseErr := wf.NewParser().Parse(ctx, res.WorkflowDoc)
	if parseErr != nil {
		return festerrors.Wrap(parseErr, "parsing WORKFLOW.md")
	}
	if len(steps) == 0 {
		return festerrors.Validation("WORKFLOW.md has no parseable steps").
			WithField("path", res.WorkflowDoc)
	}
	if _, err := EnsureTracked(ctx, res, BootstrapOptions{}); err != nil {
		return err
	}
	store := localstore.Open(filepath.Join(filepath.Dir(res.WorkflowDoc), ".workflow"), res.WorkflowDoc)
	if steps[0].Checkpoint.IsBlocking() {
		fmt.Println(ui.Success("✓ Bootstrapped tracked workflow"))
		return submitStandaloneCheckpoint(ctx, store, res.WorkflowDoc, steps, 1, true)
	}
	if err := store.AppendEvent(ctx, localstore.Event{EventType: localstore.EventStepStart}); err != nil {
		return err
	}
	if err := store.AppendEvent(ctx, localstore.Event{EventType: localstore.EventStepDone}); err != nil {
		return err
	}
	fmt.Println(ui.Success("✓ Bootstrapped tracked workflow and advanced step 1"))
	fmt.Println("next: " + ui.Accent("fest next"))
	return nil
}

// runAdvanceTracked advances a standalone tracked workflow by one step. It
// honors blocked state and blocking checkpoints with the same semantics as
// the festival navigator. Closes D030 finding #5 — previously this code path
// fell through to getWorkflowNavigator and failed.
//
// Step selection mirrors pickRenderStep so `fest workflow advance` operates
// on the same step `fest next` shows. After bootstrap (start+done for step 1)
// state.CurrentStep == state.CompletedSteps == 1, and the actionable step is
// state.CompletedSteps + 1. When a step is in flight (CurrentStep > CompletedSteps)
// only a Done event is appended; otherwise a Start+Done pair is appended for
// the next unstarted step.
func runAdvanceTracked(ctx context.Context, res *standalone.Result) error {
	store := localstore.Open(res.RuntimeDir, res.WorkflowDoc)
	state, err := store.LoadActive(ctx)
	if err != nil {
		return err
	}
	if state == nil {
		return festerrors.NotFound("no active run").
			WithHint("run 'fest workflow start' first")
	}

	steps, parseErr := wf.NewParser().Parse(ctx, res.WorkflowDoc)
	if parseErr != nil {
		return festerrors.Wrap(parseErr, "parsing WORKFLOW.md")
	}

	if state.Blocked {
		return advanceBlockedStandalone(ctx, store, res.WorkflowDoc, state, steps)
	}

	actionable := state.CurrentStep
	needStart := false
	if state.CurrentStep <= state.CompletedSteps {
		actionable = state.CompletedSteps + 1
		needStart = true
	}

	if actionable > len(steps) {
		if err := store.AppendEvent(ctx, localstore.Event{EventType: localstore.EventWorkflowRunCompleted}); err != nil {
			return err
		}
		fmt.Println(ui.Success("🎉 Workflow complete!"))
		return nil
	}
	if actionable < 1 {
		return festerrors.New("invalid step index").
			WithField("actionable_step", actionable).
			WithField("total_steps", len(steps))
	}
	step := steps[actionable-1]

	if step.Checkpoint.IsBlocking() {
		// Advancing a checkpoint step means "the work is done": record that
		// and stop. Only 'fest workflow approve' moves the run past it.
		return submitStandaloneCheckpoint(ctx, store, res.WorkflowDoc, steps, actionable, needStart)
	}

	if needStart {
		if err := store.AppendEvent(ctx, localstore.Event{EventType: localstore.EventStepStart}); err != nil {
			return err
		}
	}
	if err := store.AppendEvent(ctx, localstore.Event{EventType: localstore.EventStepDone}); err != nil {
		return err
	}
	fmt.Printf("%s Step %d: %s completed\n", ui.Success("✓"), actionable, step.Name)

	if actionable >= len(steps) {
		if err := store.AppendEvent(ctx, localstore.Event{EventType: localstore.EventWorkflowRunCompleted}); err != nil {
			return err
		}
		fmt.Println(ui.Success("🎉 Workflow complete!"))
		return nil
	}

	fmt.Println("next: " + ui.Accent("fest next"))
	return nil
}

func newAdvanceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "advance",
		Short: "Complete current step and move to next",
		Long: `Mark the current workflow step as complete and advance to the next step.

This command:
  1. Marks the current step as completed
  2. Advances the workflow to the next step
  3. Saves the updated state

If the current step has a blocking checkpoint, advance records that the work
is done and stops there, awaiting approval. Only 'fest workflow approve' moves
past a checkpoint. After you reject a step, advance re-submits the revision and
you decide again. After an approval judge rejects one, use 'fest workflow judge'.`,
		Annotations: map[string]string{
			// scope.Global so runAdvance can route to anonymous-bootstrap
			// or tracked standalone runtimes outside a festival.
			"scope": string(scope.Global),
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAdvance(cmd.Context())
		},
	}

	return cmd
}

func runAdvance(ctx context.Context) error {
	if res := resolveStandaloneWorkflow(ctx); res != nil {
		if res.Mode == standalone.ModeTracked {
			return runAdvanceTracked(ctx, res)
		}
		return runAdvanceBootstrap(ctx, res)
	}

	nav, err := getWorkflowNavigator(ctx)
	if err != nil {
		return err
	}

	if err := lifecycle.EnforcePreActive(ctx, nav.Ctx.FestivalPath, lifecycle.EnforceOptions{
		PhasePath: nav.Ctx.PhasePath,
		Reason:    "fest workflow advance",
	}); err != nil {
		return err
	}
	if _, err := refuseGateWithOpenBlockers(ctx, nav); err != nil {
		return err
	}

	state := nav.GetWorkflowState()
	steps := nav.GetSteps()

	// Check if already complete
	if state.IsComplete() {
		fmt.Println(ui.Success("✓ Workflow already complete!"))
		if gctx := nav.GetContext(); gctx.FestivalPath != "" && gctx.PhasePath != "" {
			return checkPhaseChaining(ctx, gctx.FestivalPath, gctx.PhasePath)
		}
		return nil
	}

	// Get current step info
	currentStepNum := state.CurrentStep
	if currentStepNum < 1 || currentStepNum > len(steps) {
		return fmt.Errorf("invalid workflow state: current step %d out of range", currentStepNum)
	}

	step := steps[currentStepNum-1]
	stepState := state.GetCurrentStepState()

	// Handle blocked step
	if stepState != nil && stepState.Status == wf.StepStatusBlocked && step.Checkpoint.IsBlocking() && !wf.IsJudgeRejection(stepState) {
		return resubmitRejection(ctx, nav, currentStepNum, step)
	}
	if stepState != nil && stepState.Status == wf.StepStatusBlocked {
		feedback := ""
		if note := wf.DisplayFeedback(stepState.Feedback); note != "" {
			feedback = fmt.Sprintf(": %s", note)
		}
		return fmt.Errorf("step %d is blocked%s\n\nAddress the feedback, then choose a valid approval route:\n%s\nOr use 'fest workflow reset' to start the phase workflow over", currentStepNum, feedback, approvalRecoveryTextFor(ctx, nav, step))
	}

	// Check for blocking checkpoint
	if step.Checkpoint.IsBlocking() {
		fmt.Printf("%s Step %d: %s — work complete\n", ui.Success("✓"), currentStepNum, step.Name)
		fmt.Printf("%s CHECKPOINT: Awaiting approval\n\n", ui.Warning("⚠"))
		// Nothing changed, but a checkpoint that started waiting before
		// approvals were reported to the camp is reported now.
		nav.ReportApprovals(ctx)
		printApprovalRecoveryFor(ctx, nav, step)
		fmt.Println("To reject with feedback: " + ui.Accent("fest workflow reject --reason \"...\""))
		return nil
	}

	// Advance to next step
	if err := nav.Advance(ctx); err != nil {
		return fmt.Errorf("advancing workflow: %w", err)
	}

	// Show result
	fmt.Printf("%s Step %d: %s completed\n", ui.Success("✓"), currentStepNum, step.Name)
	return showNextStep(ctx, nav, steps)
}

// resubmitRejection hands a revised step back to the person who rejected it.
// Only their decision moves the step on, so an approval judge is not offered
// here even when one is configured.
func resubmitRejection(ctx context.Context, nav *wf.Navigator, stepNum int, step wf.WorkflowStep) error {
	return withJudgeStepLock(ctx, nav.Ctx.PhasePath, stepNum, func() error {
		fresh, err := reloadWorkflowNavigator(ctx, nav)
		if err != nil {
			return err
		}
		if fresh.GetWorkflowState().GetStepState(stepNum).AwaitingReview() {
			fresh.ReportApprovals(ctx)
			fmt.Printf("%s Step %d: %s was already re-submitted\n", ui.Success("✓"), stepNum, step.Name)
		} else {
			if err := fresh.ResubmitRejection(ctx, stepNum); err != nil {
				return festerrors.Wrap(err, "re-submitting the revised step")
			}
			fmt.Printf("%s Step %d: %s re-submitted after rejection\n", ui.Success("✓"), stepNum, step.Name)
		}
		fmt.Printf("%s CHECKPOINT: Awaiting approval\n\n", ui.Warning("⚠"))
		fmt.Println("Operator approve: " + ui.Accent("fest workflow approve"))
		fmt.Println("To reject with feedback: " + ui.Accent("fest workflow reject --reason \"...\""))
		return nil
	})
}

// advanceBlockedStandalone handles 'fest workflow advance' on a standalone run
// that is already blocked.
//
// At a checkpoint that is waiting on a decision, advance changes nothing and
// says so, exactly as the festival path does. After a rejection, advance is how
// the revised step is submitted again. A block that did not come from a
// checkpoint (a hand-edited stream) has nothing these commands can clear.
func advanceBlockedStandalone(ctx context.Context, store *localstore.Store, workflowDoc string, state *localstore.RunState, steps []wf.WorkflowStep) error {
	stepNum := state.CurrentStep
	if stepNum < 1 || stepNum > len(steps) || !steps[stepNum-1].Checkpoint.IsBlocking() {
		return festerrors.New("standalone workflow step is blocked").
			WithField("step", stepNum).
			WithHint("the block was not recorded by a checkpoint, so there is no decision to record; correct the .workflow/ event stream or abandon this run")
	}
	step := steps[stepNum-1]
	if state.BlockReason == localstore.BlockReasonRejected {
		fmt.Printf("%s Step %d: %s re-submitted after rejection\n", ui.Success("✓"), stepNum, step.Name)
		return submitStandaloneCheckpoint(ctx, store, workflowDoc, steps, stepNum, false)
	}
	// Nothing changed, but re-report so a checkpoint that started waiting
	// before approvals were reported to the camp shows up there.
	reportStandaloneWaiting(ctx, workflowDoc, steps, stepNum, approvalkit.OutcomeWithdrawn, approvalReasonSuperseded)
	printStandaloneAwaitingApproval(stepNum, step)
	return nil
}

// showNextStep displays information about the next step or completion message.
func showNextStep(ctx context.Context, nav *wf.Navigator, steps []wf.WorkflowStep) error {
	state := nav.GetWorkflowState()

	if state.IsComplete() {
		fmt.Println()
		if phaseGatePending(ctx, nav) {
			fmt.Println(ui.Success("✓ Workflow complete - phase gate next: run fest next"))
		} else {
			fmt.Println(ui.Success("🎉 Workflow complete!"))
		}
		fmt.Println()

		// Propagate phase completion to PHASE_GOAL.md frontmatter
		gctx := nav.GetContext()
		if gctx.FestivalPath != "" && gctx.PhasePath != "" {
			if mgr, mgrErr := progress.NewManagerWithGate(ctx, gctx.FestivalPath,
				lifecycle.NewGateWithReason(gctx.FestivalPath, "fest workflow advance")); mgrErr != nil {
				fmt.Printf("%s %s\n", ui.Dim("Warning: could not initialize progress manager:"), ui.Dim(mgrErr.Error()))
			} else {
				if propErr := mgr.PropagatePhaseCompletion(ctx, gctx.PhasePath); propErr != nil {
					fmt.Printf("%s %s\n", ui.Dim("Warning: could not propagate phase completion:"), ui.Dim(propErr.Error()))
				}
			}
			if err := checkPhaseChaining(ctx, gctx.FestivalPath, gctx.PhasePath); err != nil {
				return err
			}
		}

		fmt.Println("Run " + ui.Accent("fest status") + " to view final state.")
		return nil
	}

	currentStepNum := state.CurrentStep
	if currentStepNum < 1 || currentStepNum > len(steps) {
		return nil
	}

	nextStep := steps[currentStepNum-1]
	fmt.Printf("→ Now on Step %d: %s\n", nextStep.Number, ui.Accent(nextStep.Name))

	if nextStep.Goal != "" {
		fmt.Printf("  %s: %s\n", ui.Dim("Goal"), nextStep.Goal)
	}

	if nextStep.HasCheckpoint() {
		fmt.Printf("  %s\n", ui.Warning("[checkpoint required]"))
	}

	fmt.Println()
	fmt.Println("Run " + ui.Accent("fest next") + " for step details.")

	return nil
}

func phaseGatePending(ctx context.Context, nav *wf.Navigator) bool {
	gctx := nav.GetContext()
	if gctx == nil || gctx.PhasePath == "" {
		return false
	}
	gatesPath := filepath.Join(gctx.PhasePath, "GATES.md")
	if _, err := os.Stat(gatesPath); err != nil {
		return false
	}
	steps, err := wf.NewParser().Parse(ctx, gatesPath)
	if err != nil || len(steps) == 0 {
		return false
	}
	store := progress.NewStore(gctx.FestivalPath)
	if err := store.LoadReadOnly(ctx); err != nil {
		return true
	}
	state, ok := store.GatePhaseState(filepath.Base(gctx.PhasePath))
	return !ok || state == nil || !state.IsComplete()
}

// checkPhaseChaining checks if a completed phase should trigger creation of the next phase.
func checkPhaseChaining(ctx context.Context, festivalPath, phasePath string) error {
	ch := chaining.NewChainer(festivalPath)

	target, err := ch.CheckChaining(ctx, phasePath)
	if err != nil {
		fmt.Printf("%s Phase chaining check failed: %v\n", ui.Warning("!"), err)
		return err
	}

	if target == nil {
		return nil
	}

	fmt.Printf("%s Phase chaining: creating %s phase...\n", ui.Accent("->"), target.PendingPhase.Name)

	result, err := ch.ExecuteChain(ctx, target)
	if err != nil {
		fmt.Printf("%s Phase chaining incomplete: %v\n", ui.Warning("!"), err)
		fmt.Printf("   After fixing the issue, run %s again to resume chaining (in-progress state is recorded under .fest/chaining/).\n",
			ui.Accent("fest workflow advance"))
		return err
	}

	fmt.Printf("%s Created phase: %s (type: %s)\n", ui.Success("->"), result.PhaseName, result.PhaseType)
	fmt.Println()
	fmt.Println("Run " + ui.Accent("fest next") + " to continue with the new phase.")
	fmt.Println()
	return nil
}
