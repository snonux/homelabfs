# Review of ad5, slice T15: the cold start

Independent safety review of 2026-12-30: commits accce6e11 to e74a172ea on 76a1fbfc9. The T14 code below them is not judged. Report and tests only.
My tests are `internal/daemoncli/review_ad5_t15_linux_test.go`: three daemons, a real etcd, the broker's state machine over a host that only pretends.
One with `Shows` in its name passes while its finding is there; the cure turns it round. Three others failed until findings 1 and 2 were cured.

**Verdict: PASS with conditions.** Findings 1 to 3 are due before the merge. I found no acknowledged write that is lost, no two authorities that
act, no launch that serves before `V1`, and no missing stop that counts as one. What I found holds a volume closed, two times for good.

## Findings

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 1 | **High** (availability) | **A cold start beside a C that lives says `FINISHED`, and the pair never serves.** An endpoint takes only the first launch of a peer that it saw (`Endpoint.incarnations`). C, which ran on, still wants the B of before and refuses the handshake of the new one, for good. A restart of C does not help: the successor names its launch, and that is the case that part 21 calls not covered. Rule 2 of the cold start says that this case is covered. Tests: `TestReviewT15BesideACThatLives`, with the command at C and at B. **The same without `--cold`,** older than T15: B lives, C's guest goes down behind the close, and C begins the next attempt (`TestReviewT15BesideABThatLives`) | before the merge | At the install of an activated successor (`successor_serve.go`, beside `AnyLaunch`) call `ExpectIncarnation` for the launch of the other node of the pair: the authority names it, and `C4` proved the end of each one before. As an experiment, not committed, this cured the two that I ran with it: the command at C, and the one without `--cold` |
| 2 | Medium, text | **The author's note is right: a wait of moments is told as the end.** Behind an earlier attempt a new launch has the reasons `CLOSED`, `GATES_STOPPED` and `JOIN_RECORD`. The first two pass, as that attempt made them. `heldOnly` fails for the third, and then `nodeBlocks` shows the first: `NOT_INSTALLED`, *only a successor of this authority; no restart helps*. Test: `TestReviewT15TheAdviceBeforeTheJoinRecord` | before the merge | `factsOfNode`: if some reasons pass and one does not, show the first that does **not** pass, with its own error and `needs`. For `JOIN_RECORD` that is *then it passes by itself*. The command stays refused |
| 3 | Medium, text | **The warnings promise a way on that ends at `I4`.** `coldWarning`: a guest that ends needs its recorded stop *and then a new command with `--supersede`*. `takeoverWarning`: without B *only a cold start can finish*. Both are true up to the commit only. From `I4` on the end of **one** of B and C closes the volume for good, before `V1` too (`TestReviewT15DownBehindEachStep/I4-3`). Part 21 says *all nodes down behind a takeover*, which is less than the truth. `NeedsCold` also says *else have the broker stop the guest first*: that records the present launch, and never the one that ended unseen | before the merge | Say it in both warnings and in part 21: up to `I4`; from there on not one of the two may end. In `NeedsCold`: this helps only if the launch of the old daemon is still the present one of the guest |
| 4 | **High** (availability), older than T15 (T10 with T12) | **A guest of A that starts again behind `C1` holds the volume for good.** `C3` gets the recorded stop of A's old launch, but the inventory names the new one, which has no join record, and it never gets one (`JOINS_CLOSED`). So `C3` is `WAITING(discovery)`: *start its daemon, or stop the guest by the broker*. Neither helps: the daemon is refused, and behind a recorded stop of that guest the inventory names the same launch. Each later attempt meets the same. In a cold start this is the usual course, as all guests come up. Test: `TestReviewT15ShowsAIsBack`, with and without `--cold`. An inventory from before that start would pass; I did not try it | before a real use, at the latest T16 | `unjoined`: a launch in `Present` that no record names is asked about too. If the broker recorded its stop as well, both are over and it is no obstacle. If not, at A's node order that stop, with an approval. It must not simply pass: the record can be stale, and then the old daemon runs in that very launch. Until then part 21 says: leave A's guest down until `FINISHED` |
| 5 | Medium, limit that is not named | **A stop in the middle of a write leaves an own journal with a cut end, and then there is no cold start.** The command waits with `discovery`. By the text, `journal-repair-tail` sets the end aside, and that is a mark that nothing clears (`end-set-aside`). The rule is older (9c), but here the hard stop of B's and C's guests is the *required* way in. Test: `TestReviewT15ShowsAnOwnEndThatIsCutStopsIt` (the file of the next frame is there, without bytes). Safe, but closed | the text before the merge; a cure before T16 | Name it under *Not covered*. Cure: the release of a torn end under the seal (R17, G-04), which both whole reports and the closed launches allow. Until then: end the daemons cleanly before the broker stops their guests |
| 6 | Low, limit that is not named | **The set-back of one disk is seen by one witness less.** If C's disk lost synced frames of its own and B's copy lags by the same ones, nothing in the pair shows it. A living B can know it; here only A's disk could, and nobody asks it, even if A runs. Part 19 has this limit for a lost A. It needs a disk that breaks its sync | any time | A sentence in rule 7: *as long as a disk keeps what it synced*. Better: if A's node answers, its journal ends are held against those of the pair, as a reason to stop only |
| 7 | Low | **B with a build from before T15 is found behind `C1`.** Such a build takes the `COLD` asks, but wants the trigger `SEQUENCER` in the manifest: `manifest-invalid` at `I2`. `AsksLast` was not raised, so `D1` does not see it. The new build and one more cold start help. By reading | before two builds run beside each other | raise `AsksLast`, or refuse `--cold` for a node that does not say it knows it |

## The cures

On branch `ad5-cold`, 2026-12-30, each with the test named above unless it says another.

| # | State | Commit |
| --- | --- | --- |
| 1 | **Cured.** `Endpoint.NamesLaunch` of the other thread took the place of `Node.meets` at the merge: each of the pair holds the other one to the launch that the authority names, but leaves a session that already has it | `f0e029e1f` |
| 2 | **Cured.** `heldMost` tells the first reason that does not pass | `e67cc0e73` |
| 3 | **Text done.** The way on ends at `I4` in both warnings, `NeedsCold` and part 21. Since the last commit it opens again with the first write of the successor (`TestAColdStartOfASuccessor`); between the two it stays closed for good (`TestReviewT15DownBehindEachStep/I4-3`) | `9105ae119`, `0023b6a92` |
| 4 | **Cured.** `proveNext`: the present launch gets a recorded stop of its own, with an approval. The test is `TestReviewT15AIsBack` now. On the way: an approval counted only at the next question to the broker | `0ad723a89`, `060b0cfc3` |
| 5 | **Text only.** Rule 3 of T2 takes no end without a seal that names it, and five places have to know that end. **The cure is open, due before T16;** its test still shows it | `f1167f7ec` |
| 6 | **Text done,** rule 7. The better one, to ask A's node, is not built | `9105ae119` |
| 7 | **Cured.** `AsksLast` is one higher | `2014af6c7` |

## The questions

- **An acknowledged write behind a cold start: none missing.** By reading: the origin appends and syncs fragment, `COMMIT` and result before it answers (`choose`,
  `HandleSelection`, `maybeReply`), so the certificate in a RAM is not needed to find the write. *Read by one, acknowledged to nobody:* A selects only from the
  origin's durable choice, so it is on that disk and is adopted. *Origin C or B, the other disk behind:* `S2` brings the frames. In 13 real runs (two
  with the cure of 1) with clients at B and C every acknowledged write was there. *Torn end, lost end:* 5 and 6; it waits, but for the case in 6.
- **`noOwnClients` is true today:** every command at A is refused, reads too. The word counts only with `Cold`.
- **`--cold` while an old launch lives.** *A living or cut off:* its guest is stopped by an approval before `C4`; until then nothing is activated. *B living:*
  `NOT_A_COLD_START`. If B is cut off and another launch answers in its name, the old one needs its recorded stop. *C living:* closed by its own answer; safe,
  but finding 1. *A daemon started again in its living guest:* `guestsOf` comes before the missing stops in `Look`, so the waiver for `NoRecordedStop` hides no harder reason.
- **A wrong word of the operator** loses nothing. At worst it closes a volume that a living C could still read, and then waits.
- **A missing stop** is a wait or a refusal in every way that I tried or read.
- **All down again behind each step** (before or behind `D2`, `C1`, `C2`, `C4`, `S2`, `L2`, `M3`, `I2`, `I3` and the INTENT of `I4`): the next cold start finishes each time, with
  every write. That covers the attempts that ended at `C1`, `I3` and in the open `I4`; etcd says whether that one was activated. Behind the commit: finding 3.
- **Two commands at once:** one gets `WAITING(other-look)` or loses the reservation in etcd. One attempt finished.
- **Serving before `V1`:** none, at no crash point (writes, reads, `Ready`).
- **The changed tests are no weakening.** In `takeover_install_test.go` both launches of the world are new, so `COLD` is right, and the new row refuses the other trigger.
  `review_ad5_cures_test.go` only lost a constant. `takeoverseat_linux_test.go` looks for the new advice, still by name and line.
- **A takeover that is not cold is unchanged,** by reading: each new branch asks for `Cold`, the word for A's clients stays unset, and the trigger is the same. Only the advice differs.

## What ran, what did not

My tests, plain. With `-race`: two commands at once, the cut end, all down at `I3` and behind `I4`; no race. `go vet` for Linux and FreeBSD, the linter. Not run: the author's tests, whole packages, a real broker,
host or guest, FreeBSD, two builds together, `journal-repair-tail` behind the cut end, the restart of C alone behind finding 1 (by the text of part 21), more than one volume.
