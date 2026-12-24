---
fest_type: phase_gate
fest_id: [REPLACE: PHASE_ID]-GATE
fest_parent: [REPLACE: PHASE_ID]
---

# Planning Phase Gate

The user already approved the plan in the workflow's PRESENT step, so this gate does
not ask again. It is a final check for the agent.

---

## Step 1: STRUCTURE - Verify Festival Integrity

**Question:** Does the scaffolded festival match the approved plan, and is it valid?

**Actions:**
1. Run `fest validate` and confirm it passes
2. Verify no `[REPLACE: ...]` markers remain in any document
3. Compare the scaffolded phases, sequences and tasks with `plan/IMPLEMENTATION_PLAN.md`
4. If the structure differs from the approved plan, fix it, or show the user the change before continuing

**Checkpoint:** None - the phase ends when these checks hold

---

## Gate State Tracking

| Step | Status | Notes |
|------|--------|-------|
| 1. STRUCTURE | [ ] pending | Valid, and matches the approved plan |
