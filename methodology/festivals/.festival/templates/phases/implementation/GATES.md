---
fest_type: phase_gate
fest_id: [REPLACE: PHASE_ID]-GATE
fest_parent: [REPLACE: PHASE_ID]
---

# Implementation Phase Gate

This gate asks one question about the finished phase. A configured approval judge
answers it; without one, the user does.

## Before you submit any step below

Whether the judge can open your repositories depends on its provider:
CLI-backed judges read the declared working directories themselves, while
judges without tool access see only what this phase wrote down. Writing the
essentials here keeps the gate independent of which judge you drew, and leaves
the festival a durable record after the worktree is gone.

Write the phase's evidence into `output_specs/` before submitting the
step. These are picked up automatically; you do not need to list them:

| File | What belongs in it |
| --- | --- |
| `output_specs/requirements.md` | each required outcome from PHASE_GOAL.md, with the raw command output that verifies it |
| `output_specs/context.md` | where the work landed: commits, PRs, branches, build provenance |
| `output_specs/constraints.md` | each quality standard, with its proof |
| `output_specs/PRESENTATION.md` | the summary, and anything that needs a human decision |

Paste real terminal output, not summaries of it. "All tests pass" is an
assertion; the test run is evidence. A gate that rejects for missing evidence is
usually correct, and the fix is to attach the artifact rather than to re-run the
judge.

Only add an `**Evidence:**` list to a step when you want to name files beyond
these. Every path in such a list must exist and be non-empty or the step blocks
before the judge runs, which is why the conventional files above are left
implicit.

---

## Step 1: PHASE GOAL - Verify the Finished Work

**Question:** Does the finished work meet PHASE_GOAL.md, with every sequence done and the build and tests passing?

**Actions:**
1. Compare each objective and deliverable in PHASE_GOAL.md with the actual result
2. Compare each sequence's result with its SEQUENCE_GOAL.md, and confirm none was skipped
3. Run the project's build, full test suite and linter, and attach the real output
4. Confirm every task is complete, and every review finding is fixed or deferred with a reason
5. Tell the user how to try the result themselves

**Checkpoint class:** artifact_review

**Checkpoint:** APPROVAL REQUIRED - Confirm the finished work meets the phase goal

---

## Gate State Tracking

| Step | Status | Notes |
|------|--------|-------|
| 1. PHASE GOAL | [ ] pending | Goal met, sequences done, build and tests pass |
