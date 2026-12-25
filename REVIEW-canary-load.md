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

**B2, due before the 24 hours: no step at all is `RESULT ALL STEPS PASS`, status 0.** `all_steps` reads its list from
`< <(sheet steps)`, whose status nobody reads. A head line in Canary-run.md that `canary_sheet.py` refuses, or an empty
sheet, gives an empty list; the loop ends at once and `finish` says PASS. Planted, seen. An honest rehearsal always ends with
`PASS WITH SKIPS`, status 4: **tonight believe only that line, and `verdict PASS` in `steps.tsv`.** The cure: read the list first, stop
if that fails or is empty, and let no run without `verdict` among its steps end as a pass. Also: the list and the helpers
come from the live checkout, not from the run's copy, so do not change branches there during a run.
Tests: `NothingDoneIsNoPass`, two expected failures.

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
**Cured on `yk5-run-sheet` since `4a38de64`** (`local rc=0 down=0`); an older head must not be used.
*Correction: the first version of this note said that `4171d580` still had it. That was wrong.*

**A2, due before the rehearsal: install `socat` on the Rocky VM.** `prep-net` proves its own filter with `socat`
(`nfs7-rocky.sh`, `prep_net_verify`): a probe that cannot run counts as "the drop counter did not rise", and `prepare`
fails. Rocky's cloud image has no `socat`, and Canary-rehearsal.md does not name it: neither under "Installed" nor in its `dnf`
line. No look before the start reads it. Tonight: `dnf install nfs-utils nftables socat`, before the snapshot. **Seen in a real run** on a FreeBSD 15.1 and a Rocky 9.9 VM set up as the page says: `prepare` stops at `net` after 9 minutes with
`timeout: failed to run command 'socat'` and `FAIL the out drop counter did not rise (0 -> 0)`. All before it passes there.

**A3, due before the rehearsal: on fresh VMs the good `cleanup` is never a PASS.** The tools make `/var/tmp/hfs-nfs7-keep` on both
hosts and never remove it (it is the parent of every run's folder). `cleanup` compares both hosts with `before`, where it was
not there: `f3: > hfs-nfs7-keep`, `rocky: > hfs-nfs7-keep`, then `RESULT STOP cleanup: the hosts are not as before prepare`, status 1, and
again so each time. **Seen in the real VMs.** So a rehearsal that goes well for two hours ends with `RESULT FAIL AT cleanup`, and
so would the 24 hours. The played hosts of the tests have the folder already.
*Correction: the first version of this point said to make the folder before the snapshots. That is wrong: `canary-rehearse.sh`
itself refuses such VMs ("something of an earlier rehearsal is left").* So its look forbids what its good end needs, and a cure
is due. Tonight without one: start the script, and as soon as it says `run canary-... in ...`, before its step `state`, in a
second terminal, with the logins of the hosts file: `doas mkdir -m 700 /var/tmp/hfs-nfs7-keep` on the FreeBSD VM and `mkdir -m 700 /var/tmp/hfs-nfs7-keep` on Rocky.
A run that does so is on its way here. The cure: the state leaves this one empty parent out, or `prepare` makes it before it reads `before`;
and the look passes over it when it is empty.
