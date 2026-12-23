# CSI records and claims

> **What:** The bytes of the host's CSI records and claim, the order of the steps, and
> what a host does when a claim or a guest's boot is in doubt. **When:** Before work on
> `internal/csirecord`, `internal/csihost` or `internal/vmproc`, or before an operator
> acts on a claim. **Sections:** records and claims; lost-claim answers; provisioning
> a claim; the guest's VM process. This summary is not normative; the text below decides.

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
  only at a `Stage`, a `ClaimStatus` or a `Publish`, and serves on until
  then. Another worker could stage meanwhile, and both hosts would write. First
  stop that host's daemon or withdraw its export.
  - What it answers once it looks is in [the table below](#lost-claim-answers).
  - The operator may restore the old value only if no other worker has staged
    since: otherwise the old guest could write its old pages over newer data. A
    free claim whose `Highest` is not 0 may show that one has. If in doubt, do not
    restore it; SIGUSR1 fails the volume, and the guest gets IO. That lasts only until
    the daemon restarts, so do not restore the claim after it either.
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
| Names `s` with this host's `Store`, `View` and `Boot` | Served, unless `s` got IO in this daemon's life (below) | It holds |
| Cannot be read (store unreachable) | A serving export goes on; one that has not checked yet: JUKEBOX | A claim never moves away from a running host |
| Missing, corrupt, or free with `Highest` below `s` | JUKEBOX | Lost, provisioned again, or an older copy of the store. Nobody else is known to have staged; waiting keeps the guest's unwritten pages while an operator looks |
| This record store's own, with `Highest` below `s` | JUKEBOX | An older copy of the store; as above |
| Free with `Highest` of `s` or more | `NFS3ERR_IO` | The right may have passed on, and is treated as if it had. It is not certain: the end of an abandoned stage raises `Highest` too, although the claim perhaps never named it |
| Of another worker, also with `Highest` below `s` | `NFS3ERR_IO` | Another may write. An older copy looks the same as a new holder |
| Of this worker with other fields | `NFS3ERR_IO` | The records contradict it |

- **IO stays.** Once a look gave IO for `s`, this daemon never serves `s` again and no
  longer reads its claim, also if the claim names `s` again: another worker may have
  written meanwhile, and the old guest's pages must not land on that.
- **Limit: the daemon forgets it.** That memory is not in the record file. After any
  restart, also one by a supervisor or a host reboot, the table applies anew: a restored
  claim that names `s` is **served**, and one that was another's and was then lost gives
  JUKEBOX. So before an old claim is restored, or an old copy of the claim store comes
  back, the operator must know that no other worker has or had a stage since `s`; the
  daemon does not prevent it after a restart. A durable mark needs a new record field and
  an audited command that lifts it: task `fc5`. Until then `nfs-supervise` [warns](CSI-supervisor.md#what-it-does).
- **Cleaning up after IO.** `Status` then names no authority, so the driver sends no
  `Unstage` and the volume stays blocked for this worker. The guest can unmount by hand.
  The host would accept an `Unstage` under the authority in the stage's record, but no
  tool sends one.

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

## The guest's VM process (xb5)

A guest that reboots leaves its stage behind, and only the host can say that the old
guest is gone. With [`guest_vm`](Configuration.md#nfs-csi), off by default, the daemon
looks at the bhyve process of that VM (`internal/vmproc`). It only reads, with
`sysctl`; it never signals, starts or stops anything. Without the key an old boot's stage blocks,
as before. On another system than FreeBSD on amd64 the key refuses the start.

**`guest_vm` is refused at the start until task `cc5` is done**, on every system. Nothing
proves that the named VM is the NFS client. The name of another VM that runs would be
accepted, and its end would then give the running guest IO and lose its unwritten pages.
`cc5` must prove, at each `Stage`: client address → MAC → bridge member → tap → the PID of
the current launch. What follows holds from then on; only tests run it now. Measured for it on 15.1-RELEASE-p2: `ifconfig tapN` names the VM's
PID in "Opened by PID" for both of its taps; the bridge's address table gives MAC, vlan,
member and an age of up to 1200 s, so an entry can be old.

**A launch** is one run of that process, named by the VM's name, the host's UUID
(`kern.hostuuid`), its boot (`kern.boot_id`), the PID, the process's start and the start of
PID 1. A start is the time since the host's boot: the kernel reports it on the wall clock,
and a clock that is set would make a living process look like another one.

**Current launch.** Exactly one live process with the program name `bhyve`, whose
effective, real and saved user is root, titled `bhyve: <guest_vm>`. None, two, or any
root `bhyve` whose title names no VM is no answer, and `Stage` is refused
(`guest-launch-unknown`; the log has the reason). That also holds for the untitled
process of another VM, for example in bhyve's monitor mode (`-M`).

- **Helpers.** One VM shows three processes (measured): `bhyve: rocky`, `bhyve: system.pwd`
  and `bhyve: system.grp`, the last two most likely its Casper helpers. All three have the
  program name `bhyve`, effective and real user root and no jail; the helpers' parent is
  init. So only the title tells them apart. They count as other VMs' and run no guest, so
  they neither disturb the look nor keep a launch alive.
  `guest_vm` with such a name (`system.*`, `zygote`, `casper`) refuses the start.
- **A launch from a descriptor** has the program name `4`, not `bhyve`, and is not looked
  at: alone it gives "none", which refuses; beside a `bhyve: NAME` it is not noticed. The
  kernel does not allow two VMs of one name.

**Ended** needs one of these, in a table that the daemon can see completely:

| The host sees | Answer |
|---|---|
| The same host UUID and another host boot | Ended |
| No process with that PID, in the table and when asked for alone | Ended |
| A process with that PID that started later (PID reuse) | Ended |
| The same process, also as a zombie | Runs |
| Another host UUID (copied records) or one that many boards share, an older process, another start of PID 1, a jail, hidden processes, any error | No answer: the stage stays |
| The launch is of another VM than `guest_vm` | The boot is unknown, as with a lost file |

- **Doubt frees nothing.** A serving export goes on. After a restart it answers JUKEBOX
  until the process can be looked at.
- **A changed `guest_vm`.** Entries of the VM named before do not count. The export goes on,
  the end of either VM frees nothing, and the guest's own next `Stage` ties its boot to
  the VM named now.
- **Nothing of the old guest is served later.** Before a stage ends as `rebooted`, every
  accepted connection is reset, used or not, and the listener is reopened, which drops
  what waits in its queue. If the address cannot be opened again the end is not complete
  and is tried again; until then nobody is served. `Status` then says `not-ready`, the
  volume's ready metric is off, and the log says it once, with `listener_lost`.
- **A decided end is finished.** Once `rebooted` is recorded, the end is completed without
  another look, also after a restart that lost `boots` or changed `guest_vm`. An end
  recorded as `unmounted` still needs the look, or the guest's own `Unstage`.
- **What an end frees.** The old stage ends as `rebooted`, so its own worker may stage
  the new boot. The old `s` stays in `Unproven` and keeps other workers out: this look is
  no [fence evidence](Takeover/09-v1-authority-and-fence.md).
- **For operators: the limit of 128.** Each guest reboot with a stage adds one `Unproven`
  entry, and nothing removes one. The first already binds the volume to this worker for
  good, even after a clean unstage. At 128 this worker cannot stage it either
  (`record-limit`), and no tool helps. The log warns at every reboot from 96 on; move the
  data to a new volume then. `ClaimStatus` has the count.
- **Kept over a restart.** The file `boots`, beside `records`, maps each guest boot to its
  launch, at most 64: a line `homelabfs.csi-boots/1 ` with the SHA-256 of the rest, then
  canonical JSON. It is synced before the stage is recorded. An entry stays true for
  good, so an old copy only knows less. A lost or damaged file means unknown boots: the
  start goes on and logs it, and the old stage blocks until its own boot stages again or
  an operator acts.
- **Limits.** The boot ID is the guest's word; a boot that the daemon first hears of after
  a restart of the VM is tied to the later process and blocks longer, never less. A new boot in
  the same process (kexec) is not seen as a reboot.
- **Suspend and restore are forbidden** for a guest with `guest_vm`. Restored in a new
  process it is served by its old mount until the next look, about 1 s, and then gets IO;
  if another boot staged meanwhile, its old pages can land there.
- **Equal host UUIDs.** Records copied to a host with the same UUID look like a reboot of
  this one, and free the stage of a guest that runs on the first. The defaults that
  FreeBSD's `/etc/rc.d/hostid` lists are refused, but no list is complete: compare the hosts' UUIDs before the first use.
- **Releases.** The supported release is FreeBSD 15.1-RELEASE on amd64. The daemon checks the size and
  layout of the process table, not the release. The FreeBSD calls have only been compiled
  and vetted, never run. Before the first use on a host or release, run
  `HOMELABFS_VMPROC_LAB=1 go test ./internal/vmproc` there, as the daemon's user and as
  root: with the variable a skipped `TestRealTable` is a failure.