# CSI records and claims

> **What:** what a host records about its stages, how it takes and gives up a volume's
> claim, and what a stage answers when its claim is in doubt (summary; the text below
> decides). **When:** before changing or repairing records or claims, or when an export
> answers IO or JUKEBOX because of its claim. **Sections:** record file, states and steps;
> what a complete stage answers when its claim is in doubt; the mark; ending a refused
> stage; provisioning a claim.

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
| Stage | `Volume`, `View`, `Boot`, `Generation` (`s`), `State`, `End`, `Refused` ([the mark](#the-mark-fc5); only there if `true`), `Authority`, `Publications` (ascending by generation) |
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
  only at a `Stage`, a `ClaimStatus` or a `Publish`, and serves on until
  then. Another worker could stage meanwhile, and both hosts would write. First
  stop that host's daemon or withdraw its export.
  - What it answers once it looks is in [the table below](#lost-claim-answers).
  - The operator may restore the old value only if no other worker has staged
    since: otherwise the old guest could write its old pages over newer data. A
    free claim whose `Highest` is not 0 may show that one has. If in doubt, do not
    restore it; SIGUSR1 fails the volume, and the guest gets IO. That lasts only until
    the daemon restarts and sets no [mark](#the-mark-fc5), so do not restore the claim after
    it either.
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

<a id="lost-claim-answers"></a>
## What a complete stage answers when its claim is in doubt (yb5)

For a `staged` record with generation `s`, after the host looked at the claim (a record in
another state always gets `NFS3ERR_IO`):

| The claim | Answer | Why |
|---|---|---|
| Names `s` with this host's `Store`, `View` and `Boot` | Served, unless `s` has [the mark](#the-mark-fc5) | It holds |
| Cannot be read (store unreachable) | A serving export goes on; one that has not checked yet: JUKEBOX | A claim never moves away from a running host |
| Missing, corrupt, or free with `Highest` below `s` | JUKEBOX | Lost, provisioned again, or an older copy of the store. Nobody else is known to have staged; waiting keeps the guest's unwritten pages while an operator looks |
| This record store's own, with `Highest` below `s` | JUKEBOX | An older copy of the store; as above |
| Free with `Highest` of `s` or more | `NFS3ERR_IO` | The right may have passed on, and is treated as if it had. It is not certain: the end of an abandoned stage raises `Highest` too, although the claim perhaps never named it |
| Of another worker, also with `Highest` below `s` | `NFS3ERR_IO` | Another may write. An older copy looks the same as a new holder |
| Of this worker with other fields | `NFS3ERR_IO` | The records contradict it |

- **IO stays.** Once a look gave IO for `s`, no daemon ever serves `s` again or reads its
  claim, also if the claim names `s` again: another worker may have written meanwhile, and
  the old guest's pages must not land on that. That is [the mark](#the-mark-fc5).
- **Cleaning up after IO.** `Status` then names no authority, so the driver sends no
  `Unstage` and the volume stays blocked for this worker. The guest can unmount by hand;
  then an operator [ends the stage](#ending-a-refused-stage-fc5). Until the daemon
  restarts, the host would also accept an `Unstage` under the authority in the stage's
  record, but no tool sends one. If the claim names `s` again by then, that `Unstage` frees it.

## The mark (fc5)

`"Refused":true` in the stage's record says that `s` got `NFS3ERR_IO` because of its claim,
or was about to (`internal/csirecord/refuse.go`).

- **Durable before the first IO.** When a look finds that the right may have passed on, the
  export first answers JUKEBOX and its authority is revoked. Then the mark is written and
  synced like every record. Only then does the export answer IO. So a kill or a power
  cut leaves either no IO, or IO and the mark.
- **If it cannot be written,** the export goes on answering JUKEBOX, in this daemon's life
  also if the claim names `s` again, and the log says so. After a failed write the store
  needs a daemon restart; if the record file is only full, the daemon tries again by itself.
  A restart knows nothing of what could not be written: the table applies anew, and a
  restored claim is served. The guest got no IO and still has its unwritten pages, so look
  at every other host before that restart. `nfs-supervise` [warns](CSI-supervisor.md#what-it-does).
- **Read at every start,** before the claim. The claim store is not needed to refuse. Until
  the daemon's first pass the answer is JUKEBOX, as after any restart.
- **Damaged or missing.** The mark is part of the one file with one checksum. If any of it is
  damaged or the file is gone, the daemon does not start and nothing is served. An intact
  file without the mark says that no IO was given.
- **Limit: an older copy of the file** (a rollback of its dataset, a restored backup) is
  intact and may lack the mark. The daemon cannot tell. Never restore the record directory
  of a host without a look at every other host.
- **Older programs.** A file without a mark has the same bytes as before. A daemon from
  before `fc5` refuses a file with one as not canonical, so a downgrade serves nothing.
- **It goes only with the record,** when the stage has ended: by the operator's command
  below, by an `Unstage` in the same daemon's life, or because the host saw the guest's VM
  process end then. No command takes the mark off a stage that goes on.
- **`refuse-all` alone sets no mark.** The supervisor's IO after a crash says nothing about
  the claim. Its host API looks at the claim too and sets the mark if it finds it gone.
- The node service does not see the mark: `Status` says `refusing`.

## Ending a refused stage (fc5)

The log names the stage: "stage N got IO because of its claim and is never served again".
Whether the mark is right or wrong (for example because an older copy of the claim store was
up for a moment) the way is the same: the guest already dropped its unwritten pages, so it
must mount anew anyway.

1. **Find out who has the volume.** Look at the claim and at every other host.
2. **Unmount in this host's guest,** in every pod too, normally. The export answers IO, so
   it does not hang. If the daemon is gone, start it first (SIGHUP): it goes on refusing.
3. `homelabfs nfs-csi-end-refused --config FILE --stage N --confirm TEXT`, with one of:

| TEXT | For |
|---|---|
| `stage N of <volume_id> is unmounted in the guest` | A claim that does not name `N`. It stays as it is |
| The same, then ` and no other host has or had a stage since` | A claim that names `N` again. It is freed. If the statement is wrong, two hosts will write |

4. Pods stage again by the ordinary rules, as soon as the claim is free.

- **Refuses by default.** Without the exact text the command says what to write and asks
  nothing. The daemon checks text, node, volume and generation again. It refuses a stage
  without the mark, and with the first text a claim that names `N`; then nothing changes.
- **The operator's word.** This host cannot see whether the guest has unmounted or what
  other hosts do. A later `Stage` still makes the node service [prove](CSI.md#proof-that-a-view-is-gone)
  that no older mount is left.
- **Steps:** record `closing`, revoke, `releasing`, free the claim if it names `N`, remove
  the record. The mark stays until the last one. If it is interrupted, repeat the command; until
  then the export answers IO, and nothing else finishes it after a restart.
- **A missing or unreadable claim** stops it: make the claim store right first.
- **Control level and audit** as for [provisioning](#provisioning-a-claim-yb5): operation
  `csi-refused-end`, the daemon's UID only. The audit has the stage and whether the second
  statement was made.
- **Limit:** it needs a running daemon. While the volume cannot be opened, the stage stays
  and `nfs-supervise` refuses to stop.

## Provisioning a claim (yb5)

`homelabfs nfs-csi-claim --config FILE --confirm "first claim of <volume_id>"` makes
the volume's first, free claim. It asks the running daemon (`nfs-serve` with `nfs_csi`)
over the [admin socket](Administration.md#socket-and-authentication), operation
`csi-claim-provision`, and prints the claim as JSON.

- **Refuses by default.** Without the exact confirmation the command says what to
  write and asks nothing. The daemon checks the confirmation, node, volume and
  generation again. The confirmation is the operator's word that **no host has ever
  staged the volume**. The command checks only this host's records. It cannot see: a
  stage or a serving export on another host; a claim that was deleted, or lost when etcd
  was wiped or restored; records of this host that were made anew or rolled back.
  Check every host first.
- **Control level**: the daemon's UID only. It makes a claim that nobody holds and
  never moves or frees one, so it is no Recovery operation. A daemon without
  `nfs_csi` does not know it.
- **Never overwrites.** The write needs the key to be absent. Any claim that exists,
  free or held, stays as it is; the answer is `exists` with its worker, `stage` and
  `highest`, and exit status 0. So a repeat is harmless.
- **Not for a lost claim.** If this host's records ever allocated a stage
  (`LastStage` is not 0), a missing claim is a lost one and the command refuses. No
  tool restores a lost claim. A record directory that was made anew no longer shows it;
  one that served another volume before keeps its `LastStage`, so the command refuses.
- **Audit**: `denied`, or `requested` and then `applied`, `unchanged`, `rejected` or
  `uncertain`. The last one means that the write had no answer: ask again. The daemon
  answers within 1.5 s, so a slow etcd gives an error or `uncertain`; a repeat is safe.
