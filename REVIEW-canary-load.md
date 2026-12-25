# Review: the canary's workload, verdict, run sheet and rehearsal (3m5, yk5)

Branch `yk5-run-sheet` at `63489c9d`. **Early note, pushed first; the full report replaces it.**

## Before anybody starts the rehearsal

**B1, due before the rehearsal: with some work directories the rehearsal talks to the REAL f3 and rocky.lan.**
Everything rests on `$W/bin/ssh` being first on PATH (`canary-rehearse.sh`, `environment`). A PATH entry that cannot be
used is passed over in silence, and the user's own `ssh` is next. Planted and seen, with the script's own `make_work`
and `environment` and a harmless `ssh` behind them:

| Case | What the step's `ssh f3` ran |
|---|---|
| `--work` (or TMPDIR) with a colon, such as `run-23:10`: PATH is cut there | the real ssh |
| the work directory on a file system mounted `noexec` (`/var/tmp` on a hardened machine) | the real ssh |
| `BASH_ENV` in the user's environment that sets PATH | the real ssh |
| a plain directory | the stand-in: right |

Nothing notices: the look at the VMs goes another way and passes. The first call is `check`, which reads f3. B4 to B6
are planted in the copy, so on a day when only Rocky runs on f3 nothing but B9 to B13 stands before
`prepare --apply` there, and F3 stops the real Rocky.
**Tonight, without a cure:** no `--work`, `unset TMPDIR BASH_ENV`, and
`findmnt -no OPTIONS -T /var/tmp` must not say `noexec`. The surest: the lab's key is not loaded in the agent.
**The cure:** inside `environment`, on each step, `ssh` with a word of its own must be answered by the stand-in, both from
bash and through `timeout`; else refuse. And `unset BASH_ENV ENV`.
Tests: `canary-review-load-tests`, `tools/lab/test_canary_load_review.py`, `NeverTheRealSsh` (three expected failures).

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
