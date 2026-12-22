# Durability review: task ib5, first slice

Reviewed: code commit 3a7b6388 on `claude/homelab-fs-task-tpout9`, against its
merge base with `main`, e62cbb55. Report only; no code was changed.

**Verdict: BLOCKED** by one finding (B1). It loses no acknowledged frame, but it
stops a stream for good that the merge base goes on with. I found no way to
lose, reorder or duplicate an acknowledged frame, and no way to remove an intent
or spool file that something still needs. Nothing in the daemon turns retention
on, so no running system is affected.

## BLOCKING

### B1. The reserve refuses the frame that would finish an open transaction

`ReserveRelease` refuses every `Append` alike (`origin_source_reserve.go:33`),
also the choice, result or acceptance of a transaction that is already open.
Two rules then lock each other:

- while a grant is unresolved or a decision is open, the loop trims nothing
  (`internal/normalnode/retention.go:382`);
- the frame that would resolve it is refused until a trim frees an instance.

The release frames' 16 places stay free and unused.

**Steps, retention loop.** Instances of 20 frames, at most 2. The stream holds
30 frames, so 10 places are free. A grant is unresolved until this node appends
its choice. Start the node with retention on and append the choice.

| | choice | trims in the next 50 passes |
|---|---|---|
| merge base | accepted at the first try | 1 |
| 3a7b6388 | `ErrLimit`, 145 tries in 3 s | 0 |

The checkpoint in this probe is a fixture that lists the grant as unresolved
until the choice is in the stream.

**Steps, real `origin.Origin` on a real rolling source.** Same limits, 23 frames
in the stream. The operation's fragment takes place 24, the last one the reserve
allows. Then the prepared acceptance arrives.

| | COMMIT | operation | next `Submit` |
|---|---|---|---|
| reserve off | written | Committed | accepted |
| reserve on | `durable outcome uncertain: journal segment limit` | Uncertain | `origin: gated` |

So `ErrLimit` is not harmless to the real writers, as
`Checkpoints-W3-cleanup.md` says ("does not poison the source; appends go on
after the next trim"). That holds for `OriginSource` only.
`StreamAllocator.place` and `Origin.place` treat every append error as an
uncertain sync and gate the whole stream until recovery. A restart with
retention on does not help: the choice is refused again.

The merge base has the same dead end at the hard bound. This change moves it 16
frames earlier, also for a stream that is already inside the reserve when
retention is switched on. Way out today: start without retention, let the
transaction finish in the free places, then switch retention on.

**A fix needs both parts:**

1. Frames that finish an open transaction may use a bounded room of their own,
   or no transaction is admitted unless its remaining frames fit. The document
   already leaves a second reserve open, but only for receiver checkpoints.
2. A refusal before any write must be told apart from an uncertain sync in the
   two `place` functions, or the document must say that it gates the stream.

Tests: the two probes above.

## NON-BLOCKING

- **N1. Guards without a test.** These mutants survive (table below). The first
  matters most: if `writeIntent` also removed the intent on `ErrExist`, a reused
  lease would delete another trim's evidence, and no test would fail.
- **N2.** If `Start` fails after `ReserveRelease`, or the node is closed, the
  caller's source keeps refusing at the reserve. `ReserveRelease` says so, but
  `RetentionOptions` should too.
- **N3.** If the last instance holds fewer than 17 frames, or too few bytes, it
  takes no ordinary frame at all. This is documented. With 2 instances, half of
  the stream is then unusable; a start-up check or a log line would help.

## The five questions

**1. Append reserve.** The arithmetic is right. I compared it with a brute-force
model on 250 random streams (1 to 24 frames per instance, 2 to 4 instances,
random fill also past the reserve, spooled frames in between): 1147 appends
accepted, 6348 refused, no difference apart from the documented whole-instance
rule (N3). A refusal writes nothing and the stream reopens. A release frame fits
in 1024 bytes. A stream already past the reserve still takes release frames
while places are left; a completely full one does not (documented). It does
refuse an ordinary append that must succeed: B1. With retention off nothing
calls it.

**2. No second undischarged release.** I found no new permanent block. The check
asks the current replica set, so a removed or relaunched replica does not hold
the old frame. A matching release is still used first. A replica that misses
frame n would also miss a later one. A checkpoint that changes in every pass
still prevents trimming, as documented.

**3. Cursor below a trimmed base.** It hides no gap. `ErrReleased` comes only
from a base that a verified anchor names, and the receiver goes on from a new
base only in its own stream, never in a foreign copy. Probe: a checkpoint is durable but was not
scanned, and the trim removes it unread. It stays pending, with and without a
crash; a missing foreign frame is still reported as a hole; the next checkpoint
is right.

**4. Intents and spool files.** Nothing reads an intent to decide. I failed two
releases with cleanup before and after at every mutating step: one failure or
all later ones, with and without a crash, three data-loss modes, 732 cases.
Every retained frame stayed identical, every next lifetime finished the trim, no
spool file was left. Resync files have other names and stay. The cleanup runs on
the loop's own goroutine, so never beside its own trim.
*Unknown outcome of a failed intent:* safe. The trim stops before its anchor and
before the first unlink. If the unlink is lost, a whole or torn intent stays,
which permits nothing.

**5. `InstallResync` bounds.** Both checks come before the first write and match
the opener's rule. A refused copy stays usable and reopens. The tests cover
anchors, instances, a remnant and the case without a short seal.

## Mutants

45 mutants ran: 35 killed, 10 survived. Three of the killed ones (cleanup off,
only once, not retried) fail by the 60 s test timeout and not by an assertion.

Killed: every term of the reserve (on/off, spooled exempt, one instance, roll,
seals, remnant, frames, bytes, frame size), its call in `startRetention`,
`ErrReleased`, the receiver's rebase, all `InstallResync` terms, the second
release check and its result, the intent's removal, the spool name pattern, the
directory sync, and most guards of `RetireIntents`.

| Survivor | Judgement |
|---|---|
| intent also removed on `ErrExist` | test missing (N1) |
| intent removal with the cancelled context | test missing |
| `RetireIntents` without the RELEASE basis check | test missing |
| `RetireIntents` without `Last.Sequence < top.First` | covered by the release check; no failure found |
| an unreadable intent stops the cleanup of the others | test missing; the document promises this |
| newest release taken from any stream | test missing; matters only when copies are trimmed |
| `ErrNotExist` hidden after some files were removed | test missing |
| cancelled context not checked between files | harmless |
| cleanup in every pass | only slower |
| receiver keeps the old instance list after a rebase | only the checkpoint budget is counted too low |

## Default path

Unchanged with `Retention` nil: one more boolean per append and one comparison
per cursor step. Two changes also apply without retention, both only in edge
cases: `InstallResync` refuses at its bounds before it writes, where it used to
leave a copy that no longer opened; and a cursor below an anchored base reports
`ErrReleased`, where it used to read a missing file or a leftover lower run.

## Checks

| Check | Result |
|---|---|
| `-race -count=1`, 4 changed packages and all importers, 55 packages | **incomplete**: stopped on request, since the fix for B1 changes the code and the next round runs it again. 4 reported, all pass: `journal/segment`, `normalnode`, `replication/receiver`, `retention` (the changed ones). The other 51 have no result |
| build, linux and freebsd | pass |
| `go vet ./...`, `gofmt` | clean |
| `golangci-lint`, whole repository | 10 issues, none in a changed package |
| docs index, links, sizes | pass |

Not checked: the lab, real disks, and a run with retention wired into the daemon
(no such wiring exists).
