# Review of the trim window r6 (rc5, `4501d669`)

> **What:** independent review of the evidence `docs/lab/results/20261225-power-cut-r6` and of section 9 of
> `docs/lab/Power-cut-trim-window.md`. **When:** before that branch is merged, and before the key `trim` is set
> on a disposable canary volume. **Sections:** verdict and conditions; findings; the 12 rounds; section 9, number
> by number; what the result allows and what still stands.

## Verdict: PASS with conditions

The window passed by its own rules. In 12 real cuts nothing acknowledged is missing, and every case has its samples.
**The key stays off:** the list at the end has five open points.

| | Condition | Due |
|---|---|---|
| C1 | The UUID that contains a hardware address goes out of the three files (F1) | before the merge of the evidence |
| C2 | Section 9 says what "0 of 6 of the daemon" is worth, and that one of the four cuts in a start shows only that the start had been called (F2, F3) | before the merge |
| C3 | The 12 `daemon.log` of the run are read for `reuse reused=` and `redo_unverified=` (F2) | before `hfsdata0/pc-power-cut-20261225-r6` is cleaned, and before the key is set |
| C4 | The cuts run again on the commit that the canary is built from, unless that is `8853cefe` (F4) | before the key is set |
| C5 | The other open points of the last section | before the key is set |

## Findings

**F1 (privacy, medium). A hardware address is still in the evidence.** Rocky's VM UUID is of version 1, so its last 12
digits are a network card's address. It stands 51 times in `facts/f3.txt`, `facts/projected.txt` and
`finish/f3-after.txt`; the plain addresses beside it were replaced by `MAC`. The repository is public. It is not new:
the same value is in many older results on `main`, r4 and r5 among them, so taking it out here stops the spread and
does not undo it. The older files are a decision of their own. The power-cut driver should replace such UUIDs itself, as
`guest-vm-window.sh` (`public`) does for f3's own. Nothing else was found: no IP address, plain hardware address, home path,
mail address, key or user name. The firewall rules with their port numbers are there, as in r4 and r5.

**F2 (low, gap in the record). The daemon's volumes say `reused: false` because nobody fills the field in.**
`checkDaemon` (`internal/powercut/daemon.go`) never sets `Reused`, `Fallback`, `Block` or `Unverified`. So `false` is no
statement, and a rebuild would not be named. **The result still holds:** `unmeasured` is empty for all 12, so the journal had lost
its beginning before the start, and such a volume cannot be rebuilt: without its pointer or its index the start is
refused (`TestRC5ReviewLostPointerOrIndex` and three more, run at `8853cefe`: green). All 12 started, so all 12 used the kept store.

- Section 9's "0 of 6 of the daemon" counts nothing: the number comes from `B` lines, and a daemon job never writes one.
- Not known: how many blocks those starts took by the redo merge rule. For the other volumes it is told (rounds 2, 3 and 6, one each).
- The daemon's own log has both. It lies in the volume's directory in the guest and was not copied. Hence C3.
- The tool should fill the fields from that log before a next window.

**F3 (low). One of the "4 cuts in a start" is weak.** `starts` is said before the process is created. In rounds 2, 4 and 10
other jobs were still heard 332, 305 and 225 ms later, so the start had run at least that long. In round 12 `starts` is the last
line of all: the start may not have opened its volume yet. Three are certain, two are needed: the PASS stands.

**F4 (medium, for the next step). The PASS belongs to `8853cefe`, and `main` has moved on.** From there to `be31574e` 54 files
of `daemoncli`, `fsservice`, `storage` and `nfsfront` changed (2,856 lines more, tests not counted): disk reserve, removal of old workspaces,
and also **`daemoncli/trim.go` and `lifecycle.go`**, the two files for which these cuts are the only evidence (section 7 of the sheet).
Section 8 has the rule: a later commit that changes the daemon runs the cuts again.

**F5 (text).**

- Section 9 does not say that `facts` stopped twice: for the swap, and at 10:09Z for room (17.6 of 20.4 billion bytes). At 10:26Z it passed.
- The swap's 93 % and the output of `go version -m` are not in the folder. The driver's log says only `FAIL f3 swap 0`.
- `docs/Trim-runbook.md` still says that the window "has not run".

**F6 (limit of the method, no fault).** "What was synced" is what the writer had told by then, so it is a lower bound: in rounds 1 and
7 the checkpoint is already one command further. A sync whose line the cut swallowed is not seen. It matters little here: each
of the 8 refused commands is the last or the last but one of its journal.

## The 12 rounds, worked out without the judge

Own script over `round.json`, `acks.log`, `acks.json`, `cut.json` and `verify.json`. Eight falsified copies (a lost
command, a short stream, a late sync, an unchanged boot, a missing line, another point, another last word, a control
that lost nothing) were all noticed.

| Question | Result |
|---|---|
| Is each cut a cut | 12 of 12: the boots form one chain of 13 different ones, the process cut is the one before, the writer went silent 0.4 to 1.8 s after the request and before the machine was gone, no error line |
| Did it hurt | the control without fsync lost frames in 12 of 12 (26 to 127) |
| Did it fall where the round says | each held job said its point before the request (0.2 s to 20 s) and did not go on; no sync was told behind it. `commit` took 2 or 3 more commands in 9 rounds, `first` one in 3: commits and trims run beside the commands |
| Is anything acknowledged missing | no: `acks.log`, counted again without a gap, equals `acks.json`; 84 of 84 volumes stand at the last acknowledged command (37) or one later (47); 144 of 144 synced streams are whole |
| Rebuilt volumes | 8, all of `write` (5) and `checkpoint` (3), none trimmed |

**The 8 blocks**, computed again from the seeds: in each the sum in the evidence is that of exactly one version of that block, the
file, the checkpoint's version and the next rewriting command agree, and the same commands on a volume here give the same journal
frame. Five stand at the checkpoint and were rewritten by a command behind the last sync told; three hold what
the last command gave them. The cut was allowed to take each.

**Samples** (section 4): `trimmed-start` 10 of 8: `payload-written`, `l0-committed`, `redo-write` 2 each, the other four 1 each;
round 1 has no start, round 9 had no file data to redo. `first-trim` 12 of 6: 4 at each point. `daemon` 12 of 8: 6 of each
kind, 4 in a start of 2 (rounds 2, 4, 10, 12). Also `write` 24, `checkpoint` 12, `rotation` 12, `tear` 144.
Four points of `trimmed-start` rest on **one** cut each; the rule asks for no more.

**The second segment.** The evidence says it only by silence (`unmeasured` is empty; the count is not kept). So each round's
`first` job ran here with its own seed: the first trim takes 18 to 21 segments, and a start on a copy of the held state
removes 17 to 20. It was there in all 12.

## Section 9, number by number

| Claim | |
|---|---|
| samples; 8 rebuilt; 0 of 84 refused for half a frame; 0 of 11 and 0 of 12 rebuilt | right |
| 0 of 6 of the daemon | true, says nothing (F2) |
| table of start times: 61 starts, medians, longest, share | all 24 numbers right |
| Rocky down 17 min, 16 for the guest, up within a minute | right (10:28:01Z to 10:44:52Z; the guest from 10:28:03Z) |
| stopped once more for a minute | right: 15 s between stop and start of its VM |
| 5.8 GiB taken, 21.7 to 15.4 billion bytes | right, up to the case `left` |
| the judge says the same | the judge built from this branch gives `judge-r6.txt` byte for byte; the copy with the real names I cannot see |
| binaries of `8853cefe`, unmodified | not shown by the folder: `commit` names it and the 12 planned scripts match, but my build has other sums (compiler and path are not recorded) |

## What the result allows

It closes the window that the rc5 review asked for: cuts of the real daemon with its key, in the start of a trimmed volume and in a
first trim, for `8853cefe`. **It does not allow the key.** Before `trim` is set on a disposable canary volume:

| # | Still open | Source |
|---|---|---|
| 1 | **The undo of half a frame on a full dataset**: at least 3 power-offs at `undone` and 3 at `failed`, from the canary's commit, with both boots and N recorded. Known are 4 and 2 from `4f75ba66`, without a folder; `undo.go` changed since. `power-cut-vm.sh ... zfsfull` can do it, no lab window needed | check list of `03-reuse-trim-performance.md`, point 1; `Power-cut.md` 5.2 |
| 2 | **The cuts for the canary's build** (F4), or a canary built from `8853cefe` | sheet, sections 3 (step 1) and 8 |
| 3 | **The daemon's logs of r6** (C3) | this review, F2 |
| 4 | **The canary's disk honours flushes.** The canary lies on f3's own pool, not on the guest's `virtio-blk` disk that was cut. Show that f3 passes flushes on, and state a power loss of f3 as a limit | `Trim-runbook.md`, "Is trim allowed here"; `Power-cut.md`, open points |
| 5 | **A canary that can have the key**: its plan has `trim` off (D4), and its driver, run sheet and evaluator have no such run. The first canary, without trim, comes before it | `Canary-plan.md`, D4 and D5 |

Conditions of use, to be met on the day: a disposable volume in the local profile on a node that never replicated; the runbook
read, and a snapshot from before the first trim (check list, points 3 and 4). Never production.

**Closed:** plan 6's measurements 1 and 2 on ZFS (in a FreeBSD VM, r91); the step, the pointer write and the trim itself (r5);
`volume-repair-tail` with a pointer (point 2); B1, N1, N3, N7, N8 and N9 of `REVIEW-rc5.md`; of `REVIEW-ub5.md` section 8 the undo and J0, the repair
command, the key, the refusal of trim with replication, the runbook, and the tests for its N1 to N3.

**Known and accepted, refused with every file kept** (point 5): a later trim cut short whose commit is lost, and a lost first-trim
commit followed by a write to part of a block. Both need storage that lost what it had confirmed; hence row 4.

**L2 and L3 of `8l5`: for the distributed core only, yes.** They are about two nodes of one group that both run low on disk and wait
for each other's copies (`normalnode/trim_hold.go`, branch `8l5-low-nodes`; `Checkpoints-W3-daemon-wiring.md`). "Before the first trim" there means the trim
of replicated streams. The key `trim` is refused with `all_origin` and on a node that ever replicated (`daemoncli/trim.go`),
and the service refuses it with a `Protocol`. They do not stand before this canary.

**Limits to state with a canary**, not open points: the first start of a new volume with the key was never cut; no step inside the daemon can be named;
the time of a start over a long journal on f3 is unknown.

## What was run

Script and test: branch `rc5-r6-review-tests` (`tools/lab/review_r6_check.py`, `internal/powercut/review_r6_test.go`, skipped
without `HFS_R6`). Four daemon tests at `8853cefe`. **Not run:** the full suite, anything on FreeBSD, ZFS or a lab host.
That the full suite was green on `8853cefe` stands in `Progress-report.md` as the agent's report; I saw no log.
