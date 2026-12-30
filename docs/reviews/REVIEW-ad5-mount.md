# Review: a mounted volume over a takeover (ad5)

2026-12-30, by an independent reviewer (an agent that did not write the change). Object: the key
`all_origin_nfs_lab_takeover` ([Over a takeover](../design/Lab-mount.md#over-a-takeover)).

**Verdict:** no wrong answer, no loss, nothing done twice, no second node that serves. Not to be merged before
finding 1 is cured. It is cured, with the cure that the reviewer proposed and tried.

| # | Severity | Finding | What was done |
| --- | --- | --- | --- |
| 1 | MEDIUM | A daemon at C did not stop while a change waited at an A that keeps its session and never answers, as with a disk that hangs: `Quit` woke only the calls that already looked for their outcome | `waitForMutation` ends with `Quit`. C ends 2 s after its stop, and the caller gets `NFS3ERR_IO` |
| 2 | LOW to MEDIUM | The text said that under a successor a node starts again. It does, but another launch of B or C serves nothing until the next takeover | Text |
| 3 | LOW | An A that starts before the files of the successor are there was told to begin with new control directories, though the volume lives at B and C | The error names `takeover-base` |
| 4 | LOW | Two log lines were false with the key: "three empty nodes", and "if node A is lost" under a successor | Both lines |
| 5 | LOW | A change that failed on C's own disk ends the mount too, not only a sync | Text |

## Attacked without a finding

- The session with A cut at each of the 13 messages of a MKDIR, while A copied, released, made checkpoints and retired: `TestReviewMountDoubtWhileARetires` (kept with four of the messages).
- A session that comes and goes 29 times under four clients with changes that fail if they are done twice: `TestReviewMountFlapsWhileARetires` (kept with two seeds).
- A whole takeover under SYMLINK, LINK, SETATTR, REMOVE and CREATE, with a client of A in the middle of a change: `TestReviewMountOtherChangesOverATakeover`.
- By reading: the inherited answers, the count of changes and syncs over the change of the authority, the calls of more than one step, the cache of repeated requests, who serves, what `authz` admits, and that nothing changes without the key.

## Not checked

A Linux client, VMs and power cuts; a takeover cut at each single message; by reading only: a takeover that is given up,
a stop of C during one, and a change in doubt that meets a second takeover.
