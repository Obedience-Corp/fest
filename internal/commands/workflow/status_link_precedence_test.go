package workflow

import (
	"encoding/json"
	"os"
	"path/filepath"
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
