# Review: a later start of the guest proves the end of the launch before (ad5)

> **What:** the independent review of `dc5a5a51e..4d5767f2a`, read and tested as it is joined with the other parts in `6426b9c5e`: audit kind 12, question `HFSFSQ3`, answer form 2, the refusal of the earlier launch, `C3` asking at every takeover, and `C3` asking behind a refusal (K3).
> **When to read:** before the fence is used for real, before two builds run beside each other, or before `succession.go`, `launchguard` or `exclusion` change.
> **Sections:** Verdict; Findings; What was attacked; What was not checked. This summary is not normative.

## Verdict

**PASS with conditions.** I found no way to have the proof signed, or taken by `C3`, while the earlier launch L runs or can run again, within what the spec names as its ground (nobody goes round the guard, the store is not put back within one boot). No finding is due before the merge. Three are due before a real use, or before two builds run beside each other. Each only makes a takeover or a start wait, and each has a way out.

## Findings

| # | Severity | What | Due | Cure |
| --- | --- | --- | --- | --- |
| 1 | Medium | **An older broker holds every takeover, with the volume closed.** A new node always asks with `HFSFSQ3`. A broker from before it says *malformed*, which is no word about a stop, so `C3` waits: also an ordinary takeover that this broker could serve, where before only a cold start needed the newer one. `AsksLast` speaks for the nodes and not for the broker, and the look before `D3` asks no broker, so nothing says it before `C1`. It goes on by itself once the broker is new. Part 04 says "upgrade the broker first", and no program checks it. `TestReviewShowsAnOlderBrokerHoldsEveryTakeover`. **Cured 2026-12-31:** `C3` asks such a broker again in its own form, in the same try (`TestReviewAnOlderBrokerServesATakeover`) | before two builds run beside each other | ask again with what the older form can say (`HFSFSQ1`, or `HFSFSQ2` at a cold start) if the broker cannot read the question. That is safe, as it asks for less. Or let `D1` ask the broker which forms it knows |
| 2 | Low | **The guard takes the same launch twice, and then nothing proves the first run.** A guest that was fenced once can start only under its grant, so a person who starts it again after a panic is led to the identities that it has. The guard permits them: it is the same launch, and no later start. If it is a guest of the pair, the daemon before is open in the launch in which the pair lives: `new-command`. The look finds that before the volume is closed, and new identities with their own grant cure it, as the test shows. But the table of part 11 (row 3) says "cured for a guest that was started again by the guard" without this. `TestReviewShowsASecondStartOfTheSameLaunchProvesNothing` | before a real use | say in part 04, in row 3 and in the runbook: start it again with **new** identities and a grant for them. Best the guard says so too when it records a launch that has a start already |
| 3 | Low | **The broker takes a request to stop a launch that is over by a later start.** `Submit` does not look at the starts. The request ends `UNKNOWN` and leaves a tombstone, so the healthy guest that runs has no grant any more, and its next start needs a proof given up by a person **and** a grant, though the later start is that proof. `C3` comes here when the guest of A starts again between the stored request and its sending; it goes on, and that guest is stopped next anyway. `TestReviewShowsARequestAboutALaunchThatIsOverCostsTheNextOne` | before a real use | let `Submit` refuse a launch that `overtaken` names, before anything is written. By K3 `C3` then asks and gets the proof at once. And let `checkProof` count a later start |
| 4 | Info | **One number for two things.** `AsksLast` 7 stands for the beginnings behind a seal and for form 2. The commits `b0c69f113` to `1703bc1e8` say 7 and do not know form 2. By reading. Right as long as no node runs one of those | nothing, if none was installed | else raise it once more |
| 5 | Info | Part 04 says that behind a store that was put back "an answer that was signed stays true" and in the same sentence that the guard would start L again. Both cannot be true of the launch. What stays true is that the **run** that was proven over is over: a guest that starts again is another boot with another daemon | with the next change of the text | say "run" |

## What was attacked

**The guard, for real, over real files** (`TestReviewNoLaunchComesBackBehindARealGuard`, `TestReviewGuardsAtOnce`). A host that keeps the truth, 30 seeds of 25 events: the guard is killed before and behind each look, behind the record, before the permit, behind the permit and in the start command; what it began goes on without it; somebody types `vm start` at any time; the guest ends unseen; four launches come back in any order. No launch ran or came up behind a later record of kind 12. Three guards at once, one of them for the launch that had ended: the last recorded one runs. With the call of `overtaken` taken out for a moment the first test fails at once, so it can see the lie.

**The reasoning behind it.** The order in the guard is locks, permit away, look, record, permit. So a "vm start" that an earlier guard left is seen as a process, or finds no permit. An identity is shared by no two launches (`RecordStart`, `startOf`, `validNext`), so By is truly another launch. An older guard, or a guard that waited for the lock, reads the store under the lock and refuses kind 12 as newer. A record whose directory was not synced is synced by the next one that opens the store, before anybody reads it. A restart of the host between the two starts, or after them, gives no form 2. The name and the UUID come from the allowlist.

**`C3`.** An answer counts only for the exact question with its nonce, attempt, promise, launch and what it takes. `Question.equal`, `form` and `QuestionBytes` all hold that byte, so form 2 is not taken for 0 or 1, nor the other way. An answer kept in RAM while the present launch is proven stays true, as L is refused for good. `I5` behind a later start works against a floor that is an attestation without a history, with the guest of A started once more, and in a later process; a permit that lies there holds it until it is gone (`TestReviewI5BehindALaterStart`). A restart of the host between `C3` and `I5` ends both nodes of the pair, so there is no such `I5`.

**K3.** A refusal leads to a question and never to another request, as the error of the refusal is returned before `order`. If the host says that it refused and the broker did the stop all the same, the question finds the stop, and nothing is stopped twice (`TestReviewARefusalThatIsNotTrue`). An operation that is still open refuses the question, and the same request goes again.

**Codecs.** By a throw-away program, not kept: 400,000 answers of all forms with changed bytes and a good signature, and 300,000 questions, read by this build and by the codec of `dc5a5a51e`. Both agree on every answer of form 0 and 1 and on every `HFSFSQ1` and `HFSFSQ2`; the older one takes nothing new; whatever is accepted is written again as the same bytes. Answers of form 0 and 1 in the log and in the floors of an older build are read, count, and `I5` goes on from them (`TestReviewAnswersOfAnOlderBuildStillCount`).

**Mixed builds.** An older node beside a newer one is refused before the close (`AsksLast`, in the joined tree). An older broker or guard refuses kind 12. An older node with a newer broker gets forms 0 and 1 as before. Finding 1 is what is left.

**Ran:** the new tests of this review, once and once with `-race`; `go vet`, also for FreeBSD; the linter. All green.

## What was not checked

- Nothing on FreeBSD, with bhyve, vm-bhyve or a real f3. That `Stopped`, no process and no vmm context mean that no run is left is the ground of the guard since before this change. The proof now rests on it too.
- The inventory of a real broker, the way of the launch into the guest, and `fencehost` with real VMs: read only.
- The fuzz target of the answers did 6 runs in 40 s on the busy machine, which says nothing. The program above stands for it.
- The whole takeovers in `internal/daemoncli`: the tests of the author, not repeated. The other parts of the joined tree were not reviewed.
