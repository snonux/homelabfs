# Run sheet: power cuts in a start, a clean stop and a removal of old workspaces (6m5, D2 and D3)

> **Summary (not normative; the text below decides).** What: real power cuts of the real daemon while it starts without
> syncing what it rebuilds, stops cleanly, removes an old workspace, and gets the key `trim` later. When: before a volume is served with
> `remove_old_workspaces` (cases 1 to 4) or `trim` (case 5), and again when the start, the stop or the removal changes. Sections: 1 what is
> cut; 2 how a round goes; 3 PASS, FAIL and INCONCLUSIVE; 4 the run; 5 what it does not show; 6 result.

The cases are those that the review of the change asked for
(`REVIEW-start-syncs.md`, conditions D2 and D3; [the change](../spec/Durability/06-old-workspaces.md)). The tool is that of the
[power-cut test](Power-cut.md), with a driver for a VM: **no lab host has a part in it**, and its evidence says nothing of f3's disk.

## 1. What is cut

Each case has 12 rounds. Cases 1 to 4 have one volume each, with the key `remove_old_workspaces`, which goes on from round to round.
In case 5 each round has a new volume, as one that was trimmed can never again be one that ran without `trim`.

| Case | Where the power goes | What it has to show |
|---|---|---|
| `start-1` | in the replay, before `LAST` names the new workspace; held after 5 to 93 % of the objects | The next start takes the `STARTING` workspace away and nothing else |
| `start-2` | 0 to 10 s after `LAST`, while files are made (odd rounds) or changed (even rounds) | With an **older journal** in place, the workspace of the cut stays and the log says that the journal has lost its end. So its one synced index is there and reads |
| `start-3` | in a clean stop: between its last commit and `STOPPED` (odd), 0 to 10 s after `STOPPED` (even) | The same, with the same exchange of the journal |
| `start-4` | in the removal of an old workspace: 0 to 88 % of its objects are gone. Even rounds at the dataset's quota: it falls to what is used, plus 0 to 4 MiB, once `LAST` is there, or near the end of the replay | A half removed workspace says so, and the next start ends the removal. At the quota the start's index is synced, or `LAST` stays and the log says why, or the start is refused for want of space (the last is an addition to the review's list, accepted by the later one) |
| `start-5` | in the first start with `trim` after `REUSE` is written; in the next start before it is ready; after that one wrote `REUSE` | The kept store is taken, or refused and built anew. It is never short of a file |
| `start-counter` | case 2 on a dataset with `sync=disabled`, one round | It **must** lose acknowledged bytes, and the judge must say FAIL. So the cut takes something and the judge sees it |

After every cut the volume starts, and every acknowledged byte is there.

## 2. How a round goes

1. The daemon is the real one, without a test hook. The tool looks at its files, and at a point that would pass too quickly it stops the daemon with `SIGSTOP`, looks again, and
   asks for the cut. A point that was missed is tried again up to 6 times after a clean stop, without a cut; else the round does not count.
2. The driver kills QEMU. The guest's memory is gone; what it had flushed is not.
3. After the boot, a snapshot (`@rNN`), then a look at the workspaces **before anything starts**.
4. Cases 2 and 3: two starts with the older journal, which lacks the last four changes. These make no new file, so an object cannot give them away and the index has to speak.
   They get an empty `reservations` directory: with the volume's own they would clean away what may have to refuse the next start.
5. A start with the journal that the cut left. All files are compared with a model that knows only the plan and what the recorder outside the VM had logged. Then four changes more, a clean stop, and for
   cases 1, 4 and 5 a second start.
6. The judge reads all rounds so far. A FAIL ends the run, so that nothing writes over it.

## 3. PASS, FAIL and INCONCLUSIVE

The rules are code: `internal/powercut/start_judge.go` and `start_facts.go`. The judge has its own copy of the removal's rules and calls no code of the daemon.

**FAIL**, in every round, also in one that does not count:

- an acknowledged command is lost, or the volume does not start with its own journal;
- a command failed while the machine ran;
- a workspace went, or lost a part, that no rule lets go: in the round's own start, or in one after the cut; also one that was free to go, lost files, and still looks whole;
- `LAST` names nothing, or an old workspace that it did not name before: it is replaced by a rename;
- something is gone that the daemon had synced before it went on: the new workspace or its marker `STARTING` once an object was in it, `LAST`, the new workspace or its marker once it served or a removal had begun, `REUSE`, the beginning of a removal once an object was gone;
- the daemon says of the journal that the cut left that it has lost its end;
- a start at the quota was refused, and the reason, the first error in its last line, is not want of space.

**A hole**, so INCONCLUSIVE: the daemon did not say "the journal has lost its end" with the older one; it could not compare a workspace; a workspace that was free to go is still there after the
last start; `STOPPED` is not on the disk 1 s or more after it was seen; anything that nobody can know.

**A round does not count** if it missed its point; if the disk shows that the cut fell elsewhere (a `LAST` that was not on the disk yet, a removal that had not begun there, a replay held at its very end); or if the unsynced control stream lost nothing (then the cut was blunt). The verdict says which. A PASS needs 8 rounds that count, and of each kind:

| Case | At least |
|---|---|
| 1 | 2 in each half of the replay |
| 2 | 1 up to 1.5 s after `LAST`, 2 up to 5.5 s, 2 later; 2 while files are made, 2 while they are changed; 3 in which the index itself spoke |
| 3 | 3 before `STOPPED`, 3 after it; 5 in which the index itself spoke |
| 4 | 4 without a quota, 2 of each kind with one; 1 removal that began without its rename, as the quota refused it; 1 replay at the quota whose daemon served |
| 5 | 4 in the first start, 2 in the second before it is ready, 2 after it |

## 4. The run

It needs a FreeBSD VM whose pool `hfsdata0` has 11 GiB free, and a folder with `run.sh`, `vssh` and `vm.pid` ([what they are](Power-cut.md#53-in-a-vm-outside-the-lab-power-cut-vmsh)).
With `tools/cloud/vm.sh`:

```sh
export HFS_VMS=/DIR/vms
DATA=24G tools/cloud/vm.sh make freebsd zc0 2431 && tools/cloud/vm.sh start zc0
mkdir /DIR/drive && cd /DIR/drive && ln -s "$HFS_VMS/zc0/vm.pid" vm.pid
printf '#!/bin/sh\nexport HFS_VMS=%s\nexec %s start zc0\n' "$HFS_VMS" /REPO/tools/cloud/vm.sh >run.sh
printf '#!/bin/sh\nexport HFS_VMS=%s\nexec %s ssh zc0 "$1"\n' "$HFS_VMS" /REPO/tools/cloud/vm.sh >vssh
chmod 0700 run.sh vssh
```

Build all three programs from one clean commit, outside the repository:

```sh
export GOARCH=amd64 CGO_ENABLED=0
go build -o /DIR/bin/hfs-powercut ./cmd/hfs-powercut
GOOS=freebsd go build -o /DIR/bin/hfs-powercut.freebsd ./cmd/hfs-powercut
GOOS=freebsd go build -o /DIR/bin/homelabfs.freebsd ./cmd/homelabfs
tools/lab/power-cut-vm.sh --vm /DIR/drive --bin /DIR/bin --run power-cut-YYYYMMDD-rN --evidence /DIR/rN starts
```

- `starts` is all six, the counter-test first. Name single cases to share them out between VMs; each run is judged by itself, and a run is never used twice.
- **A volume begins with 200 files; `--files N` takes at most 250.** The review wanted 3500 for a long replay. No volume without `trim` can carry that through 12 rounds: it takes 14,336 operations and then answers `NO_SPACE`
  to each change ([known limit](../NFS-guest-path.md), 2c5). A file takes 4 when it is made and 2 each time that all are compared, twice in a round. With 300 files cases 1 and 4 were full in round 12, and the judge said FAIL (r6, r7).
  Without KVM the replay of 200 files lasts over 10 s, longer than that of 3500 on a real processor (4 s), so the cuts lie as well in it. What gets smaller is the index: see section 5.
- Run the driver from a checkout that nobody edits meanwhile: bash reads a script while it runs.
- The daemon's log and its `control_dir` lie beside the dataset whose quota case 4 lowers (`starts/cN.log`, `starts/cN.control`), as a lab guest has a dataset of its own for the `control_dir`. On the full dataset the log
  lost the reason of a refusal (r3), and the daemon found no room for its admin socket, so it was refused before the removal began (r5).
- The verdict is `verdict.txt`. To judge again later: `hfs-powercut judge-start -cases 1,2 /DIR/rN`.
- Keep the VM's disk after a FAIL. Its datasets have a snapshot of each round from before the first start.

## 5. What it does not show

- **No real disk.** QEMU's death takes the guest's memory, as in the [power-cut test](Power-cut.md#1-what-it-can-and-cannot-show). What a disk does with a flush is the host's matter; f3's is open (E6 of `7m5`, condition 4 of `rc5`).
- **No other file system.** ZFS keeps the order of the writes. One that reorders them can lose the evidence in a cut after `LAST` ([known](../spec/Durability/06-old-workspaces.md#not-done)).
- Case 5 loses nothing even if each kept store is refused, for its journal is whole at the cut and through the first start after it; only later starts trim it. So a cut of a volume that was already trimmed is not here ([o55 and rc5](Power-cut-trim-window.md) have it). Read how it was taken: the verdict says `reused` or `built anew` for each round.
- **A small index only.** The index of 3500 files has more pages, and a sync of it takes longer.
- **A `control_dir` on the volume's own dataset.** There a full dataset has no room for the admin socket ([what follows from it](../spec/Durability/06-old-workspaces.md#before-you-set-the-key)); no round meets it.
- A start on a dataset that is full before it begins, and a clean stop at the quota. The first is refused by the check for room, which has [its own test](../spec/Durability/05-full-dataset.md#the-start).
- **Whether the disk under the pool takes flushes:** the setup file says "unknown", since the pool of such a VM lies on a raw disk without a label.
- What case 4 says of the groups that are gone is what the daemon had removed before the cut, not what was gone on the disk: some rounds had the marker `REMOVING` and every file.
- A machine that is slower or faster moves only where the cuts fall. The times in the verdict are no measure of the product.

## 6. Result

**PASS for all five cases and the counter-test**, 2026-12-27 and 29, in emulated FreeBSD 15.1 VMs with ZFS. After no cut an acknowledged command was missing, and no workspace went that had to stay. D2 and D3 are met.

| Case | Run | Build | Files | Rounds that count | What it showed |
|---|---|---|---|---|---|
| 1 | [r8](results/20261229-power-cut-r8-vm/about.txt) | `9a9dcf469` | 200 | 12 of 12 | 6 cuts in each half of the replay; the `STARTING` workspace went and nothing else |
| 2 | [r2](results/20261227-power-cut-r2-vm/about.txt) | `20d245378` | 300 | 12 of 12 | with the older journal the workspace stayed each time; in 7 rounds the synced index itself said why, in the others an object |
| 3 | [r4](results/20261227-power-cut-r4-vm/about.txt) | `20d245378` | 300 | 12 of 12 | 6 cuts before `STOPPED`, 6 up to 10.3 s after it; the index said why in all 12 |
| 4 | [r9](results/20261229-power-cut-r9-vm/about.txt) | `9a9dcf469` | 200 | 12 of 12 | 6 without a quota, 3 removals and 3 replays at the quota: 2 of those starts were refused for want of space, 1 served |
| 5 | [r4](results/20261227-power-cut-r4-vm/about.txt) | `20d245378` | 300 | 11 of 11 | the kept store was taken 10 times and built anew once, never short of a file |
| counter-test | [r2](results/20261227-power-cut-r2-vm/about.txt) | `20d245378` | 300 | 1 | with `sync=disabled` 10 acknowledged commands were lost, and the judge said FAIL |

The code of storage, start, stop, removal and trim is the same in both builds.

**Runs that do not count,** all with their evidence: [r3](results/20261227-power-cut-r3-vm/about.txt) (case 4: the tool lost the reason of a refusal, FAIL), [r5](results/20261227-power-cut-r5-vm/about.txt) (case 4: stopped by hand, no room for the admin
socket), [r6](results/20261227-power-cut-r6-vm/about.txt) and [r7](results/20261227-power-cut-r7-vm/about.txt) (cases 1 and 4: 11 good rounds, then FAIL, as the test had used up the volume's history). r1 was a trial of the tool.

**By hand:** r4 was ended by a time limit in round 11 of case 5, behind the cut. Its check after the cut was made by hand, on a clone of the snapshot from before the first start. Without that round 10 count, and the case passes too.

**Found, and written down elsewhere:** the `control_dir` belongs on another dataset, and the key `remove_old_workspaces` lets the history grow
([both](../spec/Durability/06-old-workspaces.md#before-you-set-the-key)). In case 5 round 8 the cut left a block that did not fit its checksum. Without a floor the start then builds the store anew from the whole journal; on a trimmed volume another rule
decides ([redo of a torn block](../spec/Durability/03-reuse-trim-performance.md#redo-of-a-torn-block-storage-step-s6b-task-m65-2026-12-19)), and these runs say nothing about it.

**Thin:** an index that was synced at the quota was cut and read again in one round only (r9, round 12).

**The independent reviews:** [the tool](../reviews/20261227-6m5-starts.md), [its cures](../reviews/20261227-6m5-starts-2.md), [the later changes](../reviews/20261227-6m5-starts-3.md) and
[the evidence](../reviews/20261227-6m5-starts-4.md): PASS with conditions. Its own script, without the judge, found no acknowledged command missing. The conditions are met.
