# CSI records and claims

Part of [CSI](CSI.md); moved out of it unchanged on 2026-12-22. Off by
default: only a daemon with [`nfs_csi`](Configuration.md#nfs-csi) opens them.

Implemented by task `qa5` in `internal/csirecord`, with defaults.

**Host record file.** One file `records` in its own directory, at most 1 MiB, holds
all records of one worker: a line `homelabfs.csi-records/1 ` plus the lowercase hex
SHA-256 of the rest, then one canonical JSON object without a final newline. A
reader accepts only the exact bytes the writer makes; unknown, missing, duplicate,
reordered or respelled fields and `null` lists are refused. UUIDs are lowercase
and hyphenated, counters are JSON integers up to 2^64-1.

| Object | Fields in order |
|---|---|
| File | `Format` (1), `Cluster`, `Store` (random ID of this file, made once), `Worker`, `LastStage`, `LastPublication`, `Stages` (ascending by volume, at most one per volume: D7) |
| Stage | `Volume`, `View`, `Boot`, `Generation` (`s`), `State`, `End`, `Authority`, `Publications` (ascending by generation) |
| `Authority` | `Incarnation`, `Epoch`, `Closure` (hex SHA-256 naming the closure authority vector) |
| Publication | `Generation` (`g`), `Pod`, `Target` (clean absolute path, unique in the file), `Mode` |

Format 1 holds RWO stages only; ROX and RWX are refused (D1, D8). Every change
replaces the file: temporary file, file sync, rename, directory sync. After a
failed write the outcome is unknown, so the store refuses every call until it is
opened again, except the listings `Current` and `Stages`, which answer from the
last state known to be durable. Opening writes the file back before trusting it: a
killed process can leave a visible change that is not durable. A missing file is
refused; creating one is a separate setup step.

| Stage state, durable before the next action | Meaning | Next action |
|---|---|---|
| `claiming` | `s` allocated, claim outcome unknown; never returned to a caller, so nothing is mounted | Compare-and-set the claim to `s` |
| `staged` | The claim names `s` | Serve, publish |
| `closing` | `End` decided: `unmounted`, `rebooted`, or `abandoned` (from `claiming`); no publications left | Revoke the front end, wait for nil |
| `releasing` | `s` retired | Release the claim, then remove the record |

- **Generations.** `s` is one above both `LastStage` and the claim's `Highest`,
  as read before the claim is taken. An `s` that `Stage` **returned** for a volume
  is never returned for another stage of it, by any worker, even after a rollback
  of the host's file, as long as the claim store itself is not rolled back. An `s`
  that was only allocated can be in two hosts' records, so (volume, `s`) without
  the worker is not a unique key. Retired generations need no record.
- **Authority at `Stage`.** The caller gives the installed export authority next to
  the one in the request; any difference is refused before the claim is read.
- **Boot ID.** `Unstage`, `Publish`, `Unpublish` and the host's own reboot call name
  the stage's boot ID; the first three get it from the caller. If the current
  stage has another one, the call is refused and nothing changes. A retired
  generation stays a no-op, whatever the boot ID.
- **Abandoning** rewrites an unchanged claim, because a claim write with a lost
  reply can still commit later. The rewrite makes it lose.
- **Restart.** A stage accepts calls only after readoption under the new export
  authority, which reads the claim. An unreachable store means JUKEBOX; a claim of
  another worker, or one that contradicts the records, `NFS3ERR_IO`. Records stay.
- **Lost claim key.** Never provision a lost key again while any host may have a
  stage of the volume: **a serving host does not look at its claim**. It looks
  only at a `Stage`, a `ClaimStatus` or a repeated `Publish`, and serves on until
  then. Another worker could stage meanwhile, and both hosts would write. First
  stop that host's daemon or withdraw its export.
  - Once it looks, a missing key, or a free claim where it has a complete stage,
    means JUKEBOX; a claim of another worker means `NFS3ERR_IO`. After that
    worker's `Unstage` the claim is free again and the answer goes back to JUKEBOX,
    so JUKEBOX does **not** show that nobody else wrote.
  - The operator may restore the old value only if no other worker has staged
    since: otherwise the old guest could write its old pages over newer data. A
    free claim whose `Highest` is not 0 shows that one has. If in doubt, do not
    restore it.
- **Guest reboot.** `rebooted` needs the host's own observation that the old VM
  process ended. The old `s` moves to the claim's `Unproven` list, which keeps every
  other worker out; at 128 entries this worker too. Nothing removes an entry yet:
  that is route 2, which has no approved mechanism (D5). If the old boot's unmount
  was already recorded (`closing` or `releasing`, `unmounted`), the reboot call is
  refused; the host finishes the unmount with the boot ID from the record.
- **Lost or replaced record file.** The claim also names `Store`, so a new file does
  not hold the old claim; an operator must resolve it. A new file knows no old
  generation: a stale `Unstage` or `Unpublish` can be refused as unknown or
  mismatched, instead of being the no-op of K03.
- **Rolled-back record file.** If the claim still names the file's stage,
  readoption accepts it. Later publications are then missing, their `g` can be
  issued again, and `Unstage` does not see them: only the node's `mountinfo`
  check protects those mounts.
- **Limit for D8.** The claim records RW stages only. RO views need a new claim
  format that shows RO stages to other hosts, or D7 cannot hold between guests.
