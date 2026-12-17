# NFS11 result: volume budget for NFS-served volumes (task e55)

Status: 2026-12-17, cloud container (`uname -n`: `vm`). Code and Go tests
only. No lab, no host, no kernel NFS client (the container cannot mount NFS).
The kernel-client check is a script for a local Linux machine
(`tools/lab/nfs11-budget.sh`); it has not run yet.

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
  | replay memory estimate | 336 MiB (592 MiB at 128 MiB) | at most 768 MiB on a 2 GiB guest |

  It also refuses non-disposable volumes and controlled views (the
  controlled profile keeps its own 4 MiB canary), and any caller value that
  differs from what the budget needs.
- `nfsdev.OpenWithBudget` and `hfs-nfs1-dev serve --logical-bytes N`
  (opt-in). Without the flag, `serve` keeps the 4 MiB dev budget.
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

- **NFS11-F1: a serving lifetime ends after about 500 small mutations, and
  the volume then cannot be reopened.** Every applied operation writes a
  full progress image that grows with history, against
  `Apply.MaxProgressBytes` (256 MiB per workspace). Measured: 500 one-byte
  FILE_SYNC writes through NFS, write 500 answers NFS3ERR_NOSPC, with the 4
  MiB dev budget and with this budget alike. A restart then fails:
  `nfsdev: replay into workspace ...: NO_SPACE`. The logical budget cannot
  fix this, and raising the progress bound only moves the wall (the cost is
  quadratic). This blocks G9 (SQLite) and probably every guest gate run
  longer than a few hundred operations. It belongs to the storage rework
  (`n55` design; `m55` no full catalog copy per commit; `f55` commit cost
  must not grow with journal history), which `b55` already waits for.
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

## For the orchestrator (local Linux machine)

`tools/lab/nfs11-budget.sh`: loopback only, bounded soft mount, sudo only
for mount and umount, cleanup on every path, refuses a taken port or an
existing mount. Expect a few minutes because of the write cost above.
