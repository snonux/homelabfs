# Review of the canary's planned failures (task wk5, CN8)

> **What:** three reviews of wk5, each with its verdict. Part 1: `wk5-failures` at 85ea4fe8. Part 2: `wk5-cures` at
> 29818bdd, with `f3-carries-r2`. Part 3: `wk5-vms` at 586a4177.
> **When:** before the merge, the rehearsal or the canary of F1 to F3. The later part is the newer word.
> **Sections:** part 1: verdict, findings, a VM that is not ours, the six places, what was run; part 2: verdict, W2 and r2,
> a stop with no start after it, the other findings, what was run; part 3: verdict, the questions, findings, what was run.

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

# Part 2: the cures, and f3 with a production VM (wk5-cures at 29818bdd)

> **What:** the second look, at W1 to W8 and D1 and at the first half of W2 (`f3-carries-r2`, e663d5a1).
> **When:** before the merge of `wk5-cures`, and before any lab step on f3.
> **Sections:** verdict; W2 and r2; the stop with no start after it; the other findings; what was run.

Tests: `tools/lab/test_wk5_review_2.py` on `wk5-review-2-tests`. No host was contacted, no product code was changed.

## Verdict

**PASS with conditions.** W1 to W8 hold: the 28 tests of part 1 pass. No action of `tools/lab` can stop or cut a VM that
is not ours. The new checks on f3 are right for every VM that `vm list` shows as not `Stopped`. They are blind to a VM that
is about to start, and r2 is one that starts by itself.

| # | Condition | Due |
|---|---|---|
| X1 | No start beside a VM that is starting, or that is stopped but starts by itself | **merge** |
| X2 | No start of Rocky or of the lab beside a vmm context that is not ours | **merge** |
| X7 | A word for stopping Rocky with no start after it | **merge** |
| X8 | `AGENTS.md`: the rule for f3 and r2 stands in the list of the hard rules | **merge** |
| X3 | A dead replication target does not lock Rocky out | before a lab step on f3 |
| X4 | `start-lab` and `start-guest0` fail closed as `start-rocky` does | before a lab step on f3 |
| X5 | A `Locked` Rocky is named, with status 1 | before a lab step on f3 |
| X9 | Part 7: a restart of f3 also ends Rocky | canary |
| X6 | A clock set forward gives no `ok: false` | canary |

The four for the merge are small. Until then AGENTS.md ("no lab step on f3") is what protects r2, not the tool.

## W2 and r2

**What holds.** Beside r2, nothing starts for `Running`, `Bootloader`, `Locked` with any host, an unknown or empty word, other
spelling, or a row cut short at any place. The same for VMs named `Rocky`, `rocky2`, `hfs-test3`, `freebsd2` and others like
ours, and for two rows of `rocky`. For `start-rocky` an empty answer refuses, and so does a failure of any single reading of
`vm list`. A start of r2 between the first and the last look is seen. The 13 GiB hold to the page, and what `sysctl` or
`swapinfo` does not say is no zero. Half a text touches no VM. No bashism: dash runs it, shellcheck as `sh` says nothing. It did
not run under FreeBSD's own `sh` here.

**X1. A VM that is about to start reads as `Stopped`.** Two cases, both tested, and in both Rocky was started:
- *It is starting.* This repository says it itself (`docs/spec/Fence-store.md`, step 3): after `vm start`, `vm list` says
  `Stopped` until the loader runs. Only a process shows it (`vm start r2`, `vm _run r2`). `start-lab` and `start-guest0` start
  as well. The memory is still free then, so the memory rule does not help.
- *It starts by itself, later.* f3 has just booted, or r2's owner stopped it for a moment: `Stopped`, `AUTO Yes`, all memory
  free. Rocky takes 12 GiB, then r2 starts beside it or cannot start. A cut-off run's own command (`BACK`) does this too.
  The author's test `test_a_vm_that_is_stopped_hinders_nothing` has this very row, and expects the start.

Cure: refuse when a VM that is not the lab's has `Yes` under AUTO, whatever its state; and read the processes as
`refuse_zq3_launch` does, for `vm start`, `vm _run` and `bhyve:` of another name. The first is the rule D80 already has for
F3, brought to f3. It keeps Rocky down as long as r2 lives there, which is what AGENTS.md says anyway.
A gap of milliseconds between the last look and `vm start rocky` stays. Nothing in this tool can close it.

**X2. A VM without a row.** `vm list` shows what its datastores hold. A bhyve started by hand, or one whose configuration was
moved, has only a context in `/dev/vmm`. `start-guest0` asks for it and refuses; `start-rocky` and `start-lab` do not.

**X3. Locked out by a replication that is dead.** Every driver waits for `repl_idle` before it stops or starts Rocky. With f2
out, a push job that still runs ends each try with `planning-error`. The pattern `planning` matches that, so the driver waits
600 s and refuses, each time. A run that owes Rocky's start cannot give it back; `vms.sh` typed by hand still can. Whether
the job still runs on f3 I do not know. The same order makes a dry run of F3 wait 600 s before it says that r2 is there.

**X4. Three smaller holes**, each covered by the memory rule as long as r2 really holds its 12 GiB:
- In `vm list | awk ... ||` a failing `vm list` gives no row, and that passes as "no other VM" (`start-lab`, `start-guest0`).
- `start-lab` looks once and then starts three guests. r2 came up after the first; the second and third were started.
- The first line is skipped unread. If the header is missing, that line is a VM (all three actions).

**X5. `Locked` after a crash of f3.** With Rocky `Locked (f3)`, `start-rocky` starts nothing, says nothing and ends with 0. A
lab guest that is `Locked` refuses Rocky with "once that is over", but a stale lock is never over by itself: a person clears it.

**Can Rocky be locked out for good?** Not by a note: no refusal leaves one. By a state, yes: r2 (wanted), swap that f3 keeps
(the text says what to do), a stale lock (X5), the dead replication (X3).
**Can it start below the memory rule?** No.

**Who else touches a VM on f3?** Besides `vms.sh` only `guest-vm-host.sh` (starts `hfs-test1`, with its own admission, contexts
included; stops `hfs-test0` or `1`) and `power-cut-host.sh` (cuts `hfs-test0`, proved by PID, start and program). The names are
fixed. `guest-vm-host.sh` has the pipe of X4 and the blindness of X1. A test holds this list, so a new place shows.
Not covered by any tool: `vm start` typed by hand. Three older documents still print it: `docs/PoC-runbook.md:79`,
`docs/lab/NFS7-window-plan.md:571` and `docs/lab/Fence-store.md:349`.

**X8. The documents.** `AGENTS.md`, `Lab-operations.md` and `Lab-replication.md` say the right thing at the top. But AGENTS.md
also says that agents open "disruptive lab VM windows" without asking, and that this approval does not lift the rules in its
list. Neither "no lab step on f3" nor "never stop `r2`" is in that list. Put both there.
`Lab-operations.md` says that `vms.sh` "starts nothing beside a VM that is not `Stopped`": true for the word of `vm list` only (X1).

## X7: a stop with no start after it

**Yes, and with the merge.** The refusal of `stop-rocky` was my own demand in part 1. It is right for F3, where a start must
follow. It is wrong when Rocky and r2 run side by side or f3 swaps: then a clean stop is the help. Before this branch
`stop-rocky` would have done it, so the merge takes the way away. A person under pressure would then type `vm` commands by
hand, and there `poweroff` is one word away.

What it must be:
1. The same `stop_vm rocky`: one clean `vm stop`, 120 s, never a kill, no second way.
2. No question about other VMs, swap or memory, and it also tries when `vm list` gives no answer about others.
3. It says before the stop that Rocky then stays down, and that `start-rocky` judges by its own rules later. It is no lock, so
   I would not call it "for good"; `stop-rocky-stay-down` says it better. The name is the author's choice.
4. It says to look at `pin-check` first, but does not refuse: with a pinned mount the clean shutdown may not end in 120 s.
   Then it reports that and forces nothing.
5. No driver uses it; a static test holds that. A run that is under way must not take this stop for its own: today a driver
   treats a Rocky that somebody else stopped as "left as it is", which is right.
6. AGENTS.md names it as the one exception to "no Rocky step on f3", for the case that r2 suffers.

## The other findings

| # | Holds | Remark |
|---|---|---|
| W1 | yes | Between the time and the signal lies one more proof, seconds at most on a slow f3; the read after the kill covers it. That read also stops F1 when a good round begins before it: "not known", the safe side (D81). If the rehearsal shows it often, compare the round's time with the kill's |
| W3 | yes | With status 4 and `ok: false` together the last line still says NOT KNOWN; the record decides |
| W4 | yes | |
| W5 | yes | |
| W6 | yes | X6 is its mirror |
| W7 | yes | The guard held up before the cut, the time over when it sees the turn, a turn without an owner: the link was up each time and no cut was left over |
| W8 | yes | The workload's real command line is not counted, a running `check` is |
| D1 | in part | X9 |

**X6.** f3's clock goes 130 s forward during F1. "Writes went on after 131 s" sets `FAILED_BY`, and then `clocks_same` is not
asked any more: `ok: false`. The table of part 7 says "none" for a clock that was set. The evaluator mostly catches it, because
the record then ends outside the journal's step.

**X9.** The new row "f3 restarts after the cut" says that Rocky "runs, its mount waits". Rocky is a VM on f3: it goes down with
it. It no longer starts by itself, may read `Locked` (X5), and the journal shows no debt, so `BACK` is refused. The row was
missing in my part 1 too. It holds for every point of F1 to F3, not only for the cut, and needs the way back by name.

`canary-fail.sh` changed, so its run on FreeBSD (`canary-fail-vm.sh`) is due once more before the rehearsal; part 7 says so.

## What was run

- `test_wk5_review_2.py`: 25 tests, 15 pass, 10 are open findings (`HFS_SHOW=1` shows each reason). On ext4 as root, and on
  btrfs as uid 65534 with PIDs over 1,500,000 and bash in place of dash: the same result for each.
- `test_wk5_review_1.py` as the author changed it: all pass. The changes keep what each test wants.
- The quick set at 834047dd6: `RESULT PASS`, 0 skipped. No full suite.
- Not shown: `vm list` of the real vm-bhyve while a UEFI guest starts. That it says `Stopped` is this repository's own record for
  the lab's guests; how long it lasts for r2 is not known.

# Part 3: vms.sh with one look at every other VM (wk5-vms at 586a4177)

Tests: `tools/lab/test_wk5_review_3.py` on `wk5-review-3-tests`. No host was contacted, no product code was changed.
X3, X6 and X9 are on another branch and were not looked at.

## Verdict

**BLOCK, for one line (Y1).** X1, X2, X4, X5, X7 and X8 are cured in `vms.sh` and the documents. But on the real f3
`stop-rocky` would refuse every time, and F3 with it. It fails to the safe side: nothing harms r2. With Y1 cured and its two
tests turned round this is a PASS; no further look is needed for it.

| # | Finding | Due |
|---|---|---|
| Y1 | bhyve's own helper processes count as VMs: a running Rocky cannot be stopped | **merge** |
| Y5 | `stop-rocky-stay-down` says "stays down" of a Rocky that is just starting | before Rocky next runs on f3 |
| Y2 | `guest-vm-host.sh start-second` does not have the new look | before a lab step on f3 |
| Y3 | After the last look comes one more `vm list`, in `start-guest0` more than that | before a lab step on f3 |
| Y4 | Four ways to start a VM that the process look does not know | before a lab step on f3; `-name=` before the guard is on |

## The questions

**Can something still start beside another VM?** Yes, in these cases:
- For longer than milliseconds (Y3). `stopped rocky` and `stopped hfs-testN` after the last look are a whole `vm list` each,
  and what it says about others is thrown away. In `start-guest0` swap, configuration and memory are read after the look too.
- `hfs-test1` by `guest-vm-host.sh` (Y2).
- Beside a start in one of the forms of Y4, as long as no context shows it.

r2 itself has `Yes` under AUTO, so `vms.sh` refuses beside it in any state. Y3 and Y4 concern VMs without AUTO.

**Can the process look refuse for a word that is no VM?** Yes, for one that is always there when Rocky runs: Y1. Nothing else
that I could think of: zrepl and its `zfs send`, `zfs:` titles, tmux (also a session named `vm` or `bhyve`), vi, less and tail on
vm-bhyve's files and logs, `cu` and `vm console`, `man vm`, `daemon`, Garage, a shell with our own command line. A command
such as `sh -c "vm start rocky; vm list"` or `grep bhyve: FILE` does refuse, while it runs. The refusal names the PID, and it is
over when that process is. So a stopped Rocky is not locked out for good by a word.

**The awk of FreeBSD.** All programs ran under the one-true-awk (Debian's `original-awk`, version 20231127), mawk and gawk
with the same results: `index`, `sub` with the regex, `$(i+1)` beyond NF (empty, and no field is made), a name with `%s`, a line of
200 KB. Which version f3 has I do not know.

## Findings

**Y1.** Beside `bhyve: rocky (bhyve)` f3 shows `bhyve: system.pwd (bhyve)` and `bhyve: system.grp (bhyve)`. That is in
`tools/lab/testdata/canary-check-real.txt` of 2026-12-25, and in many records of a running Rocky since 13 November. They are bhyve's Casper helpers. `internal/vmproc` knows them and leaves out `system.*`, `zygote` and `casper`.
`find_beside` takes them for two VMs. So:
- `stop-rocky` refuses whenever Rocky runs. F3 never gets past it, nor do the other drivers that stop Rocky.
- `start-rocky` with Rocky up ends with an error, not with "nothing to do".
- `stop-rocky-stay-down` does not ask and works.

Cure: leave out the names of `helperName` in `internal/vmproc/vmproc.go` after `bhyve:`. I tried it on a scratch copy: both
tests pass, and r2 with helpers of its own still refuses. A VM of such a name would still show in `vm list` and `/dev/vmm`.
The author's tests did not find it because their played Rocky has no helpers; the rig should take its lines from the recording.

**Y2.** `admit_second` reads the inventory and the contexts, but neither AUTO nor the processes, and its `vm list | awk` passes when
`vm list` fails. It admitted `hfs-test1` beside a stopped r2 with AUTO, and beside `vm _run r2`. Part 2 named this.

**Y3.** Take Rocky's or the guest's own state from `$inventory` of the last look, and make that look the last thing before the
start, in `start-guest0` too. Then only `ls`, `ps` and awk lie between.

**Y4.** Not known: `hfs-fence launch -name=N` and `--name N` (Go takes both; the scripts write `-name N`), `vm install`, and options
of vm-bhyve before the verb (`vm -tf _run r2`). I did not see the last form on f3; vm-bhyve's source was not at hand.

**Y5.** While `vm start rocky` works, `vm list` says `Stopped`. The stop then does nothing, says that Rocky stays down, and ends
with 0; Rocky comes up. This is X1 seen from the other side, and the word is for just the moment when Rocky harms r2. Look
for `vm start` and `vm _run` of rocky, and for its context: then say "Rocky is starting, give the command again", status 1.
And "is shut down cleanly" is printed before the attempt; "is being shut down" would be true.

**Remarks**, no condition:
- `rocky_is_up` says of `Locked` that a person clears it. The attempt n8 saw `Locked (this host)` on a guest that was just starting.
  The text should say to look for a process of Rocky first, or somebody removes a live lock.
- `start-lab` and `start-guest0` still take a `swapinfo` that fails for swap 0. Their memory rule stays.
- AGENTS.md wants Paul's word for the stop with no start. That is stricter than my X7, and right.

**A fault of my own.** `test_r2_starts_between_the_first_look_and_the_last` in part 2 kept the changed inventory from one step to
the next. So it never tested the last reading, and I wrote that such a start is seen. It is seen at every reading but the last (Y3).

## What was run

- `test_wk5_review_3.py`: 17 tests, 9 pass, 8 are open findings (`HFS_SHOW=1` shows each reason). Under dash, busybox and bash, each with three awks. The same as uid 65534 with PIDs over
  1,500,000. Not run on btrfs this time.
- The quick set at be13a2440: `RESULT PASS`, 0 skipped. No full suite.
- Not shown: FreeBSD's own `sh`, and how long `vm list` takes on f3.
