//go:build integration
// +build integration

package integration

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	approvalsFestival = "/festivals/active/approvals-mode-test"
	approvalsPhase    = approvalsFestival + "/001_INGEST"
	approvalsRequest  = "/opt/approvals-mode/request.json"
)

// setupApprovalsFestival builds an ingest phase that uses the gate document fest
// ships, whose third step is an operator attestation. An empty mode omits the
// approvals block from that layer.
func setupApprovalsFestival(t *testing.T, container *TestContainer, workspaceMode, festivalMode, judge string) {
	t.Helper()
	setupWorkspace(t, container, "/")
	approvals := func(mode string) string {
		if mode == "" {
			return ""
		}
		return "approvals:\n  mode: " + mode + "\n"
	}
	hooks := ""
	if judge != "" {
		hooks = "hooks:\n  definitions:\n    approval_judge:\n      command: /opt/approvals-mode/" + judge + "\n"
	}
	script := fmt.Sprintf(`
set -eu
rm -rf "%[5]s"
mkdir -p /opt/approvals-mode "%[1]s/output_specs"
rm -f %[2]s
cat > /opt/approvals-mode/approve <<'EOF'
#!/bin/sh
cat > %[2]s
printf '%%s\n' '{"schema_version":"fest.approval.judge/v1","decision":"approve","reason":"stub approve"}'
EOF
cat > /opt/approvals-mode/reject <<'EOF'
#!/bin/sh
cat >/dev/null
printf '%%s\n' '{"schema_version":"fest.approval.judge/v1","decision":"reject","reason":"stub reject"}'
EOF
printf '#!/bin/sh\necho judge exploded >&2\nexit 3\n' > /opt/approvals-mode/crash
chmod 755 /opt/approvals-mode/approve /opt/approvals-mode/reject /opt/approvals-mode/crash
cat > /festivals/.festival/config.yaml <<'EOF'
version: "1.0"
%[3]s%[4]sEOF
cat > "%[5]s/fest.yaml" <<'EOF'
version: "1.0"
metadata:
  id: AM0001
  name: approvals-mode-test
  status_history:
    - status: active
      timestamp: 2026-12-23T00:00:00Z
%[6]sEOF
printf '# Overview\nApprovals mode fixture.\n' > "%[5]s/FESTIVAL_OVERVIEW.md"
printf '# Rules\nFixture only.\n' > "%[5]s/FESTIVAL_RULES.md"
cat > "%[1]s/PHASE_GOAL.md" <<'EOF'
---
fest_type: phase
fest_id: 001_INGEST
fest_phase_type: ingest
---

# Phase Goal
Ingest the request.
EOF
printf '# Requirements\n- due dates\n' > "%[1]s/output_specs/requirements.md"
cat > "%[1]s/GATES.md" <<'EOF'
---
fest_type: phase_gate
fest_id: 001_INGEST-GATE
fest_parent: 001_INGEST
---

# Ingest Phase Gate

## Step 1: COMPLETENESS - Verify All Inputs Processed

**Question:** Were all input specifications processed?

**Checkpoint class:** artifact_review

**Checkpoint:** APPROVAL REQUIRED - Confirm all inputs processed

---

## Step 2: APPROVAL - Verify User Validated Output

**Question:** Did the user validate the structured output?

**Actions:**
1. Confirm the user reviewed and approved the output specifications

**Checkpoint class:** operator_attestation

**Checkpoint:** APPROVAL REQUIRED - Confirm user validated output
EOF
`, approvalsPhase, approvalsRequest, approvals(workspaceMode), hooks, approvalsFestival, approvals(festivalMode))
	_, err := container.runCommand([]string{"sh", "-c", script})
	require.NoError(t, err, "setup approvals festival")
}

func approvalsStatus(t *testing.T, container *TestContainer) string {
	t.Helper()
	out, err := container.RunFestInDir(approvalsPhase, "workflow", "status", "--json")
	require.NoError(t, err, out)
	return out
}

func approvalsLedger(t *testing.T, container *TestContainer) string {
	t.Helper()
	events, err := container.ReadFile(approvalsFestival + "/.fest/progress_events.jsonl")
	require.NoError(t, err)
	return events
}

// driveApprovals runs fest next, as an agent would, until the gate completes or
// attempts run out.
func driveApprovals(t *testing.T, container *TestContainer) string {
	t.Helper()
	status := ""
	for i := 0; i < 10; i++ {
		_, _ = container.RunFestInDir(approvalsPhase, "next")
		for wait := 0; wait < 40; wait++ {
			status = approvalsStatus(t, container)
			if !strings.Contains(status, `"waiting_on_judge": true`) {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		if strings.Contains(status, `"complete": true`) {
			break
		}
	}
	return status
}

func TestApprovalsModeAutoClearsAttestationWithoutAPerson(t *testing.T) {
	container := GetSharedContainer(t)
	setupApprovalsFestival(t, container, "auto", "", "approve")

	status := driveApprovals(t, container)
	require.Contains(t, status, `"complete": true`, status)

	request, err := container.ReadFile(approvalsRequest)
	require.NoError(t, err)
	require.Contains(t, request, `"step_number":2`)
	require.Contains(t, request, "no user review is expected")
	require.Contains(t, request, `"approval_mode":"auto"`)
	require.Contains(t, request, "output_specs/requirements.md")

	events := approvalsLedger(t, container)
	require.NotContains(t, events, `"decision_actor":"user"`)
	require.Equal(t, 2, strings.Count(events, `"event":"wf_step_done"`), events)
	require.Equal(t, 2, strings.Count(events, `"approval_mode":"auto","approval_mode_source":".festival/config.yaml"`), events)
}

func TestApprovalsModeFestivalOverridesWorkspace(t *testing.T) {
	container := GetSharedContainer(t)

	setupApprovalsFestival(t, container, "auto", "human", "approve")
	out, _ := container.RunFestInDir(approvalsPhase, "next")
	require.NotContains(t, out, "Judge launched", out)
	status := approvalsStatus(t, container)
	require.Contains(t, status, `"current_step": 1`, status)
	require.Contains(t, status, `"approval_mode": "human"`, status)
	require.Contains(t, status, `"approval_mode_source": "fest.yaml"`, status)
	out, err := container.RunFestInDir(approvalsPhase, "workflow", "approve")
	require.Error(t, err, "human mode needs a terminal: %s", out)
	out, err = container.RunFestInDir(approvalsPhase, "workflow", "judge", "--wait")
	require.Error(t, err, "human mode must refuse the judge: %s", out)

	setupApprovalsFestival(t, container, "human", "auto", "approve")
	status = driveApprovals(t, container)
	require.Contains(t, status, `"complete": true`, status)
}

func TestApprovalsModeUnsetStillStopsAtAttestation(t *testing.T) {
	container := GetSharedContainer(t)
	setupApprovalsFestival(t, container, "", "", "approve")

	status := driveApprovals(t, container)
	require.Contains(t, status, `"current_step": 2`, status)
	require.NotContains(t, status, `"complete": true`, status)
}

func TestApprovalsModeAutoStillStopsWithoutAnApproval(t *testing.T) {
	container := GetSharedContainer(t)

	for _, tt := range []struct{ judge, want string }{
		{"reject", "stub reject"},
		{"crash", "judge exploded"},
	} {
		setupApprovalsFestival(t, container, "auto", "", tt.judge)
		status := driveApprovals(t, container)
		require.Contains(t, status, `"current_step": 1`, status)
		require.Contains(t, status, tt.want, status)
		out, err := container.RunFestInDir(approvalsPhase, "workflow", "approve")
		require.Error(t, err, "%s: non-interactive approve must be refused: %s", tt.judge, out)
	}

	setupApprovalsFestival(t, container, "auto", "", "")
	out, _ := container.RunFestInDir(approvalsPhase, "next")
	require.Contains(t, out, "no approval judge is configured", out)
	require.Contains(t, approvalsStatus(t, container), `"current_step": 1`)
}

func TestApprovalsModeUnknownValueIsAnError(t *testing.T) {
	container := GetSharedContainer(t)
	setupApprovalsFestival(t, container, "auto", "yolo", "approve")

	out, err := container.RunFestInDir(approvalsPhase, "next")
	require.Error(t, err, out)
	require.Contains(t, out, "approvals.mode in fest.yaml")
	require.NotContains(t, out, "Judge launched", out)
	require.Contains(t, approvalsStatus(t, container), `"approval_mode_error"`)
}
