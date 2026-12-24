---
fest_type: phase_gate
fest_id: [REPLACE: PHASE_ID]-GATE
fest_parent: [REPLACE: PHASE_ID]
---

# Research Phase Gate

The findings were already approved in the workflow's PRESENT step, so this gate does
not ask again. It is a final check for the agent.

---

## Step 1: FINDINGS - Verify Findings Are Usable

**Question:** Are the approved findings documented well enough for the next phase?

**Actions:**
1. Re-read PHASE_GOAL.md and confirm each research question has an answer or a stated gap
2. Confirm findings cite their sources
3. Confirm the conclusions say what the next phase should do
4. If a fix changes the approved findings, show the user the change before continuing

**Checkpoint:** None - the phase ends when these checks hold

---

## Gate State Tracking

| Step | Status | Notes |
|------|--------|-------|
| 1. FINDINGS | [ ] pending | Documented, sourced and usable |
