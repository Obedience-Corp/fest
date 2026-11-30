package standalone

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Obedience-Corp/fest/internal/commands/shared"
	festerrors "github.com/Obedience-Corp/fest/internal/errors"
)

func TestResolve_PropagatesNonNotFoundFestivalError(t *testing.T) {
	prev := resolveFestival
	t.Cleanup(func() { resolveFestival = prev })

	want := festerrors.IO("walking festivals dir", errors.New("permission denied"))
	resolveFestival = func(_, _ string) (shared.FestivalResolution, error) {
		return shared.FestivalResolution{}, want
	}

	dir := t.TempDir()
	res, err := Resolve(context.Background(), dir)
	if err == nil {
		t.Fatalf("expected error, got nil (res=%+v)", res)
	}
	if res != nil {
		t.Errorf("expected nil result on propagated error, got %+v", res)
	}
	if !errors.Is(err, want) {
		t.Errorf("expected wrapped festErr, got %T: %v", err, err)
	}
}

func writeF(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolve_None(t *testing.T) {
	dir := t.TempDir()
	r, err := Resolve(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModeNone {
		t.Errorf("Mode = %q, want %q", r.Mode, ModeNone)
	}
}

func TestResolve_Festival(t *testing.T) {
	root := t.TempDir()
	festDir := filepath.Join(root, "festivals", "active", "test-TF0001")
	writeF(t, filepath.Join(festDir, "fest.yaml"), `version: "1.0"
metadata:
  id: TF0001
  name: test
`)

	r, err := Resolve(context.Background(), festDir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModeFestival {
		t.Errorf("Mode = %q, want %q", r.Mode, ModeFestival)
	}
}

func TestResolve_FestivalPhaseWithWorkflowDoc(t *testing.T) {
	root := t.TempDir()
	festDir := filepath.Join(root, "festivals", "active", "test-TF0002")
	writeF(t, filepath.Join(festDir, "fest.yaml"), `version: "1.0"
metadata:
  id: TF0002
  name: test
`)
	phaseDir := filepath.Join(festDir, "001_INGEST")
	writeF(t, filepath.Join(phaseDir, "PHASE_GOAL.md"), "# phase")
	writeF(t, filepath.Join(phaseDir, "WORKFLOW.md"), "## Step 1: X\n")

	r, err := Resolve(context.Background(), phaseDir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModeFestival {
		t.Errorf("Mode = %q, want festival", r.Mode)
	}
	if r.PhasePath == "" {
		t.Errorf("PhasePath should be set inside a phase")
	}
	if r.WorkflowDoc == "" || filepath.Base(r.WorkflowDoc) != "WORKFLOW.md" {
		t.Errorf("WorkflowDoc = %q", r.WorkflowDoc)
	}
}

func TestResolve_Tracked(t *testing.T) {
	dir := t.TempDir()
	writeF(t, filepath.Join(dir, "WORKFLOW.md"), "## Step 1: X\n")
	writeF(t, filepath.Join(dir, ".workflow", "workflow.yaml"), `version: 1
kind: workflow-runtime
workflow_id: wf-x
`)

	r, err := Resolve(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModeTracked {
		t.Errorf("Mode = %q, want tracked", r.Mode)
	}
	if r.RuntimeDir == "" {
		t.Errorf("RuntimeDir should be set")
	}
}

func TestResolve_Anonymous(t *testing.T) {
	dir := t.TempDir()
	writeF(t, filepath.Join(dir, "WORKFLOW.md"), "## Step 1: X\n")

	r, err := Resolve(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModeAnonymous {
		t.Errorf("Mode = %q, want anonymous", r.Mode)
	}
	if r.RuntimeDir != "" {
		t.Errorf("RuntimeDir should be empty for anonymous, got %q", r.RuntimeDir)
	}
	if filepath.Base(r.WorkflowDoc) != "WORKFLOW.md" {
		t.Errorf("WorkflowDoc = %q", r.WorkflowDoc)
	}
}

// TestResolve_CwdOnly_NoWalkUp asserts D013: standalone detection checks
// cwd only, not parent directories. A WORKFLOW.md in a parent dir must not
// surface as ModeAnonymous when invoked from a child.
func TestResolve_CwdOnly_NoWalkUp(t *testing.T) {
	root := t.TempDir()
	parent := filepath.Join(root, "wf-parent")
	subdir := filepath.Join(parent, "deeper", "nested")
	writeF(t, filepath.Join(parent, "WORKFLOW.md"), "## Step 1: X\n")
	if err := os.MkdirAll(subdir, 0o755); err != nil {
		t.Fatal(err)
	}

	r, err := Resolve(context.Background(), subdir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModeNone {
		t.Errorf("Mode = %q from child dir, want ModeNone (cwd-only detection)", r.Mode)
	}
}

func TestResolve_ContextCancelled(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Resolve(ctx, dir)
	if err == nil {
		t.Fatal("expected context.Canceled error")
	}
}

const steppedWorkflowDoc = "# wf\n\n## Step 1: ALIGN\n\n**Goal:** g\n"

func newCampWithRootLinkedRitual(t *testing.T) (campRoot, ritualDir string) {
	t.Helper()
	campRoot = t.TempDir()
	if err := os.MkdirAll(filepath.Join(campRoot, "festivals", ".festival"), 0o755); err != nil {
		t.Fatal(err)
	}
	ritualDir = filepath.Join(campRoot, "festivals", "ritual", "outreach-RI-OR0001")
	writeF(t, filepath.Join(ritualDir, "fest.yaml"), `version: "1.0"
metadata:
  id: RI-OR0001
  name: outreach
  festival_type: ritual
`)
	writeF(t, filepath.Join(campRoot, ".campaign", "fest", "navigation.yaml"), `version: 1
links:
  outreach-RI-OR0001:
    path: .
    festival_path: festivals/ritual/outreach-RI-OR0001
`)
	t.Setenv("CAMP_ROOT", campRoot)
	return campRoot, ritualDir
}

func TestResolve_WorkflowDocOutranksAncestorLink(t *testing.T) {
	campRoot, _ := newCampWithRootLinkedRitual(t)
	dir := filepath.Join(campRoot, "workflow", "explore", "docs-agent")
	writeF(t, filepath.Join(dir, "WORKFLOW.md"), steppedWorkflowDoc)

	r, err := Resolve(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModeAnonymous {
		t.Fatalf("Mode = %q, want %q (FestivalPath=%q)", r.Mode, ModeAnonymous, r.FestivalPath)
	}
	if r.WorkflowDoc != filepath.Join(dir, "WORKFLOW.md") {
		t.Errorf("WorkflowDoc = %q", r.WorkflowDoc)
	}
}

func TestResolve_TrackedWorkflowOutranksAncestorLink(t *testing.T) {
	campRoot, _ := newCampWithRootLinkedRitual(t)
	dir := filepath.Join(campRoot, "workflow", "explore", "docs-agent")
	writeF(t, filepath.Join(dir, "WORKFLOW.md"), steppedWorkflowDoc)
	writeF(t, filepath.Join(dir, ".workflow", "workflow.yaml"), "workflow_id: wf-docs\n")

	r, err := Resolve(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModeTracked {
		t.Fatalf("Mode = %q, want %q", r.Mode, ModeTracked)
	}
}

func TestResolve_LinkStillAppliesWithoutWorkflowDoc(t *testing.T) {
	campRoot, ritualDir := newCampWithRootLinkedRitual(t)
	dir := filepath.Join(campRoot, "workflow", "explore", "plain")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	r, err := Resolve(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModeFestival || r.FestivalPath != ritualDir {
		t.Fatalf("got Mode=%q FestivalPath=%q, want festival %q", r.Mode, r.FestivalPath, ritualDir)
	}
}

func TestResolve_InsideFestivalOutranksWorkflowDoc(t *testing.T) {
	_, ritualDir := newCampWithRootLinkedRitual(t)
	dir := filepath.Join(ritualDir, "notes")
	writeF(t, filepath.Join(dir, "WORKFLOW.md"), steppedWorkflowDoc)

	r, err := Resolve(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModeFestival || r.FestivalPath != ritualDir {
		t.Fatalf("got Mode=%q FestivalPath=%q, want festival %q", r.Mode, r.FestivalPath, ritualDir)
	}
}

func TestResolve_WorkflowDocOutranksLinkOnCwdItself(t *testing.T) {
	campRoot, _ := newCampWithRootLinkedRitual(t)
	writeF(t, filepath.Join(campRoot, ".campaign", "fest", "navigation.yaml"), `version: 1
links:
  outreach-RI-OR0001:
    path: projects/app
    festival_path: festivals/ritual/outreach-RI-OR0001
`)
	dir := filepath.Join(campRoot, "projects", "app")
	writeF(t, filepath.Join(dir, "WORKFLOW.md"), steppedWorkflowDoc)

	r, err := Resolve(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModeAnonymous {
		t.Fatalf("Mode = %q, want %q", r.Mode, ModeAnonymous)
	}
}

func TestResolve_LinkedFestivalReportsLinked(t *testing.T) {
	campRoot, _ := newCampWithRootLinkedRitual(t)
	dir := filepath.Join(campRoot, "projects", "app")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	r, err := Resolve(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModeFestival || !r.Linked {
		t.Fatalf("got Mode=%q Linked=%v, want a linked festival", r.Mode, r.Linked)
	}
}

func TestResolve_StepLessWorkflowDocDoesNotOutrankLink(t *testing.T) {
	campRoot, ritualDir := newCampWithRootLinkedRitual(t)
	dir := filepath.Join(campRoot, "projects", "app")
	writeF(t, filepath.Join(dir, "WORKFLOW.md"), "# How we work\n\nProse, no steps.\n")

	r, err := Resolve(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModeFestival || r.FestivalPath != ritualDir {
		t.Fatalf("got Mode=%q FestivalPath=%q, want the linked festival", r.Mode, r.FestivalPath)
	}
}

func TestResolve_StepLessWorkflowDocUnlinkedStaysAnonymous(t *testing.T) {
	dir := t.TempDir()
	writeF(t, filepath.Join(dir, "WORKFLOW.md"), "# How we work\n")

	r, err := Resolve(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModeAnonymous {
		t.Fatalf("Mode = %q, want %q", r.Mode, ModeAnonymous)
	}
}
