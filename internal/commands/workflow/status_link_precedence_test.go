package workflow

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const linkPrecedenceWorkflowDoc = `# Explore

## Step 1: ALIGN

**Goal:** prove routing.

**Actions:**
1. Step one.

**Output:** done
`

func writeLinkPrecedenceFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWorkflowStatusWorkflowDocOutranksCampRootRitualLink(t *testing.T) {
	campRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(campRoot, "festivals", ".festival"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeLinkPrecedenceFile(t, filepath.Join(campRoot, "festivals", "ritual", "outreach-RI-OR0001", "fest.yaml"), `version: "1.0"
metadata:
  id: RI-OR0001
  name: outreach
  festival_type: ritual
`)
	writeLinkPrecedenceFile(t, filepath.Join(campRoot, ".campaign", "fest", "navigation.yaml"), `version: 1
links:
  outreach-RI-OR0001:
    path: .
    festival_path: festivals/ritual/outreach-RI-OR0001
`)
	t.Setenv("CAMP_ROOT", campRoot)

	dir := filepath.Join(campRoot, "workflow", "explore", "docs-agent")
	writeLinkPrecedenceFile(t, filepath.Join(dir, "WORKFLOW.md"), linkPrecedenceWorkflowDoc)

	out, err := runStatusInDir(t, dir, true)
	if err != nil {
		t.Fatalf("status in a WORKFLOW.md dir under a camp-root ritual link: %v\n%s", err, out)
	}
	var got workflowStatusJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if got.Mode != "standalone-anonymous" || got.TotalSteps != 1 {
		t.Errorf("want the local anonymous workflow with 1 step, got %+v", got)
	}
}

// setupLinkedProjectWithLocalWorkflow builds a camp whose active festival is
// linked to projects/app, puts a stepped WORKFLOW.md in projects/app, and
// returns the project and festival paths.
func setupLinkedProjectWithLocalWorkflow(t *testing.T) (project, festivalPath string) {
	t.Helper()
	campRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(campRoot, "festivals", ".festival"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(campRoot, "festivals", "active"), 0o755); err != nil {
		t.Fatal(err)
	}
	festivalPath = filepath.Join(campRoot, "festivals", "active", "test-festival")
	if err := os.Rename(setupWorkflowFestival(t), festivalPath); err != nil {
		t.Fatal(err)
	}
	writeLinkPrecedenceFile(t, filepath.Join(campRoot, ".campaign", "fest", "navigation.yaml"), `version: 1
links:
  test-festival:
    path: projects/app
    festival_path: festivals/active/test-festival
`)
	t.Setenv("CAMP_ROOT", campRoot)

	project = filepath.Join(campRoot, "projects", "app")
	writeLinkPrecedenceFile(t, filepath.Join(project, "WORKFLOW.md"), linkPrecedenceWorkflowDoc)
	return project, festivalPath
}

func setPhaseFlag(t *testing.T, phase string) {
	t.Helper()
	prev := phaseFlag
	phaseFlag = phase
	t.Cleanup(func() { phaseFlag = prev })
}

func TestWorkflowStatusExplicitPhaseTargetsLinkedFestival(t *testing.T) {
	project, _ := setupLinkedProjectWithLocalWorkflow(t)
	setPhaseFlag(t, "001_INGEST")

	out, err := runStatusInDir(t, project, true)
	if err != nil {
		t.Fatalf("status --phase from a linked project: %v\n%s", err, out)
	}
	var got workflowStatusJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if got.WorkflowDoc != "" || got.Phase != "001_INGEST" {
		t.Errorf("want festival phase 001_INGEST, got phase=%q workflow_doc=%q", got.Phase, got.WorkflowDoc)
	}
}

func TestWorkflowStatusWithoutPhaseUsesLocalWorkflowUnderLink(t *testing.T) {
	project, _ := setupLinkedProjectWithLocalWorkflow(t)

	out, err := runStatusInDir(t, project, true)
	if err != nil {
		t.Fatalf("status from a linked project: %v\n%s", err, out)
	}
	var got workflowStatusJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if got.Mode != "standalone-anonymous" {
		t.Errorf("want the local workflow, got mode %q", got.Mode)
	}
}

func TestWorkflowAdvanceExplicitPhaseLeavesLocalWorkflowAlone(t *testing.T) {
	project, _ := setupLinkedProjectWithLocalWorkflow(t)
	setPhaseFlag(t, "001_INGEST")
	t.Chdir(project)

	_ = captureStdout(t, func() {
		if err := runAdvance(context.Background()); err != nil {
			t.Fatalf("advance --phase from a linked project: %v", err)
		}
	})
	if _, err := os.Stat(filepath.Join(project, ".workflow")); err == nil {
		t.Fatal("advance --phase bootstrapped the local workflow instead of the festival phase")
	}
}

func TestWorkflowResetRefusesLinkedFestivalWhenCwdHoldsWorkflow(t *testing.T) {
	project, _ := setupLinkedProjectWithLocalWorkflow(t)
	t.Chdir(project)

	err := runReset(context.Background(), true)
	if err == nil || !strings.Contains(err.Error(), "standalone workflow") {
		t.Fatalf("reset should refuse to act on the linked festival, got %v", err)
	}
}

func TestWorkflowResetExplicitPhaseActsOnLinkedFestival(t *testing.T) {
	project, _ := setupLinkedProjectWithLocalWorkflow(t)
	setPhaseFlag(t, "001_INGEST")
	t.Chdir(project)

	_ = captureStdout(t, func() {
		if err := runReset(context.Background(), true); err != nil {
			t.Fatalf("reset --phase from a linked project: %v", err)
		}
	})
}
