# Review of fc5: the durable refusal

**What it is:** an independent exclusivity review of task `fc5`, `03f4a0dd` on
`fc5-durable-refusal`: commits `c4039b28`, `f2252d6a` and how the merge joined them with
`387a80b`. The base itself was not reviewed. Report only; no product code was changed.
**When to read it:** before `fc5` is merged.
**Sections:** verdict, blocking, non-blocking, the orders of steps, the author's four points,
the command, versions and default path, each rule undone, not checked; then **round 2** on
`62fd3375` with its own verdict, which is the one that counts now.

"Tried" means a test ran. "Read" means only the code was read. `s` is this host's stage, `r1`
another host.

## Verdict

The mark does what it promises. No order of look, revoke, mark, sync and IO was found in which
the claim gives the guest IO without a durable mark, or in which a marked stage is served again.

The new command has one hole (B1). With its **shorter** text it ends a refused stage although
the claim is free only because it is older than the stage. The next pod stages here while the
other host still has its stage. The ordinary `Unstage` refuses exactly this. The fix is one
condition; it was tried.

## BLOCKING

### B1. The short text is enough when the free claim is older than the stage

`internal/csirecord/refuse.go:89-99` (`claimOfRefused`) and `:102` (`releaseRefused`). Tried.

A claim that does not name `s` counts as "of no concern", so the short text is enough. But a
**free claim whose `Highest` is below `s`** was never `s`'s and never released it. It is an
older copy of the claim store. It says nothing about who has the volume now. `release`, the
ordinary way, refuses it: `store.go:481`, "stage N was never released". `EndRefused` uses its own
release step, which lacks that check.

Steps, all tried in one test on `03f4a0dd`:

1. `s` is staged here. This host sees the claim held by `r1`, marks `s` and answers IO.
2. The claim store comes back as a copy from before any stage: free, `Highest` 0.
3. `Unstage` under the recorded authority: refused, "stage 1 was never released". Good.
4. `EndRefused` with the short text: **no error**. The same after a daemon restart.
5. The next `Stage` here succeeds and the export answers `serving`. `r1`'s stage is still `staged`.

The operator's statement "is unmounted in the guest" was true. Neither the text, the command nor
the answer asked about another host. The table in `CSI-records.md` ("Ending a refused stage")
also says that the short text is for "a claim that does not name `N`". Step 1 of that procedure
does say to look at every other host; the command must not depend on that, because the longer
text exists for this very question.

It needs an old copy of the claim store. That is no reason to leave it: the mark exists for
exactly such copies.

**Fix (tried).** In `claimOfRefused`, before the last `return`:

```go
if !held && !alone && r.Claim.takeable(s.owner) == nil && r.Claim.Highest < cur.Generation {
	return r, false, fmt.Errorf("%w: stage %d: the free claim is older than it", ErrClaimNamed, cur.Generation)
}
```

A new error with its own words would be better than `ErrClaimNamed`. With this change every test
of `csihost` and `csirecord` passes; the short text is refused and changes nothing; the longer
text ends the stage and the next one is served. Please add the five steps as a test, and the case
to the table and to the command's help.

## NON-BLOCKING

- **N1. No test notices IO before the mark while the authority is being revoked.**
  `backend.go:279-287`: `doubt` sets the gate to unknown, then `Revoke` waits up to 5 s for
  running calls, then the mark is written. With the gate set to refused at that place, all tests
  of both packages pass. New calls would get IO during the wait (read: `admitCall`,
  `nfsfront/claim.go:80`), and a kill then leaves IO without a mark. The code is right today; this
  is the promise of the task, so it needs a test: hold a call open, lose the claim, look at the
  gate before the call ends.
- **N2. `Unstage` of a marked stage frees a claim that names it again** (the author's point 3).
  See below. Not needed now; a fix is suggested.
- **N3. "Rejected" although the end has begun.** `endrefused.go:29-30` says that `ErrClaimNamed`
  began nothing. Tried: the claim begins to name `s` between the two reads; the call returns
  `ErrClaimNamed`, not `ErrEndUncertain`, and the record is already `releasing`. So the audit
  says `rejected`. Nothing is served and a repeat with the longer text finishes it. Leave only
  `ErrBusy` there, or test the record's state first.
- **N4. One sentence is wrong beside the refuse-all server.** `CSI-records.md`, "If it cannot be
  written": "The guest got no IO and still has its unwritten pages". After a daemon crash the
  supervisor's server answers IO to everything. Tried: its host API sees the claim held
  elsewhere, the mark cannot be written, the guest gets IO, and a new daemon with the claim back
  serves the stage. The log line "so the export answers JUKEBOX, not IO" is wrong there as well.
  Except the refuse-all server in both.
- **N5. A new test can fail by chance.** `supervise_claim_test.go:104-105` kills the daemon and
  then calls `daemonGone`, which must connect to that daemon to learn its PID. It failed once
  here ("connection refused") while other suites ran; 25 repeats alone and a second full run
  passed. Remove the `kill` on line 104: `daemonGone` kills the daemon itself.
- **N6. Tests that are missing** (rules that can be undone unnoticed, see the table): the store
  failure being noted in `withhold` (`backend.go:304`); `ClaimIO` for a stage that is ending; the
  command without `nfs_csi`; `uncertain` passed from the backend to the audit
  (`nfscsirefused.go`, `endRefusedHook`). None of them affects exclusivity.
- **N7. `refuse_test.go:80`** checks that a file without a mark has no `Refused`, but on a store
  without any stage. Only the size in `TestFullRecordFile` notices a lost `omitempty`. Stage first.

## The orders of steps

The order is: gate unknown (JUKEBOX) → authority revoked → claim judged → mark written and synced
→ gate refused (IO).

| Stopped at | The guest had | After a restart | |
|---|---|---|---|
| Before or during the revocation | JUKEBOX | The claim is judged anew | Read |
| Any of the write's steps (open, write, sync, close, rename, directory sync), killed before or after it | JUKEBOX | Old file: judged anew. New file: refused | Tried by the author at each step; repeated |
| Write or sync fails, the daemon lives | JUKEBOX, also if the claim names `s` again | Judged anew | Tried |
| After the directory sync, before IO | JUKEBOX | Refused | Tried |
| After IO | IO | Refused, before the claim is read | Tried |
| The caller's time is over, or the daemon stops, in the middle | JUKEBOX, then IO | The write ignores cancellation and is completed: mark present | Tried |

- **IO without the mark:** never because of the claim. IO for other reasons exists: the refuse-all
  server, `Closing` and later (durable by then; the guest has unmounted or is gone), a failed service.
- **Served again with the mark:** no. `Readopt`, `Stage` and `Publish` each refuse on their own, and
  the backend refuses before it asks them.
- **Two marks or two stages:** a store has one stage per volume, and a backend refuses a store with
  other volumes. `Refuse` checks the generation and runs in the volume's turn. A mark cannot reach
  the next stage: it is a field of the record that is removed. Two processes are kept apart by the
  lock on the directory. Read; one generation after another was tried.

## The author's four points

1. **The mark was never written, and a restart judges the claim anew. Accepted.** The guest got no
   IO, so nothing was lost that must be protected (except N4). The remaining danger is a claim that
   went to `r1` and back by a restored copy while the disk failed. Without a working disk no
   record is possible; the daemon stays closed, says so, and the supervisor warns before SIGHUP.
2. **An older intact copy of the record file. Accepted as a documented limit.** Tried: with the
   older file and the claim back, `s` is served. The file cannot show its own age. The advice in
   the document is right.
3. **`Unstage` under the recorded authority. A real gap, but it need not be closed now.** Tried:
   with the claim back on `s` and `r1` still staged, that `Unstage` succeeds, the claim is free, and
   any host may stage beside `r1`. What limits it: `Status` names no authority once IO is given, so
   the node service cannot begin such a call; the authority dies with the daemon; an `Unstage` that
   was already on its way would have to arrive after the claim had gone to `r1` **and** come back,
   within one call. A caller with the node's certificate that kept the old authority could do it.
   `fc5` does not make it worse. **Suggested:** let `end` use `releaseRefused(…, false)` for a marked
   stage. Tried: it closes the gap; three tests that now expect the claim to be freed must change
   (`TestClaimIO`, `TestUnstageAfterIO`, `TestClaimSeenHeld`).
4. **The command needs a running daemon. Accepted.** It costs availability, not exclusivity: the
   stage stays refused and the supervisor does not stop. Writing the records from another process
   would be worse.

## The command

- **Can it free a stage that is still mounted in a guest?** Yes, if the operator's statement is
  false; the host cannot see it, and the document says so. What then holds: the export is revoked,
  every connection is reset and the listener reopened, so nothing sent before reaches a later
  stage; the old mount gets no service until something stages again; and the node service ends or
  proves gone older mounts before a new stage (read, `csidriver/node.go`, `stage`). A guest whose
  node service is bypassed could go on with an old mount under the new stage. That is the same guest,
  not a second writer on another host.
- **Who may run it:** only a process with the daemon's own UID, at Control level. Tried.
- **Confirmation:** the exact text with stage and volume, checked by the command and again by the
  daemon, with node, volume and generation. Another stage's or volume's text is denied. Tried.
- **Audit:** written before the effect; without it nothing happens. Afterwards `applied`, `rejected`
  or `uncertain`, with the stage and whether the second statement was made. Tried; see N3.
- **Two statements:** right for a claim that names `s`; incomplete for an older free one (B1). A claim
  held by another host stays as it is. Tried.
- **Interrupted:** the mark stays until the record is gone, and the repeat finishes. Tried by the
  author at each write step.
- **The end of the VM's process** does not end a refused stage. Right: it proves the unmount, not what
  other hosts did. Tried by the author; repeated.

## Versions and default path

- **Old daemon, new file:** the program at `387a80b` read a file with a mark written by `fc5`: "invalid
  stored record: not canonical". It does not start, so it serves nothing. Tried.
- **New daemon, old file, or new file without a mark:** the same bytes. Read, and see N7.
- **Old node service:** `Status` hides the field. Tried by the author; repeated.
- **Without `nfs_csi`:** no hook, so the operation is unknown as before; the command refuses. The front
  end's code is unchanged. Tried for the socket; read for the rest.
- **The merge:** three files had conflicts. The parts of both sides are there, and the change to
  `revokeAll` for the command is right and tested.

## Each rule undone

All tests of the package or, for the daemon, those that concern the claim. "None" means that no test
failed.

| Rule undone | Noticed by |
|---|---|
| IO before the mark is written | `TestRefusalIsDurableBeforeIO` and 2 more |
| IO although the write failed | `TestCrashWhileRefusing`, `TestFullRecordFile` |
| No mark at all | 10 tests |
| IO already while revoking | **None** (N1) |
| No revocation before the mark | 7 tests |
| Refusal not remembered if it cannot be written | `TestCrashWhileRefusing`, `TestFullRecordFile` |
| The backend ignores the mark | `TestRefusalSurvivesRestart` |
| `Readopt` / `Stage` / `Publish` accept a marked stage | `TestRefusedIsNeverServable` each |
| Mark on a stage that is not complete | `TestRefuseOnlyACompleteStage`; in a file: `TestMarkStates` |
| `EndRefused` without the mark | `TestEndRefused`, `TestRefuseOnlyACompleteStage` |
| `EndRefused` of a later generation | The same two |
| Claim names `s`, short text enough | `TestEndRefused` |
| Claim not read before the end begins | `TestEndRefusedInterrupted` |
| Claim that names `s` not freed | 5 tests |
| Mark taken off when the end begins | `TestCrashInEndRefused` and 2 more |
| Connections not reset by the command | `TestEndRefusedReopensTheExport` |
| Interrupted end not called uncertain | `TestEndRefusedInterrupted` and 1 more |
| `Status` shows the mark | `TestStatusHidesTheMark` |
| Mark always written out | `TestFullRecordFile` (by size only, N7) |
| Admin: level, text, target, second statement, audit | `TestRefusedEndDenied`, `TestRefusedEndServed` |
| Command: text | `TestCSIEndRefusedCommand` |
| Supervisor does not read the mark | `TestSuperviseWarnings` |
| Store failure noted; `ClaimIO` while ending; command without `nfs_csi`; `uncertain` passed on | **None** (N6) |

Also run: all tests of `admin`, `csirecord`, `csihost`, `csihostapi`, `nfsfront` and `csidriver`; the
first three with the race detector; the CSI and supervisor tests of `daemoncli` twice (one failure,
N5); `go vet` for FreeBSD on the four changed packages; the document checks on `03f4a0dd`. This
report is not in `docs/Index.md`, so `doc_index.py check` complains on this branch.

## Not checked

- Anything on the lab, on FreeBSD or ZFS, or with a real guest or a real power cut. Crashes were
  simulated.
- The base `387a80b`, and the other tests of `daemoncli`.
- `guest_vm` with a real VM process.
- That a real guest drops its unwritten pages at the first IO. The design assumes it.

BLOCKED (round 1, `03f4a0dd`)

# Round 2: `62fd3375`

Reviewed: only the fixes in `62fd3375` and the merge `b286b863` of `main` with `cc5`.

## Verdict of round 2

B1 is closed, and so is point 3 for every stage that has the mark. The merge is right and its hook
works. No ordinary `Unstage` is refused wrongly. Two rare paths beside point 3 are left (R1, R2). In
both the stage has **no mark** although a daemon met `r1`'s claim. Neither comes from these fixes.
R2 deserves a task of its own.

## B1

The five steps of round 1 are now a test, with and without a restart and an earlier `Unstage`. I also
ran **every order of four events** after the mark, 28,561 in all. The events were: restart, settle,
`Unstage` under the recorded and under the reported authority, the short statement, the short
statement cut off during the revocation, a guest reboot, a `Stage`, and a change of the claim to one of
five: names `s`, older and free, older and this store's own, held by `r1`, gone. Tried, in all of them:

- the stage ended without the longer statement only while the claim was `r1`'s (1,355 times);
- the claim that names `s` was never freed, and nothing was served;
- afterwards the longer statement always ended a stage that was left (where the claim was gone, after a
  claim was there again).

## Point 3

**Is there a stage that nobody can end?** Not among those orders. A marked stage that stays
`releasing` after a refused `Unstage` is ended by the command, also after a restart. A missing claim
must be restored first, as documented. A claim with this stage's generation but another view or boot
is refused with both statements (read). That is a contradiction in the records, already listed as open in `CSI.md`.

**Is an ordinary `Unstage` refused wrongly?** No. Without the mark the path is the same code as before.
With the mark, all of it tried:

| The claim | `Unstage` under the recorded authority |
|---|---|
| Held by `r1` | Ends the stage, leaves the claim. Also with `r1`'s `Highest` below `s`, where it was refused before (read) |
| Free, `Highest` of `s` or more | Ends the stage |
| Free, `Highest` below `s` | Refused; it was refused before too |
| Names `s` | Refused: the change |

A planned restart does not set the mark, so a readopted stage unstages as before. A repeated call after
the end is still a success. A retry of the driver against a marked stage gets `claim-mismatch` until an
operator acts; the driver cannot begin one, because `Status` names no authority.

## Non-blocking

- **R1. The full record file.** `csihost/backend.go:455`. If the mark does not fit, only the daemon's
  memory knows of the refusal, and `Unstage` does not look there. Tried: the claim names `s` again, the
  publications are removed, and an `Unstage` before the next pass (at most 1 s) frees the claim while
  `r1` may be staged. It also needs the old authority, so it is very unlikely. *Fix (tried):* in
  `Backend.Unstage`, if `b.refused(cur) && !cur.Refused`, call `withhold` first and stop if it
  fails. Then the call is refused, and the tests of `csihost`, `nodemount` and `csidriver` pass.
- **R2. A stage that was already ending gets no mark.** Tried: an `Unstage` is recorded but its
  revocation fails; the claim goes to `r1`, and a restarted daemon sees that ("held by another worker:
  r1"); the claim store comes back and names `s`; the daemon readopts; the node's **ordinary repeated**
  `Unstage` succeeds and frees the claim. The next `Stage` here serves beside `r1`. Here `Status` does
  name an authority, so the driver does this by itself. It needs an unfinished end and a claim store
  that is replaced and restored meanwhile. It was so before `fc5` (read), and if no daemon looks in
  between, nothing can notice it. *Suggested:* let a look that finds the claim held elsewhere mark a
  `closing` stage too, so that only the command frees a claim that names it again. Not tried.
- **R3. The longer statement can be impossible to make truthfully.** It says "no other host has **or
  had** a stage since". Tried: `r1` had stage 1 of a newly provisioned claim and released it, while this
  host's refused stage is 2. The claim is free with `Highest` 1, so the short text is refused, and the
  longer one is false. An honest operator is stuck. For exclusivity it is enough that no other host has
  a stage **now**. Change the text, or say in the procedure what to do.
- **R4. An older claim of this store's own.** After the longer statement the refused stage is gone, but
  if that claim names an earlier stage, every later `Stage` is refused, and no command frees it (tried).
  It fails closed. The sentence "It stays" in the table could say that the volume stays blocked.
- **R5. Two halves of the new condition have no test** (`csirecord/refuse.go:104`). It can cover only
  free claims, or also those of other workers, and no test fails. The first matters: a claim of this
  store with only unproven stages can be taken again. Two more rows in `refusedEnds` are enough.

## The three changed tests

| Test | Old expectation | Wrong? |
|---|---|---|
| `TestClaimIO` | `Unstage` frees the restored claim | Yes: `r1` was still staged. The end was only a means there; what the test is about is unchanged |
| `TestUnstageAfterIO` | The same, then a new stage serves | Yes: it served beside `r1`. Now `r1` releases first, which is the case where it is right |
| `TestClaimSeenHeld` | The same | Yes, but less plainly: `r1` had released, so freeing did no harm there. This host cannot tell that from the case above, so refusing is right |

No coverage was lost: `TestUnstageFreesNoRestoredClaim` and `TestCrashInUnstageOfRefused` have the
opposite expectation.

## IO while the authority is being revoked

`TestNoIOWhileRevoking` notices when the order is undone: with the gate refused before the revocation it
failed 20 times out of 20. Without the change it passed in every run here. If the gate is left as it was
during the wait, no test fails. That is harmless: the revoked authority already gives JUKEBOX.

## `TestSuperviseClaimIO`

50 runs out of 50 passed, in 136 s, on 4 processors while the race detector and the undone rules ran
beside it. The `kill` that raced with `daemonGone` is gone.

## The merge with `cc5`

- `nfscsi.go`: the hook is set in `build`, after the backend exists and before the admin socket starts, as
  on `main`. `TestReviewRefusalIsLogged` drives the metric through 0, 1 and 0 in a running daemon. It
  fails if the hook is lost, and also if the hook is there without `guest_vm`. Tried.
- The client's address reaches the observer in the daemon and in the supervisor's check. Read.
- A `Stage` of a marked stage is refused before the guest is proved, so it does not change the metric. Read.
- `CSI-records.md`: the summary names the sections of both sides.
- A trial merge with today's `main` has no conflict.

## Each rule undone in round 2

| Rule undone | Noticed by |
|---|---|
| Older claim, short text enough | `TestOlderClaimNeedsBothStatements`, `TestCrashInEndRefused` |
| Longer text needed also with `Highest` of `N` | `TestUnstageAfterIO` and 2 more |
| Claim names `s`, short text enough | `TestUnstageFreesNoRestoredClaim` and 4 more |
| `Unstage` frees a restored claim | `TestUnstageFreesNoRestoredClaim`, `TestCrashInUnstageOfRefused` |
| `Unstage` never ends a marked stage | `TestUnstageBesideTheHolder` and 4 more |
| Overtaken end called rejected (N3) | `TestEndRefusedOvertaken` |
| Log promises JUKEBOX beside refuse-all (N4); store failure not noted (N6) | `TestUnwrittenMark` |
| `ClaimIO` while ending (N6) | `TestBrokenOffEndKeepsIO` |
| IO while revoking (N1) | `TestNoIOWhileRevoking` |
| Hook `guestRefused` | `TestReviewRefusalIsLogged` |
| Hook of the command or of provisioning lost | The daemon crashes at the start of the tests |
| Older claim only if free; or also another worker's | **None** (R5) |

Also run on `62fd3375`: `csirecord`, `csihost`, `admin` and `csihostapi` three times with the race
detector; the CSI and review tests of `daemoncli`; `go vet` for Linux and FreeBSD; document sizes and links. All pass.

## Not checked in round 2

- `daemoncli` with the race detector (it runs at the author), and its other tests.
- `cc5` itself, `guest_vm` with a real VM, the lab, FreeBSD, a real guest.
- R2 through a real daemon and driver; it was tried with the backend alone.

PASS
