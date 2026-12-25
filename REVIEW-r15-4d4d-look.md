# Review of r15 slice 4d-4d (independent look)

This file gets one part per part of the slice. "A new part in your review file of r15" is
taken as this: a file of its own for 4d-4d, so that the second part can be added below.

## Part 1: Recover of the transaction service, B1, H1, E1

Subject: `r15-one-order-4d4d` d43f84c9 against main 2d9b911f. The slice's own commits are
cab2fd31 (B1, H1), 7cc21f7a (recovery, E1), ee793a89 (tests), 6b870366 (limits).
Tests: branch `r15-review-4d4d-look-tests`, file `internal/normalnode/review_4d4d_look_test.go`.
No product code changed. Host: `vm`.

### Verdict

**PASS with conditions.** Nothing was found that loses an answered write, brings back a
refused one or uses a generation twice, with evidence that is true. The conditions:

| | What | Due |
|---|---|---|
| B2 | An install still waits, with the lock of the Replication, for a cache domain that is silent in `Clean`. `Clean` has no context and is asked under A's stream lock, which the release of the roles takes. B1 is cured for the barrier only. | Before a daemon builds a cache domain for runs (as B1 was) |
| E2 | The look of an install (`beginRuns`) is taken before the lock, and nothing compares it with what was installed since. With true evidence the look is refused, so this needs a control plane that calls a launch ended too early; then an answered write is missing without an error. The node can see it itself: the evidence names its own launch as ended, and the generation changed. | Before anything but a test hands evidence in (second part of 4d-4d) |
| O1 | The refusals do not tell an operator what to do; see below. | Before runs can be reached by a key |
| M1 | The two mutants are caught by no test of the author; keep the two tests of this review that catch them. | With the merge of this part |
| C1 | The comment at `installChanging` says that a refusal leaves the installed authority as it is. With runs that is no longer so: the old roles go before the look. | With the second part |

### The two places the author named

**`sealedDisk.read`, the cut-off end.** Held.
- Only a true beginning of the frame counts as cut off: the last byte gone, one byte, an
  empty file. A wrong byte at the end, in the middle or in the first bytes, an end of zeros,
  a byte more, and a cut frame with a wrong byte in what is left are all refused, with B's
  copy there (`TestLook4d4dADamagedFrameAtTheEnd`, 11 cases).
- A cut frame with whole frames behind it is refused at each frame (99 of 99).
- A cut frame with everything behind it gone, at each of 100 frames: the recovery goes on
  from B's copy, and each answer and each rename is as the client was told (100 of 100).
  That rests on B keeping every slot of the authority in RAM, which it does today.
- A copy opens the way only if it is B's: one of B's next launch, of the third node, of A
  itself, for B's journal, of the epoch before, and that one under this hash are refused, by
  `origintxn.Recover` and not by `read`, which looks at the hash and the node only.
- B's copy older than A's journal (B sealed while A, which does not hear of it, writes on):
  the request gets one answer after the recovery, and it stays through one more recovery.

**`recoverRuns`, the serials.** Held. The base is the sum of the highest serial of each
authority, which is the generation chain. Eight lives one after the other went on behind
0, 11, 22, 33, 35, 37, 39, 41, never behind a generation that was given out. With one frame
cut off no serial is in B's copy alone, since A syncs the fragment before B hears the choice.

### The two mutants, done properly

Both were made in the working tree only, compiled, run and taken back
(`git diff --quiet` afterwards); neither was committed.

| Mutant | The author's `TestRecover*` and `TestRunsLook*` | This review |
|---|---|---|
| "trimmed goes on": the check of the sequence in `diskLook.frames` removed | all pass | `TestLook4d4dARecoveryDoesNotReadATrimmedJournal` fails: 3 frames and no error after a real trim |
| "copies unread": the loop over `e.Copies` in `recoverRuns` removed | all pass | `TestLook4d4dAnEndCutAtEachFrameOfTheJournal` fails: goes on behind 18, B's copy speaks of serial 20 |

The second one shows only when more than one frame is lost; with a single cut frame the
copies add no serial, so there the mutant changes nothing.

### B1, and the author's change to my test

The change is right. `TransactionService.End` does not wait for the barrier's goroutine,
and the late word of the domain is dropped under the service's lock. A cache cannot keep
serving a cut that it may not serve: the commit behind the barrier was shown to nobody, the
one who asked hears INDETERMINATE, and the old cut is the right answer until a successor
has asked `Hold` again and has whole evidence. `Hold` has no second half that a late return
could undo. The test still checks what it was written for.

What is left is B2: `TestLook4d4dAnInstallBesideADomainThatIsSilentInClean` shows the
install waiting with the Replication's lock until `Clean` answers.

### H1 and E1

H1 is met by a rule and a list, not by a check: nobody but the service's configuration gets
the handle, and `TestNoProductionPathAllowsRuns` lists `HeldBy`. One use in product code.
E1 is met: every node with runs looks at its whole disk in every install. See E2 for the
look against a second install.

### The hang "carriers did not settle"

By reasoning, with one test for the first point:
- No endless talk between a living A and a B that is sealed or lost: one envelope, then
  quiet, idle and in a run (`TestLook4d4dASealedBAndALivingADoNotTalkForEver`).
- The worker's wake-up cannot be lost: the wake channel keeps one token, and the worker
  reads `orderDue` after each token.
- `Settled` is false for ever on a carrier that is told `TellOrder` after its worker ended.
  The power tests take such a carrier out of the list before they settle again, so I do not
  think this is it, but it is the only state I found that never settles.
- In the product a worker can stand still behind an install: the install holds the
  Replication's lock while it waits for the stream lock (B2). In the tests `Clean` returns
  at once, so this is not the hang that was seen.
- The recovery itself waits for the disk and for the evidence without a lock, and
  `KeptPartners.Seal` for B's one lock. I found no cycle.

So the one hang stays unexplained. The stack dump that the author added is the right tool.

### Is each refusal told with what to do? (O1)

| Refusal | Says what to do |
|---|---|
| A launch may still hold choices: "seal it, or prove that it ended" | yes |
| Data of the same authority: "only a new one goes on" | yes |
| `WAITING(run-evidence)`: nothing was handed in | no, and nothing but a test can hand it in |
| The last write was cut off (doubtful-disk) | no: B's copy is what helps |
| An authority that the control root does not name | no |
| A journal that was trimmed, an ordinary write, more than 256 MiB | no |
| Nobody has the ledger of A | no |

Two texts mislead. Each refusal of the recovery comes behind the text of the earlier-data
look, which says that a new authority needs new, empty directories; and that look calls a
healthy phase fragment damaged ("a fragment without a grant: journal stream corruption").
And a refused install does not say that the node now has no authority
(`TestLook4d4dARefusedInstallBesideARunningAuthority`; every answer is recovered afterwards).

### Off

No product code sets `RoleConfig.runs` or `runsConfig.evidence`. Without runs
`installChanging` takes the old branch, and `lookForEarlierData` is as before.

### Not checked

- A transaction decided on one disk and not on the other, beyond the copies above; the
  witnesses of the third node's disk were not attacked.
- A second power cut inside the recovery: the author's sweep was not repeated.
- B's ordinary role, the phase cuts in `PublishedLog`, who asks the service: second part.
- The spec text of 06-one-order-joining.md against the code, and its summary.
- The sweeps ran once in full (every frame, every message); in the quick set they take
  every 24th step. The full race suite was not run.

### Quick set

`python3 tools/quickset.py origin/main`, once, on 1383dc1d:
`RESULT PASS quick set of 1383dc1d against 5f2591e5, 355 s`. My tests alone under `-race`:
ok, and `golangci-lint` 0 issues.
