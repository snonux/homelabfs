# Guest path over local NFS: plan

> **What:** The plan for the local NFS guest mount: decision, design, gate
> G1-G10, safety limits and tasks. **When:** Before any guest-path work; it
> replaces the 9p path. **Sections:** Decision (Paul, 2026-12-17); Design; Why
> not FreeBSD's own NFS server over the FUSE mount; What changes compared with
> 9p; Guest gate (replaces zq3); Safety limits; NFS5 daemon configuration;
> Half a frame at the end of the journal (operator page: a volume that does not
> start); Tasks; What happens to the 9p work. This summary is not normative; the text below decides.

[Direction](Direction.md) · [Architecture](Architecture.md) · [Platform interfaces](Platform-interfaces.md)

Status: plan, 2026-12-17. NFS1 (`455`) has a first slice in `internal/nfsfront`, off by default, tested in Go; it ended in **GO** with a real Linux kernel client, off the lab on loopback (7 of 7 runs, go criterion), with one open finding for NFS3 ([NFS1 result](NFS1-result.md)). NFS2 (`555`) added the namespace and attribute procedures, tested in Go and with a real Linux kernel client, off the lab on loopback (23 of 23 steps, [NFS2 result](NFS2-result.md)). NFS3 (`655`) added commit-before-reply for CREATE and every NFS2 namespace and SETATTR reply, durable EXCLUSIVE CREATE, a duplicate request cache, connection deadlines and crash tests, tested in Go; NFS1-F1 is not reproduced on 7.3.4 after a clean stop (0 of 60); after a kill 2 of 20, within G8's 15 s; G8 requires a first-try umount after a clean stop and allows 15 s of retries only after a killed server ([NFS3 result](NFS3-result.md)). NFS5 (`855`) serves it from the daemon as `homelabfs nfs-serve`, off by default, tested in Go; NFS6 (`955`) ran it with a real Linux kernel client, off the lab ([NFS5 result](NFS5-result.md), [NFS6 result](NFS6-result.md)).

## Decision (Paul, 2026-12-17)

Paul asked to re-plan from virtio-9p "to go to the NFS to local connection",
which also removes "the complexity of managing our own kernel". A Rocky guest
mounts HomelabFS over NFS from **its own** FreeBSD host, with the stock Rocky
kernel. HomelabFS below it stays the same: it still does ordering, replication,
recovery and fencing. Long term, workloads run natively on FreeBSD, so this path
is also transitional and should stay small.

The details below are the observer session's choices under Paul's standing rule
("do what you recommend"). They are not Paul's words.

## Design

```
pod → Rocky kernel NFSv3 client → host-only network → HomelabFS daemon on the same host
                                                      (NFS front end → fsapi.Filesystem)
```

| Choice | Default | Why |
|---|---|---|
| Server | NFS front end **inside the HomelabFS daemon** | See the next section |
| Version | NFSv3 over TCP | Small and mostly stateless; the server restart is simple. NFSv4 is much larger |
| Writes | Every WRITE is answered `FILE_SYNC`, after the service commit | No acknowledged data exists only in memory of the NFS layer |
| Locks | `nolock`: POSIX and flock locks stay inside one guest | Same scope Paul accepted for 9p on 2026-10-30. No locks between hosts |
| Credentials | AUTH_SYS: uid, gid and up to 16 groups from the guest | The guest kernel is trusted. More than 16 groups are not supported: Linux sends the first 16 and says nothing, so a later group neither permits nor forbids |
| Network | Private host-only network, no physical uplink, no encryption | The traffic never leaves the host |
| Admission | One listen address, one client address, reserved source ports, filter rules | AUTH_SYS lets any admitted client claim any uid, so pods must not reach the port |
| Not serving | Answer `NFS3ERR_JUKEBOX`; the client waits and retries | Fits gated I/O during recovery; no stale answer |
| Blocked for good | Answer `NFS3ERR_IO`, or `NFS3ERR_NOSPC` when space ran out for the data of a WRITE or a SETATTR size (COMMIT and directory commits answer IO, task 765); this holds while not serving too, where it wins over JUKEBOX (task 865); the reporter is the explicit `nfsfront.Config.FinalRefusal`, without which the front end does not start | A state that cannot end by itself must not be retried without end (task 565: JUKEBOX hung the client in state D) |
| Permission refused | `NFS3ERR_PERM` for a SETATTR of mode, uid, gid or client times that only the owner or root may do; `NFS3ERR_ACCES` for everything else: missing access, a size or times set to now without write access, sticky directories (task 1c5) | The guest shows the status as it is: `EPERM` for a refused chmod or chown and `EACCES` for missing access, as on a local filesystem. A sticky directory gives `EACCES` where a local one gives `EPERM` |
| Guest mount | `hard`, fixed ports, stock `nfs-utils` | No custom kernel; no silent I/O errors on a short outage |

## Why not FreeBSD's own NFS server over the FUSE mount

It would be less code, but it was rejected as the default:

- [FreeBSD bug 283448](https://bugs.freebsd.org/bugzilla/show_bug.cgi?id=283448):
  a use-after-free in fusefs that is reached through `nfsd`, with a kernel panic
  reported on a debug kernel. The copy read on 2026-12-17 was still open and
  named no fix. f3 runs 15.1-RELEASE-p2; whether that has a fix is unknown. A
  panic on f3 would also take Rocky down.
- FUSE servers must meet extra conditions to be exported (export flag, no
  `opendir`, `LOOKUP "."`, 32-bit generations). Our adapter implements `OpenDir`
  and authenticates each calling process, which does not fit `nfsd` requests.

It is the fallback if NFS1 ends in "no-go". Any trial of it then runs in a
disposable FreeBSD guest, never on f3 itself.

## What changes compared with 9p

Given up:

- **No recall of guest caches.** The custom kernel dropped cached data before
  another node changed it. NFS clients normally check when a file is opened. A
  program on another node can briefly read old data. NFS6 measures this and
  fixes the mount options.
- Sharing one file for writing between guests is therefore **not a supported
  pattern**, databases included. One writing guest at a time with failover is
  the supported pattern. Read-only users elsewhere may see short delays.
- All-origin writes stay the HomelabFS core's contract; only the guest's cache
  promise becomes weaker.

### Cache domain rule

The specs ([Takeover](spec/Takeover.md), [Replication](spec/Replication-protocol.md),
[View barriers](spec/View-barriers.md)) require every client view to be closed or
fenced before another authority serves. For NFS this means:

- The domain that closes is the **NFS front end** in the daemon. It stops
  admitting calls, finishes or refuses the ones in flight, and sends no
  successful reply under the old authority. HomelabFS can prove that itself.
- The page cache **inside the guest** lies outside the guarantee. It cannot be
  recalled or proven empty from the host. Reads from it may be old for a time
  that NFS6 measures.
- Dirty guest pages reach the daemon later as new WRITE calls. They are accepted
  only under current authority, and ordered then like any other write. They can
  overwrite newer data from another guest. That is why only one writing guest at
  a time is supported.
- Before another guest takes over as the writer, the old one must have unmounted
  cleanly or be fenced.

This is weaker than the 9p design. FUSE mounts keep the full contract.

Still required:

- Data acknowledged by `fsync` survives a daemon or host crash.
- A guest whose host lost authority gets no successful write.
- The guest never falls back to an ordinary directory below the mount point.

## Guest gate (replaces zq3)

Run by NFS8 on f3 and Rocky with the real single-node daemon and stock kernel.

| Gate | Shows |
|---|---|
| G1 | Mount, read, write, unmount; stock kernel, no added module |
| G2 | uid, gid, groups and permission errors |
| G3 | Data answered by `fsync`/`O_SYNC` survives `kill -9` of the daemon |
| G4 | Create, rename, link, unlink, large directories |
| G5 | mmap with `MS_SYNC` on a 4 MiB file within a stated time (the old T5) |
| G6 | flock and POSIX locks between processes in one guest |
| G7 | Two pods with SELinux enforcing on one mount |
| G8 | Daemon restart with open files: I/O waits, then continues or fails clearly. After a clean stop, a normal umount must work at the first try (NFS1-F1 is not reproduced on 7.3.4 after a clean stop (0 of 60); after a kill 2 of 20, within G8's 15 s). Only after a killed server (SIGKILL), if F1 appears, may a normal umount be retried for up to 15 s, once a `hard` mount on Rocky 5.14 shows the same and no data is lost. Never forced or lazy; longer fails; every wait recorded ([NFS3 result 4.4](NFS3-result.md#44-gate-g8-rule-observer-decisions-2026-12-17)) |
| G9 | SQLite WAL workload with integrity check, across a restart |
| G10 | Daemon stopped or authority lost: no access to the directory below, no successful write |

The volume budget must fit the whole gate. Deleted files free their space at once
when nothing holds them, else when the front end drops its reference (no call in
flight, `IdleRelease` 300 s, LRU), and leftovers at start (`265`, NFS11-F3, S4 plan
5); an orphan whose pin a crash left active keeps counting ([D45-1](lab/D45-1-enospc.md)). The daemon's test setups still
pin it to 4 MiB; `e55` added a reviewed larger budget (`internal/nfsbudget`: default 64 MiB,
at most 128 MiB; [result](NFS11-result.md)). The gate is also bounded by finding NFS11-F1:
after about 500 small mutations a serving lifetime stops and cannot reopen (`m55`, `f55`). Every step is rehearsed
off the lab first with the same settings.

Known limit for G4 and every gate that creates many files (`2c5`): with Trim
off (the default) the journal's history only grows, and a remove makes no room
in it. The history holds 16,384 operations for every NFS budget, and an empty
file created with `O_EXCL` uses 4 of them (5 before task 8m5). The default volume therefore answers
`NO_SPACE` after about 3,580 empty files, not at its 4,096 objects. On a volume
filled that way **at least 256 removes still work**, also after a clean restart
and whatever was read before; then every remove answers `NO_SPACE` for good.
Every file stays readable, also after more restarts
([`xc5`](spec/Durability/04-reads-of-a-full-history.md)).
Truncates to a smaller size use the same share, so each one takes from the 256.
The number holds for a volume filled by a binary with `2c5`: one that an older
binary filled and read up to the limit starts, but may allow no remove at all.
A gate step that must remove everything it made therefore needs far fewer files
than fill the volume (create and remove together stay below 7/8 of 16,384
operations), or Trim on. Trim alone is not enough for a fast client: with the
default sizes one that creates, writes and removes small files is still refused
after about 2,800 of them, until a restart ([why](NFS11-result.md)).

Known limit for G4 and every gate that lists a large directory (`q55`): READDIR
cookies live in one FIFO table of 16,384 per server, and each listing issues new
ones. If more are issued, by any listings, between two READDIR calls of one
listing, its next call gets `BAD_COOKIE` and a Linux client most likely ends the
listing short **without an error** (from `fs/nfs/dir.c`, not yet seen on a
kernel; [NFS2 result section 5](NFS2-result.md#5-findings-and-gaps)). A gate
step therefore never trusts an exit status alone: it compares the names listed
with the names it created (count and set), runs no other listing of the volume
alongside, and keeps one directory well below 16,384 entries (the default volume's
4,096 objects cannot reach that). A short listing is a gate failure, not
a retry. The recommended fix, cookies that are the same for the same entry, is
filed with `q55` and not implemented.

## Safety limits

`AGENTS.md`'s hard rules apply. On 2026-12-17 Paul agreed to word the NFS rule as
"production NFS". This plan stays clear of it:

- the new export is a lab-only listener in the HomelabFS daemon, on its own
  private network, with a disposable volume and synthetic data;
- f0's production NFS server, its exports, stunnel, CARP, mount monitors, PVs
  and consumers are not used, changed, mounted or restarted;
- the port, address and export path must not collide with any of them, and the
  tools check that before starting;
- Rocky is never force-killed. It has had its private network card since NFS7's
  window ([passed 2026-12-23](lab/results/20261223-nfs7-r8/README.md)).

## NFS5 daemon configuration

Task `855` wires the front end into the daemon as `homelabfs nfs-serve
--config FILE --disposable-validation`. Every key is off by default and read
only by that command; `serve` and `mount` refuse them, and with them absent
the daemon is main's (`TestNFSKeysAbsentChangeNothing`). Defaults, safest
first (observer decisions under Paul's standing rule):

- `nfs_listen`: one IP address and port on a private network (RFC 1918 or
  an IPv6 unique local address). The wildcard (`0.0.0.0`, `::`), loopback,
  link-local, multicast, `255.255.255.255` and public addresses are refused.
  That the address is on a host-only link is not checked: the operator
  keeps the port off the LAN; loopback is admitted only inside Go tests. Port 1024-65535, not
  2049, no default.
- `nfs_client`: exactly one address of the same family, not the listen
  address. Client source ports must be reserved (below 1024); no key relaxes
  that.
- `nfs_logical_bytes`: required; the budget comes only from `nfsbudget`
  (4-128 MiB). There is no implicit budget.
- `nfs_max_connections`: 1-16, default 4. Timeouts and the duplicate cache
  keep the front end's defaults.
- `nfs_unpinned_reads`: false. Set, reads journal no pins
  ([`3d5`](spec/Durability/04-reads-of-a-full-history.md#step-b-nfs-reads-without-a-pin)).
- The authority is granted epoch 1 at start. A clean stop closes the server
  first and then revokes; Revoke's nil result is the one "domain closed"
  condition (`Quiesced`). If it is not reached, the volume stays open until
  process exit (fail closed).
- On a dataset that runs short of space growing commands get `NO_SPACE`, reads and removes
  go on, and the volume opens again: **once** without `trim`, since each start leaves its
  workspace behind, unless `remove_old_workspaces` [is on](spec/Durability/06-old-workspaces.md)
  ([el5](spec/Durability/05-full-dataset.md)).
- Status is the read-only admin operation `nfs` (`homelabfs nfs-status`);
  `status` itself is unchanged. `serving` is false too once the volume has failed for good
  (`SIGUSR1`, or a blocked service): then every volume call gets an error.

## Half a frame at the end of the journal

Operator page (`9c5`). You are here because a volume does not start and its log
says this (names in capitals and `N` stand for your values):

```text
incomplete journal tail segments/UUID/UUID/UUID/eN/owner/N-open.hfj at N of N; the last frame of the journal is not whole, and no start cuts it: keep the volume and follow docs/NFS-guest-path.md, "Half a frame at the end of the journal"
```

A kill, a power cut or a full dataset stopped the last write in the middle. That
write was never answered. Everything acknowledged is before it. One command cuts
the half frame off; it keeps the cut bytes. Do not edit or delete anything by hand.

**1. Stop** the supervisor or service that restarts the volume. **2. Look.** This
changes nothing:

```text
homelabfs volume-repair-tail --config FILE --disposable-validation
```

Good answer:

```text
DRY RUN: nothing was changed.
volume:    UUID
journal:   DIR/volume/source/segments/UUID/UUID/UUID/eN/owner/N-open.hfj
cut:       from N to N bytes, which removes the N bytes of frame N that are there
tail:      sha256 SHA256
last kept: frame N, sha256 SHA256
evidence:  the removed bytes are first kept in
           DIR/volume/source/torn-evidence/UUID/UUID/UUID/eN/owner/sN.SHA256.partial
           and described in the .json file beside it
checked:   C1 to C6; C7 and C8: no record evidence, no kept store
plan:      SHA256

If this storage ever reported a sync it did not keep, this cut can drop the
last acknowledged writes, and nothing on disk will show it. Check first:
  - the dataset does not have sync=disabled, and zpool status shows no errors;
  - every layer below keeps a flush (bhyve virtual disks: not verified);
  - a kill, a power cut or a write to a full dataset explains the half frame;
  - the log has no failed journal sync. This command cannot know of one;
  - the system log has no memory or disk errors. A whole last frame that such
    an error damaged in several places can look like half a frame.

To make this cut:
  homelabfs volume-repair-tail --config DIR/config.json --disposable-validation --confirm SHA256
```

**3. Check** the five points with `zfs get sync DATASET`, `zpool status`, the
volume's log and the system log (`dmesg`, `/var/log/messages`). If one is not true, stop: keep the volume and ask. **4. Cut** with the last
line of that answer. Only this says that it worked:

```text
done: DIR/volume/source/segments/UUID/UUID/UUID/eN/owner/N-open.hfj was cut from N to N bytes, and the cut is durable.
The journal ends with frame N. The N bytes are kept in
  DIR/volume/source/torn-evidence/UUID/UUID/UUID/eN/owner/sN.SHA256.partial
Start the volume as usual; the start checks the journal again.
```

**5. Start** the volume as usual. If the command was killed or the power went,
begin again at step 2; that is always safe. If the cut was already made it says:

```text
no torn tail: the journal ends with a whole frame. Nothing was changed.
Start the volume as usual. If an earlier run said "NOT done", make room in the dataset first.
```

### A trimmed volume

On a volume that ran with the key [`trim`](Trim-runbook.md), `workspaces/REUSE` names
the store that every start goes on from. The command reads it by itself; the steps are
the same. The answers of steps 2 and 4 then have more lines. In step 2:

```text
checked:   C1 to C6; C7 and C8: checkpoint N of the kept store names frame N
```

And if the journal was trimmed, after the `plan:` line and at the end of `done:`:

```text
This volume was trimmed. What was written up to frame N is in no journal any
more, only in the kept store
  DIR/volume/workspaces/UUID
Never remove, move or empty that directory, also if the next start refuses it.
This command only reads it.
```

- **Never** touch `workspaces/`, and do not write or remove `REUSE` by hand. Without
  that store the volume is lost, whatever the journal holds.
- Start it as before, with `trim` or without: both go on from that store. An older
  version without the key refuses the volume and harms nothing.
- **Restoring from a snapshot discards every write acknowledged since it was taken**, so
  it is the last resort, never the answer to half a frame. Restore only the whole volume
  directory, from one snapshot, to a new place: clone it, do not roll back
  (`zfs rollback -r` also destroys newer snapshots). A journal and a store of different
  times do not fit. Keep the old directory.

### Every other answer

After a refusal the journal is as it was. Never try to get around one. No answer
at all: see [below](#the-command-does-not-come-back).

| It says | What to do |
|---|---|
| `NOT done: the tail is cut, but the cut is not durable: ...` | The dataset is full or a sync failed. If full: make room as below. Then step 2 |
| `torn tail repair refused: C1: exclusive volume lifecycle: resource temporarily unavailable. Nothing was changed; keep the volume.` | The volume is still open: stop the daemon and its supervisor, then step 2 |
| `torn tail repair refused: C2: the configuration turns replication on; a partner may have accepted the torn frame. Nothing was changed; keep the volume.` Also: `only the disposable single-server profile is repaired`, `the volume takes part in closures`, `the service configuration is not admitted: ...` | There is no repair for such a volume or configuration yet. Keep it and ask |
| `C3: ... stale index` | The journal and the kept index do not fit. Keep the volume and ask |
| `torn tail repair refused: C3: the journal was trimmed and begins at frame N, and workspaces/REUSE names no kept store. Nothing was changed; keep the volume.` | The pointer is gone, but the store is probably still in `workspaces/`. Remove nothing there and ask |
| `C4: <file> at <offset>: ...` | The journal could not be read, or is damaged in another way than by a missing end. First `zpool status`: a read error (`input/output error`) can pass. Put the pool right, then step 2. Only if a healthy pool gives the same answer again (a bad checksum, zeros, a frame of another stream): restore from a snapshot; keep the volume |
| `torn tail repair refused: C5: the N bytes behind the last whole frame are not the beginning of frame N: the magic at byte 0 is wrong. Nothing was changed; keep the volume.` (or another field) | As C4: those bytes are garbage, not half a frame |
| `C6: frame N is whole at byte N of the N bytes behind the last good frame: a frame there is damaged, not cut off` or `C6: the first N of the N bytes behind the last good frame are frame N, whole but for its two length fields: ...` | As C4: a cut would remove a whole frame, perhaps an acknowledged one |
| `C7: checkpoint N names frame N, and frame N is torn. It may have been acknowledged, ...` | The cut could lose an acknowledged write. Suspect the storage. Restore from a snapshot; keep the volume |
| `C7: checkpoint N names frame N with SHA-256 ...` | Nothing says how far the journal was acknowledged. First `zpool status`: put the pool right, then step 2. The same answer again: keep the volume and ask |
| `torn tail repair refused: C7: the index record of the kept store UUID cannot be read, so it does not say how far the journal was acknowledged: the workspace holds no store. Nothing was changed; keep the volume.` (or another reason: `open index read-only: index: corrupt record: the file is empty`, or `mismatching format marker`: the store of another volume) | As the row above. Do not empty or remove the store |
| `torn tail repair refused: C7: the kept store cannot be found: INVALID: reuse pointer "x". Nothing was changed; keep the volume.` (or `names a missing workspace`, or a read error) | As the row above. Do not correct the pointer by hand |
| `C8: checkpoint N has a redo bucket, ...`, `C8: checkpoint N names floor N, and the guard is not on for it` | No crash of this code leaves this. Keep the volume and ask |
| `C9: the journal cannot be synced: ...`, `C9: after the sync of the journal ...` | The storage failed, or somebody else changed the file. Check `zpool status`, then step 2 |
| `torn tail repair refused: C10: the plan has digest SHA256 now, and SHA256 was confirmed. Nothing was changed; keep the volume.` | The digest was mistyped, or the journal changed since. Go back to step 2 and use the new line |
| `torn tail repair refused: C10: the evidence is not durable: no space left on device. The journal was not changed; keep the volume.` | The dataset is full (also `disk quota exceeded`): make room as below, then step 2. With `holds other bytes`: keep the volume and ask |
| `C10: the tail was not cut: the dataset stayed full for 15s: ...` | Make room as below, then step 2 |
| `torn tail repair refused: C10: the tail was not cut: evidence torn-evidence/UUID/UUID/UUID/eN/owner/sN.SHA256.partial holds other bytes. The journal was not changed; keep the volume.` Also: any other text after `the tail was not cut:`, such as `input/output error`, `has N bytes now` | The storage failed, or somebody changed the files. Stop, keep the volume and ask |
| `the cut is durable, but the journal ...` | Do not start. Keep the volume and ask |
| Any other error without a `C` number | It stopped before the journal was read: a wrong `--config`, a missing `volume.json`, bad NFS settings, a directory that cannot be opened. Nothing was changed. Put right what it names, then step 2. Do not create a missing file by hand |

### The command does not come back

Up to 15 seconds on a full dataset is normal, and it says so. A large tail can take
some seconds more to be searched. If it stays longer than a minute, the pool
probably does not answer. In a second terminal look at `zpool status -x`:
`SUSPENDED` means that a device is gone.

- **Do:** bring the device back, then `zpool clear POOL`. The command goes on by
  itself and its answer counts. If it was ended meanwhile, begin at step 2.
- **Do not** remove or replace the lock file: it is `volume.json`, the volume's
  identity. The lock goes away with the command, and until then a start says that
  the volume is in use, which is right.
- **Do not** kill the machine, and do not start a second repair or the volume.
  Ctrl-C and `kill -9` do nothing while the call is stuck in the kernel.
- The pool is healthy and the command still hangs, or the device does not come
  back: leave everything as it is and ask.

**Making room.** Nothing inside a stopped volume can be deleted. Raise the quota
or the reservation, add a vdev, or let the owner of a snapshot release it (in the
lab read [Lab replication](Lab-replication.md) first). The command waits up to 15
seconds by itself for the room that its own cut frees.

The conditions C1 to C10 and why the cut is safe: [design](design/Torn-tail-repair.md).

## Tasks

Execution order (Paul, 2026-12-20): `n65` gets its fresh review and merge;
`955` runs off the lab in parallel with `a55`'s preflight/window. `a55` may
prepare through W5c before `n65`, but W6 onward requires the merged serve-lifetime
fix. `b55` waits for the dependencies below and `n65`, not for S5/S6, emergency
wiring or documentation cleanup. Record G1-G10 separately and resume a failed
gate on the same reviewed candidate rather than repeating earlier passes; the
failed state and evidence stay preserved. After `b55` passed, `d55` removed the
9p code, which reduces the later test burden.

| Task | Content | After |
|---|---|---|
| `455` NFS1 | First slice in the daemon, library or own code, go/no-go | |
| `555` NFS2 | All namespace and attribute operations, credentials | `455` |
| `655` NFS3 | Durability, retries, crash tests | `455` |
| `755` NFS4 | Stable file handles, not-serving and fencing answers ([result](NFS4-result.md)) | `455` |
| `e55` NFS11 | Volume budget above 4 MiB for NFS-served volumes | `455` |
| `855` NFS5 | Daemon configuration, off by default ([result](NFS5-result.md)) | `455`, `e55` |
| `f55` | Core: commit cost must not grow with journal history | `455` |
| `i55` | Core: measure write cost against history, file size, file count and stored data; [it must not grow](Performance.md#write-cost-must-not-grow-with-stored-data-paul-2026-12-17) | `455` |
| `g55` | Core: commit cost must not grow with file size; profile, then design | `f55`, `i55`, `n55` |
| `n55` | Core: one storage design for `g55`, `l55`, `m55` and `k55` | |
| `l55` | Core: no hashing or syncing of every file per command | `n55` |
| `m55` | Core: no full catalog copy per commit | `n55` |
| `k55` | Core: journal trim; blocks every canary, not this gate | `f55`, `n55` |
| `h55` NFS12 | Bounded handle cache in the front end ([result](NFS12-result.md)) | `755` |
| `955` NFS6 | Mount options and guarantees, two clients ([result](NFS6-result.md): `actimeo=1,lookupcache=positive`) | `555`, `655`, `755`, `f55` |
| `n65` | NFS7 serve-lifetime locking and stale-heartbeat fix | existing branch; fresh review, then merge |
| `a55` NFS7 | Lab network, tools, rollback ([passed](lab/results/20261223-nfs7-r8/README.md)) | W6 onward: `n65` |
| `b55` NFS8 | The guest gate on f3 and Rocky ([passed](lab/results/20261223-guest-gate-r9/README.md)) | `855`, `955`, `a55`, `e55`, `f55`, `g55`, `h55`, `i55`, `l55`, `m55`, `n65` |
| `c55` NFS9 | Align the remaining documents | |
| `d55` NFS10 | Remove the 9p code and custom kernel patches (done; tag `last-9p`) | `b55` |

NFS1 stops the route early if it has to: if a Linux client cannot write, fsync,
restart and read back correctly after the first slice and one correction round,
report that instead of starting NFS2.

## What happens to the 9p work

- zq3 ends incomplete and superseded, with r40 as its best result: T1-T4 and
  T6-T10, plus T11 in a weaker form. T5 never passed. It is not recorded as
  passed.
- NFS10 (`d55`) removed the 9p code, the custom kernel patches, the exporter and
  the zq3 harness from `main` after NFS8 had passed (G1-G10, 2026-12-23). The
  tag `last-9p` marks the last commit that has them.
- Unmerged branches are kept, not merged: q45 `bb0ee1a9`, r45 `0bac3a8a`, s45
  `605ae73d`, v45 `f02ac8a7`, x45 `22a3701e`.
- Run records and evidence stay. The filesystem core that zq3 tested (journal,
  commits, permissions, restarts) is used unchanged.
