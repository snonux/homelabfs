# Review of the canary's planned failures (task wk5, CN8)

Reviewed: `wk5-failures` at 85ea4fe8. Tests: `tools/lab/test_wk5_review_1.py` on `wk5-review-1-tests`. No host was
contacted and no product code was changed.

## Verdict

**PASS with conditions.** F1 and F2 touch only the run's own daemon and link in every order that was tried. The two weak
places are the start of Rocky, which can happen beside a VM of others or below 13 GiB, and records that say "survived"
when it was not shown.

| # | Condition | Due |
|---|---|---|
| W2 | Rocky's stop and start refuse on f3 itself, in the same call, beside any other VM or without room; nothing is waited for between the reading and the start | **merge** |
| W1 | The kill's time limit is read right before the signal; F1 counts only a round that began after the kill | rehearsal |
| W3 | A known failure gets its `ok: false` also when a later read is unknown | rehearsal |
| W5 | F2 does not pass when a round was acknowledged while the link was down | rehearsal |
| W8 | `cleanup` asks for running calls before it unmounts | rehearsal |
| W4 | A lost read, a dead guard and f3's slow memory give no `ok: false` | canary |
| W6 | The clocks are compared again after the failure | canary |
| W7 | A cut that was held up cannot outlive its guard | canary |
| D1 | Three rows are missing in part 7 (below) | canary |

W2 is due at the merge because f3 now carries a production VM, and because part 7 already promises what the code does not
keep: "No way back starts Rocky beside a guest or below 13 GiB". The rest can wait for the pair of local VMs.

## The findings

**W2. Rocky is started by an old reading.** `admitted` (`canary-failsteps.sh:429`) reads the VMs, the swap and the
memory, and *then* calls `repl_idle`, which waits up to 600 s for the replication. Then Rocky is started. In the tests
the memory fell under 13 GiB, or another VM started, during that wait: `start-rocky` was called each time. The last guard,
`vms.sh start-rocky` on f3, asks only for `hfs-test0` to `2`: not for any other VM, not for swap, not for memory. Its
real text, on a played `vm`, starts Rocky beside a running VM of others. `rocky_may_stop` has the same order for who
is logged in: somebody who logs in during the wait does not stop Rocky's stop.
Cure: `repl_idle` first and the reading last; and the whole admission inside the text that runs on f3, right before
`vm start`. That also covers a call that ssh delivers late. `nfs7-window.sh` `rocky_start` has the same order (older code,
not part of this change).

**W1. A late kill, and a round from before it.** Two ways around the 15 s before the round:
- `sh -s` runs the line with the time as soon as that line is there. When ssh stalls after it, the rest, and the kill,
  come later. The driver's 180 s are the bound. (Half a text kills nothing: six cuts tried.)
- The time is read before `lock`. The wait for the volume's lock is up to 230 s in the joined tool.

In both, the daemon was killed after `NOT_AFTER`. Then a round can end between `F1-began` and the kill. `resumed` takes it
for the first round after the failure. In the test no round ever ended after the kill, and the driver said
`RESULT PASS fail F1` and wrote `ok: true`. `canary-fail.sh` is not affected: its `main` is the last line, and it has no lock.
Cure: read the time inside `kill9`, after the lock and next to the last proof; take `rounds` as F3 does, from the newest
INTENT after the kill.

**W3. A known failure is lost.** `failure_made` writes no record for status 4, also when `FAILED_BY` is set. In the test the
daemon ended with 0 instead of 137, then the check stayed `unknown`: no record, so the evaluator says `INCONCLUSIVE`
instead of `FAIL`. The same path loses "the daemon restarted" in F2 and "writes resumed after more than 120 s".

**W4. `ok: false` for what is not HomelabFS's fault**, against D79:
- ssh loses the read of Rocky's superblocks (`:470`): "still holds the export", `ok: false`. `pin-check` one line above
  does it right.
- f3 needs long for its 13 GiB, but less than `ADMIT_S`. All survives, F3 takes over 1,800 s, `ok: false`. The evaluator
  itself calls that a gap, not a failure.
- The guard is killed: the driver sets the link up, and the record says that F2 was not survived (read from the code).

**W5. F2 can pass without having cut anything.** A round was acknowledged while the link was down, so the traffic did not
use it. `body_F2` moves `UP_AT` back to that round, notes `writes_resumed_seconds` 0, and passes. A second or two are
rounding; more means that the cut had no effect, which is "not known".

**W6. A clock that steps back shortens the record.** f3's clock went back during F1. Writes went on after more than the
limit; the record said 2 s, and F1 passed. The clocks are compared before the failure only. A step forward is caught:
the record then lies outside the journal's step. A step of Rocky's clock can only move `ended` up to the driver's read.

**W7. A cut that is held up.** Order: `cut` takes the turn, then stands still before `ifconfig down` for more than 90 s (f3
had 93 % of its swap in use). The guard waits 60 s, reads UP, looks 30 s more and ends. Then the link goes down with no
guard. The driver sets it up, if it lives; otherwise only `cleanup` does. Only the run's own link is concerned.
Cure: let the guard do both, down and up, in one process; `cut` only asks for it. Or read the time and the guard again
directly before `ifconfig down`.

**W8. `cleanup` changes things before it asks who still runs.** `undo_client` stops the workload, unmounts and ends the
namespace; `nothing_runs` comes after it. With a lost `mount` call still running on Rocky, `cleanup` ended the holder
beside it, and then said "nothing was changed". If that mount completes later, it goes away with its last process
and not by a normal unmount. The question must not count the workload itself.

**D1. Missing in part 7's table:** the guard *and* the driver dead after the cut (link down until `cleanup`; tested, it does
set it up); a restart of f3 after the cut (jail and pair are gone, nothing stays down); another VM started while Rocky is
down (next section).

## A VM that is not ours on f3

What F3 must refuse, and whether it does at 85ea4fe8:

| Moment | Must | Does |
|---|---|---|
| Before F3 begins | refuse, nothing touched | yes, tested: "only Rocky runs on f3" |
| Right before Rocky's stop | refuse; Rocky runs on | the driver yes; `vms.sh stop-rocky` itself no (W2) |
| It starts while Rocky is down | not start Rocky; leave that VM alone | yes, tested. **But Rocky then stays down**, and `BACK` refuses too, until a person stops that VM |
| Between the admission and the start, or a late call | refuse | **no** (W2) |

So a VM that is only *stopped* is a danger too: if it starts by itself or by another person while Rocky is down, Rocky has
no way back by this tool. That is the right side to fail on, but it must be decided before Rocky is stopped. My
recommendation: **no F3 on f3 as long as a VM that is not ours is configured there, running or stopped.** Besides, a
running VM and Rocky's 13 GiB hardly fit into about 16 GiB, so the memory rule will mostly refuse as well.
With that VM running, B9 already refuses `prepare`, so no canary begins on f3 at all. F1 and F2 do not ask for other
VMs. They need not: the kill has its proof and the link its three readings. If B9 is ever relaxed for this VM, F3's
rule must not be relaxed with it.

## The six places

1. **F2's link.** No other interface: the name is a constant, and jail path, jail journal and bridge are read before each
   change. Four cuts at once: one wins. A cut after the guard's end is refused. A second `arm` beside a live guard is refused.
   Guard killed: the driver sets the link up. Guard and driver killed: `cleanup` does. Lost ssh changes nothing. Left: W7.
   Not closed, and harmless under the lab's one lock: another run's jail between the three readings and `ifconfig`.
2. **F3.** Never forced: `vms.sh` only asks for a stop. With a pin, or an unmount that hangs, Rocky is not stopped. A way
   back exists from every point, `BACK`; it waits 300 s for a late stop and never starts Rocky twice. Left: W2. Note: swap
   must be 0 with Rocky down too. One page left in swap keeps Rocky down until a person empties it; the text should say so.
3. **`cleanup`.** Not for ever: each call has the driver's limit. An unmount that hung ended it with 4, and holder, daemon
   and directory stayed. With a dead holder and a mount still there, `pin-check` stopped it and nothing was removed.
   Left: W8. A workload without any `Fn` in the journal ends as PINNED; the later workload steps must bring their own undo.
4. **Records.** Losses: W3, W1, W5, W6. False failures: W4. The evaluator's 5 s excuse nothing more: a second new daemon in
   F1 or F3, or any in F2, is still a `FAIL` (read from the code).
5. **Late calls.** `began` and `cut` are safe. The kill is not (W1), nor Rocky's start (W2). A late `up`, `disarm`, `record` or
   second `arm` does no harm.
6. **`kill9`.** It is the run's own daemon: volume `canary`, PID from the current lifetime, proved by jail, user, command
   line and start time, twice, the second time right before the signal. The driver does not compare the killed PID with the
   one it read before; nothing else starts a daemon in between, so this is a remark only.

## What was run

- 27 tests of this review: 11 pass, 16 are open findings (expected failures; `HFS_SHOW=1` shows each reason). Run on ext4 as
  root, and on btrfs as uid 65534 with PIDs over 1,500,000 and bash in place of dash: the same result for each test.
- The quick set at cf90fc73e: `RESULT PASS`, 94 s, 0 skipped. No full suite.
- shellcheck 0.11.0 on the four new shell files: only the notes SC2015 and SC2034.
- Not by me: `canary-fail-vm.sh` on a real FreeBSD 15.1 with `canary-fail.sh` of 85ea4fe8, reported by the operator: PASS, 18
  of 18, the link back after 61 s by the guard alone. Its setup needed one correction (`ifconfig` `addm` and `inet` in
  two calls), which the author takes over.
- Not shown by anyone yet: Rocky's NFS client after a real cut, `systemd-run` under SELinux, `vms.sh stop-rocky` within 120 s,
  a second `prep-net` after a boot. These are for the rehearsal.
