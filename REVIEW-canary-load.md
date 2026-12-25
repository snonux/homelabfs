# Review: the canary's workload, verdict, run sheet and rehearsal (3m5, yk5)

Branch `yk5-run-sheet` at `63489c9d`. **Early note, pushed first; the full report replaces it.**

## What spoils tonight's rehearsal

**A1, BLOCK: every smoke that passes kills the driver.** `tools/lab/canary-loadsteps.sh:220`:

    smoke_down || down=$?
    if [ "$down" != 0 ]; then

`down` is not declared and has no first value, and `canary-window.sh` runs under `set -u`. When `smoke_down` ends well,
nothing sets it: `line 221: down: unbound variable`, status 1, no last line, no `smoke-passed` in the journal. `watch`
then refuses for ever ("this run's smoke did not pass"), and `smoke` is made once. The rehearsal ends with
`RESULT FAIL AT smoke` after about half an hour, and the VMs must go back to their snapshots.
It came with `f1416a2b` and is still there at `4171d580`. The author's own `test_canary_loadsteps.Smoke.test_the_list_then_watch`
is red with it, and `test_canary_whole` must be too.
Cure: `local rc=0 down=0` in `canary_smoke`.
