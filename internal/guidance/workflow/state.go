package workflow

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Obedience-Corp/fest/internal/hooks"
	"github.com/Obedience-Corp/fest/internal/yamlutil"
	"gopkg.in/yaml.v3"
)

const (
	// StateFileName is the legacy YAML workflow state file name.
	// Exported for migration detection in the progress package.
	StateFileName = "workflow_state.yaml"
	stateDirName  = ".fest"
	stateVersion  = 2 // Version 2 uses festival-level storage
)

// StateStore is an interface for persisting workflow state via the progress event log.
// The progress.Store implements this interface, allowing workflow state to be stored
// as events in progress_events.jsonl instead of a separate YAML file.
type StateStore interface {
	// LoadWorkflowPhaseState returns the materialized workflow state for a phase.
	// Returns nil, false if no workflow state exists for the phase.
	LoadWorkflowPhaseState(phaseName string) (*WorkflowState, bool)

	// QueueWorkflowEvents queues workflow events to be written on next save.
	QueueWorkflowEvents(events []WorkflowEvent)

	// SaveEvents persists all queued events to disk.
	SaveEvents(ctx context.Context) error
}

// WorkflowEvent is a lightweight event representation used to communicate
// workflow state changes from the workflow package to the progress store
// without importing the progress package (avoiding import cycles).
type WorkflowEvent struct {
	EventType        string
	Phase            string
	Step             int
	TotalSteps       int
	Feedback         string
	RemediationPhase string
	DecisionActor    string
	DecisionSummary  string
	// ApprovalMode and ApprovalModeSource; see DecisionMetadata.
	ApprovalMode       string
	ApprovalModeSource string
	Followups          []string
	JudgeStatus        string
	JudgeCommand       string
	JudgeDetail        string
	JudgePid           int
	JudgeRunID         string
	// JudgeConfidence and JudgeEvidenceStatus carry the rest of the verdict the
	// judge returned beyond its decision and reason.
	JudgeConfidence     *float64
	JudgeEvidenceStatus string
	// What the judge was pointed at, never what it read. See the ledger field
	// comments in internal/progress/events.go.
	JudgeEvidenceOffered    []string
	JudgeWorkingDirsOffered []string
	// DeferredBlockers is the number of deferred blockers in the phase when a
	// gate step was approved. Zero for every other event.
	DeferredBlockers int

	// Hook-run fields (wf_hook_run). Hook runs are events, never decisions (D9).
	HookName       string
	HookLayer      string
	HookTiming     string
	HookVerb       string
	HookOutcome    string
	HookSkip       string
	HookExitCode   int
	HookDurationMS int64
	HookFail       string
	HookBlocked    bool
}

// DecisionMetadata records who made a checkpoint decision and the rationale.
type DecisionMetadata struct {
	Actor   string
	Summary string
	// Followups carries the judge's concrete, itemized fixes for a rejection
	// so a blocked agent knows exactly what to revise before re-submitting.
	Followups []string
	// DeferredBlockers is how many blocked tasks in the phase had a deferred
	// blocker when a gate step was approved, so the record shows the gate was
	// not approved blind to them.
	DeferredBlockers int
	// ApprovalMode and ApprovalModeSource are the explicitly configured
	// approvals.mode the decision was made under and the file that set it.
	ApprovalMode       string
	ApprovalModeSource string
}

// Judge lifecycle status values recorded on StepState.Judge.
const (
	JudgeRunning  = "running"
	JudgeApproved = "approved"
	JudgeRejected = "rejected"
	JudgeFailed   = "failed"
	JudgeCanceled = "canceled"
)

// JudgeState tracks the lifecycle of a delegated approval judge run for a
// blocking checkpoint. It is persisted (and event-sourced) so concurrent
// watchers like 'fest show --watch' can render a waiting-on-judge indicator
// while the judge command runs, and so timeouts or judge crashes leave a
// durable failed record instead of vanishing.
type JudgeState struct {
	// Status is one of running, approved, rejected, failed.
	Status string `yaml:"status" json:"status"`

	// Command is the judge command that was invoked.
	Command string `yaml:"command,omitempty" json:"command,omitempty"`

	// Detail carries the judge reason (approved/rejected) or the error text (failed).
	Detail string `yaml:"detail,omitempty" json:"detail,omitempty"`

	// StartedAt is when the judge command was invoked.
	StartedAt *time.Time `yaml:"started_at,omitempty" json:"started_at,omitempty"`

	// Pid is the process id of the detached judge runner, used to detect a
	// stale running record after a crash so the judge can be relaunched.
	Pid int `yaml:"pid,omitempty" json:"pid,omitempty"`

	// RunID uniquely identifies one delegated evaluation. Detached runners
	// must still own this ID before they may update or decide the checkpoint.
	RunID string `yaml:"run_id,omitempty" json:"run_id,omitempty"`

	// FinishedAt is when the judge outcome was recorded.
	FinishedAt *time.Time `yaml:"finished_at,omitempty" json:"finished_at,omitempty"`

	// Confidence is the judge's self-reported confidence in the verdict. It is
	// a pointer so a reported 0 stays distinguishable from no report at all.
	Confidence *float64 `yaml:"confidence,omitempty" json:"confidence,omitempty"`

	// EvidenceStatus is the judge's assessment of the evidence it was offered:
	// none, insufficient, or ok. Empty when the judge did not report one.
	EvidenceStatus string `yaml:"evidence_status,omitempty" json:"evidence_status,omitempty"`
}

// DisplayFeedback removes implementation details from approval-judge feedback
// before it is shown in normal command output. Older event logs stored the
// complete judge audit string; keep accepting those records while presenting
// only the actionable reason to users and agents.
func DisplayFeedback(feedback string) string {
	feedback = strings.TrimSpace(feedback)
	if feedback == "" {
		return ""
	}

	if strings.HasPrefix(feedback, "approval auto mode:") {
		if rawReason, ok := legacyJudgeReason(feedback); ok {
			if reason, err := strconv.Unquote(rawReason); err == nil {
				return reason
			}
			return strings.Trim(rawReason, "\"")
		}
	}

	const preflightPrefix = "detached approval judge preflight rejected:"
	if strings.HasPrefix(feedback, preflightPrefix) {
		return strings.TrimSpace(strings.TrimPrefix(feedback, preflightPrefix))
	}

	return feedback
}

// legacyJudgeReason finds the final, unquoted reason field in the legacy
// approval audit format. A plain LastIndex is unsafe because free-form reason
// text can itself contain "reason=".
func legacyJudgeReason(audit string) (string, bool) {
	const delimiter = " reason="
	inQuote := false
	escaped := false
	for i := 0; i < len(audit); i++ {
		if inQuote {
			if escaped {
				escaped = false
				continue
			}
			switch audit[i] {
			case '\\':
				escaped = true
			case '"':
				inQuote = false
			}
			continue
		}

		if audit[i] == '"' {
			inQuote = true
			continue
		}
		if strings.HasPrefix(audit[i:], delimiter) {
			return strings.TrimSpace(audit[i+len(delimiter):]), true
		}
	}
	return "", false
}

// IsJudgeRejection reports whether a blocked step was produced by an approval
// judge or by the deterministic readiness checks that precede one. Ordinary
// operator rejections intentionally return false and cannot be reopened by
// the agent-facing judge command.
func IsJudgeRejection(stepState *StepState) bool {
	if stepState == nil || stepState.Status != StepStatusBlocked {
		return false
	}
	if stepState.Judge != nil && stepState.Judge.Status == JudgeRejected {
		// A manual rejection can leave an older terminal judge record in
		// append-only history. The current decision actor is authoritative;
		// only an agent-owned decision may be reopened by the judge command.
		return stepState.DecisionActor == "agent"
	}
	if stepState.DecisionActor == "agent" {
		return true
	}
	if stepState.DecisionActor != "" {
		return false
	}
	feedback := strings.ToLower(stepState.Feedback)
	return strings.Contains(feedback, "approval auto mode") ||
		strings.Contains(feedback, "approval readiness") ||
		strings.Contains(feedback, "detached approval judge preflight rejected")
}

// StepState tracks the state of a single workflow step.
type StepState struct {
	// Number is the step number.
	Number int `yaml:"number" json:"number"`

	// Status is the current execution status.
	Status StepStatus `yaml:"status" json:"status"`

	// StartedAt is when the step was started.
	StartedAt *time.Time `yaml:"started_at,omitempty" json:"started_at,omitempty"`

	// CompletedAt is when the step was completed.
	CompletedAt *time.Time `yaml:"completed_at,omitempty" json:"completed_at,omitempty"`

	// Feedback stores rejection reasons or notes.
	Feedback string `yaml:"feedback,omitempty" json:"feedback,omitempty"`

	// Followups stores the judge's itemized fixes for a blocked step so a
	// blocked agent has a concrete revise list, not just the one-line reason.
	Followups []string `yaml:"followups,omitempty" json:"followups,omitempty"`

	// RemediationPhase is the linked phase name for a step in
	// StepStatusFailedRemediation. Empty for any other status.
	RemediationPhase string `yaml:"remediation_phase,omitempty" json:"remediation_phase,omitempty"`

	// Resubmitted is true once a step a person rejected has been revised and
	// handed back to them. The step stays blocked until they decide again.
	Resubmitted bool `yaml:"resubmitted,omitempty" json:"resubmitted,omitempty"`

	// DecisionActor identifies who made the checkpoint decision.
	DecisionActor string `yaml:"decision_actor,omitempty" json:"decision_actor,omitempty"`

	// DecisionSummary records the decision rationale or approval summary.
	DecisionSummary string `yaml:"decision_summary,omitempty" json:"decision_summary,omitempty"`

	// DecisionAt is when the checkpoint decision was recorded.
	DecisionAt *time.Time `yaml:"decision_at,omitempty" json:"decision_at,omitempty"`

	// Judge tracks the delegated approval judge run for this checkpoint, when
	// one was invoked via 'fest workflow approve --auto'.
	Judge *JudgeState `yaml:"judge,omitempty" json:"judge,omitempty"`

	// DeferredBlockers is how many deferred blockers the phase had when this
	// gate step was approved. Zero when there were none or the approval was
	// recorded before fest tracked the count.
	DeferredBlockers int `yaml:"deferred_blockers,omitempty" json:"deferred_blockers,omitempty"`
}

// FestivalWorkflowState contains workflow state for all phases in a festival.
// Stored at <festival>/.fest/workflow_state.yaml
type FestivalWorkflowState struct {
	// Version for future migrations.
	Version int `yaml:"version" json:"version"`

	// Phases maps phase directory name to phase workflow state.
	Phases map[string]*WorkflowState `yaml:"phases" json:"phases"`

	// UpdatedAt is the last time any phase state was modified.
	UpdatedAt time.Time `yaml:"updated_at" json:"updated_at"`

	// CreatedAt is when the festival workflow state was created.
	CreatedAt time.Time `yaml:"created_at" json:"created_at"`
}

// WorkflowState tracks the workflow progress for a single phase.
type WorkflowState struct {
	// CurrentStep is the step number currently being executed.
	CurrentStep int `yaml:"current_step" json:"current_step"`

	// TotalSteps is the total number of steps in the workflow.
	TotalSteps int `yaml:"total_steps" json:"total_steps"`

	// Steps maps step number to step state.
	Steps map[int]*StepState `yaml:"steps" json:"steps"`

	// UpdatedAt is the last time the state was modified.
	UpdatedAt time.Time `yaml:"updated_at" json:"updated_at"`

	// CreatedAt is when the workflow was started.
	CreatedAt time.Time `yaml:"created_at" json:"created_at"`
}

// festivalStateMu protects concurrent access to festival workflow state files
var festivalStateMu sync.Mutex

// NewWorkflowState creates a new workflow state with the given total steps.
func NewWorkflowState(totalSteps int) *WorkflowState {
	now := time.Now().UTC()
	return &WorkflowState{
		CurrentStep: 1,
		TotalSteps:  totalSteps,
		Steps:       make(map[int]*StepState),
		UpdatedAt:   now,
		CreatedAt:   now,
	}
}

// NewFestivalWorkflowState creates a new festival-level workflow state.
func NewFestivalWorkflowState() *FestivalWorkflowState {
	now := time.Now().UTC()
	return &FestivalWorkflowState{
		Version:   stateVersion,
		Phases:    make(map[string]*WorkflowState),
		UpdatedAt: now,
		CreatedAt: now,
	}
}

// loadFestivalState loads the festival-level workflow state file.
// Returns a new state if the file doesn't exist.
func loadFestivalState(ctx context.Context, festivalPath string) (*FestivalWorkflowState, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	statePath := filepath.Join(festivalPath, stateDirName, StateFileName)

	data, err := os.ReadFile(statePath)
	if os.IsNotExist(err) {
		return NewFestivalWorkflowState(), nil
	}
	if err != nil {
		return nil, err
	}

	var state FestivalWorkflowState
	if err := yaml.Unmarshal(data, &state); err != nil {
		return nil, err
	}

	// Ensure maps are initialized
	if state.Phases == nil {
		state.Phases = make(map[string]*WorkflowState)
	}
	for _, phaseState := range state.Phases {
		if phaseState.Steps == nil {
			phaseState.Steps = make(map[int]*StepState)
		}
	}

	return &state, nil
}

// saveFestivalState persists the festival-level workflow state file.
func saveFestivalState(ctx context.Context, festivalPath string, state *FestivalWorkflowState) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	state.UpdatedAt = time.Now().UTC()

	stateDir := filepath.Join(festivalPath, stateDirName)
	if err := os.MkdirAll(stateDir, 0755); err != nil {
		return err
	}

	data, err := yamlutil.Marshal(state)
	if err != nil {
		return err
	}

	statePath := filepath.Join(stateDir, StateFileName)
	return os.WriteFile(statePath, data, 0644)
}

// LoadState loads workflow state for a specific phase from the festival-level state file.
// Returns a new state if no state exists for this phase.
func LoadState(ctx context.Context, festivalPath, phaseName string) (*WorkflowState, error) {
	festivalStateMu.Lock()
	defer festivalStateMu.Unlock()

	festState, err := loadFestivalState(ctx, festivalPath)
	if err != nil {
		return nil, err
	}

	phaseState, ok := festState.Phases[phaseName]
	if !ok {
		return NewWorkflowState(0), nil
	}

	// Ensure maps are initialized
	if phaseState.Steps == nil {
		phaseState.Steps = make(map[int]*StepState)
	}

	return phaseState, nil
}

// LoadStateFromStore loads workflow state for a specific phase from a StateStore.
// This reads from the JSONL-backed store instead of the YAML file.
// Returns a new state if no state exists for this phase.
func LoadStateFromStore(store StateStore, phaseName string) (*WorkflowState, error) {
	state, ok := store.LoadWorkflowPhaseState(phaseName)
	if !ok || state == nil {
		return NewWorkflowState(0), nil
	}

	if state.Steps == nil {
		state.Steps = make(map[int]*StepState)
	}

	return state, nil
}

// Save persists the workflow state for a specific phase to the festival-level state file.
func (s *WorkflowState) Save(ctx context.Context, festivalPath, phaseName string) error {
	festivalStateMu.Lock()
	defer festivalStateMu.Unlock()

	s.UpdatedAt = time.Now().UTC()

	// Load existing festival state
	festState, err := loadFestivalState(ctx, festivalPath)
	if err != nil {
		return err
	}

	// Update phase entry
	festState.Phases[phaseName] = s

	// Save back to file
	return saveFestivalState(ctx, festivalPath, festState)
}

// Initialize sets up the workflow state with step information.
func (s *WorkflowState) Initialize(steps []WorkflowStep) {
	s.TotalSteps = len(steps)
	s.Steps = make(map[int]*StepState)

	for _, step := range steps {
		s.Steps[step.Number] = &StepState{
			Number: step.Number,
			Status: StepStatusPending,
		}
	}
}

// GetCurrentStepState returns the state for the current step.
// Returns nil if no state exists for the current step.
func (s *WorkflowState) GetCurrentStepState() *StepState {
	return s.Steps[s.CurrentStep]
}

// GetStepState returns the state for a specific step number.
func (s *WorkflowState) GetStepState(stepNum int) *StepState {
	return s.Steps[stepNum]
}

// StartCurrentStep marks the current step as in progress.
func (s *WorkflowState) StartCurrentStep() {
	state := s.GetOrCreateStepState(s.CurrentStep)
	if state.Status == StepStatusPending {
		state.Status = StepStatusInProgress
		now := time.Now().UTC()
		state.StartedAt = &now
	}
}

// BeginJudge records a delegated judge run starting on a step.
func (s *WorkflowState) BeginJudge(step int, command, runID string, pid int, at time.Time) {
	state := s.GetOrCreateStepState(step)
	started := at
	state.Judge = &JudgeState{
		Status:    JudgeRunning,
		Command:   command,
		StartedAt: &started,
		Pid:       pid,
		RunID:     runID,
	}
}

// ClaimJudge records the detached runner PID only while the supplied run still
// owns the checkpoint. Repeating the same claim is idempotent.
func (s *WorkflowState) ClaimJudge(step int, runID string, pid int) bool {
	state := s.GetStepState(step)
	if state == nil || state.Judge == nil || state.Judge.Status != JudgeRunning ||
		state.Judge.RunID != runID {
		return false
	}
	if state.Judge.Pid != 0 && state.Judge.Pid != pid {
		return false
	}
	state.Judge.Pid = pid
	return true
}

// JudgeRunOwned reports whether a running judge still owns the current step.
// Unlike JudgeOwned, this does not require the step to remain pending or
// in-progress. A dead detached runner may need to be marked failed after a
// concurrent transition has blocked the step.
func (s *WorkflowState) JudgeRunOwned(step int, runID string) bool {
	state := s.GetStepState(step)
	return state != nil && state.Judge != nil && state.Judge.Status == JudgeRunning &&
		state.Judge.RunID == runID && s.CurrentStep == step
}

// JudgeOwned reports whether a running judge still owns the current decision.
func (s *WorkflowState) JudgeOwned(step int, runID string) bool {
	state := s.GetStepState(step)
	return s.JudgeRunOwned(step, runID) &&
		state != nil &&
		(state.Status == StepStatusPending || state.Status == StepStatusInProgress)
}

// JudgeVerdictExtras carries the verdict metadata a judge reported beyond the
// decision and its reason. A zero value records nothing extra, which is what
// the failure, cancellation, and supersession paths have to report.
type JudgeVerdictExtras struct {
	Confidence     *float64
	EvidenceStatus string
}

// RecordJudgeOutcome records how an owned judge run ended. It returns false
// without changing state when a manual decision, reset, or newer run has
// superseded the caller.
func (s *WorkflowState) RecordJudgeOutcome(step int, runID, status, detail string, at time.Time) bool {
	return s.RecordJudgeVerdict(step, runID, status, detail, JudgeVerdictExtras{}, at)
}

// RecordJudgeVerdict records how an owned judge run ended together with the
// verdict metadata the judge reported. It returns false without changing state
// when a manual decision, reset, or newer run has superseded the caller.
func (s *WorkflowState) RecordJudgeVerdict(step int, runID, status, detail string, extras JudgeVerdictExtras, at time.Time) bool {
	if runID != "" && !s.JudgeOwned(step, runID) {
		return false
	}
	state := s.GetOrCreateStepState(step)
	if state.Judge == nil {
		state.Judge = &JudgeState{}
	}
	finished := at
	state.Judge.Status = status
	state.Judge.Detail = detail
	state.Judge.FinishedAt = &finished
	state.Judge.Confidence = extras.Confidence
	state.Judge.EvidenceStatus = extras.EvidenceStatus
	return true
}

// RecordJudgeFailure records a failure for an owned judge lease. This is
// intentionally allowed after a step becomes blocked so a stale detached
// runner cannot leave the durable state looking permanently "waiting".
func (s *WorkflowState) RecordJudgeFailure(step int, runID, detail string, at time.Time) bool {
	if runID != "" && !s.JudgeRunOwned(step, runID) {
		return false
	}
	state := s.GetOrCreateStepState(step)
	if state.Judge == nil {
		state.Judge = &JudgeState{}
	}
	finished := at
	state.Judge.Status = JudgeFailed
	state.Judge.Detail = detail
	state.Judge.FinishedAt = &finished
	return true
}

// CompleteCurrentStep marks the current step as completed.
func (s *WorkflowState) CompleteCurrentStep() {
	s.MarkCurrentStep(StepStatusCompleted, "")
}

// MarkCurrentStep marks the current step with a terminal status and optional note.
func (s *WorkflowState) MarkCurrentStep(status StepStatus, note string) {
	state := s.GetOrCreateStepState(s.CurrentStep)
	state.Status = status
	state.Feedback = note
	now := time.Now().UTC()
	state.CompletedAt = &now
}

// Advance moves to the next step if current is completed.
// Returns error if current step is not terminal or if already at the last step.
func (s *WorkflowState) Advance() error {
	state := s.GetCurrentStepState()
	if state == nil || !state.Status.IsTerminal() {
		return errors.New("current step must be terminal before advancing")
	}

	if s.CurrentStep >= s.TotalSteps {
		return errors.New("already at the last step")
	}

	s.CurrentStep++
	s.StartCurrentStep()
	return nil
}

// Approve approves a blocking checkpoint and advances to the next step.
func (s *WorkflowState) Approve() error {
	return s.ApproveWithAudit("", DecisionMetadata{})
}

// ApproveWithDecision approves a blocking checkpoint with decision metadata.
func (s *WorkflowState) ApproveWithDecision(decision DecisionMetadata) error {
	return s.ApproveWithAudit("", decision)
}

// ApproveWithAudit approves a blocking checkpoint, recording durable audit
// text and decision metadata, then advances to the next step.
func (s *WorkflowState) ApproveWithAudit(feedback string, decision DecisionMetadata) error {
	state := s.GetOrCreateStepState(s.CurrentStep)
	s.cancelCurrentJudge("superseded by manual approval")
	if decision.Actor != "agent" && state.Judge != nil && state.Judge.Status != JudgeCanceled {
		state.Judge = nil
	}
	s.MarkCurrentStep(StepStatusCompleted, feedback)
	s.recordDecision(s.CurrentStep, decision)
	state.DeferredBlockers = decision.DeferredBlockers
	if s.CurrentStep < s.TotalSteps {
		return s.Advance()
	}
	return nil
}

// Reject rejects the current step with feedback and marks it as blocked.
func (s *WorkflowState) Reject(feedback string) {
	s.RejectWithDecision(feedback, DecisionMetadata{})
}

// RejectWithDecision rejects the current step with feedback and decision metadata.
func (s *WorkflowState) RejectWithDecision(feedback string, decision DecisionMetadata) {
	state := s.GetOrCreateStepState(s.CurrentStep)
	s.cancelCurrentJudge("superseded by manual rejection")
	state.Status = StepStatusBlocked
	state.Resubmitted = false
	state.Feedback = feedback
	state.Followups = decision.Followups
	state.RemediationPhase = ""
	if decision.Actor != "agent" && state.Judge != nil && state.Judge.Status != JudgeCanceled {
		// Replace any prior terminal judge outcome so a later judge command
		// cannot reopen a checkpoint after an operator has taken ownership.
		state.Judge = nil
	}
	s.recordDecision(s.CurrentStep, decision)
}

// RejectWithRemediation records a non-passing gate decision with a linked
// remediation phase. The step enters StepStatusFailedRemediation and remains
// non-terminal so the gate must be re-evaluated after the remediation phase
// completes.
func (s *WorkflowState) RejectWithRemediation(feedback, remediationPhase string) {
	s.RejectWithRemediationDecision(feedback, remediationPhase, DecisionMetadata{})
}

// RejectWithRemediationDecision records a non-passing gate decision with metadata.
func (s *WorkflowState) RejectWithRemediationDecision(feedback, remediationPhase string, decision DecisionMetadata) {
	state := s.GetOrCreateStepState(s.CurrentStep)
	s.cancelCurrentJudge("superseded by manual remediation decision")
	state.Status = StepStatusFailedRemediation
	state.Feedback = feedback
	state.Followups = decision.Followups
	state.RemediationPhase = remediationPhase
	if decision.Actor != "agent" && state.Judge != nil && state.Judge.Status != JudgeCanceled {
		state.Judge = nil
	}
	s.recordDecision(s.CurrentStep, decision)
}

func (s *WorkflowState) cancelCurrentJudge(detail string) {
	state := s.GetOrCreateStepState(s.CurrentStep)
	if state.Judge == nil || state.Judge.Status != JudgeRunning {
		return
	}
	now := time.Now().UTC()
	state.Judge.Status = JudgeCanceled
	state.Judge.Detail = detail
	state.Judge.FinishedAt = &now
}

func (s *WorkflowState) recordDecision(step int, decision DecisionMetadata) {
	if decision.Actor == "" && decision.Summary == "" {
		return
	}
	state := s.GetOrCreateStepState(step)
	state.DecisionActor = decision.Actor
	state.DecisionSummary = decision.Summary
	now := time.Now().UTC()
	state.DecisionAt = &now
}

// ClearFailedRemediation transitions the current step out of the failed
// remediation state, returning it to in-progress for re-evaluation. Called
// when the linked remediation phase has completed and the gate is ready to
// be rechecked.
func (s *WorkflowState) ClearFailedRemediation() {
	state := s.GetOrCreateStepState(s.CurrentStep)
	if state.Status != StepStatusFailedRemediation {
		return
	}
	state.Status = StepStatusInProgress
	state.RemediationPhase = ""
	state.Followups = nil
	state.DecisionActor = ""
	state.DecisionSummary = ""
	state.DecisionAt = nil
}

// ReopenJudgeRejection moves a judge-owned blocked step back to in-progress
// so the approval judge can evaluate the revised evidence. The prior rejection
// remains in the append-only event log; the active state is cleared for the
// new judge run.
func (s *WorkflowState) ReopenJudgeRejection(step int) bool {
	if s.CurrentStep != step || !IsJudgeRejection(s.GetStepState(step)) {
		return false
	}
	state := s.GetOrCreateStepState(step)
	state.Status = StepStatusInProgress
	state.Feedback = ""
	state.Followups = nil
	state.RemediationPhase = ""
	state.DecisionActor = ""
	state.DecisionSummary = ""
	state.DecisionAt = nil
	state.Judge = nil
	s.UpdatedAt = time.Now().UTC()
	return true
}

// AwaitingReview reports whether a step a person rejected has been revised and
// is waiting for that person to decide again.
func (s *StepState) AwaitingReview() bool {
	return s != nil && s.Status == StepStatusBlocked && s.Resubmitted
}

// ResubmitRejection hands a step a person rejected back to them after a
// revision. The step stays blocked with its feedback, so nothing except their
// decision moves it on. A judge's own rejection is not eligible: that goes back
// to the judge through ReopenJudgeRejection.
func (s *WorkflowState) ResubmitRejection(step int) bool {
	state := s.GetStepState(step)
	if s.CurrentStep != step || state == nil || state.Status != StepStatusBlocked || IsJudgeRejection(state) {
		return false
	}
	state.Resubmitted = true
	s.UpdatedAt = time.Now().UTC()
	return true
}

// Reset resets the workflow to step 1 and clears all step states.
func (s *WorkflowState) Reset() {
	s.CurrentStep = 1
	for _, state := range s.Steps {
		state.Status = StepStatusPending
		state.StartedAt = nil
		state.CompletedAt = nil
		state.Feedback = ""
		state.Followups = nil
		state.DecisionActor = ""
		state.DecisionSummary = ""
		state.DecisionAt = nil
		state.Judge = nil
		state.DeferredBlockers = 0
	}
	s.UpdatedAt = time.Now().UTC()
}

// IsComplete returns true if all steps are completed.
func (s *WorkflowState) IsComplete() bool {
	if s.TotalSteps == 0 {
		return false
	}

	for i := 1; i <= s.TotalSteps; i++ {
		state := s.Steps[i]
		if state == nil || !state.Status.IsTerminal() {
			return false
		}
	}
	return true
}

// CompletedCount returns the number of terminal steps (completed or skipped).
func (s *WorkflowState) CompletedCount() int {
	count := 0
	for _, state := range s.Steps {
		if state.Status.IsTerminal() {
			count++
		}
	}
	return count
}

// ProgressPercent returns the completion percentage.
func (s *WorkflowState) ProgressPercent() float64 {
	if s.TotalSteps == 0 {
		return 0
	}
	return float64(s.CompletedCount()) / float64(s.TotalSteps) * 100
}

// GetOrCreateStepState returns existing step state or creates a new one.
func (s *WorkflowState) GetOrCreateStepState(stepNum int) *StepState {
	if s.Steps == nil {
		s.Steps = make(map[int]*StepState)
	}

	if state, ok := s.Steps[stepNum]; ok {
		return state
	}

	state := &StepState{
		Number: stepNum,
		Status: StepStatusPending,
	}
	s.Steps[stepNum] = state
	return state
}

// --- Event generation helpers for StateStore integration ---

// EmitInitEvents generates events for workflow initialization.
func EmitInitEvents(phaseName string, totalSteps int) []WorkflowEvent {
	return []WorkflowEvent{{
		EventType:  "wf_init",
		Phase:      phaseName,
		TotalSteps: totalSteps,
	}}
}

// EmitStepStartEvents generates events for starting a step.
func EmitStepStartEvents(phaseName string, step int) []WorkflowEvent {
	return []WorkflowEvent{{
		EventType: "wf_step_start",
		Phase:     phaseName,
		Step:      step,
	}}
}

// EmitStepDoneEvents generates events for completing a step.
func EmitStepDoneEvents(phaseName string, step int) []WorkflowEvent {
	return EmitStepDoneWithFeedbackEvents(phaseName, step, "")
}

// EmitStepDoneWithFeedbackEvents generates completion events with optional note metadata.
func EmitStepDoneWithFeedbackEvents(phaseName string, step int, feedback string) []WorkflowEvent {
	return EmitStepDoneWithDecisionEvents(phaseName, step, feedback, DecisionMetadata{})
}

// EmitStepDoneWithDecisionEvents generates completion events with decision metadata.
func EmitStepDoneWithDecisionEvents(phaseName string, step int, feedback string, decision DecisionMetadata) []WorkflowEvent {
	return []WorkflowEvent{{
		EventType:          "wf_step_done",
		Phase:              phaseName,
		Step:               step,
		Feedback:           feedback,
		DecisionActor:      decision.Actor,
		DecisionSummary:    decision.Summary,
		ApprovalMode:       decision.ApprovalMode,
		ApprovalModeSource: decision.ApprovalModeSource,
		DeferredBlockers:   decision.DeferredBlockers,
	}}
}

// EmitStepSkipEvents generates events for intentionally skipped steps.
func EmitStepSkipEvents(phaseName string, step int, feedback string) []WorkflowEvent {
	return []WorkflowEvent{{
		EventType: "wf_step_skip",
		Phase:     phaseName,
		Step:      step,
		Feedback:  feedback,
	}}
}

// EmitStepBlockEvents generates events for blocking a step.
func EmitStepBlockEvents(phaseName string, step int, feedback string) []WorkflowEvent {
	return EmitStepBlockWithDecisionEvents(phaseName, step, feedback, DecisionMetadata{})
}

// EmitStepBlockWithDecisionEvents generates blocking events with decision metadata.
func EmitStepBlockWithDecisionEvents(phaseName string, step int, feedback string, decision DecisionMetadata) []WorkflowEvent {
	return []WorkflowEvent{{
		EventType:          "wf_step_block",
		Phase:              phaseName,
		Step:               step,
		Feedback:           feedback,
		Followups:          decision.Followups,
		DecisionActor:      decision.Actor,
		DecisionSummary:    decision.Summary,
		ApprovalMode:       decision.ApprovalMode,
		ApprovalModeSource: decision.ApprovalModeSource,
	}}
}

// EmitStepFailRemediationEvents generates events for marking a step as
// failed with a linked remediation phase.
func EmitStepFailRemediationEvents(phaseName string, step int, feedback, remediationPhase string) []WorkflowEvent {
	return EmitStepFailRemediationWithDecisionEvents(phaseName, step, feedback, remediationPhase, DecisionMetadata{})
}

// EmitStepFailRemediationWithDecisionEvents generates failed-remediation events with decision metadata.
func EmitStepFailRemediationWithDecisionEvents(phaseName string, step int, feedback, remediationPhase string, decision DecisionMetadata) []WorkflowEvent {
	return []WorkflowEvent{{
		EventType:          "wf_step_fail_remediation",
		Phase:              phaseName,
		Step:               step,
		Feedback:           feedback,
		Followups:          decision.Followups,
		RemediationPhase:   remediationPhase,
		DecisionActor:      decision.Actor,
		DecisionSummary:    decision.Summary,
		ApprovalMode:       decision.ApprovalMode,
		ApprovalModeSource: decision.ApprovalModeSource,
	}}
}

// EmitStepRecheckEvents generates events for re-entering a failed
// remediation step once the remediation phase has completed.
func EmitStepRecheckEvents(phaseName string, step int) []WorkflowEvent {
	return []WorkflowEvent{{
		EventType: "wf_step_recheck",
		Phase:     phaseName,
		Step:      step,
	}}
}

// EmitJudgeRecheckEvents generates an event for reopening a judge-owned
// rejection before submitting revised evidence to the judge again.
func EmitJudgeRecheckEvents(phaseName string, step int) []WorkflowEvent {
	return []WorkflowEvent{{
		EventType: "wf_judge_recheck",
		Phase:     phaseName,
		Step:      step,
	}}
}

// EmitStepResubmitEvents generates an event for handing a rejected step back to
// the person who rejected it.
func EmitStepResubmitEvents(phaseName string, step int) []WorkflowEvent {
	return []WorkflowEvent{{
		EventType: "wf_step_resubmit",
		Phase:     phaseName,
		Step:      step,
	}}
}

// EmitAdvanceEvents generates events for advancing to a step.
func EmitAdvanceEvents(phaseName string, step int) []WorkflowEvent {
	return []WorkflowEvent{{
		EventType: "wf_advance",
		Phase:     phaseName,
		Step:      step,
	}}
}

// EmitResetEvents generates events for resetting a workflow.
func EmitResetEvents(phaseName string) []WorkflowEvent {
	return []WorkflowEvent{{
		EventType: "wf_reset",
		Phase:     phaseName,
	}}
}

// EmitJudgeStartedEvents generates events for a delegated judge run starting
// on a blocking checkpoint.
func EmitJudgeStartedEvents(phaseName string, step int, command, runID string, pid int, offered JudgeInputs) []WorkflowEvent {
	return []WorkflowEvent{{
		EventType:               "wf_judge_started",
		Phase:                   phaseName,
		Step:                    step,
		JudgeStatus:             JudgeRunning,
		JudgeCommand:            command,
		JudgePid:                pid,
		JudgeRunID:              runID,
		JudgeEvidenceOffered:    offered.Evidence,
		JudgeWorkingDirsOffered: offered.WorkingDirs,
	}}
}

// JudgeInputs is what a judge run was pointed at when it started.
//
// It is deliberately not "what the judge read". Once the judge opens files
// itself, two runs of the same checkpoint can consult different things, and
// nothing fest can see distinguishes them. Recording the offer is honest and
// cheap; recording a self-reported read list would look like provenance while
// being authored by the thing under audit.
type JudgeInputs struct {
	Evidence    []string
	WorkingDirs []string
}

// EmitHookRunEvents generates one wf_hook_run event per hook runner record so
// the festival audit trail captures every hook execution or skip (D9).
func EmitHookRunEvents(phaseName string, step int, runs []hooks.HookRun) []WorkflowEvent {
	events := make([]WorkflowEvent, 0, len(runs))
	for _, run := range runs {
		events = append(events, WorkflowEvent{
			EventType:      "wf_hook_run",
			Phase:          phaseName,
			Step:           step,
			HookName:       run.Name,
			HookLayer:      string(run.Layer),
			HookTiming:     string(run.Timing),
			HookVerb:       string(run.Verb),
			HookOutcome:    string(run.Outcome),
			HookSkip:       string(run.Skip),
			HookExitCode:   run.ExitCode,
			HookDurationMS: run.Duration.Milliseconds(),
			HookFail:       string(run.Fail),
			HookBlocked:    run.Blocked,
		})
	}
	return events
}

// EmitJudgeClaimedEvents binds a durable judge lease to the detached process
// that may evaluate it.
func EmitJudgeClaimedEvents(phaseName string, step int, runID string, pid int) []WorkflowEvent {
	return []WorkflowEvent{{
		EventType:  "wf_judge_claimed",
		Phase:      phaseName,
		Step:       step,
		JudgePid:   pid,
		JudgeRunID: runID,
	}}
}

// EmitJudgeReturnedEvents generates events recording how a delegated judge
// run ended: approved, rejected, or failed (timeout, missing command,
// malformed verdict).
func EmitJudgeReturnedEvents(phaseName string, step int, runID, status, detail string) []WorkflowEvent {
	return EmitJudgeVerdictEvents(phaseName, step, runID, status, detail, JudgeVerdictExtras{})
}

// EmitJudgeVerdictEvents records how a delegated judge run ended along with the
// verdict metadata it reported. The event type stays wf_judge_returned: this is
// the same event with two more optional fields, not a new one.
func EmitJudgeVerdictEvents(phaseName string, step int, runID, status, detail string, extras JudgeVerdictExtras) []WorkflowEvent {
	return []WorkflowEvent{{
		EventType:           "wf_judge_returned",
		Phase:               phaseName,
		Step:                step,
		JudgeStatus:         status,
		JudgeDetail:         detail,
		JudgeRunID:          runID,
		JudgeConfidence:     extras.Confidence,
		JudgeEvidenceStatus: extras.EvidenceStatus,
	}}
}

// EmitJudgeClearedEvents generates an event that removes a prior terminal
// judge outcome after an operator takes ownership of the checkpoint.
func EmitJudgeClearedEvents(phaseName string, step int, runID string) []WorkflowEvent {
	return []WorkflowEvent{{
		EventType:  "wf_judge_cleared",
		Phase:      phaseName,
		Step:       step,
		JudgeRunID: runID,
	}}
}
