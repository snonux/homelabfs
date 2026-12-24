# Report: what is left of G-09, and what r15 can start

> **What:** answers to three questions, on `origin/main` at `2d882c4c`. **When:** before
> r15 or the rest of G-09 is started. **Sections:** Short; 1 G-09; 2 The two branches;
> 3 The task and the order; Checks.

## Short

- With `all_origin_client_io`, CREATE and WRITE are planned and granted. Every other
  mutation is still open. Without the key every REQUEST is refused, as before.
- Public (class 1) documents are **not** what r15 waits for: a transaction never rides in
  a `NormalGrant`; it has its own kinds 40 to 54. That refusal should stay.
- Both blocked branches can go on now. Findings C and D are still right on today's main, the
  branches merge without a code conflict, and the cures have nothing to do with G-09.

## 1. What of G-09 is open

| Part | Without the key | With the key | Where |
|---|---|---|---|
| REQUEST at A | refused, the session ends | planned | `normalnode/carrier_recv.go:252`; `client.go:130` |
| CREATE (exclusive), WRITE | refused | **done**, one volume, O is not A | `client_intent.go:32`, `:61` |
| TRUNCATE, SETATTR, MKDIR, SYMLINK, LINK | refused | **open**, refused before sending | the `default` of `intentOf` |
| UNLINK, RMDIR, RENAME | refused | **open, and needs a rule** (below) | the same |
| Class 1 document | refused | refused | `client_intent.go:85`, `sequencer/machine.go:122`, `frames.go:65`, `allorigin/adapter.go:137` |
| Object with another home | refused | refused | `journal/record/normal_validate.go:151` |
| More than one volume | refused | refused | `client.go:233`, `closure.go:74`, `empty_baseline.go:49`, `catchup.go:242` |
| Calls on A (O = A) | refused | refused | `client.go:302` |

No mount, NFS or socket calls the client path yet, so with the key only tests write through it.

**The part that needs a rule.** `Unlink.Removed`, `Rmdir.Removed` and
`Rename.Source/Replaced/Noop` are resolved by A on its cut, but O compares the grant with its
own request byte for byte (`replication/origin/handlers.go:108`). A does not compare before it
grants (`sequencer/frames.go:68` puts its own intent in). Throwaway test, with the mapping
extended by hand, over the real roles:

| Request | Answer | A's slot |
|---|---|---|
| MKDIR | OK | closed |
| UNLINK naming the right object | OK | closed |
| UNLINK naming another object | `IO`; O: "grant claim differs from the submitted request" | **still open** 0.3 s after the answer; the test did not renew the session |

So a simple extension of the table would let a race between two clients block
all writes, at least until O's session ends and comes back (slice 2a then declines the grant; by reading).

**The claims:** `Planner: k.plan` is right. "G-09 for class 2 documents, both ways" was too
wide: two operations. "Refuses every application write" is true of the adapter and of a daemon
without the key only. "What is left may be only class 1" is wrong: eight more mutations
are left (table above), and class 1 is not needed. "No task names them" was outdated: `9d5` slices 2b and 6e do.

## 2. What can start without the rest

| | `r15-resume-fix` (`05234075`) | `claude/homelab-fs-r15-published` (`c61ccf8f`) |
|---|---|---|
| Finding | C: a restarted memory holder's empty copy counts as proof | D: an empty operation hides a missing half of a rename |
| Still right? | yes: 2 lost frames are enough, an answered COMMIT is gone; 58 of 60 lengths accepted | yes: source or target half replaced by an empty one, both accepted |
| Merge with today's main | clean, 457 commits behind | clean; the two clash only in `REPORT-r15.md` (drop it) |
| Cure tried | `Seal` answers `ErrLost` if its launch is not A or B of the authority: one condition | the set of homes that need an operation instead of their number: 4 lines |
| With the cure | my test of C is refused at `Seal` | all four wrong cases refused, the honest one passes |
| Depends on G-09? | no | no |

Neither branch uses a `RequestDocument`, `normalnode` or a key. The cures here are trials in a
scratch tree and are **not pushed**. For C the review also asks that `Equivalent` names its launch and that
`Recover` refuses a copy without the choice of a result in the journal; do both.
D was shown on the effect check with a hand-made chain; the review showed it on an honest one.

Not tested: transactions on a view with the permanent ledger (`Limits.Ledger`, new on main
since the branches). `ReserveTransaction` answers `STALE` for an ID the ledger knows, so a
resumed COMMIT needs a test there before it is wired.

## 3. The task and the order

**Owner:** `9d5` slice 2b, as a task of its own. r15 needs it only for slice 6 below.

> **Task: the other mutations of one volume through the distributed core (rest of G-09)**
> **Goal.** With `all_origin_client_io`, TRUNCATE, SETATTR, MKDIR, SYMLINK, LINK, then UNLINK, RMDIR
> and RENAME go from O to A as class 2 documents, both ways in `client_intent.go`.
> **First step, before any new operation:** A compares its planned intent (without
> `SelectedMetadata`) with the request's and denies a difference *before* the grant, with
> `Unavailable`: no slot, no effect, the client may try again.
> **Then** O looks the names up at A and puts the objects it saw into the request. O's own check
> stays byte for byte.
> **Limits.** One volume, O is not A. Refused by name: class 1, foreign homes, append, a
> non-exclusive CREATE, SETATTR with "now". No new key, no change of format or of O's check.
> **Proof.** Each operation over three daemons on loopback, read back on both others; every
> errno of the planner; a race of RENAME and UNLINK on one name from two nodes: never an open
> slot, never `IO` without a lost session; seeded histories with `CheckConcurrentHistory`; key
> absent: `TestClientIOKeyAbsentChangesNothing`. Two reviews: the comparison with the argument-only operations; the three others.

**r15, in this order.** All off by default; nothing before slice 9 is built by a daemon.

| # | Slice | Needs |
|---|---|---|
| 1 | Cure C, merge `r15-resume-fix` | nothing |
| 2 | Cure D, merge the published check | nothing |
| 3 | The request wire: Execute, Cancel, status and session from O to A, as own control kinds; A refuses them without the service | nothing |
| 4 | One order for ordinary and phase grants (today `ClaimTransactionOrder` shuts out every ordinary write), library and simulation | 2 |
| 5 | Recovery reads ordinary kind 3 grants in the chain | 1, 4 |
| 6 | Lift the foreign-home half of `normal_validate.go:151` for class 2; permissions at the object's home | 4, 5, **the task above** |
| 7 | Locks, handles and the cache barrier of the NFS front end | 6, `9d5` slice 5 |
| 8 | Kinds 46 and 47, reclaim, checkpoint | 5, 6 |
| 9 | A closure of several volumes in `normalnode`, then the service with its closure gate and disk log (two reviews) | 3 to 8 |
| 10 | Takeover in the daemon; then the key and the socket | 9, `ad5` |

Slices 1 to 5 need nothing of G-09. 1, 2 and 3 can run side by side.

**Defaults taken** (fail closed, smallest scope): class 1 stays refused in `NormalGrant` and
in the 3.0 `Request`; O's check is not loosened; the Class half of `normal_validate.go:151` is
never lifted; the new wire comes as own kinds, not as a wider `Request`.

## Checks

- Branch `r15-g09-look`: six documents corrected, no code. Index, sizes and links pass;
  `quickset.py` PASS (354 s, a little over its five minutes on this machine).
- Main: the client path's tests with and without the key, and the refusals of class 1, pass.
- Both branches merged into main, with both cures, `-short`, no `-race`: `origintxn`, `verify`,
  `record`, `logicalview`, `simtest`, `txconformance`, `selection` and the transaction tests of `fsservice` pass. Not run: the
  other `fsservice` tests, `normalnode` and `daemoncli` on that tree.
- Left as it is, since code was out of scope: the comment in `allorigin/adapter.go:19-25` calls
  the grant for application writes "the next step".
