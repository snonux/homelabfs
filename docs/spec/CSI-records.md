# CSI records and claims

> **What:** The bytes of the host's CSI records and claim, the order of the steps, and
> what a host does when a claim or a guest's boot is in doubt. **When:** Before work on
> `internal/csirecord`, `internal/csihost` or `internal/vmproc`, or before an operator
> acts on a claim or on an export that answers IO or JUKEBOX because of it. **Sections:**
> records and claims; lost-claim answers; the mark; ending a refused stage; provisioning
> a claim; the guest's VM process; the proof that this VM is the NFS client: when it is
> wrong and what the operator must make sure of, what is measured on f3, and the conditions
> for its release. This summary is not normative; the text below decides.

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
| File | `Format` (1), `Cluster`, `Store` (random ID of this file, made once), `Worker`, `LastStage`, `LastPublication`, `Stages` (ascending by volume, at most one per volume: D7). Several configured views of that volume still share this one stage |
| Stage | `Volume`, `View`, `Boot`, `Generation` (`s`), `State`, `End`, `Refused` ([the mark](#the-mark-fc5); only there if `true`), `ReadOnly`, `SharedReaders` (each only there if `true`), `Authority`, `Publications` (ascending by generation) |
| `Authority` | `Incarnation`, `Epoch`, `Closure` (hex SHA-256 naming the closure authority vector) |
| Publication | `Generation` (`g`), `Pod`, `Target` (clean absolute path, unique in the file), `Mode` |

RWX is refused (D1). A stage taken as ROX is `ReadOnly`, and its publications are ROX; one
of a writer has neither, so its bytes are as before `zb5`. An older program refuses a file
with a read-only stage. A stage never changes from one kind to the other. Every change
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
- **Read-only stages** take the exclusive claim by default. With
  [shared readers](CSI-views.md#read-only-views), a claim names a stage only
  through its own matching reader entry. The stage must be read-only. Compare
  the worker, store, generation, view and boot even on readoption. Adding or
  removing a reader preserves every other entry and the generation floor.
  Abandoning a pending join advances the revision if that join can still land.
  A lost reply is resolved against the complete list. An unproven end retains
  its entry and blocks new admissions. No expiry or automatic clearing.
  In the exclusive table below, for shared claims use membership for “names”,
  absence below the stage generation as an older copy and absence at or above
  that generation as a lost right. A format mismatch counts as corrupt.

<a id="lost-claim-answers"></a>
## What a complete stage answers when its claim is in doubt (yb5)

For a `staged` record with generation `s`, after the host looked at the claim (a record in
another state always gets `NFS3ERR_IO`; the last three rows still
[mark](#the-mark-fc5) one that is ending):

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
  record, but no tool sends one. If the claim names `s` again by then, or is older than `s`,
  that `Unstage` frees nothing (`claim-mismatch`): the stage stays `releasing` until an
  operator has looked at the other hosts and ends it.

## The mark (fc5)

`"Refused":true` in the stage's record says that `s` got `NFS3ERR_IO` because of its claim,
or was about to (`internal/csirecord/refuse.go`).

- **Durable before the first IO.** When a look finds that the right may have passed on, the
  export first answers JUKEBOX and its authority is revoked. Then the mark is written and
  synced like every record. Only then does the export answer IO. So a kill or a power
  cut leaves either no IO, or IO and the mark.
- **Also while the stage is ending** (`closing` or `releasing`; task `wc5`). Its export
  answers IO anyway, but its end still has to free the claim, and the driver and the host
  go on with that by themselves. If a look finds that the right may have passed on, by the
  [same table](#lost-claim-answers), the stage gets the mark and its end stops: a claim that
  names `s` again is freed only by the operator's command below. The looks are the
  first pass after a start, a `ClaimStatus` and the release itself. A `ClaimStatus` counts
  before the first pass too, also for a complete stage. It reports the claim that it judged,
  or an error (`busy` while another step runs). Four limits are left:
  - **An ordinary release looks the same.** Once a stage is `releasing` and `unmounted`,
    another worker's claim with `Highest` of `s` or more can be what follows this host's
    release, so the stage ends without a mark. If in truth the claim was lost before it was
    released, and the old value is restored later, no record speaks against it. That holds
    during the release too: after a kill before the record is removed, the next daemon frees
    the restored claim.
  - **What nobody looks at, nobody sees:** if the other worker's claim came and went between
    two looks, the end goes on.
  - **If this mark cannot be written,** the end stops for this daemon's life. A restart
    forgets it, goes on with the end, and frees a claim that names `s`.
  - **An abandoned stage never gets the mark.** The claim may have named it, if only the
    answer to its write was lost. But this host cannot tell a lost claim from an ordinary lost
    race for it, which would then need an operator each time. So if the old claim that names
    `s` is restored, the end frees it, also beside another worker's stage. The stage was
    never served, so its guest has no old pages.
- **If it cannot be written** for a complete stage, the export goes on answering JUKEBOX, in this daemon's life
  also if the claim names `s` again, and the log says so. After a failed write the store
  needs a daemon restart; if the record file is only full, the daemon tries again by itself,
  also before an `Unstage`, which does nothing until the mark is written.
  A restart knows nothing of what could not be written: the table applies anew, and a
  restored claim is served. So look at every other host before that restart;
  `nfs-supervise` [warns](CSI-supervisor.md#what-it-does). The guest got no IO from the
  daemon and still has its unwritten pages. **Beside the refuse-all server** after a crash
  that is not so: it answers IO to every call, whether or not the mark could be written, and
  the guest has dropped its pages.
- **Read at every start,** before the claim. The claim store is not needed to refuse. Until
  the daemon's first pass the answer is JUKEBOX, as after any restart.
- **Damaged or missing.** The mark is part of the one file with one checksum. If any of it is
  damaged or the file is gone, the daemon does not start and nothing is served. An intact
  file without the mark says that no daemon gave IO because of the claim.
- **Limit: an older copy of the file** (a rollback of its dataset, a restored backup) is
  intact and may lack the mark. The daemon cannot tell. Never restore the record directory
  of a host without a look at every other host.
- **Older programs.** A file without a mark has the same bytes as before. A daemon from
  before `fc5` refuses a file with one as not canonical, so a downgrade serves nothing.
- **It goes only with the record,** when the stage has ended: by the operator's command
  below, or by an `Unstage` in the same daemon's life while the claim is another's or was
  released since. No command takes the mark off a
  stage that goes on. The end of the [guest's VM process](#the-guests-vm-process-xb5) does
  not end such a stage: that would free a claim that names `s` again, which needs the
  operator's word about the other hosts.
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
   it does not hang. A guest that has rebooted since has nothing mounted from before. If
   the daemon is gone, start it first (SIGHUP): it goes on refusing.
3. `homelabfs nfs-csi-end-refused --config FILE --stage N --confirm TEXT`, with one of:

| TEXT | For |
|---|---|
| `stage N of <volume_id> is unmounted in the guest` | A claim of another worker, or a free one with `Highest` of `N` or more. It stays as it is |
| The same, then ` and no other host has a stage now` | A claim that names `N` again: it is freed. Or one that is free or this record store's own with `Highest` below `N`: it stays; if it names an earlier stage of this store, the volume stays blocked and no command frees it. Both are copies of the claim store from another time and do not show who has the volume now. If the statement is wrong, two hosts will write |

4. Pods stage again by the ordinary rules, as soon as the claim is free.

- **Refuses by default.** Without the exact text the command says what to write and asks
  nothing. The daemon checks text, node, volume and generation again. It refuses a stage
  without the mark, and with the first text a claim that needs the second; then nothing
  changes. If the claim becomes such a one after the end has begun, the answer is `uncertain`.
- **Why "now" is enough.** Another host may have had a stage meanwhile and ended it. Its data
  is safe: stage `N` is never served again, so the old pages of this guest cannot land on it,
  and the next stage begins with a new mount. Only a stage that still exists would write
  beside it. A host whose guest rebooted or stopped with a stage **counts as having one**:
  that end is unproven, and only the claim that was replaced said so.
- **What the claim cannot show:** a free claim with `Highest` of `N` or more can be an older
  copy too, from before another host's latest stage. It looks like an ordinary release, and
  the first text is enough. Only step 1 finds that.
- **The operator's word.** This host cannot see whether the guest has unmounted or what
  other hosts do. A later `Stage` still makes the node service [prove](CSI.md#proof-that-a-view-is-gone)
  that no older mount is left.
- **Steps:** record `closing`, revoke, `releasing`, free the claim if it names `N`, remove
  the record. The revocation resets every connection and reopens the listener, as after a
  guest's end: the operator's word is no proof that nothing of the old mount is on its way.
  If the address is taken meanwhile, nobody can connect until the command is repeated. The
  mark stays until the last step. If it is interrupted, repeat the command; until then the
  export answers IO, and nothing else finishes it after a restart.
- **A missing or unreadable claim** stops it: make the claim store right first.
- **Control level and audit** as for [provisioning](#provisioning-a-claim-yb5): operation
  `csi-refused-end`, the daemon's UID only. The audit has the stage and whether the second
  statement was made. The time limits and "outcome unknown" are the same too.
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
- **A slow claim store.** The daemon gives it 1.5 s for a read and then the write. A read without an answer fails with
  "nothing was written". A write without one, or no answer of the daemon within 5.5 s, fails with "outcome unknown; ask
  again": the claim may be there. Ask again in both cases; `exists` means that it is.
- **Not for a lost claim.** If this host's records ever allocated a stage
  (`LastStage` is not 0), a missing claim is a lost one and the command refuses. No
  tool restores a lost claim. A record directory that was made anew no longer shows it;
  one that served another volume before keeps its `LastStage`, so the command refuses.
- **Audit**: `denied`, or `requested` and then `applied`, `unchanged`, `rejected` or
  `uncertain`. The last one means that the write had no answer: ask again. The store
  has 1.5 s, so a slow etcd gives an error or `uncertain`; a repeat is safe.

## The guest's VM process (xb5)

A guest that reboots leaves its stage behind, and only the host can say that the old
guest is gone. With [`guest_vm`](Configuration.md#nfs-csi), off by default, the daemon
looks at the bhyve process of that VM (`internal/vmproc`). It only reads, with
`sysctl`, `arp` and `ifconfig`; it never signals or stops anything of the host's. Without the key an old boot's stage blocks,
as before. On another system than FreeBSD on amd64 the key refuses the start.

**`guest_vm` is refused at the start**, on every system, by the constant `guestVMReleased`
in `internal/daemoncli`. With the name of another VM, that VM's end would give the running
guest IO and lose its unwritten pages. The [proof](#the-named-vm-is-the-nfs-client-cc5) that
prevents this ran on f3, but alone and never beside a second VM. The constant changes only
by a decision, once its [conditions](#before-guestvmreleased-may-become-true) are met.
What follows holds from then on; only tests run it now.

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
  another look, also after a restart that lost `boots` or changed `guest_vm`. So is
  `abandoned`: that stage was never returned to a guest or served, so nothing is mounted.
  Without `guest_vm` an `abandoned` end still waits for the guest's own `Unstage`. An end
  recorded as `unmounted` needs the look, or the guest's own `Unstage`.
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
  layout of the process table, not the release. On f3 the look at the
  running VM has worked, as an ordinary user; the end of a real VM was never observed.
  Before the first use on a host or release, run
  `HOMELABFS_VMPROC_LAB=1 go test ./internal/vmproc` there, as the daemon's user and as
  root: with the variable a skipped `TestRealTable` is a failure.

## The named VM is the NFS client (cc5)

`guest_vm` is the operator's word. Before the daemon ties a guest boot to that VM's
process, and again at every later `Stage`, it follows the client's address to a process:

| Link | Asked with | Wrong or old when | So the proof needs |
|---|---|---|---|
| The request → `nfs_client` | The host API and the export admit this one address | Someone else on the segment uses the address and has the worker's key | The API's own certificate check |
| Address → MAC, interface | `arp -n -a` | Any station on the bridge can claim the address with a forged ARP answer; root can set an entry. An entry lives up to 1200 s without being checked | Exactly one entry, learned, complete, not expired; not `permanent`, not `published` |
| Interface → bridge | `ifconfig -n -a` | Only root changes it | Exactly one bridge that is this interface or has it as a member |
| MAC → bridge member | `ifconfig -n BRIDGE addr` | Any station can send with a foreign MAC: the last sender has the entry. It stays up to the bridge's timeout after the last frame | Exactly one entry, learned (`flags=0`), untagged, last frame at most 10 s old |
| Member → tap, PID | `ifconfig -n -a`, "Opened by PID" | Only root, or who can open `/dev/tapN`. The kernel forgets the PID when the tap is closed | A member of that bridge alone, with one PID |
| PID → launch | The process table, as above | PID reuse, a VM that starts again | The same launch before, between and after |

- **When.** The whole chain is followed twice and must be the same both times. Anything
  missing, old, ambiguous or not understood refuses the `Stage` with `guest-not-client`,
  which the driver repeats. A refused `Stage` changes nothing: no boot is tied, no claim
  taken, no stage ended. An existing stage serves on and keeps its claim.
- **Who sees a refusal.** The daemon logs its reason as a warning, once for each new
  reason, and once that a proof is back. Meanwhile `homelabfs_csi_guest_refused` is 1. The
  same holds for `guest-launch-unknown`. The guest gets only the label. `Status` stays
  ready, because the driver would otherwise not ask again. So a pod that hangs in
  `ContainerCreating` beside a ready host needs a look at that log or metric.
- **Nobody waits for a proof.** It runs outside the daemon's one step, so the end of a
  guest, a lost claim and an `Unstage` go on; only a second `Stage` gets `busy`. The process
  is looked at again in the step that ties the boot. A proof ends after 5 s; a command that
  its kill does not end is given up 0.5 s later. Up to 4 such commands can hang while new
  proofs are tried; beyond that every `Stage` is refused until one of them ends.
- **Why 10 s are enough: a `Stage` always follows a fresh frame.** The host asks for the
  proof only inside a `Stage` request, never by itself, and the worker opens a new
  connection for every request. So its frames renewed the entry just before, however
  quiet the guest was. If the request then waits in the daemon for more than 10 s, it is
  refused. The answer is `UNAVAILABLE`; kubelet repeats the call, and each repetition asks
  the host again, over a new connection, also for a stage that is mounted (tested).
- **Why an old ARP entry is harmless.** The host's answers in the request's own TCP
  connection go to the MAC of that entry. A station that does not have it could not have
  finished the TLS handshake. An entry that *changed* after the handshake is not harmless:
  the table is read later (next section).
- **Descriptions.** `ifconfig` prints an interface's description as it is. One with line
  breaks could show a made-up PID, so its list must have exactly the kernel's own
  interfaces, each once, and one PID for each.
- **The table's number is the time that is left**, not an age (measured, below). 1200 is a
  frame of this second. On a release where it is an age, old entries would pass.
- **A forger that is not the named VM** moves an entry to its own member. That has another
  PID or none, so it can prevent a `Stage`, but not prove the named VM.

### When the named VM is proved wrongly

The proof shows which VM answers for `nfs_client`, not which VM mounts. A wrong name alone
never proves. But if `guest_vm` names W while R is the client, W is proved if:

| Case | Why |
|---|---|
| W has R's address too, with its own MAC (duplicate address) | W's ARP answer came last, also between the handshake and the look |
| W answers ARP for R's address (proxy ARP) | The same |
| R is behind W, which does NAT or routes for it | The host only ever sees W |
| `nfs_client` is a shared address (CARP, VRRP) that moves from W to R after the `Stage` | It was true then; nobody looks until the next `Stage` |
| W is a clone with R's MAC and address and sent the last frame | The bridge has one entry for both |

No ill will and no key of the worker is needed. W's end then gives R `NFS3ERR_IO`, and R
loses its unwritten pages. No other worker gets in: the claim keeps this worker, and the old
stage as unproven. The daemon cannot see any of these cases, so **the operator makes sure,
before `guest_vm` is set and after every change of the network or a VM:**

- `nfs_client` is a fixed address on an interface of the VM that `guest_vm` names. Look
  inside the guest, and compare its MAC with the ARP entry and the bridge's entry.
- Nothing else has this address or this MAC: no second VM, no clone or restored copy that
  runs, no other station on the LAN.
- No NAT, router or proxy ARP is between the guest and the host.
- The address is not shared or moved: no CARP, VRRP or other failover address.

### Not covered

- The proof is of the moment of `Stage`. If the address moves to another VM later, nobody
  notices until the next `Stage`, and the end of the first VM takes the export away.
- The bridge's timeout is read now. If root lowers it, an old entry looks fresh; the
  request's own frames renew it anyway.
- An interface whose name has a space refuses every guest of the host.
- **A daemon in a jail**, as in the [NFS7 window](../lab/NFS7-r8-jail.md), cannot use
  `guest_vm`: it sees neither the VM's process nor the bridge, and f3 itself has no ARP
  entry for that private segment. It is refused at every `Stage`. The next section says
  where the daemon runs instead.
- IPv6 clients are refused at the start. An address behind a router has no ARP entry.

### Where the daemon with `guest_vm` runs (qc5)

Decided for the lab, as the safest default. Production decides again.

- **On the host itself, in no jail**, as an unprivileged user of its own that no other
  process has. It needs no right of root's: the look at the VM worked as an ordinary user.
- **`nfs_listen` is the host's own address on the bridge that the guest is on.** For Rocky
  on f3 that is `vm-public`, 10.20.0.133. Only there does the host have an ARP entry for
  the guest, and only there does f3's pf let the guest in: it passes `<trusted_lan>` on
  `vm-public`. On `vm-hfslab` and any other private bridge pf drops every TCP connection to
  f3 itself. So the lab's FreeBSD guests cannot be this daemon's client, and
  `/etc/pf.conf` is not changed for them.
- **The price: the port is on the LAN.** The other stations of `<trusted_lan>` reach it
  too. The export serves `nfs_client` alone, from a reserved port; the host API wants the
  worker's certificate. NFSv3 is not encrypted there. So the lab does it only with a
  disposable volume, for the length of one window.

### What is measured

On f3 (15.1-RELEASE-p2, 2026-12-23), as an ordinary user in group `wheel`, only reading:

| Question | Result |
|---|---|
| Direction of the number | Time left. Silent stations fell from 404 to 384 and from 87 to 67 in 20 s |
| A frame renews it | Rocky stood at 1200 right after a ping, and at 1186 20 s later: its last own frame was 14 s old |
| Form of the tables | As in the tests, which have made-up addresses. Untagged frames are `Vlan0` |
| Settings | `net.link.ether.inet.max_age` 1200, `net.fibs` 1, not in a jail |
| `-n` loads no driver | `kldstat` is the same before and after, 25 modules |
| `ifconfig -a` | Both taps of `rocky` name its PID. The tests' fixture is a recording with one tap |
| `rocky` with its address | Proved twice, in 27 and 36 ms |
| The same, after 11 s without a frame | Refused (1189) |
| `rocky` with the router's address | Refused: no process opened `re0` |
| `rocky` with its address on `vm-hfsnfs` | Refused: no ARP entry |
| A VM that does not run | Refused: no process runs it |
| `rocky` with its address, with the merged code (`981db158`) | Proved, so the comparison with the kernel's list of interfaces and the time limits hold there too. Reported by the operator; the output is not in the repository |

**Not measured:**

- A second VM that runs while `guest_vm` names it. This is the mistake that the proof is
  for, and only the tests' fake has it. Not beside Rocky (memory), but the lab's three
  FreeBSD guests can show it while Rocky is off (condition 2 below).
- A daemon outside a jail, so the whole way from a real `Stage` to the proof, under the
  daemon's own user.
- The end of a real VM and a real guest reboot.
- A tap's holder as `fstat` sees it: for this user it prints only its header.

### Commands to measure it again

For another host or release. They only read; `ping` sends one packet. `GUEST` is the
guest's address and `BRIDGE` its bridge. Run them as the daemon's user, one by one:

```sh
kldstat
/usr/sbin/arp -n -a
/sbin/ifconfig -n -a
ping -c 1 GUEST
/sbin/ifconfig -n BRIDGE addr
sleep 20
/sbin/ifconfig -n BRIDGE addr
sysctl net.link.ether.inet.max_age net.fibs security.jail.jailed
kldstat
```

The guest's number is the bridge's timeout, or 1 less, right after the ping. After the
pause it is lower by the seconds since the guest's last own frame: up to 20 for a quiet
guest. That of a silent station falls by about 20. If a number rises, it is an age and the
proof is wrong there.

Then the proof itself. Build on the workstation, copy the file to the host, and ping the
guest right before each run, because the proof needs a frame of the last 10 s:

```sh
env GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go test -c -o vmproc.test ./internal/vmproc
env HOMELABFS_GUEST_VM=VM HOMELABFS_GUEST_CLIENT=GUEST ./vmproc.test -test.v -test.run '^TestRealClient$'
env HOMELABFS_GUEST_WRONG=1 HOMELABFS_GUEST_VM=VM HOMELABFS_GUEST_CLIENT=ROUTER ./vmproc.test -test.v -test.run '^TestRealClient$'
```

The first must prove the guest. The second passes because the router is refused.

### Runbook

For a host whose daemon has `guest_vm`:

- **After every upgrade of FreeBSD, and before the daemon starts with the key:** run
  `TestRealTable` and `TestRealClient` as above, as the daemon's user. If one fails,
  remove `guest_vm` and start without it: an old stage then blocks after a guest reboot, as
  before, but nothing is freed wrongly.
- **`HomelabFSCSIGuestRefused` fires:** no new pod gets the volume; what is mounted goes on.
  The daemon's log has the reason (`guest-not-client` or `guest-launch-unknown`). Compare
  it with the [operator's list](#when-the-named-vm-is-proved-wrongly). Never answer it with
  another VM's name. The metric stays 1 until a `Stage` is proved, so it also fires after a
  refusal that nobody repeated.
- **Count the unproven stages** with `ClaimStatus` before planned guest reboots: each reboot
  with a stage adds one, no tool removes one, and at
  [128](#the-guests-vm-process-xb5) the volume cannot be staged any more.

### Before `guestVMReleased` may become true

The conditions of the review of `cc5`. Each needs its evidence in the lab results. One
window on f3 measured 2 to 6 and 9 on 2026-12-25, by its [run sheet](../lab/Guest-vm-window.md),
as [r1](../lab/results/20261225-guest-vm-r1/driver.log). Open are 11 and 12.

| # | Condition | State |
|---|---|---|
| 1 | Refusals are logged; a proof is bounded and nobody waits for it; the text on wrong proofs is right | **Met**: by tests, and `TestRealClient` passed on f3 with the merged code |
| 2 | A wrong, running VM is refused on f3, in both directions, right after a frame of each guest, and the right name is proved in the same setting. With the lab's FreeBSD guests while Rocky is off: `HOMELABFS_GUEST_WRONG=1`, the name of one and the address of another | **Met** (r1, `two-guests`): each guest refused under the name of the other, "behind tap1, which PID … opened", and proved under its own |
| 3 | The same with a duplicate address on purpose, to see what a wrong proof looks like | **Met** (r1, `duplicate`): hfs-test1 with the address of hfs-test0 was proved in three rounds of three, hfs-test0 refused. That is why the operator's list above exists. Without the second address the right name was proved again |
| 4 | The end of a real VM is observed: a shutdown and a reboot in the guest, and the VM manager's stop. `Ended` is false until the process is gone, then true, and the new run has another launch. A guest that restarts without the end of its process stays blocked | **Met** (r1, `end-*`): the end was seen 5 to 9 s after it was asked for, and the reboot had another launch. The last sentence by tests, [off the lab](../lab/Guest-vm-window.md#7-what-the-window-cannot-answer): the observer never looks at the guest, only at its process |
| 5 | After the end, "Opened by PID" names nobody or the new run; no helper keeps the old PID | **Met** (r1, the same steps): the tap had the PID before the end, nobody after it, and after the reboot the new run |
| 6 | The whole way in a real daemon outside a jail, as its own user: `Stage`, guest reboot, IO or JUKEBOX for the old boot, `Stage` of the new boot, a claim with one unproven stage. Then a kill of the daemon in the middle of that end | **Met** (r1, `install`, `guest-end`, `after`), with Rocky as the guest: the daemon was killed in the middle of the end, the next one finished it; the new boot got IO, then its own stage, with one unproven stage in the claim. The old boot cannot ask any more; no kernel client was mounted |
| 7 | It is decided where that daemon runs. The jail of the NFS7 window cannot use the key | **Met** for the lab: [on f3 itself, on `vm-public`](#where-the-daemon-with-guest_vm-runs-qc5) |
| 8 | A disposable canary volume only, and the operator's list above checked by hand | **Met** for the lab: the volume is new in each run, and a used folder is refused (tested); the list is filled in (r1, `by-hand.txt`). It is due again before `guest_vm` is set and after each change of the network or a VM |
| 9 | `TestRealTable` with `HOMELABFS_VMPROC_LAB=1`, as the daemon's user and as root, and the hosts' UUIDs compared | **Met** (r1, `install`): as root and as uid 8750 on f3; the UUIDs of f0 to f3 differ (`by-hand.txt`) |
| 10 | An alarm for a guest that stays refused, and a runbook line: after each upgrade of FreeBSD, `TestRealClient` before the daemon starts with the key | **Met**: the rule `HomelabFSCSIGuestRefused` with its test, and the [runbook](#runbook). Installing the rule is the operator's |
| 11 | The operator knows the [limit of 128](#the-guests-vm-process-xb5) unproven stages, one for each guest reboot, and that no tool removes one | Partly: documented, and logged from 96 on; not confirmed |
| 12 | A review of the change that sets the constant | Open |