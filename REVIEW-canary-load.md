# Review: the canary's workload, verdict, run sheet and rehearsal (3m5, yk5)

Branch `yk5-run-sheet` at `63489c9d`. **Early note, pushed first; the full report replaces it.**

## What spoils tonight's rehearsal

**A1, due before the rehearsal: at `63489c9d` every smoke that passes kills the driver.** `tools/lab/canary-loadsteps.sh:220`:

    smoke_down || down=$?
    if [ "$down" != 0 ]; then

`down` is not declared and has no first value, and `canary-window.sh` runs under `set -u`. When `smoke_down` ends well,
nothing sets it: `line 221: down: unbound variable`, status 1, no last line, no `smoke-passed` in the journal. `watch`
then refuses for ever ("this run's smoke did not pass"), and `smoke` is made once. The rehearsal ends with
`RESULT FAIL AT smoke` after about half an hour, and the VMs must go back to their snapshots.
It came with `f1416a2b`, which `yk5-run-sheet` at `63489c9d` holds. The author's own
`test_canary_loadsteps.Smoke.test_the_list_then_watch` is red with it.
**Already cured on `canary-load-steps` at `4171d580`** (`local rc=0 down=0`), but not on `yk5-run-sheet`.
*Correction: the first version of this note said that `4171d580` still had it. That was wrong.*
Due before the rehearsal: merge `canary-load-steps` at `4171d580` or later into `yk5-run-sheet`, and run it from there.
