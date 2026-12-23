# NFS11 result: volume budget for NFS-served volumes (task e55)

> **What:** the result of NFS11 (task e55): the reviewed volume budget for
> NFS-served volumes (`internal/nfsbudget`, default 64 MiB, at most 128 MiB),
> its tests, and findings NFS11-F1 (no reopen after about 500 writes; fixed
> by storage step S4a),
> NFS11-F2 (soft-mount timeout) and NFS11-F3 (REMOVE returns no budget), and
> how many small files a volume takes in its life (task vb5).
> **When:** before changing a volume budget or the journal, replay or progress
> limits, before G5 or G9, or before running `tools/lab/nfs11-budget.sh`.
> **Sections:** what was built, evidence, findings, for the orchestrator.

Status: 2026-12-17, cloud container (`uname -n`: `vm`). Code and Go tests
only. No lab, no host, no kernel NFS client (the container cannot mount NFS).
The kernel-client check is a script for a local Linux machine
(`tools/lab/nfs11-budget.sh`). Its first local run (orchestrator, Fedora 45,
kernel 7.3.4) failed at write-4mib: dd's fsync got `Input/output error` and
the kernel logged "nfs: server 127.0.0.1 not responding, timed out"
repeatedly; the server log was clean (soft-mount timeout, NFS11-F2). The
script was changed after that run (timeo=600 for the criterion, the
original timeo=30 as a separate known-failure check, ENOSPC required for
over-budget) and has not run again.

## What was built

- `internal/nfsbudget` (new, off by default): the reviewed budget. Default
  64 MiB, accepted 4-128 MiB in whole MiB; anything else, zero included, is
  refused. `Apply` sets the matching limits, `Check` refuses any
  configuration where they do not match:

  | Limit | Value at 64 MiB | Rule |
  | --- | --- | --- |
  | `Limits.LogicalBytes` | 64 MiB | the budget |
  | `Limits.IOBytes` | 64 KiB | as the existing profiles |
  | journal (`Segment.Recovery.Limits`) | 256 MiB in 256 x 1 MiB segments | 4 x the budget; overwrites and deletes stay in the journal |
  | replay bytes (`Apply.MaxBytes`) | 256 MiB | at least the journal |
  | replay frames (`Apply.MaxFrames`) | 131072 | at least 4 frames per storage operation (16384) |
  | progress (`Apply.MaxProgressBytes`) | 256 MiB | the apply default, set explicitly |
  | storage file bytes | 16 MiB | the storage default, set explicitly |
  | replay memory estimate | 336 MiB (592 MiB at 128 MiB) | at most 768 MiB on a 2 GiB guest (an estimate, see below) |

  The replay memory figures are an estimate (journal bytes, 512 bytes per
  frame, the catalog bound), not a measurement. They must be measured
  before any gate uses a budget above 64 MiB.

  It also refuses non-disposable volumes and controlled views (the
  controlled profile keeps its own 4 MiB canary), and any caller value that
  differs from what the budget needs.
- `nfsdev.OpenWithBudget` and `hfs-nfs1-dev serve --logical-bytes N`
  (opt-in). Without the flag, `serve` keeps the 4 MiB dev budget. The
  ready line reports `logical_bytes`, read from the opened service (Statfs
  capacity), and `TestServeLogicalBytesBudget` checks it (review round 1:
  the earlier test also passed with the budget branch disabled).
- `daemoncli.nfsServiceConfig` (not wired to a command; task 855 wires the
  daemon configuration).
- Unchanged: `internal/daemoncli/controlled.go`, `initialize.go`,
  `OpenControlled`, `internal/controlledruntime`, `nfsdev.Open`,
  `nfsdev.DefaultLimits`, every format. `TestControlledProfileUnchangedByNFSBudget`
  pins every limit `serviceConfig` sets, as it was before e55.

## Evidence (Go tests)

- `TestDefaultNFSBudgetServesAboveFourMiBAndRestarts` (real NFS RPC through
  `nfsfront`): one byte, then a 4 MiB file (the D45-1 and G5 case), a fill to
  63 MiB, NOSPC past 64 MiB, restart, the 4 MiB file reads back, and 512 KiB
  more fits. Red first: with the 4 MiB dev budget its 4 MiB write fails with
  NFS3ERR_NOSPC (28).
- `TestDevBudgetStillRefusesFourMiBAfterOneByte`: the dev default is
  unchanged.
- `internal/nfsbudget` tests: pinned bounds, refusal above and below, every
  mismatched limit refused.
- `cmd/hfs-nfs1-dev` `TestServeLogicalBytesBudget`: out-of-bound values
  refused before the volume opens; serve works with and without the flag.

## Findings

- **NFS11-F1 (fixed by S4a A2, `m55`: 2,000 writes leave 0 images): a serving
  lifetime ended after about 500 small mutations, and the volume then could
  not be reopened.** Every applied operation writes a
  full progress image that grows with history, against
  `Apply.MaxProgressBytes` (256 MiB per workspace). Measured: 500 one-byte
  FILE_SYNC writes through NFS, write 500 answers NFS3ERR_NOSPC, with the 4
  MiB dev budget and with this budget alike. A restart then fails:
  `nfsdev: replay into workspace ...: NO_SPACE`. The logical budget cannot
  fix this, and raising the progress bound only moves the wall (the cost is
  quadratic). This blocks G9 (SQLite) and probably every guest gate run
  longer than a few hundred operations. It belongs to the storage rework
  (`n55` design; `m55` no full catalog copy per commit; `f55` commit cost
  must not grow with journal history), which `b55` already waits for. No
  interim patch.

  **Rule (observer, 2026-12-17):** a volume that acknowledged writes must
  always open again with the same settings. Running out of any budget may
  refuse new growth, never a restart.
  `TestExhaustedVolumeReopens` checks that rule: about 500 small writes until
  NOSPC, stop, reopen with the same budget, every acknowledged byte readable,
  REMOVE works. Before S4a it was skipped as a known failure ("m55/S4");
  S4 removes the progress images and then drops the skip. With the skip
  removed it failed then: "a volume with 500 acknowledged writes does not reopen with the
  same settings: ... NO_SPACE".

  **Not openable, not lost (before S4a).** `TestNFS11F1Evidence` (run on request:
  `HFS_NFS11_F1_EVIDENCE=1 go test ./internal/nfsfront -run F1Evidence -v`,
  about 3 minutes) checked this on 2026-12-17:
  - 500 writes were acknowledged before NOSPC;
  - the segment reader verified the whole owner journal from frame 1 to its
    end (every frame checked, no error): 2009 frames, 502 commits, i.e. the
    CREATE, all 500 acknowledged writes and the genesis;
  - the reopen failed with NO_SPACE (not a corruption error), and afterwards
    the SHA-256 over every file in `source/` was unchanged
    (`d2117e96…`) and the journal verified again with the same counts;
  - the failed reopen's workspace was kept for inspection (one more
    directory under `workspaces/`).
  The same run as a non-root user (uid 30033) gave the same counts.
  So the acknowledged data is all in an intact journal; only the replay
  cannot finish within the progress bound.

  **Fixed by storage step S4a, commit A2 (task m55, 2026-12-17).** Applying
  an effect no longer writes a progress image; only a frozen 9p controlled
  suspend publishes one. `TestExhaustedVolumeReopens` runs without skip and
  checks that the progress roots hold 0 images after the 2,000 writes.
  `TestNFS11F1Evidence` now asserts the fix (cloud container, `vm`): 2,000
  of 2,000 one-byte FILE_SYNC writes acknowledged in 14.3 s, 0 progress
  images, the journal verified to its end (8,010 frames, 2,001 commits),
  the reopen with the same settings succeeded in 7.0 s into one new
  workspace and left `source/` unchanged. Whether the lab's soft mount
  (NFS11-F2) now passes is for the orchestrator's rerun of
  `tools/lab/nfs11-budget.sh`. After A3 (no catalog copy per applied
  effect) the same reopen takes 2.6 s, the whole run 12.8 s.

  **It is also a recovery defect, older than e55.** Acknowledged FILE_SYNC
  writes become unreadable after a restart: the journal bound is checked
  when a write is accepted, the progress bound is not (it is only hit when
  applying, and again by the replay at reopen). So the service acknowledges
  writes durably that its own restart cannot bring back. The same happens
  with the 4 MiB dev budget and the existing profiles; e55 neither causes
  nor fixes it.
- **NFS11-F2: with the original soft mount the kernel client times out on
  4 MiB writes.** Local run (orchestrator, Fedora 45, kernel 7.3.4):
  `nfs11-budget.sh` with `soft,timeo=30,retrans=2` failed at write-4mib, dd's
  fsync got `Input/output error`, and the kernel logged "nfs: server
  127.0.0.1 not responding, timed out" repeatedly. The server log was
  clean. The client sends parallel 64 KiB WRITEs, and the server works
  through them more slowly than 3 s per try, because write cost grows with
  stored data and history (next finding). The budget criterion now mounts
  with `timeo=600` (60 s per try) so it tests the budget. The original
  settings stay as a separate check, `soft-default`: a 4 MiB write with
  fsync on a fresh volume, failing if dd fails or the kernel log shows "not
  responding". It was a known failure until storage step S4; since S4
  (2781a8f6, 2026-12-18: 4 MiB with fsync in 0.2 s, no "not responding")
  it passes and is required by default (`HFS_NFS11_SOFT_REQUIRED=0` keeps
  the old report-only mode). The dev server has no reply trace, so the
  script prints each step's wall time and the longest step.
- **NFS11-F3: REMOVE does not return budget.** On the 4 MiB dev budget: a 3
  MiB file, REMOVE (OK), then another 3 MiB file gets NFS3ERR_NOSPC, also
  after a restart. The removed file becomes an unpinned orphan that keeps
  its size (D45-1), and the NFS path has no reclaim. `TestRemoveReleasesBudget`
  checks it and is skipped as a known failure. No task owns it yet; it needs
  a reclaim on the NFS path, and the guest gate needs it (deleted files
  otherwise fill any budget).
- **Write cost grows with history and stored data** (`f55`, `g55`, `i55`):
  one-byte writes took about 0.07 s each at 100 writes and about 0.4 s at
  400. 1 MiB files cost about 0.7 s each on an empty volume and 1 s at 8 MiB
  stored; a 4 MiB file after 8 MiB took 37 s. 127 writes of 512 KiB took
  about 6 minutes.
- **Raising only `Limits.LogicalBytes` is not enough.** The service stops
  writes once its journal reaches the 64 MiB replay default: 128 MiB logical
  with 512 KiB writes got NOSPC at write 127 (about 63.5 MiB). It does not
  accept a journal it cannot replay, but every byte ever written counts.
  This is why the budget raises the journal and replay bounds together.

- **Small files in a volume's life (task vb5, 2026-12-22).** Reservation
  files were never removed, so no volume took more than about 4,096 creates.
  With the default NFS budget another limit ends most volumes earlier. Files
  accepted until NOSPC, over NFS RPC on one connection
  (`HFS_VB5_EVIDENCE=1 go test ./internal/nfsfront -run SmallCreateBudget -v`):

  | Each file | Trim | Before vb5 | Since vb5 | What ends it now |
  | --- | --- | --- | --- | --- |
  | create | off | 4,095 | 4,095 | the 4,096 live objects |
  | create, 1-byte write | off | 3,840 | 3,840 | the operation receipts |
  | create, remove | off | 2,868 | 2,868 | the operation receipts |
  | create, write, remove | off | 2,389 | 2,389 | the operation receipts |
  | create, remove | on | 4,095 | over 6,000 (test stopped) | not reached |
  | create, write, remove | on | 2,813 | 2,813 or more, by speed (below); goes on after a restart | the operation receipts, after two trims |

  With `2c5` on top (measured 2026-12-23) two rows are lower. Create and write:
  3,584, because growing commands now leave room for the release of each of the
  1,024 references the front end holds. Create and remove: 2,867, because a
  create now also counts its own pin and release. The other rows are the same.

  With `ub5` on top (measured 2026-12-23) the last row has no refusal either:
  6,000 files (test stopped) at about 28 ms a file, and a create after a
  restart. The service now cuts by the limits as well
  ([the pace of the history](spec/Durability/03-reuse-trim-performance.md#the-pace-of-the-history-task-ub5-2026-12-23)).
  The next paragraph describes the state before `ub5`.

  **The last row depended on the speed.** Receipts are freed only when the store
  cuts a checkpoint, and a cut frees those up to the last segment sealed before
  the third cut back. A cut has two causes here: 16,384 changed index keys
  (every 585 of these files) or 60 s since the first change. A client faster
  than about 103 ms a file gets cuts by keys only, and is refused at 2,813
  files, just before the cut that would free the next receipts. A slower one
  gets cuts by age, each after fewer files, and goes on: one run at 107 ms a
  file on average ended at 5,777, and three at about 120 ms had no refusal in
  12,000. The counters are right: at the refusal and after 12,000 files they
  equalled a recount of the catalog and of the journal, also in a copy opened
  as after a kill and after a clean restart.

  "The operation receipts" are `StorageOperations` (16,384), of which growing
  commands may use 7/8 (14,336). With Trim off, as `nfs-serve` runs, they are
  never freed, also not by a restart. So **the guest gate is not stopped by
  reservation files, before or after vb5**: its largest case, G4, names 1,500
  files, and its fill case ends at the objects limit by design, each on a new
  volume. A volume that lives longer than some 2,400 small files needs Trim
  or a larger receipt limit, not only vb5.

## For the orchestrator (local Linux machine)

`tools/lab/nfs11-budget.sh`: loopback only, bounded soft mounts, sudo only
for mount and umount, cleanup on every path, refuses a taken port or an
existing mount, reads the kernel log without sudo (dmesg or journalctl -k).
The budget criterion uses `timeo=600`; `soft-default` repeats the original
`timeo=30,retrans=2` 4 MiB write as a known failure (NFS11-F2). Expect
several minutes because of the write cost above. Exit 0 means the budget
criterion passed; read the `soft-default` line separately.
