# Review: power-off and start of the cluster in order (mv3), 2026-12-31

> **What:** the independent review of `hfs-lab power-off` and `power-on` (commit `2497a5d91`), the second look (`d027fdfb5`), and what became of each finding.
> **Result of the first look:** do not merge as it is, 16 findings. The code decides, and [the page of the harness](../Power-cycle-harness.md) says what it does now.

The reviewer had an own work tree, wrote ten tests against the harness, the last of them with the real state machine of the broker, and changed 28 lines of the code one by one: 19 changes were seen by no test.

| # | Finding | Now |
|---|---|---|
| 1 | The cold start asks for a stop of A's guest, which is down: nothing proves how it ended, and no stop can be proven either. The first run in VMs ended there too | A's guest is started without its daemon. That proves the end of the launch before, and the takeover stops the new one, with an approval. `TestTheStartBehindAPowerOffNeedsAsGuest`, `TestLabPowerCycleThreeVMs` |
| 2 | The first stop was given although the partner was unknown, down, or in another launch | `lastLook`: all three daemons as at the beginning |
| 3 | An attempt from before the power-off was taken for the one of this start, and one that a person began was not | The last attempt before is written down in `PLANNED`; each later one counts |
| 4 | A client that mounted again behind the drain was not seen | Looked at right before the first stop, and the drain begins again |
| 5 | After a loss of power under a mounted client nothing went on | The client is left and named, and the power-off is not a clean one |
| 6 | `power-status` always said `complete` | Only at `STOPPED` and `SERVING` |
| 7 | `drained` could come from a cut of an earlier call | Each drain begins without one |
| 8 | `WAITING` for ever if a node of the pair went down in the takeover | `NEEDS_OPERATOR`, and `-again` takes the guest that a person started |
| 9 | The runbook did not say who writes the launch file of a guest | The service `homelabfs_launch`, and the start of the daemon waits for it |
| 10 | The SHA-256 of the manifest does not cover the scripts it calls | `files` with a SHA-256 for each, compared before each use |
| 11 | Wrong roles in the manifest were not found before the power-off | The `plan` of the leader names them, and a block stops nothing |
| 12 | A journal of an earlier launch that cannot be opened was only in a text for people | Field `earlier_unknown` in `replication-lag`, and it holds the drain |
| 13 | The last look could be older than the last write | Two new passes right before the first stop |
| 14 | A call can last longer than `-remaining` | The report is bounded, and the page does not promise the time of a battery |
| 15 | `power-check` let through `umount --force`, `pkill -9` and more | They are refused |
| 16 | `tools/cloud/takeover.sh` did not count the new test | It wants 15 passes |

The tests of the reviewer are in `review_mv3_test.go`. For the 19 changes there are now a table with each word of the status that holds the drain, and tests for the passes between two looks, the plan, a guest in another launch,
a client that comes back, the wait for copies, and an unknown target.

## Second look

At `d027fdfb5`: the main path is sound, and exactly one stop, bound to A and to its launch of this start, is accepted. Not to be merged yet, for the runbook and a hole in the last look. The first look's rows 2, 4, 6, 8, 10 and 13 were cured only in part; what was missing is below.

| # | Finding | Now |
|---|---|---|
| 1 | The runbook had a guest's `observe` print its process, and the harness compares it with the launch that the takeover names: every start would have ended | The runbook prints the launch, and any other ID ends the power-off before its first effect |
| 2 | A guest that a broker once stopped does not start again without a grant, so A's guest would not start in a second drill | A step of the runbook in `PAIR_STARTING`, from the documents of the broker; not tried |
| 3 | The enrolment behind the start of the guests was missing, and without it the broker refuses the stop | A step of the runbook, also behind A's return; not tried |
| 4 | No last look behind a call that ended between the intent of the first stop and its effect | The look is taken again. If A gives no status then, the stop goes on as an unclean one |
| 5, 6 | A guest that boots or goes down is unknown for a moment, and that ended the start | It waits, and `WAITING` where it looks once |
| 7 | `WAITING` for ever in `OPENING` with the leader down | The pair is looked at there too |
| 8 | `power-status` said `complete` before the last look had passed | Only behind it (`done` in the state) |
| 9 | A script behind `/bin/sh` needed no hash, and a changed script was only *unknown* | Such programs are refused, and the report names the changed file |
| 10 | A panic behind one false look at a power cut | The drain begins again if all three run as at the beginning |
| 11 | `drained` although the leader had ended by itself behind the first stop | Not clean |
| 12 | 13 of 22 changes of the new code were seen by no test | Twelve are seen now. The other, a cut that is forgotten at the begin of a drain, has no effect of its own |
