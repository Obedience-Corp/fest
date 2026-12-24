---
fest_type: phase_gate
fest_id: [REPLACE: PHASE_ID]-GATE
fest_parent: [REPLACE: PHASE_ID]
---

# Ingest Phase Gate

The user already approved the output specs in the workflow's PRESENT step, so this
gate does not ask again. It is a final check for the agent.

---

## Step 1: COMPLETENESS - Verify Nothing Was Missed

**Question:** Do the approved specs cover every input?

**Actions:**
1. Confirm every file in `input_specs/` was read completely
2. Confirm the user's corrections from PRESENT are in `output_specs/`
3. If either is false, fix the specs. If the fix changes what the user approved, show them the change before continuing

**Checkpoint:** None - the phase ends when these checks hold

---

## Gate State Tracking

| Step | Status | Notes |
|------|--------|-------|
| 1. COMPLETENESS | [ ] pending | Inputs covered, corrections applied |
