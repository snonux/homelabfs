# Review of ad5, slice T18: the successor authority on disk

Independent safety review of 2026-12-27, commit ae40937f (`ad5-t18`) against its parent. Report only: no product code or
spec text changed. My tests: `internal/normalnode/review_ad5_t18_test.go`. Where one names a finding it holds what the
code does today, and the cure turns it round.

**Verdict: PASS with conditions.** The merge needs none of them, as no daemon calls the library. T12 needs findings 1, 2, 3,
4, 6 and 9. I found no way in which a start takes the installed authority without etcd naming it, and none in which a crash or
a power cut makes it take something else than what etcd names.

## Findings

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 1 | **High once wired** | **The lineage rule does not see a skipped authority.** The installed file stays the first authority for good, and naming it counts as descent for ever. After S1 was activated and chosen, a second takeover that names the *first* authority as predecessor passes `Reserve`, `Store` and `Activate`, and `Choose` takes it. What was acknowledged under S1 is in no survey. A stored predecessor is not compared with the installed file either, so once that file is replaced an older one beside it vouches for a fork | before T12 calls `Store` | [Part 01](../spec/Takeover/01-recovery-unit-and-restart.md#owner-and-authority-discovery-g-06) asks for the authority **and its activation evidence**; only the first is kept. Keep the activation that a start or `I5` saw, synced, with its lineage. `Store` and `Choose` then want a chain back to the last one that was activated. `D1` compares its predecessors with etcd's activation too; no `D1` for a crash takeover is built yet, and `Reserve` does not do it |
| 2 | **Medium** | **The bound is a trap.** Files of takeovers that succeeded count too. After 16 takeovers, or restarts of A, which are takeovers, the next is refused at `I3`: behind `C1`, so the old authority is closed and the volume stands until a person deletes files. The error says that an operator must look, and no text says which may go. Deleting the predecessor of the active one holds the node | before T12 | Ask for room before `D2`. Remove, in `Store`, what has a lower epoch than the activated one and is not named by its lineage (tested by hand: enough, and the node goes on). Leftovers above it may go only if etcd's reservation is not theirs |
| 3 | Medium | **A damaged predecessor holds a node whose named successor is whole.** It may: this is the safe side, and G-06 asks for the descent. But the hash that etcd gives proves the successor's bytes, and `I3` had compared the predecessor, so the hold protects little. No text gives the way out, and a repeated `I3` never cures it, though it brings the right bytes | before T12 | Text and status: move the file away, store the same bytes again from another node (tested). Or `Store` does it itself, keeping the damaged file under another name |
| 4 | Medium | **The choice can be old when it is used.** `Choose` reads etcd once and returns no revision. If the floor was completed before `I4` and the choice made before it too, the floor lets the old authority act at a node that had no `C1` | before T12 | T12 completes the floor from a grant that is read **after** the choice, and chooses again when the floor refuses. Return the attempt and revision, so that the caller can compare. What is left between that read and the install is closed by `C2` or `C3` only |
| 5 | Low | The text says that after a failed sync this process stores nothing more. After the failed sync of a *new* file's bytes it does. That is safe: the next try writes another file | with T12 | the text |
| 6 | Medium | `follows` compares neither `FenceLineage` nor `ManifestVersion`. A successor that lost its predecessor's fences is stored and chosen. `origintxn` relies on it that each successor inherits them all; without that a node that came back can count as fenced, which its own comment calls a lost commit. No code checks it, `checkSuccessor` (`I1`) included | before T12 | the predecessor's fences are a subset, the manifest version is higher; also in `checkSuccessor` |
| 7 | Low now | A node that one authority left out, or that was away at its `I3`, can store no later one: it may not store the one that it missed, and without it the next has no known predecessor. `SEQUENCER` waits for every node of S, so not in the first version. `PARTNER`, `PLACEMENT` and `ADMIT` let such a node come later | before T14 | a chain of authorities from a peer, each proved by the hash in the next one's activation |
| 8 | Low | The new names are 75 bytes longer than the authority file's. An authority file name that leaves no room is found out only at `I3` | with T12 | refuse it in `NewSuccessorFiles` |
| 9 | **High once wired** | After an `I3` without `I4` the node refuses each later attempt: the report of the second session, below | in T12 | below |

Text, with T12: the table in part 06 has no row for a named successor that does not descend. G-06 says `QUARANTINED` there;
the comment in `successor_choice.go` calls every error a wait. `ErrActivationMixed` is called refused, but it also comes from an
`I4` between two reads and then passes at the next look (tested), so T12 has to look again.

## The questions

- **Does the lineage rule hold across a second takeover?** If each names the activated one before it: yes. If not, nothing
  notices (finding 1). **A superseded attempt:** its leftover holds nothing and cannot be activated. It is accepted as a
  *predecessor*, though, as the disk does not know that it never was one.
- **The bound of 16:** yes, a trap (finding 2).
- **A damaged predecessor:** it may hold the node, but not without a written way out (finding 3).
- **Between the read of etcd and the use:** yes, it can change (finding 4).
- **A new process after a failed fsync:** it is told that all is synced and answers `I3`, though the name may be lost. After a power
  cut the node then waits with `ErrSuccessorAbsent`; it never takes the old one, and the same bytes stored again end it. The bytes are not
  at risk, as they were synced before the name existed. ZFS does not fail a sync in that way. Accepted.
- **Grant and activation:** they need not be compared here. `I4` writes both in one transaction, and the floor holds the grant's
  epoch against the authority. That is only true with the order of finding 4.

## The report about rule 3 of part 16

**True, with a test** (`TestReviewAd5T18AnAttemptThatDiedBehindI3`, `TestReviewAd5T18NoOtherNameHelps`). After `C2` and `I3`, and without
`I4`, a node answers `D3`, `D4`, `C1` and `C2` of the next attempt about the old authority with `PERSON(unknown-predecessor)`. The rights that
`I3` made under the successor admit; the readiness gate stands before clients, but no step closes these rights. To name the successor helps only where
`I3` came, and both names in one ask are refused. "For good" is not quite right: after a restart the node has the old authority from its disk, is held by its
promise, and answers. But that is a new launch, and the one before it then needs a proof of its end.

**T18 has nothing to solve; T12 has.** T18 gives the means: if `I3` only *stores* the successor, the same node answers the next attempt, and there
are no rights under the successor (the second half of the same test). So for T12:

1. `I3` stores and answers. The successor goes into the roles only after a read that shows `I4`, by `Choose`.
2. Rule 3 says that a predecessor is gone since its successor is here, "so its attempt has ended or is wrong". That is true only of an *activated*
   successor. The text has to say so.
3. Then the other side: `I4` was written and the controller died. The next attempt names the successor, and a node that still has the old one in its
   roles does not know it. Such an ask has to make the node look at etcd again, not answer `PERSON`.
4. If T12 keeps the install at `I3`: `C2` about the old authority must also close every right of this launch under a successor that was never activated.

## Attacks that found nothing

A rename that is cut between link and unlink (UFS): the start refuses two links, the repeated `I3` cleans up. I4 between the reads of two
volumes, with and without an activation before. The way of two attempts with the coordinator's own records. Read only: links, pipes and
directories at the names; a successor that names itself; two `Store` at once.

## What ran, what did not

My 14 tests, once plain and once with `-race`; `go vet` for Linux and FreeBSD. Not run: the author's tests, any whole package, a FreeBSD
VM, a real power cut, a real etcd. Not judged: who brings the bytes to a node, the recovery of `repair-journal`, which refuses the new names today (the author says so, and
`journal_control.go` shows it), and a full disk at `I3`.
