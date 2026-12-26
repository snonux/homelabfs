# Eighth review of cl5: cl5-traces at 0b449276

**What:** the cures of S1 to S7 (7a1449e0 and 0b449276), with main 87ad30d6 merged in. 2026-12-26.

| Question | Verdict |
|---|---|
| The branch to `main`, the tool still forbidden on data that is not disposable | **PASS with conditions** (U1, U2, U4, U6) |
| The list of losses to the owner | **BLOCK**: three ways are missing (V1 to V3) |
| The tool on any data that is not disposable | stays forbidden |

**Tests:** branch `cl5-review-8-tests`, `cl5_review_8_test.go` in `daemoncli`, `normalnode` and `receiver`, and `cl5_review_8_linux_test.go`. `TestRcl8U*` and `TestRcl8Z1*` are findings and red; the others are guards. No product code changed.

**New:** I ran ZFS itself, 2.2.2 on Linux in a local virtual machine, not FreeBSD's. No host was contacted.

## Conditions

| | What | Due |
|---|---|---|
| U1 | A copy with an unconfirmed cut end is no damage, also if the end could not be set aside; the other copies do not close for it | before the merge |
| U2 | One failed read of the closure checkpoint is no damage of a cut copy | before the merge |
| U4 | A limit is no damage of an own journal either | before the merge |
| U6 | `Holds` marks only for a frame that this copy still has to have | before the merge |
| V1 to V4 | The list names them, in the plan and in the spec | before the owner is asked |
| U3, U5, Z1 | Cured, or named under the price | before the owner is asked |
| FreeBSD | S1, S3, Z1 and one whole repair on FreeBSD's ZFS | before the tool is used |

U1, U2, U4 and U6 are due with the merge because the daemon does this without the tool, and a trace is for good.

## 1. S2 to S7: cured, and the opposite fault

| | Cured? | A healthy disk marked for good? |
|---|---|---|
| S2 | **yes** | yes: U1, U2, U3, U5 |
| S3 | **yes**, also on ZFS | yes: Z1 |
| S4 | **yes** | yes: U3, U4 |
| S5 | **yes**; I also cut the power at every step of a start that sets an end aside, with an own journal cut too | none found |
| S6 | **yes** | none found |
| S7 | **yes** | yes: U6 |

On `main` (87ad30d6) none of the findings in `receiver` occurs: they come with this branch.

**U1 (medium). A power cut, and no room to set the half frame aside.** `noteDamaged` spares a cut end only if `rolling`. If the open may repair and the move fails (`ENOSPC`, `EDQUOT`), the same half frame is damage. The noting fails for want of room too, so **every copy of the node closes until its next start, also after there is room again**; on `main` only the cut one does. The next new copy then makes the trace. How far this reaches: on a dataset that is full from the beginning, a start cannot make its own journal and does not come this far. By reading, it takes one that fills up later, and a new round (a new authority) in the same start.

**U2 (medium). The same power cut and one failed read.** `openCut` asks the closure checkpoint once about a cut copy. If that read fails, the trace is made at once. The second look finds a clean cut end and is not used, again for want of `rolling`.

**U3 (medium). Errors that are not the disk's.** `EMFILE`, `ENFILE`, `ENOMEM` and `EACCES` fail twice as easily as once, since the second look follows directly. A daemon with too few files marks a whole disk for good, for a copy and for an own journal. *Cure:* leave these out. A pause between the looks, as `storeReads` has, also helps with a slow disk.

**U4 (low). A limit.** The spec says that it is no damage. `noteDamaged` holds to that, `SharedJournals.Damaged` does not.

**U5 (low). A power cut that leaves zeros.** ext4 and xfs can keep the length of an unsynced file and zeros in it; the repository's own simulator does so (`vfs.Tear`). Such a copy did not open before either; now the disk is marked too (128 of 150 cuts). ZFS does not do this to a frame written at once. Name it.

**U6 (medium). `Holds` is asked for a frame that it should not have.** A trim removed the frame on purpose, or the asker names another hash: the copy is whole, and the node is marked. Shown with a real trim. Today's caller is the release of the memory role, which reads without a lock; by reading, a release that runs behind a trim would do it, which I did not produce.

**Z1 (medium). A power cut in the first seconds, on ZFS.** After a power cut ZFS replays its log, and the replay of a rename is a new rename that sets the change time anew. On real ZFS: record made, reset directly after it, pool imported. `born` had the time of the import, and the refusal calls the disk "a copy of a journal". One transaction group later (about 5 s) it is safe. ext4 and btrfs keep the time. The price names only a first start that was killed before the record was whole. *Cure:* name it. Or let the next start write `since` anew while the disk has no frame; not tried.

**Cure tried in a copy:** without `rolling`, with the errors of U3 left out for copies and a limit for own journals, U1, U2, U4 and U3 for copies are green. It is **not** good as it stands. It loses a real sign: a cut end behind a frame that is not the one this node confirmed (`TestCutEndAndAClosureCheckpoint`, "another one before was covered"), and that test also counts one question to the store. So: skip only if the confirmed frames before the end were read and fit.

## 2. The change time of `born`

| Attack | Result |
|---|---|
| `cp -a` onto a new ZFS dataset | same number (3), other time: refused |
| `zfs rollback`, `zfs send` and `receive`, `zfs clone` | number and time stay: fits |
| `zpool checkpoint` and import with a rewind | fits (V2) |
| A copy of the disk image below | fits (V1) |
| tmpfs (your test), ext4, btrfs | hold what they promise |
| ext4 with whole seconds | **the record fits**, also after a new mount. The spec says that such a disk is out for good; that is wrong |
| `chmod`, `chown`, a hard link made and removed | refused; the link is not named |
| **A backup with `tar --atime-preserve`** | **refused: a program that only reads takes a healthy disk out** |
| A restore on the same host | a new time: refused |
| A clock set back or forward | nobody compares two clocks, so a step alone does nothing. To forge the time the clock must hit it: to the nanosecond on ZFS, hopeless; to the second on a file system with whole seconds, possible (by reading) |

**Format 10:** the programs of 81f0d797 and 3a855203 refuse a disk with this record; the first refuses the witness too, this build theirs. (With 3a855203 `TestCl5Format8AndOlderBuilds` is red only for its words.) A disk that 3a855203 began has no `since` and is refused.

## 3. S1: can nothing tell it?

On the disk alone: right. **But in most cases the plan tells it already.** It compares the end of each journal with the copies on the other disks (`shorter`). As soon as one other node has one frame that B wrote after the snapshot, B is refused, at once and after a new start (`TestRcl8S1_AnotherNodeHasWhatBWroteSince`). The checkpoint in which B confirms a frame is such a frame. What is left: B secured the frame, and nothing that B wrote after the snapshot reached another disk that still has it. The text should say so.

| Sign | Finds | Cost |
|---|---|---|
| Ends of the copies on the others | all but the gap above | none, it is there |
| **At a clean stop the daemon writes the end of each journal and copy into the control directory; the witness and the next start compare** | every rollback of the journal alone after a clean stop, which is when an operator does one | one file and two syncs at each stop, nothing while it runs |
| The same at each receiver checkpoint | also after a kill, up to the last one | two syncs more at each checkpoint |
| A counter of the starts at the other nodes | nothing here: there was no start | not worth it |

I recommend the second one, but not as a condition. No sign on B tells journal and control directory set back together; there only the first row helps.

## 4. The list as the owner reads it

Cases 1, 2, 4 and 5 are true. Case 3 and "closed by the birth record" are not complete, and the plan says "no check here sees it, if" and then lists five cases, so the owner takes them for all.

- **V1 (high). The disk below is set back or copied.** If the node is a virtual machine, a snapshot of the host, or its replica, brings the whole disk back, with every number and time. That is how `docs/Lab-replication.md` recovers a node. The list speaks of `zfs rollback` and `zfs send` of the node's data, and the check sends the person to "the snapshots and the history of every pool". The guest's pool has no line about it.
- **V2 (medium). A pool set back without a snapshot:** `zpool import --rewind-to-checkpoint`, shown; `zpool import -F`, which drops the last seconds, by reading. The list says "to a snapshot".
- **V3 (medium). The journal alone as a copy:** `zfs send` or `zfs clone` of a snapshot since the last start, also on the same host. Case 3 says "both are a copy on another host". Only the check above it is wide enough.
- **V4 (low). "An older version is closed"** holds for versions without the record. A build of this branch before 7a1449e0 writes its `launch` and leaves out S2, S6 and S7. None was released; say so, or give the record a new name.

**Proposal for case 3:** "A node's disk was set back in time or is a copy, by any means that keeps file numbers and times: a snapshot, a clone, `zfs send`, a pool rewound at its import, or the disk of a virtual machine set back or copied by its host. Its journal alone, if that is from after the node's last start; its journal and control directory together, from any time. Often another node's copies show it; not always." And in the check: "the snapshots and history of every pool, **and of the host below it**".

**The price** lacks a power cut in the first seconds (Z1), a backup that puts back the read time, a hard link, and U3 and U5. The sentence on nanoseconds is wrong.

## 5. To `main`?

**Yes, after U1, U2, U4 and U6.** `journal-repair-tail` still needs its flag for disposable data.

Is the daemon without the tool changed so that a healthy node could stop? I found no new reason not to start: an error of the record is a warning. **One new way to stop is U1:** all copies of a node close until its next start. A trace alone stops nothing in the daemon. The rest is a mark on a healthy disk that nobody can take back.

## Runs

- golangci-lint 2.15.0 (all issues shown): nothing in the new tests. shellcheck 0.11.0 was there; no script changed.
- Quick set of 747881f0 (0b449276 with my tests) against `origin/main` 87ad30d6: only my U and Z tests are red.
- The 15 packages that use a changed one, whole and without `-race`: only my U and Z tests are red; all `TestWho*` in them are green.
- `-race` under load, 200 times: `TestRcl8S1_*` with the real daemons, green each time; `TestRcl8U6_HoldsIsAskedForATrimmedFrame`, red each time, as it is meant. No data race. The other new tests start no goroutine of their own and ran without `-race`.
- The tests on ext4 and btrfs need loop devices and the right to mount, and are skipped without.
- ZFS: Ubuntu's kernel 6.8 with its ZFS 2.2.2 in QEMU, one run of each state, with the code of this branch (`TestRcl8OnAnotherFileSystem`). The start script is on no branch.
- **Not run:** FreeBSD, the daemon on ZFS, a really full dataset with the daemon, `zpool import -F`. U1 is shown in the receiver, not with a daemon.

## Attack first in the next look

The cure of U1 and U2: does it still mark a disk whose copy ends in a cut frame **and** has lost or changed something before it?
