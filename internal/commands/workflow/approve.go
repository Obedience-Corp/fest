package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/Obedience-Corp/fest/internal/config"
	festerrors "github.com/Obedience-Corp/fest/internal/errors"
	wf "github.com/Obedience-Corp/fest/internal/guidance/workflow"
	"github.com/Obedience-Corp/fest/internal/hooks"
	"github.com/Obedience-Corp/fest/internal/lifecycle"
	"github.com/Obedience-Corp/fest/internal/scope"
	"github.com/Obedience-Corp/fest/internal/ui"
	"github.com/Obedience-Corp/fest/internal/workspace"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var workflowApproveTTYCheck = term.IsTerminal

func isHumanRequired(step wf.WorkflowStep) bool {
	return strings.EqualFold(strings.TrimSpace(step.Approval), "human-required")
}

func requireHumanGateTTY() error {
	if workflowApproveTTYCheck(int(os.Stdin.Fd())) && workflowApproveTTYCheck(int(os.Stderr.Fd())) {
		return nil
	}
	return festerrors.Validation("this step requires an interactive human approval").
		WithHint("run 'fest workflow approve' directly in a terminal as a human operator")
}

func humanRequiredAutoRefusal(stepNum int, step wf.WorkflowStep) error {
	return festerrors.Validation(
		"cannot auto-clear a human-required gate (step "+
			strings.TrimSpace(step.Name)+")").
		WithField("step", stepNum).
		WithField("gate", step.Name).
		WithHint("this checkpoint is marked approval: human-required; a human must run 'fest workflow approve' in a terminal")
}

const approvalJudgeSchemaVersion = "fest.approval.judge/v1"

type approvalJudgeOptions struct {
	Auto          bool
	Rejudge       bool
	JudgeCommand  string
	Timeout       time.Duration
	WorkDir       string // festival path; set as judge process cwd
	OverrideJudge bool
	Summary       string // manual path summary (also used with --override-judge)
	Wait          bool
	// ExpectStep pins the decision to one step: when non-zero and the
	// checkpoint is at a different step, nothing is decided. See
	// checkExpectedStep.
	ExpectStep int

	// Source is the config layer the resolved judge definition came from,
	// recorded on the judge's wf_hook_run audit event.
	Source hooks.Layer
	// Coord is the lifecycle location for this judge run. It seeds the same
	// FEST_* environment every other hook process receives (spec: hook
	// process context); the judge keeps its own fest.approval.judge/v1 stdin.
	Coord hooks.Coord
	// OnHookRuns receives the judge execution's runner records so callers can
	// persist them to the festival audit trail (D9).
	OnHookRuns func([]hooks.HookRun)
}

type approvalJudgeRequest struct {
	SchemaVersion string   `json:"schema_version"`
	FestivalPath  string   `json:"festival_path"`
	PhasePath     string   `json:"phase_path"`
	Document      string   `json:"document"`
	StepNumber    int      `json:"step_number"`
	StepName      string   `json:"step_name"`
	Goal          string   `json:"goal,omitempty"`
	Actions       []string `json:"actions,omitempty"`
	Output        string   `json:"output,omitempty"`
	Checkpoint    string   `json:"checkpoint"`
	// Evidence lists phase-relative deliverable files the judge should read as
	// evidence, beyond Document (which is only the step definition for a
	// WORKFLOW.md checkpoint). These are the same existing, non-empty artifacts
	// the readiness gate validated. Additive to fest.approval.judge/v1: an older
	// judge ignores it and sees only Document, as before. fest warns when this
	// list is non-empty and the verdict omits evidence_status, and fails closed
	// if that verdict is approve with evidence_status=none.
	Evidence []string `json:"evidence,omitempty"`
	// CampaignRoot is the campaign directory containing this festival, so a
	// judge can resolve working dirs and read the repositories the phase
	// actually changed. Empty when no campaign root is found.
	//
	// It is the one absolute path in the request, and it is here so the
	// working dirs themselves can stay relative: an absolute path per working
	// dir would put the operator's home directory and username into every
	// judge prompt, provider log, ledger entry and transcript.
	CampaignRoot string `json:"campaign_root,omitempty"`
	// WorkingDirs are the fest_working_dir declarations of the phase's
	// sequences: where the work landed, as opposed to where the plan lives.
	//
	// Without these a judge evaluating an implementation phase can only read
	// the executor's own account of what it did, because the deliverable is
	// code in another repository that the request never mentioned. Additive to
	// fest.approval.judge/v1: an older judge ignores the field and behaves
	// exactly as before.
	WorkingDirs []judgeWorkingDir `json:"working_dirs,omitempty"`
	// PhaseTasks summarizes the task states of the checkpoint's phase: counts
	// by status plus every blocked task with its reason and whether its
	// blocker was deferred. A gate is only judged with no undeferred blocker,
	// so for GATES.md the blocked list holds deferred blockers the judge must
	// weigh. Additive to fest.approval.judge/v1: omitted for a phase with no
	// sequences, and an older judge ignores it.
	PhaseTasks *wf.PhaseTasks `json:"phase_tasks,omitempty"`
	// ApprovalMode and ApprovalModeSource carry an explicitly configured
	// approvals.mode and the file that set it. Under "auto" no user review of
	// the work is expected. Additive to fest.approval.judge/v1.
	ApprovalMode       string `json:"approval_mode,omitempty"`
	ApprovalModeSource string `json:"approval_mode_source,omitempty"`
}

type approvalJudgeResponse struct {
	SchemaVersion string   `json:"schema_version"`
	Decision      string   `json:"decision"`
	Reason        string   `json:"reason"`
	Confidence    *float64 `json:"confidence,omitempty"`
	Followups     []string `json:"followups,omitempty"`
	// EvidenceStatus is additive. An older judge omits it. Known values:
	// none, insufficient, ok. Unknown values are treated as omitted.
	EvidenceStatus string `json:"evidence_status,omitempty"`
}

type approvalJudgeRunner func(ctx context.Context, command string, stdin []byte, dir string, env []string) ([]byte, error)

var runApprovalJudgeCommand approvalJudgeRunner = runApprovalJudgeCommandDefault

func newApproveCmd() *cobra.Command {
	var actor string
	opts := approvalJudgeOptions{}

	cmd := &cobra.Command{
		Use:   "approve",
		Short: "Approve a blocking checkpoint",
		Long: `Approve a blocking checkpoint and proceed to the next step.

Some workflow steps require explicit user approval before proceeding.
This is typically used for review gates or major decision points.

After approval:
  - The current step is marked as approved
  - The workflow advances to the next step

Auto approval:
  Configuring hooks.definitions.approval_judge is the operator opt-in that
  delegates blocking checkpoints away from human review. With that hook set,
  fest next auto-invokes the judge on blocking WORKFLOW.md / GATES.md steps.

  Use 'fest workflow judge' to re-run the judge explicitly after a rejection;
  '--auto' remains a backwards-compatible alias. Agents must not clear checkpoints with --as agent;
  agent-actor decisions are recorded only via the judge path.

  Checkpoint classes:
    artifact_review         : deliverables can be auto-judged when evidence is ready
    operator_attestation    : human must approve; --auto is refused and plain
                              manual approval requires an interactive TTY

  approvals.mode changes who decides. Set it in .festival/config.yaml for the
  workspace or in fest.yaml for one festival; fest.yaml wins.
    judge (default)         : as described above
    auto                    : the configured judge also decides
                              operator_attestation checkpoints
    human                   : a person decides every blocking checkpoint
  Steps marked approval: human-required need a person in every mode.

  Presentation-like steps require non-empty evidence (e.g. output_specs/PRESENTATION.md)
  before the judge is invoked. Missing evidence blocks deterministically without a model call.

  After a judge reject, re-submit with: fest workflow judge
  Operator override: run --override-judge --summary "..." from a real terminal
  and type APPROVE when prompted; records decision_actor=user_override.

  When an approval judge is configured, non-interactive manual approve is
  refused, including --override-judge and --judge-command, so agents cannot
  mint decision_actor=user or user_override. Use a real terminal and type
  APPROVE.

  The judge command receives JSON on stdin using schema fest.approval.judge/v1
  and must return JSON on stdout with decision "approve" or "reject" and a
  reason. Missing commands, timeouts, non-zero exits, malformed JSON, unknown
  decisions, and empty reasons fail closed and do not approve the checkpoint.

  The request's phase_tasks field lists the phase's task counts and every
  blocked task with its reason and deferral, so a gate is never judged blind
  to blocked work. A GATES.md step is refused while any task in the phase is
  blocked without a deferral.

  The judge command is resolved as: --judge-command flag, else the
  hooks.definitions.approval_judge hook in .festival/config.yaml. If neither is
  set, --auto fails closed and leaves the checkpoint unchanged.

  To choose and test a judge step by step, run 'fest hooks judge' in a terminal.
  By hand: install the reference judge, then declare it in festivals/.festival/config.yaml
  (swap claude for grok, codex, or fx):

      ` + hooks.JudgeInstallCommand + `

      ` + indentBlock(hooks.JudgeConfigExample, "      ") + `

  By default --auto launches the judge in the background and returns
  immediately; the checkpoint stays blocked until the verdict lands, and
  'fest show' renders the waiting-on-judge state while it runs. Use --wait
  to block until the judge returns instead.

Standalone workflows:
  A WORKFLOW.md outside a festival has no approval judge to delegate to, so
  its blocking checkpoints are always a human decision. Approving one requires
  an interactive terminal and typing APPROVE; --auto, --judge-command and
  --override-judge do not apply there.

Pinning:
  --expect-step N refuses the approval, changing nothing, unless the
  checkpoint is at step N. A tool that shows the user one checkpoint and then
  runs this command passes the step it showed, so a workflow that has moved on
  is not approved at a different step.`,
		Annotations: map[string]string{
			// scope.Global so a standalone WORKFLOW.md outside a festival can
			// be approved; inside a festival the navigator enforces context.
			"scope": string(scope.Global),
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if res := resolveStandaloneWorkflow(cmd.Context()); res != nil {
				if opts.Auto || opts.OverrideJudge || strings.TrimSpace(opts.JudgeCommand) != "" {
					return festerrors.Validation("approval judges are not available for standalone workflows").
						WithHint("a standalone checkpoint is a human decision; run 'fest workflow approve' in a terminal")
				}
				return runStandaloneApprove(cmd.Context(), res, standaloneApproveOptions{
					Summary:    opts.Summary,
					ExpectStep: opts.ExpectStep,
				})
			}
			if opts.Auto {
				opts.Rejudge = true
				return runApproveWithOptions(cmd.Context(), wf.DecisionMetadata{}, opts)
			}
			decision, err := normalizeDecision("approval", actor, opts.Summary)
			if err != nil {
				return err
			}
			if err := runApproveWithOptions(cmd.Context(), decision, opts); err != nil {
				return err
			}
			offerJudgeSetup(cmd.Context())
			return nil
		},
	}

	cmd.Flags().StringVar(&actor, "as", decisionActorUser, "deprecated: manual approvals are always recorded as the user; agent decisions require --auto with a configured judge")
	_ = cmd.Flags().MarkHidden("as")
	cmd.Flags().StringVar(&opts.Summary, "summary", "", "approval summary or rationale (required with --override-judge)")
	cmd.Flags().BoolVar(&opts.Auto, "auto", false, "delegate this checkpoint decision to the configured approval judge command")
	cmd.Flags().StringVar(&opts.JudgeCommand, "judge-command", opts.JudgeCommand, "approval judge command for --auto (overrides the .festival/config.yaml hooks.definitions.approval_judge hook; requires an interactive TTY)")
	cmd.Flags().DurationVar(&opts.Timeout, "judge-timeout", opts.Timeout, "maximum time to wait for the approval judge (0 waits until it returns)")
	cmd.Flags().BoolVar(&opts.OverrideJudge, "override-judge", false, "operator override of a judge/readiness reject (requires --summary and an interactive TTY)")
	cmd.Flags().IntVar(&opts.ExpectStep, "expect-step", 0, "refuse unless the checkpoint is at this step number")
	cmd.Flags().BoolVar(&opts.Wait, "wait", false, "block until the judge returns instead of launching it in the background")
	cmd.MarkFlagsMutuallyExclusive("auto", "as")
	cmd.MarkFlagsMutuallyExclusive("auto", "summary")
	cmd.MarkFlagsMutuallyExclusive("auto", "override-judge")

	return cmd
}

func runApprove(ctx context.Context) error {
	return runApproveWithDecision(ctx, wf.DecisionMetadata{Actor: decisionActorUser})
}

func runApproveWithDecision(ctx context.Context, decision wf.DecisionMetadata) error {
	return runApproveWithOptions(ctx, decision, approvalJudgeOptions{})
}

func runApproveWithOptions(ctx context.Context, decision wf.DecisionMetadata, opts approvalJudgeOptions) error {
	nav, err := getWorkflowNavigator(ctx)
	if err != nil {
		return err
	}

	if err := lifecycle.EnforcePreActive(ctx, nav.Ctx.FestivalPath, lifecycle.EnforceOptions{
		PhasePath: nav.Ctx.PhasePath,
		Reason:    "fest workflow approve",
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
		return nil
	}

	// Get current step info
	currentStepNum := state.CurrentStep
	if currentStepNum < 1 || currentStepNum > len(steps) {
		return festerrors.Validation("invalid workflow state").
			WithField("current_step", currentStepNum).
			WithField("total_steps", len(steps))
	}

	step := steps[currentStepNum-1]

	if err := checkExpectedStep(opts.ExpectStep, currentStepNum); err != nil {
		return err
	}

	// Verify this is a checkpoint step
	if !step.Checkpoint.IsBlocking() {
		return festerrors.Validation("step does not have a blocking checkpoint").
			WithField("step", currentStepNum).
			WithHint("Use 'fest workflow advance' for regular steps")
	}

	if err := nav.ApprovalPolicy().Err; err != nil {
		return err
	}

	if isHumanRequired(step) {
		if opts.Auto {
			return humanRequiredAutoRefusal(currentStepNum, step)
		}
		if err := requireHumanGateTTY(); err != nil {
			return err
		}
	}

	// Pre hooks gate the approve verb (spec 03, D4): a fail-closed failure
	// refuses the approval before any decision is recorded.
	if _, err := runGateHookStage(ctx, nav, currentStepNum, step, hooks.TimingPre); err != nil {
		return err
	}

	if opts.Auto {
		judgeCommand, err := resolveApprovalJudgeCommandFor(ctx, nav, opts.JudgeCommand)
		if err != nil {
			return err
		}
		opts.JudgeCommand = judgeCommand
		opts.WorkDir = nav.Ctx.FestivalPath
		return runApproveAuto(ctx, nav, currentStepNum, step, opts)
	}

	return withJudgeStepLock(ctx, nav.Ctx.PhasePath, currentStepNum, func() error {
		fresh, err := reloadWorkflowNavigator(ctx, nav)
		if err != nil {
			return err
		}
		freshState := fresh.GetWorkflowState()
		if freshState.CurrentStep != currentStepNum {
			return festerrors.Validation("checkpoint changed before approval").
				WithField("expected_step", currentStepNum).
				WithField("current_step", freshState.CurrentStep)
		}
		freshSteps := fresh.GetSteps()
		if currentStepNum < 1 || currentStepNum > len(freshSteps) {
			return festerrors.Validation("checkpoint changed before approval")
		}
		freshStep := freshSteps[currentStepNum-1]
		phaseTasks, err := refuseGateWithOpenBlockers(ctx, fresh)
		if err != nil {
			return err
		}
		judgeConfigured, err := approvalJudgeConfiguredFor(ctx, fresh)
		if err != nil {
			return err
		}
		decision, err = resolveManualApprovalDecision(
			decision,
			judgeConfigured,
			wf.ClassifyCheckpoint(freshStep) == wf.CheckpointClassOperatorAttestation,
			opts.OverrideJudge,
			freshState.GetCurrentStepState(),
			currentStepNum,
			freshStep.Name,
		)
		if err != nil {
			return err
		}
		decision.DeferredBlockers = phaseTasks.DeferredBlockers()
		if err := fresh.ApproveWithDecision(ctx, decision); err != nil {
			return festerrors.Wrap(err, "approving checkpoint")
		}

		fmt.Printf("%s Step %d: %s approved\n", ui.Success("✓"), currentStepNum, freshStep.Name)
		if decision.Actor != "" {
			fmt.Printf("  %s: %s\n", ui.Label("Approved by"), decision.Actor)
		}
		if decision.Summary != "" {
			fmt.Printf("  %s: %s\n", ui.Label("Summary"), decision.Summary)
		}
		if _, postErr := runGateHookStage(ctx, fresh, currentStepNum, freshStep, hooks.TimingPost); postErr != nil {
			fmt.Fprintf(os.Stderr, "Warning: gate post hooks: %v\n", postErr)
		}
		return showNextStep(ctx, fresh, fresh.GetSteps())
	})
}

type workspaceConfigLoader func(string) (*config.WorkspaceConfig, error)

func approvalJudgeConfiguredFor(ctx context.Context, nav *wf.Navigator) (bool, error) {
	cmd, err := lookupApprovalJudgeCommand(ctx, nav)
	if err != nil {
		return false, err
	}
	return cmd != "", nil
}

// lookupApprovalJudgeCommand returns the effective approval_judge command from
// the three-layer hooks resolver.
func lookupApprovalJudgeCommand(ctx context.Context, nav *wf.Navigator) (string, error) {
	festivalPath := ""
	if nav != nil && nav.Ctx != nil {
		festivalPath = strings.TrimSpace(nav.Ctx.FestivalPath)
	}
	festivalsRoot, err := approvalJudgeFestivalsRoot(ctx, nav)
	if err != nil {
		return "", err
	}
	return resolveApprovalJudgeCommandFromHooks(ctx, festivalPath, festivalsRoot)
}

// resolveApprovalJudgeCommandFromHooks uses hooks.Resolve so
// definitions.approval_judge across all three layers configures auto-judge
// discovery (fest next / judge / approve --auto).
func resolveApprovalJudgeCommandFromHooks(ctx context.Context, festivalPath, festivalsRoot string) (string, error) {
	return hooks.ResolveApprovalJudgeCommand(ctx, festivalPath, festivalsRoot)
}

func approvalJudgeCommandFromEffective(eff *hooks.Effective) string {
	return hooks.ApprovalJudgeCommand(eff)
}

func approvalJudgeFestivalsRoot(ctx context.Context, nav *wf.Navigator) (string, error) {
	if ws, ok := scope.WorkspaceFrom(ctx); ok && ws != nil && strings.TrimSpace(ws.FestivalsPath) != "" {
		return ws.FestivalsPath, nil
	}
	if nav == nil || nav.Ctx == nil || strings.TrimSpace(nav.Ctx.FestivalPath) == "" {
		return "", nil
	}
	ws, err := workspace.FindWorkspace(ctx, nav.Ctx.FestivalPath)
	if err != nil {
		if errors.Is(err, workspace.ErrNoWorkspace) || errors.Is(err, workspace.ErrNoCampaign) {
			return "", nil
		}
		return "", festerrors.Wrap(err, "resolving approval judge authority configuration")
	}
	return ws.FestivalsPath, nil
}

func approvalJudgeConfiguredWithLoader(ctx context.Context, load workspaceConfigLoader) (bool, error) {
	ws, ok := scope.WorkspaceFrom(ctx)
	if !ok || ws == nil || strings.TrimSpace(ws.FestivalsPath) == "" {
		return false, nil
	}
	cfg, err := load(ws.FestivalsPath)
	if err != nil {
		return false, festerrors.Wrap(err, "loading approval judge authority configuration")
	}
	if cfg == nil {
		return false, festerrors.Validation("approval judge authority configuration is empty")
	}
	// Test loader path: resolve via hooks so definitions.approval_judge works too.
	festivals := cfg.Hooks
	eff, err := hooks.Resolve(nil, &festivals, nil)
	if err != nil {
		return false, err
	}
	return approvalJudgeCommandFromEffective(eff) != "", nil
}

// resolveApprovalJudgeCommand resolves the command used for --auto approval.
// Precedence: the --judge-command flag, then the resolved approval_judge hook
// (definitions.approval_judge across layers, or the legacy flat
// hooks.definitions.approval_judge). It fails closed when neither is set so
// no checkpoint is delegated to an unconfigured (or assumed) command.
func resolveApprovalJudgeCommand(ctx context.Context, flagValue string) (string, error) {
	return resolveApprovalJudgeCommandFor(ctx, nil, flagValue)
}

func resolveApprovalJudgeCommandFor(ctx context.Context, nav *wf.Navigator, flagValue string) (string, error) {
	if cmd := strings.TrimSpace(flagValue); cmd != "" {
		if !stdinIsInteractiveFn() {
			return "", festerrors.Validation("--judge-command requires an interactive operator TTY").
				WithField("judge_command", cmd).
				WithHint("agents must not choose their own judge; configure hooks.definitions.approval_judge so non-interactive runs use the operator-controlled command")
		}
		return cmd, nil
	}

	cmd, err := lookupApprovalJudgeCommand(ctx, nav)
	if err != nil {
		return "", err
	}
	if cmd != "" {
		return cmd, nil
	}

	return "", festerrors.Validation("approval judge command is not configured").
		WithHint(`this checkpoint can be delegated to an approval judge command, but none is configured.

Install the reference judge:

  ` + hooks.JudgeInstallCommand + `

Then declare it in festivals/.festival/config.yaml (swap claude for grok, codex,
or fx; any command that reads the fest.approval.judge/v1 request on stdin and
prints a JSON verdict on stdout works):

` + hooks.JudgeConfigExample + `

Or pass --judge-command <cmd> for a one-off from an interactive terminal.`)
}

// AutoDelegateBlockingCheckpoints runs the configured approval judge for each
// consecutive blocking checkpoint while a judge is configured.
//
// This is the fest next integration path: configuring hooks.definitions.approval_judge is
// an operator opt-in to skip human pings on GATES.md / WORKFLOW.md checkpoints.
// When no judge is configured, this is a no-op and the caller formats the
// manual checkpoint instructions.
//
// Fail-closed: judge errors leave the checkpoint unchanged and return the
// error. Reject verdicts are recorded by runApproveAuto and return nil so the
// agent can address feedback.
func AutoDelegateBlockingCheckpoints(ctx context.Context, nav *wf.Navigator) error {
	if nav == nil {
		return nil
	}
	if err := nav.EnsureInitialized(); err != nil {
		return err
	}

	// Cap iterations so a misbehaving state machine cannot loop forever.
	const maxAutoSteps = 32
	for i := 0; i < maxAutoSteps; i++ {
		state := nav.GetWorkflowState()
		steps := nav.GetSteps()
		if state == nil || state.IsComplete() || len(steps) == 0 {
			return nil
		}
		current := state.CurrentStep
		if current < 1 || current > len(steps) {
			return nil
		}
		step := steps[current-1]
		if isHumanRequired(step) {
			// Human gate: never delegate. Leave the checkpoint for the human approve path.
			return nil
		}
		if step.Checkpoint.IsBlocking() && nav.ApprovalPolicy().Err != nil {
			return nav.ApprovalPolicy().Err
		}
		if wf.ClassifyCheckpoint(step) == wf.CheckpointClassOperatorAttestation {
			// Not delegated under the approvals.mode in effect. Leave the
			// checkpoint untouched so fest next renders the human approval path.
			return nil
		}
		stepState := state.GetStepState(current)
		// Pending or in_progress blocking checkpoints are eligible. fest next
		// often lands here before GetNext promotes pending → in_progress.
		if stepState == nil || !step.Checkpoint.IsBlocking() {
			return nil
		}
		switch stepState.Status {
		case wf.StepStatusInProgress, wf.StepStatusPending:
			// eligible
		default:
			return nil
		}

		judgeConfigured, err := approvalJudgeConfiguredFor(ctx, nav)
		if err != nil {
			return err
		}
		if !judgeConfigured {
			// No judge configured — leave checkpoint for manual / agent instruction path.
			return nil
		}
		judgeCommand, err := resolveApprovalJudgeCommandFor(ctx, nav, "")
		if err != nil {
			return err
		}

		// fest next must not error while a prior fire-and-forget judge is still
		// alive — report waiting-on-judge and leave the checkpoint blocked.
		if stepState.Judge != nil && stepState.Judge.Status == wf.JudgeRunning &&
			judgeLeaseActive(stepState.Judge) {
			cmd := stepState.Judge.Command
			if cmd == "" {
				cmd = judgeCommand
			}
			fmt.Printf("%s Approval judge still running: %s (pid %d)\n",
				ui.Value("⚖", ui.JudgeColor), cmd, stepState.Judge.Pid)
			fmt.Println("  Checkpoint stays blocked until the verdict lands.")
			fmt.Printf("  Watch progress: %s\n", ui.Accent("fest workflow status"))
			fmt.Printf("  After it returns, run %s again.\n", ui.Accent("fest next"))
			return nil
		}

		// A prior delegated run that failed closed (judge crashed, bad
		// command, provider or daemon error, timeout) is not relaunched by
		// fest next. Relaunching only repeats the same failure while every
		// fest next reports "already running" for the few milliseconds the
		// new child survives, so the agent never sees why the checkpoint is
		// stuck. Surface the recorded failure instead; an explicit
		// fest workflow judge resubmits once the cause is fixed.
		if stepState.Judge != nil && stepState.Judge.Status == wf.JudgeFailed {
			printJudgeFailedNotice(current, step, stepState.Judge)
			return nil
		}

		// Pre hooks gate the approve verb (spec 03, D4): a fail-closed
		// failure parks the checkpoint instead of launching the judge. The
		// block is recorded in the audit trail; fest next keeps rendering the
		// checkpoint until the hook failure is fixed.
		if blocked, hookErr := runGateHookStage(ctx, nav, current, step, hooks.TimingPre); blocked || hookErr != nil {
			if hookErr != nil {
				fmt.Fprintf(os.Stderr, "Warning: gate pre hooks blocked judge delegation: %v\n", hookErr)
			}
			return nil
		}

		fmt.Printf("%s Checkpoint delegated to approval judge (%s)\n", ui.Info("→"), judgeCommand)
		fmt.Printf("  Step %d: %s\n", current, step.Name)

		opts := approvalJudgeOptions{Auto: true, JudgeCommand: judgeCommand}
		if err := runApproveAuto(ctx, nav, current, step, opts); err != nil {
			return err
		}

		// A judge that dies on launch (unreachable provider, bad command)
		// returns within milliseconds. Give it a short grace window so this
		// fest next reports the failure instead of "already running", and so
		// the rendered checkpoint reflects the settled state.
		if judge := awaitImmediateJudgeOutcome(ctx, nav, current); judge != nil && judge.Status == wf.JudgeFailed {
			printJudgeFailedNotice(current, step, judge)
			return nil
		}

		// Reject or fail-closed leave state non-progressing; stop so the
		// caller can render the blocked checkpoint / next instructions.
		nextState := nav.GetWorkflowState()
		if nextState == nil || nextState.IsComplete() {
			return nil
		}
		if nextState.CurrentStep == current {
			return nil
		}
		// Approved and advanced — continue if the next step is also a
		// delegated blocking checkpoint.
	}
	return nil
}

// judgeLaunchGrace bounds how long fest next waits after a fire-and-forget
// launch for a judge that fails immediately. A healthy judge takes seconds to
// minutes and is never waited on here.
const judgeLaunchGrace = time.Second

// awaitImmediateJudgeOutcome polls the durable judge record for up to
// judgeLaunchGrace and returns it once it is no longer running, reloading nav
// in place so callers render the settled state. It returns nil while the judge
// is still running at the deadline or when the state cannot be read.
func awaitImmediateJudgeOutcome(ctx context.Context, nav *wf.Navigator, stepNum int) *wf.JudgeState {
	deadline := time.Now().Add(judgeLaunchGrace)
	for {
		fresh, err := reloadWorkflowNavigator(ctx, nav)
		if err != nil {
			return nil
		}
		ss := fresh.GetWorkflowState().GetStepState(stepNum)
		if ss == nil || ss.Judge == nil {
			return nil
		}
		if ss.Judge.Status != wf.JudgeRunning {
			return ss.Judge
		}
		if time.Now().After(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// printJudgeFailedNotice tells the agent the delegated judge failed closed,
// why, and the routes that recover: fix the judge and resubmit, or an operator
// approving from a terminal. fest next never relaunches on its own.
func printJudgeFailedNotice(stepNum int, step wf.WorkflowStep, judge *wf.JudgeState) {
	fmt.Printf("%s Approval judge failed (fails closed): step %d: %s\n", ui.Error("✗"), stepNum, step.Name)
	if judge.Command != "" {
		fmt.Printf("  %s %s\n", ui.Label("Judge command:"), judge.Command)
	}
	if detail := wf.DisplayFeedback(judge.Detail); detail != "" {
		for _, line := range strings.Split(detail, "\n") {
			fmt.Printf("  %s\n", line)
		}
	}
	fmt.Println("  The checkpoint was not approved. fest next does not relaunch a failed judge.")
	fmt.Printf("  Fix the judge, then resubmit: %s\n", ui.Accent("fest workflow judge"))
	fmt.Printf("  Operator alternative from a terminal: %s\n", ui.Accent("fest workflow approve"))
}

// prepareAutoJudgeReadiness runs deterministic authorization and evidence
// checks while the caller holds the step lock. Readiness failures are recorded
// durably as agent decisions before any judge process is launched.
func prepareAutoJudgeReadiness(ctx context.Context, nav *wf.Navigator, currentStepNum int, step wf.WorkflowStep) error {
	if err := checkAutoJudgeAllowed(step); err != nil {
		return err
	}
	if err := checkApprovalReadiness(nav.Ctx.PhasePath, step); err != nil {
		reason := formatReadinessBlockReason(err)
		if recErr := nav.RejectWithDecision(ctx, reason, wf.DecisionMetadata{
			Actor:   decisionActorAgent,
			Summary: reason,
		}); recErr != nil {
			return festerrors.Wrap(recErr, "recording readiness rejection")
		}
		fmt.Printf("%s Step %d: %s blocked (readiness)\n", ui.Warning("⚠"), currentStepNum, step.Name)
		fmt.Printf("  %s: %s\n\n", ui.Label("Reason"), reason)
		printApprovalRecoveryFor(ctx, nav, step)
		return festerrors.Validation(reason).
			WithHint("fix the evidence, then use one of the approval routes shown above")
	}
	return nil
}

func checkAutoJudgePreflight(phasePath string, step wf.WorkflowStep) error {
	if err := checkAutoJudgeAllowed(step); err != nil {
		return err
	}
	return checkApprovalReadiness(phasePath, step)
}

func runApproveAuto(ctx context.Context, nav *wf.Navigator, currentStepNum int, step wf.WorkflowStep, opts approvalJudgeOptions) error {
	if !opts.Wait {
		return launchApproveAuto(ctx, nav, currentStepNum, step, opts)
	}

	runID, err := newJudgeRunID()
	if err != nil {
		return err
	}
	err = withJudgeStepLock(ctx, nav.Ctx.PhasePath, currentStepNum, func() error {
		fresh, err := reloadWorkflowNavigator(ctx, nav)
		if err != nil {
			return err
		}
		if fresh.GetWorkflowState().CurrentStep != currentStepNum {
			return festerrors.Validation("checkpoint changed before approval judge started")
		}
		freshSteps := fresh.GetSteps()
		if currentStepNum < 1 || currentStepNum > len(freshSteps) {
			return festerrors.Validation("checkpoint changed before approval judge started")
		}
		step = freshSteps[currentStepNum-1]
		if _, err := refuseGateWithOpenBlockers(ctx, fresh); err != nil {
			return err
		}
		rejudgePreflighted, err := reopenJudgeRejectionIfRequested(ctx, fresh, currentStepNum, step, opts)
		if err != nil {
			return err
		}
		if err := reconcileJudgeBeforeLaunch(ctx, fresh, currentStepNum); err != nil {
			return err
		}
		if !rejudgePreflighted {
			if err := prepareAutoJudgeReadiness(ctx, fresh, currentStepNum, step); err != nil {
				return err
			}
		}
		if err := fresh.BeginJudge(ctx, currentStepNum, opts.JudgeCommand, runID, os.Getpid(), judgeInputsOffered(fresh, step)); err != nil {
			return festerrors.Wrap(err, "recording judge start")
		}
		nav = fresh
		return nil
	})
	if err != nil {
		return err
	}

	decision, audit, err := judgeApproval(ctx, nav, step, opts)
	if err != nil {
		// Synchronous --wait path: the agent is still mid-turn, so no detached
		// continuation is delivered (the ad-hoc payload carries no session
		// identity and delivery must not interleave an in-flight turn).
		if _, recErr := recordJudgeFailureIfOwned(ctx, nav, judgeExecPayload{
			StepNumber: currentStepNum, RunID: runID,
		}, err.Error()); recErr != nil {
			fmt.Printf("%s failed to record judge outcome: %v\n", ui.Warning("⚠"), recErr)
		}
		return err
	}

	return withJudgeStepLock(ctx, nav.Ctx.PhasePath, currentStepNum, func() error {
		fresh, err := reloadWorkflowNavigator(ctx, nav)
		if err != nil {
			return err
		}
		_, err = applyApproveAutoVerdict(ctx, fresh, currentStepNum, step, runID, decision, audit)
		return err
	})
}

// reconcileJudgeBeforeLaunch closes a dead detached judge lease before a new
// run starts. The failure is persisted through the event log so another
// process cannot continue to render the checkpoint as waiting forever.
func reconcileJudgeBeforeLaunch(ctx context.Context, nav *wf.Navigator, step int) error {
	state := nav.GetWorkflowState()
	stepState := state.GetStepState(step)
	if stepState == nil || stepState.Judge == nil || stepState.Judge.Status != wf.JudgeRunning {
		return nil
	}
	if judgeLeaseActive(stepState.Judge) {
		return judgeAlreadyRunningError(stepState.Judge)
	}

	recorded, err := nav.RecordJudgeFailure(ctx, step, stepState.Judge.RunID,
		"detached judge process exited before recording a verdict")
	if err != nil {
		return festerrors.Wrap(err, "recording stale judge failure")
	}
	if !recorded {
		return festerrors.Validation("approval judge lease changed before stale-run cleanup").
			WithHint("run fest workflow status, then retry the approval judge")
	}
	return nil
}

// reopenJudgeRejectionIfRequested clears only a judge-owned blocked state
// after the same deterministic preflight used for a fresh auto-judge run.
// Rejected preflight leaves the original blocked state untouched.
func reopenJudgeRejectionIfRequested(ctx context.Context, nav *wf.Navigator, stepNum int, step wf.WorkflowStep, opts approvalJudgeOptions) (bool, error) {
	if !opts.Rejudge {
		return false, nil
	}
	state := nav.GetWorkflowState().GetStepState(stepNum)
	if state == nil || state.Status != wf.StepStatusBlocked {
		return false, nil
	}
	if err := checkAutoJudgePreflight(nav.Ctx.PhasePath, step); err != nil {
		return false, err
	}
	if err := nav.ReopenJudgeRejection(ctx, stepNum); err != nil {
		return false, err
	}
	return true, nil
}

func applyApproveAutoVerdict(ctx context.Context, nav *wf.Navigator, currentStepNum int, step wf.WorkflowStep, runID string, decision *approvalJudgeResponse, audit string) (bool, error) {
	judgeDecision := wf.DecisionMetadata{Actor: decisionActorAgent, Summary: decision.Reason, Followups: decision.Followups}
	extras := wf.JudgeVerdictExtras{
		Confidence:     decision.Confidence,
		EvidenceStatus: decision.EvidenceStatus,
	}

	switch decision.Decision {
	case "approve":
		// The judge saw the phase's tasks when it was launched; a task blocked
		// without a deferral since then still stops the gate.
		phaseTasks, guardErr := refuseGateWithOpenBlockers(ctx, nav)
		if guardErr != nil {
			if _, recErr := nav.RecordJudgeOutcome(ctx, currentStepNum, runID, wf.JudgeFailed, guardErr.Error()); recErr != nil {
				fmt.Printf("%s failed to record judge outcome: %v\n", ui.Warning("⚠"), recErr)
			}
			return false, guardErr
		}
		judgeDecision.DeferredBlockers = phaseTasks.DeferredBlockers()
		applied, err := nav.ApplyJudgeApproval(ctx, currentStepNum, runID, audit, judgeDecision, extras)
		if err != nil {
			return false, festerrors.Wrap(err, "approving checkpoint from judge decision")
		}
		if !applied {
			return false, nil
		}
		fmt.Printf("%s Step %d: %s auto-approved\n", ui.Success("✓"), currentStepNum, step.Name)
		fmt.Printf("  %s: %s\n", ui.Label("Reason"), decision.Reason)
		if _, postErr := runGateHookStage(ctx, nav, currentStepNum, step, hooks.TimingPost); postErr != nil {
			fmt.Fprintf(os.Stderr, "Warning: gate post hooks: %v\n", postErr)
		}
		return true, showNextStep(ctx, nav, nav.GetSteps())
	case "reject":
		applied, err := nav.ApplyJudgeRejection(ctx, currentStepNum, runID, audit, judgeDecision, extras)
		if err != nil {
			return false, festerrors.Wrap(err, "recording judge rejection")
		}
		if !applied {
			return false, nil
		}
		fmt.Printf("%s Step %d: %s auto-rejected\n", ui.Warning("⚠"), currentStepNum, step.Name)
		fmt.Printf("  %s: %s\n", ui.Label("Reason"), decision.Reason)
		printJudgeFollowups(decision.Followups)
		fmt.Println()
		fmt.Println("The step is now blocked. Address the feedback and revise the work.")
		printApprovalRecoveryFor(ctx, nav, step)
		return true, nil
	default:
		// Unreachable today: parseApprovalJudgeResponse already rejects any
		// decision outside {approve, reject} (that path records JudgeFailed via
		// the error branch above). Kept fail-closed so the judge lifecycle is
		// still resolved rather than left "running" if that validation is ever
		// relaxed.
		unsupported := festerrors.Validation("approval judge returned unsupported decision").
			WithField("decision", decision.Decision).
			WithHint("allowed decisions are approve and reject")
		if _, recErr := nav.RecordJudgeOutcome(ctx, currentStepNum, runID, wf.JudgeFailed, unsupported.Error()); recErr != nil {
			fmt.Printf("%s failed to record judge outcome: %v\n", ui.Warning("⚠"), recErr)
		}
		return false, unsupported
	}
}

func judgeApproval(ctx context.Context, nav *wf.Navigator, step wf.WorkflowStep, opts approvalJudgeOptions) (*approvalJudgeResponse, string, error) {
	req := approvalJudgeRequest{
		SchemaVersion: approvalJudgeSchemaVersion,
		FestivalPath:  nav.Ctx.FestivalPath,
		PhasePath:     nav.Ctx.PhasePath,
		Document:      "WORKFLOW.md",
		StepNumber:    step.Number,
		StepName:      step.Name,
		Goal:          step.Goal,
		Actions:       step.Actions,
		Output:        step.Output,
		Checkpoint:    step.Checkpoint.String(),
	}
	// Where the work landed, not just where the plan lives. Best-effort: a
	// phase with no declared working dirs (design, docs) simply sends none, and
	// the judge sees the festival through phase_path as before.
	req.CampaignRoot = campaignRootFor(ctx, nav.Ctx.FestivalPath)
	workingDirs, skipped := collectPhaseWorkingDirs(nav.Ctx.PhasePath)
	req.WorkingDirs = workingDirs
	reportWorkingDirSkips(os.Stderr, skipped, len(workingDirs))
	if nav.IsGate() {
		req.Document = "GATES.md"
	}
	// Prefer human checkpoint text when available for the judge rubric.
	if text := strings.TrimSpace(step.CheckpointText); text != "" {
		req.Checkpoint = text
	}
	// Attach the step's deliverable files so the judge reads the actual work,
	// not just the step definition. Without this the judge sees only Document
	// and rejects (no evidence) or approves on the agent's self-report.
	req.Evidence = resolveExistingEvidencePaths(nav.Ctx.PhasePath, step)
	// The phase's task states, so a gate is never judged blind to blocked
	// work. A gate with a blocker that was not deferred is refused outright.
	phaseTasks, err := loadPhaseTasks(ctx, nav)
	if err != nil {
		return nil, "", err
	}
	if nav.IsGate() {
		if len(phaseTasks.OpenBlockers()) > 0 {
			return nil, "", openBlockersError(phaseNameOf(nav), phaseTasks)
		}
	}
	req.PhaseTasks = phaseTasks
	if policy := nav.ApprovalPolicy(); policy.Explicit() {
		req.ApprovalMode = string(policy.Mode)
		req.ApprovalModeSource = policy.Source
	}
	opts.Source = resolveJudgeHookSource(ctx, nav, opts.JudgeCommand)
	opts.Coord = hooks.Coord{
		FestivalPath: nav.Ctx.FestivalPath,
		FestivalID:   hooks.FestivalID(nav.Ctx.FestivalPath),
		Phase:        nav.Ctx.PhaseName,
		Step:         step.Number,
	}
	stepNum := step.Number
	opts.OnHookRuns = func(runs []hooks.HookRun) {
		emitJudgeHookRuns(ctx, nav, stepNum, runs)
	}

	return evaluateApprovalJudge(ctx, req, opts)
}

// judgeInputsOffered computes what a judge run is about to be pointed at, for
// the wf_judge_started ledger entry. It mirrors what judgeApproval puts on the
// request, so the record and the prompt agree.
//
// Recorded at launch rather than on return: a judge that crashes or times out
// still leaves behind what it was asked to look at, which is when knowing is
// most useful.
func judgeInputsOffered(nav *wf.Navigator, step wf.WorkflowStep) wf.JudgeInputs {
	if nav == nil || nav.Ctx == nil {
		return wf.JudgeInputs{}
	}
	offered := wf.JudgeInputs{Evidence: resolveExistingEvidencePaths(nav.Ctx.PhasePath, step)}
	dirs, _ := collectPhaseWorkingDirs(nav.Ctx.PhasePath)
	for _, d := range dirs {
		offered.WorkingDirs = append(offered.WorkingDirs, d.Path)
	}
	return offered
}

// resolveJudgeHookSource resolves which config layer declared the approval_judge
// hook being run, for the judge's wf_hook_run audit event. Best-effort: resolve
// failures and a command mismatch both fall back to the festivals-layer default.
func resolveJudgeHookSource(ctx context.Context, nav *wf.Navigator, judgeCommand string) hooks.Layer {
	source := hooks.LayerFestivals
	if nav == nil || nav.Ctx == nil || nav.Ctx.FestivalPath == "" {
		return source
	}
	eff, err := hooks.LoadAndResolve(ctx, nav.Ctx.FestivalPath)
	if err != nil || eff == nil {
		return source
	}
	h, ok := eff.Hooks[hooks.ApprovalJudgeName]
	if !ok {
		return source
	}
	if h.Command == judgeCommand {
		source = h.Source
	}
	return source
}

func evaluateApprovalJudge(ctx context.Context, req approvalJudgeRequest, opts approvalJudgeOptions) (*approvalJudgeResponse, string, error) {
	stdin, err := json.Marshal(req)
	if err != nil {
		return nil, "", festerrors.Wrap(err, "encoding approval judge request")
	}

	// No default deadline: judge evaluations can legitimately run long, and
	// killing one mid-inference wastes the run. --judge-timeout opts into a
	// bound; the judge remains observable while it runs (wf_judge_started,
	// waiting-on-judge indicator).
	judgeCtx := ctx
	cancel := context.CancelFunc(func() {})
	if opts.Timeout > 0 {
		judgeCtx, cancel = context.WithTimeout(ctx, opts.Timeout)
	}
	defer cancel()

	// Execute through the hooks runner seam so there is one command path.
	out, judgeRuns, err := runApprovalJudgeViaHooks(judgeCtx, opts.JudgeCommand, append(stdin, '\n'), opts.WorkDir, opts.Source, opts.Coord)
	if opts.OnHookRuns != nil && len(judgeRuns) > 0 {
		opts.OnHookRuns(judgeRuns)
	}
	if err != nil {
		if errors.Is(judgeCtx.Err(), context.DeadlineExceeded) {
			return nil, "", festerrors.Wrap(judgeCtx.Err(), "approval judge timed out").
				WithField("judge_command", opts.JudgeCommand).
				WithHint("the checkpoint was not approved; rerun manually or raise --judge-timeout")
		}
		return nil, "", festerrors.Wrap(err, "approval judge failed").
			WithField("judge_command", opts.JudgeCommand).
			WithHint("the checkpoint was not approved; install the judge command or run 'fest workflow approve' interactively")
	}

	decision, err := parseApprovalJudgeResponse(out)
	if err != nil {
		return nil, "", err
	}
	if err := reportJudgeEvidenceStatus(os.Stderr, req, decision); err != nil {
		return nil, "", err
	}

	audit := approvalJudgeAudit(opts.JudgeCommand, decision)
	return decision, audit, nil
}

func runApprovalJudgeCommandDefault(ctx context.Context, command string, stdin []byte, dir string, env []string) ([]byte, error) {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return nil, festerrors.Validation("approval judge command is empty")
	}
	cmd := exec.CommandContext(ctx, fields[0], fields[1:]...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Stdin = bytes.NewReader(stdin)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	return out, nil
}

// runApprovalJudgeViaHooks executes the judge command through hooks.Runner so
// there is a single command-execution path. The package var
// runApprovalJudgeCommand remains injectable for tests. The returned runs are
// the runner's audit records for the execution.
//
// The judge keeps its own fest.approval.judge/v1 stdin (never the generic
// fest.hook.context/v1 payload), but it still gets the same FEST_* env as
// every other lifecycle hook process: r.Exec is overridden below so the
// runner's own Coord/execEnv plumbing never fires, so the env has to be
// built here and threaded through the runApprovalJudgeCommand seam
// explicitly.
func runApprovalJudgeViaHooks(ctx context.Context, command string, stdin []byte, dir string, source hooks.Layer, coord hooks.Coord) ([]byte, []hooks.HookRun, error) {
	if source == "" {
		source = hooks.LayerFestivals
	}
	planned := []hooks.PlannedHook{{
		Name:   hooks.ApprovalJudgeName,
		Timing: hooks.TimingPost,
		Hook: hooks.ResolvedHook{
			Name:    hooks.ApprovalJudgeName,
			Command: command,
			Fail:    hooks.FailClosed,
			Timeout: 0, // no deadline unless caller already bound ctx
			Source:  source,
		},
	}}
	extraEnv := hooks.BuildPayload(coord, hooks.LevelGate, hooks.VerbGateApprove, planned[0]).Env()
	r := hooks.NewRunner(dir)
	r.Coord = coord
	r.Exec = func(ctx context.Context, command string, stdin []byte, dir string) hooks.CommandResult {
		out, err := runApprovalJudgeCommand(ctx, command, stdin, dir, extraEnv)
		res := hooks.CommandResult{Stdout: out, Err: err}
		if err != nil {
			res.ExitCode = 1
			if ee, ok := err.(*exec.ExitError); ok {
				res.ExitCode = ee.ExitCode()
			}
		}
		return res
	}
	runs, _, err := r.Run(ctx, hooks.LevelGate, hooks.VerbGateApprove, planned, stdin)
	if err != nil {
		return nil, runs, err
	}
	if len(runs) == 0 {
		return nil, nil, festerrors.Validation("approval judge produced no hook run")
	}
	run := runs[0]
	if run.Outcome != hooks.OutcomePass {
		if run.Outcome == hooks.OutcomeTimeout {
			return run.Stdout, runs, context.DeadlineExceeded
		}
		if run.Err != nil {
			return run.Stdout, runs, run.Err
		}
		return run.Stdout, runs, festerrors.New("approval judge hook failed").
			WithField("outcome", string(run.Outcome)).
			WithField("exit_code", run.ExitCode)
	}
	return run.Stdout, runs, nil
}

func parseApprovalJudgeResponse(out []byte) (*approvalJudgeResponse, error) {
	var resp approvalJudgeResponse
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, festerrors.Parse("parsing approval judge response", err).
			WithHint("judge stdout must be JSON matching schema fest.approval.judge/v1")
	}

	resp.SchemaVersion = strings.TrimSpace(resp.SchemaVersion)
	resp.Decision = strings.ToLower(strings.TrimSpace(resp.Decision))
	resp.Reason = strings.TrimSpace(resp.Reason)
	resp.EvidenceStatus = normalizeEvidenceStatus(resp.EvidenceStatus)

	if resp.SchemaVersion != approvalJudgeSchemaVersion {
		return nil, festerrors.Validation("approval judge returned unsupported schema").
			WithField("schema_version", resp.SchemaVersion).
			WithHint("expected schema_version fest.approval.judge/v1")
	}
	if resp.Decision != "approve" && resp.Decision != "reject" {
		return nil, festerrors.Validation("approval judge returned unsupported decision").
			WithField("decision", resp.Decision).
			WithHint("allowed decisions are approve and reject")
	}
	if resp.Reason == "" {
		return nil, festerrors.Validation("approval judge returned empty reason").
			WithHint("judge responses must include a reason so the approval audit trail is useful")
	}

	return &resp, nil
}

func approvalJudgeAudit(command string, decision *approvalJudgeResponse) string {
	status := evidenceStatusUnacknowledged
	if decision != nil && decision.EvidenceStatus != "" {
		status = decision.EvidenceStatus
	}
	// evidence_status sits before reason= so DisplayFeedback can still unquote
	// the trailing reason field. Do not append after reason.
	return fmt.Sprintf("approval auto mode: schema_version=%s judge_command=%q decision=%s evidence_status=%s reason=%q",
		approvalJudgeSchemaVersion, command, decision.Decision, status, decision.Reason)
}

// indentBlock prefixes every line after the first with indent so a multi-line
// constant can be dropped into an already-indented help paragraph.
func indentBlock(block, indent string) string {
	return strings.ReplaceAll(block, "\n", "\n"+indent)
}
