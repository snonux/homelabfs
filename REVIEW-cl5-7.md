# Seventh review of cl5: cl5-traces at 3a855203

**What:** step 2 of the cures, the birth record of a disk and the table of places that learn of a loss, against cl5-l1 at 81f0d797. 2026-12-26.
**Verdict: PASS with conditions.** The birth record is a good idea and closes what it was made for: the unmounted dataset, the emptied or replaced disk and the older build. **But the owner cannot be asked yet.** The list promises more than the program does (S1, S2, S3), and one ordinary power cut can now put a node out of every repair for good (S4, S5).
**Tests:** branch `cl5-review-7-tests`, `cl5_review_7_test.go` in `internal/daemoncli`, `internal/normalnode` and `internal/replication/receiver`. `TestRcl7S<N>_*` are findings and red, the others are guards. No product code changed.

## Conditions

| | What | Due |
|---|---|---|
| S4 | An earlier start that wrote no frame is not damage | merge |
| S5 | A copy with a cut end is not damage while an own journal is cut | merge |
| S2a | A changed byte in a copy is a doubt, like a missing frame | merge |
| S2b | A read error of a copy: a doubt if it stays, or named in case 2 | before the owner is asked |
| Texts | What S1, S3 and S6 say of the spec and of the plan's text is put right | merge |
| S1, S3 | Case 3 of the list names both, or the record tells them apart | before the owner is asked |
| S6 | The copy of an origin that left: noted, or named in case 2 | before the owner is asked |
| S7 | The table gets the places that the words miss, and says what it cannot find | before the owner is asked |
| ZFS | S1, S3 and one whole repair on real ZFS datasets | before the tool is used on anything |

## Findings: a frame that a node had secured is cut, and every disk has a full birth record

**S1 (high). The journal alone set back.** The spec says that the launches tell "the journal set back to a snapshot alone", and case 3 and the plan speak only of the journal and the control directory "together". That holds for a snapshot from before the last start. A daemon runs for weeks, so the usual snapshot is a newer one. It has every launch, and `zfs rollback` keeps the file numbers. Frame 6 was set aside, at once and also after one more start.
*Cure:* name it in case 3, in the plan's "Check first" and in its list. No sign in the journal root can tell it.

**S2 (high). Q6 is half cured: damage that is not `ErrCorrupt`.** `noteDamaged` notes only that error. A missing or shortened frame gives it. **One changed byte does not** (the record's own check sum error), and **neither does a read error**, which is what ZFS gives for a block that is damaged. The daemon closes the copy and says so, the other copies take frames, and there is no trace. With the real daemons: a byte of B's copy of C's journal changed, B ran, a second loss took that copy, and frame 6 was set aside. The table says "trace before any copy takes a frame", and case 2 says that every such place writes the record. Both are wrong.
*Cure, tried in a copy, together with S5:* note every error of a copy that does not open, except an ended context, a limit, and an end that `FindOwnCutEnd` calls cut. With it one test of the product fails, `TestLossKnownToTheCallerOnly` ("a failed read was noted as a loss"). So a single failed read is left out on purpose, and the changed byte is not. For the read error I would read again and note it if it stays; else case 2 has to name it. An own journal that fails one read is noted already, by `Damaged`, without a second look.

**S3 (medium). A copy made file by file can have its number again.** The spec says that such a copy "is worth nothing", and lists it as closed. A new, empty file system gives its numbers in order, and `birth-v1/born` is the first file in the order of names. I copied a root with `cp -a` onto a new file system: on ext4, btrfs and tmpfs `born` got the same number; with `tar`, on btrfs. The test does it with the real daemons on two tmpfs mounts, and frame 6 was set aside. The lab gives the journal a dataset of its own, which is this case. ZFS I could not try.
*Cure:* name it in case 3. Or keep the number together with the file's change time in the control directory: a copy cannot give that time back. Not tried.

**S6 (medium). The copy of an origin that left S.** `loadDeparted` sees that it lost a confirmed frame or is damaged, and nothing is noted, in this start or the next. The table says "the next start's `load` judges the disk", but `load` is never called for such a copy. Part 1 of the sixth review named this place by reading; now a test shows it. The scan refuses while the evidence is there.

## Findings: nothing was lost, and the node is out for good

**S4 (high). A start that wrote nothing is called damage.** `Earlier` closes a journal without a frame again (`forget`). `Damaged` then finds it not open and without a cut end, and reports "neither opens nor ends in one cut write: %!w(<nil>)". It is asked only when another own journal does not open, so it takes one power cut in the middle of a write, which is the very case the tool is for. At its next start B makes the trace, and no journal of the cluster is ever repaired. Before that start the same repair was planned.
*Cure, tried in a copy:* only an error of `FindOwnCutEnd` counts.

**S5 (high). One power cut that hits two journals is called damage.** B was writing its own journal and its copy of A's, and both end in half a frame. With a cut own journal the receiver does not repair copies (`EarlierUnknown`), so the copy does not open, with `ErrCorrupt`, and that now makes the trace. Without `noteDamaged` there is none. The sixth review named this as the price of Q6; the spec does not say it.

Both leave a trace on the disk that nothing removes, so they are due with the merge although all of this is off by default.

## The questions

1. **Before the record.** Nothing in the product writes into the journal root before it: `openServedJournal` makes the directory and locks it, and a start with trim only removes an empty one. A first start that died before the record, within it, or before its launch file, and one whose root is gone: after two more starts none counts (`TestRcl7AFirstStartThatDied`).
2. **Each way to cut.**

| Way | Named to the owner? |
|---|---|
| Journal and control directory set back together; a `zfs send` copy | yes, case 3 |
| The journal alone, to a snapshot from before the last start | refused |
| **The journal alone, to one made since the last start** | **no: S1** |
| **A copy file by file onto a new file system** | **no, it is called closed: S3** |
| One disk changed for another node's | refused (cluster and node) |
| A node set up again under its name | yes, case 4 |
| A dataset that is not mounted, with a start in between or not | refused |
| Two daemons on one control directory | the second gets no lifetime, so it writes no record (by reading) |
| Two daemons on two copies of one node | case 3, by what the copy is |
| A clock step | plays no part: no time is compared, only shown (by reading) |
| **Damage that was noticed and not noted** | **no: S2, S6, S7.** Case 2 says only "cannot write it down" |

3. **`cl5SameDisk`** hides no wrong answer of the tests that use it: they put one kept state back again and again, and stand for the same disk. But it hides from its author that a root that was set back counts, which is S1. The fixtures' record without a launch before the first start cannot come about in life; my tests take the record from real starts.
4. **Damage** that is not `ErrCorrupt`: S2. **Half a first frame** is no damage: I cut an own journal at every byte of the first, second and third frame, and `Damaged` was quiet each time.
5. **Format 9 and an older daemon.** I ran the daemon of 81f0d797 on roots with a birth record. With frames it runs, takes its copies and leaves `birth-v1` as it was; this build's witness of that disk then has a start without a launch file, and does not count. Without a frame it installs no authority, for good: "found 1 files (birth-v1 1)". The spec says both "by its program text"; that can now say that it was run. Going back between the first start and the first write therefore stops a node with the client path, and the ways on are the newer program again, or to remove `birth-v1` by hand, which the text forbids. That belongs in the spec's paragraph on older versions. Its witness cannot read such a disk.
6. **By default,** for a node that never uses the tool (by reading): a node that was begun before reads one name and the list of its starts, and writes nothing. A new node writes one record at its first start (five syncs) and one empty file with two syncs at each start; the files are never removed, as the node's `incarnations` are not. I found no new reason not to start: every error is a warning. A dataset that is full at one start puts the disk out of every repair for good, with nothing lost; the spec names only the first start for this.
7. **The table.** The test finds what uses its words. `Receiver.Holds` reads a frame of a copy again, finds it gone or changed, uses none of the words and is in no row; the copy stays OK, takes its next frame, and there is no trace (S7). By reading, `Receiver.discover` is another one: a directory of copies that cannot be listed becomes a stray name. The row of `load` and the row of `loadDeparted` are wrong (S2, S6), which no list of words can find.

## The earlier conditions

| | Cured? |
|---|---|
| Q1 | **yes**, for every kind of damage; but it calls too much damage (S4) |
| Q2 | **yes** |
| Q3 | **yes** |
| Q4 | **yes** |
| Q5 | **yes** |
| Q6 | **in part**: a missing or short frame only (S2), and too much (S5) |
| Q7 | **yes**; the text promises no repair |
| R1 | **yes** |
| T1, T2, T4 | **yes** |
| T3 | **yes** as it was asked; the new text claims too much again (S2) |

`Checkpoints-W3-daemon-retention.md` still speaks of format 8 and does not name the birth record; one sentence with the merge.

## Runs

- golangci-lint 2.15.0 (all issues shown) finds nothing in the new tests; shellcheck 0.11.0 was there, no script changed.
- Quick set of 9e1281f1 (3a855203 with my tests) against `origin/main` 2f85b5d5, as it was fetched at the start: only my S tests are red. An earlier run failed at `vet` for FreeBSD through my own mount test; that one is now for Linux only.
- The 15 packages that use a changed one, whole and without `-race`, at 95249251: only my S tests are red; all `TestWho*` in them are green.
- `-race` under load: the tests in `daemoncli` 200 times, the same result each time, no data race. The other two packages, which start no goroutine of their own, 10 times. `TestRcl7S2_AChangedByteAndASecondLoss` came later and ran without `-race`.
- With the tried cures of S2, S4 and S5 these findings turn green, `normalnode` is whole green, `receiver` but for S6, S7 and the test named above, and `daemoncli` in its tests of the repair. The cures are on no branch.
- The older daemon ran in its own worktree, by a test that is on no branch.
- S3 needs the right to mount and is skipped without it.
- Not run: ZFS, a real rollback, a real full disk, FreeBSD, the older builds of `HFS_CL5_OLD`. No host was contacted.

## Attack first in the next look

Whether the cure of S2 and S5 calls an honest power cut damage: every place of a cut in an own journal and a copy together, also in a seal.
