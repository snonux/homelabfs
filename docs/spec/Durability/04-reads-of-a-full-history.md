# Durability and read freshness, part 4: reads of a full history (task xc5)

> **What:** part 4 of [Durability and read freshness](../Durability.md), new in
> task xc5 (2026-12-23): why a read journals a pin, three ways to read a volume
> whose journal history is full, the choice, and what is built. **When:**
> before changing when a lookup or an open journals a `HANDLE_PIN`.
> **Sections:** The fault; Who needs the pin; Three ways; Decision; What is
> built (the rule in force); Tests; With ub5 and ac5; Not done. This summary is
> not normative; the text below decides.

## The fault

With Trim off the journal history never shrinks. The first lookup or open of a
file in a serving generation journals a `HANDLE_PIN`, the end of its last
reference a `HANDLE_RELEASE`: two operations of the history that writes use
([tiers](02-journal-verification-and-limits.md#known-limits-of-storage-step-s4a-task-m55-2026-12-17)).
Pins stop at 31/32 of a limit, and from there on a file that is not open
answered `NO_SPACE` to a read. Review ec5-1 measured it on the 64 MiB NFS
budget with files of 8 bytes: of 2,270 files on a volume 95 % full 120 could
not be read, 1,144 after one restart, and after a copy and one more restart
**none, for good**. The data was intact and could not be copied out.

## Who needs the pin

A pin matters only for an object without a name: a named object is never
reclaimed, pinned or not. So the question is who reads a file after its last
name is gone.

| Case | What keeps or ends the object | Needs the durable pin |
|---|---|---|
| Unlinked, still open, same generation | The lifetime in memory: a reap skips every object that has one | no |
| The same, then a crash | Handles die with their generation (`STALE`), NFS answers `STALE` for an object without a name, and no name leads there. The pin only keeps the space, until a fenced reclaim that no policy offers yet ([D45-1](../../lab/D45-1-enospc.md)) | no |
| Named at the crash, removed later | The old pin turns the file into an orphan nobody can reclaim | no, it harms |
| Another node takes over | Open handles never migrate to a new owner ([Backing store](../Backing-store.md)), and the old owner is fenced first | no |
| Kernel references that outlive the daemon: the retained 9p bridge | It resumes grants and mappings of an earlier generation under the controlled views; its evidence is the pin | **yes** (frozen) |
| A later live handover of handles, or a second node that serves reads of the home's objects | Would need the home to know the reader | yes, or a message of its own |

The pin is thus a conservative rule for front ends whose references survive the
daemon. The NFS front end has none.

## Three ways

**1. No durable pin for a reader.** A read-only open keeps its object by the
lifetime in memory alone.

- Cost: none in the history; no change of the format, since a missing pin is
  what every journal has for an object that was never opened.
- Risk: after a crash the start reclaims a file that was unlinked while only
  such readers had it open. By the table nobody can reach it. The controlled
  views must keep their pins. Without a reclaim policy nothing is reclaimed.
- An older binary starts such a volume: it sees fewer pins, nothing new.

**2. A reserve that only reads may use.**

- Cost: room taken from writes. One complete read of the 2,270 files is 4,540
  operations, 28 % of the 16,384; a read after each of two restarts makes it
  83 %.
- Risk: it only moves the end. Every `grep`, backup or restart uses it up, and
  then the volume is unreadable again. The front end keeps 1,024 references,
  so a second pass over more files pays again without any restart.

**3. A start for reading only, which needs no history.**

- Cost: a mode of the daemon, its CSI and supervisor wiring, and an operator
  who restarts the volume at the right time. No removes meanwhile.
- Risk: readers of such a start still need way 1, because the read is what
  journals. It is way 1 plus a mode, and helps nobody before the restart.

## Decision

Way 1, in two steps. Ways 2 and 3 are rejected: 2 does not solve it, 3 contains
way 1.

- **Step A, built here:** a read-only open goes without a pin **only when there
  is no room for one**. Nothing changes on a volume that is not full.
- **Step B, proposed, not built:** no read-only open and no lookup of the NFS
  front end journals a pin. Then reads use no history at all, a copy cannot
  fill a volume, and a crash leaves no pinned orphans (D45-1). It changes what
  every volume journals and the rule of
  [Handles and locks](../Handles-and-locks.md), so it wants its own review.

## What is built

`Service.referenced` (`internal/fsservice/execute.go`):

- An open for reading whose pin is refused with `NO_SPACE` before anything is
  journaled succeeds without the pin. The refusal may come from a history
  limit, `Limits.Pins` or the allowance of operation IDs. `Limits.Handles`
  bounds such opens.
- Only with a `ReclamationPolicy`, which the NFS volumes have. The controlled
  views run without one and refuse as before.
- An append that fails blocks the volume, also with `ENOSPC`: then the open
  fails.
- Every later reference of the object tries for the pin again. A lookup and an
  open for writing are refused if it still has no room, as before. The NFS
  front end then answers the LOOKUP without a reference (task 2c5), so the
  whole path LOOKUP, READ works.
- The end of such a lifetime journals no release, and nothing is owed for it.
  The reclaim of a file unlinked meanwhile is owed as always and follows the
  last release. If such a file gets its pin late, its reclaim must cite one
  release more, and that is owed from the pin on (`oweCitation`).
- A remove costs what it did: an unlink and a reclaim. So the
  [256 removes](../../NFS-guest-path.md) of a full NFS volume still hold after
  any number of reads. For this reason the unlink does not journal the missing
  pin late.

No record, field or meaning of a record changes.

## Tests

Red before the change: with Trim off and on, no file could be read after one
restart of a worn volume.

- `TestReadAtEveryHistoryLimit`: a volume filled to each history limit, with
  Trim off, with Trim on, and filled without Trim and then started with it.
  Every file is read twice while serving, after setattrs and lookups used up
  their shares, after one, two and three restarts, and after removes.
- `TestReadWithoutPinOutlivesTheName`, `TestReadWithoutPinAfterACrash`: the
  unlinked file that is still open, without and with a crash.
- `TestOnlyReadersGoWithoutPin`, `TestReaderOnAPoolWithoutSpaceIsRefused`,
  `TestPinFollowsWhenThereIsRoom`: the limits of the rule.
- `TestLatePinOfAnOrphanIsOwed`: the last release reclaims the file with the
  byte limit exactly at what is used and owed.
- `TestRemoveOnVolumeFullOfEmptyFiles` (`internal/nfsfront`): LOOKUP and READ
  of every file after two starts, then the guaranteed removes.

## With ub5 and ac5

ub5 is on main, ac5 is not; nothing here depends on them.

- **ub5** (the pace of the history): with Trim on a history no longer fills by
  writes, so step A is then for volumes with Trim off, the default, and for
  volumes filled that way and opened with Trim on. Under the small limits of
  the tests a trim may or may not come in time, so the tests with Trim on hold
  for both: a fill stops at a number of files, and removes may empty the
  volume. That a trim does come in time is what ub5's own tests prove. Reads
  that journal pins also count towards ub5's steps, so step B would save
  checkpoints.
- **ac5** (objects with more than 4,096 releases): every pinned read adds a
  release that the reclaim has to cite. Reads without a pin add none, so they
  never make such an object. Both change `laterFrames`, in different lines:
  this change counts the release of a held pin only if there is a pin.

## Not done

- Step B, and with it: reads below the pin share still use up history that
  writes need.
- A volume that is blocked, or refuses to start, is not readable by this.
- Nothing ran on the lab.
