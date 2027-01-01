# Fence broker store: file store, external copy, readers, installation

> **What:** how the `native-vm-stop-v1` broker keeps its records on the fence
> host, how a lost or old store is noticed, how other processes read it, how the
> launch guard uses it, what closes the other ways to start a guest, what an installation must look like
> how the broker learns what a guest hosts, and what it signs about a stop long past (8b5, lb5, mb5).
> **When:** before changing `internal/fencebroker/filestore`, `launchguard`, `collateral`,
> `copy.go` or `check.go`, starting a lab guest in a new place, or installing the
> store. **Sections:** File store; Record checks; External tombstone copy; A host with one device;
> Reading beside the broker; Launch guard; Installation check; Collateral inventory; Looks and ends; Recorded stop. Record bytes, paths and the
> policy are in [Takeover part 9](Takeover/09-v1-authority-and-fence.md). This
> summary is not normative; the text below decides.

Status 2026-12-24: code only. One command opens the store for writing, [`broker-end`](Takeover/11-broker-process.md), the daemon
does not import it, and nothing has run on FreeBSD or the lab. Decided under the
owner's delegation; the owner may override. The
[runbook](../lab/Fence-store.md) has the installation and incident steps.

## File store

`internal/fencebroker/filestore` implements the `Store` over the
[pinned paths](Takeover/09-v1-authority-and-fence.md#pinned-fence-artefact-formats-sn18).

- **Installation.** The store root and the directories `ops`, `guard`, `attest`
  and `audit` are made at installation, root-owned. The root must have mode
  0700; the four need only be without group or other write. The broker never
  creates them: a missing one refuses, because it may have held guards.
- **Safe files.** Every directory above the store and in it, and every record,
  must be owned by root, without group or other write, and no symlink; a record
  is a regular file with one link. Anything else is an error, which differs from
  "not found". Only names of the pinned layout are reachable, never `key/` or
  the helper's files. A foreign name in the four directories is an error.
- **Writes.** One temporary file `.put.tmp` in the root is written, synced and
  renamed, then every directory from the record up to the root is synced.
  Requests, attestations and audit records are written once: equal bytes
  succeed, different bytes are refused. The allowlist is never written.
- **Uncertain writes.** When the rename or a later sync fails, the record may be
  visible without being durable. The store then refuses every call until it is
  opened again. Opening syncs all its directories before anything is read,
  because a killed broker can leave the same state.
- **One broker.** The inhibition lock is inside one process, so an open store
  holds an exclusive `flock` on its root directory. This is not the helper's
  `lock` file, which each helper call takes while the broker waits for it. The
  lock follows the directory, so each operation first compares it with the
  path. After a difference the store answers nothing more.

## Record checks

Records are checked against each other before a request, `CheckLaunch`, a
recovery authorization or a guard read (`ReadGuard`, `Current`) relies on them.
A record that names another request, VM or number than its path is corrupt.
These are manual incidents, with no stop, no result and no launch:

- a tombstone or an audit record names an operation whose request or state is
  missing, a state has no request, or the audit numbers have a gap;
- a state is behind its audit records or its stored attestation;
- the tombstone is missing or at a lower revision than an operation holds, or
  has fewer recovery grants than the audit;
- the stored ordinal is below that of an operation (checked for requests).

**A damaged proof** (O1): bytes in `attest` whose SHA-256 is not their name. It is corrupt. If COMPLETED operations of exactly one guest name the file, it refuses for that guest only (P5, Q2);
else it may be about any guest and refuses for all three. Nothing is recorded: the name says which bytes were there, so the same file can be put back. `sign` compares too, before it completes.

An audit record whose frame and checksum are right but whose kind this build does not know gives
`ErrNewer`, "written by a newer build" (J2). It refuses the same, for it may forbid a launch, but it is neither
damage nor an incident, and nothing is written beside it. Builds from before this rule call it corrupt.

While an operation is open no launch of its VM starts, and a recovery grant
counts only with its own audit record. That is the newest grant record of the VM,
and its detail reads `grant N launch UUID incarnation UUID` with the values of
the tombstone. N is the grant's number, the revision less the number of revoked
launches; a later revocation does not change it. The number and the incarnation
are new with lb5. No store was ever installed, so none holds an older detail and
nothing converts one. Two losses stay unnoticed: the newest audit
record, whose number is then used again, and the newest write of a broker
killed before its next one, on which nothing had relied yet. Losing every
record of an operation, or restoring the whole store, shows only against the
[external copy](#external-tombstone-copy).

## External tombstone copy

A store put back as a whole, for example with an older boot environment, agrees with itself. The copy is what notices: a second directory with the same `allowlist.bin` and the same `guard/<vm>` records,
and nothing else. Every rule of the file store applies to it, its own `flock` included.

**Place.** The copy is on f3, on another ZFS pool than the store, and outside the boot environments. `Open` refuses a copy on the file system of the store; the installation check demands the other pool.
Without a second pool there is no copy, and the policy stays unavailable. A copy on another host would also survive the loss of f3, but it needs a credential and a network path at every stop, and losing f3
already blocks promotion. It is deferred.

**Order.** A tombstone is made durable in the store, then in the copy, and only then is anything written or done that relies on it: the GUARDED state, a stop, or the audit record of a recovery grant.
Before writing, the broker proves that both are readable and equal.

**Every read needs both, and they must be equal byte for byte.**

| Found | Result |
|---|---|
| neither has a tombstone | the VM was never fenced |
| copy missing, older, newer or different | manual incident: no stop, no result, no launch, no grant |
| copy unreadable, unmounted or replaced | error: the same refusals for every VM, but no incident; the operation resumes when the copy is back |
| copy without the store's allowlist (an empty mount point) | the broker does not start |

**No automatic repair (decision).** A kill between the two writes also leaves a difference, one revision wide, on which nothing relied. The broker could finish that write by itself. It does not: an old
copy must never look normal, so this too is an incident. `InspectCopy` calls it "interrupted" when the copy is exactly one revision behind, is a predecessor of the store's tombstone, and no record relies
on the newest revision. An operation relies on it when it holds that revision; a confirmed grant does only if the newest revision is that grant and not a revocation after it. Then the runbook says how to
finish it by hand. The price is a manual step after a kill in that short window.

**Limit.** The copy holds tombstones only. A store put back to a moment after the VM's newest tombstone is not noticed. That allows no launch and no guard that was not allowed before, because every
revocation and grant is a new tombstone. But an operation can then run again with fresh stop attempts and get a second, different attestation, and an action ordinal can be given out twice. Both
attestations are true and bind the same guard. **Nobody may use the ordinal for order or against replay.** Losing store and copy together is not noticed either. `filestore.Open` takes both directories;
only tests can open a store without a copy.

## A host with one device

**Decided 2026-12-25 by the owner: f3 gets no second storage device.** It has one pool on one disk. What follows:

- **The rule of the second pool stays as it is and is not loosened.** Two datasets, two partitions or a file of the same pool are no second place: one rewind or loss of the pool takes store and copy together, and
  that is [not noticed](#external-tombstone-copy). **`store-check` enforces it** since 2026-12-31: it compares the disks under both pools,
  and refuses one that it cannot tell (a file, a label). It sees names only: two paths to one disk, two volumes of one RAID card, two namespaces of one NVMe device, or a LUN of the host's own first pool pass, and a person has to look for those. `Open` refuses only the same file system, so run `store-check` before each first use.
- **So the store is not installed, the launch guard is not switched on, and there is no proof of the fence at f3.** `launch_guard` stays `off`, `GUARD` stays `none`, and `sshexec.New` refuses. `mb5-5c-on` stays unmerged.

| Part | Without a second device |
|---|---|
| The [isolated exercise](../lab/Fence-exercise.md) and its helper | works at f3 and needs no store. It can stop a lab guest and see it end; every result says `fence_proof: false` |
| Codecs, verifiers, file store, record checks, broker, guard, recorded stop, `broker-show`, `broker-end` | of use in tests, and in a VM with two virtual disks. They hold the rules for the takeover's code and its fake broker. At f3 they have no store to work on |
| `store-check` at f3 | can only say `FAIL` |
| Installation, the closed configurations of the guests, 5c, `Submit`, a [recorded stop](#recorded-stop), `guard-later-start` and `host-boot-succession` at f3 | not possible. The last three need the guard's own records |

**What depends on it** ([slices of the takeover](../design/Takeover-in-the-daemon.md#slices)). A test or a VM can show the code; it says nothing about f3:

- **T7, T8** can be built and tested: they need no proof themselves. In a real takeover with a report from the lost node, T8 there needs a recovery launch, which only the guard permits: not at f3.
- **T10, T12, T14, T15** need the broker's answer: only with the fake broker of a test build, or in VMs. In a daemon the missing proof stays a wait.
- **T16, the lab evidence, and step 6 of `mb5`** cannot be done on this lab. So no takeover of a lost sequencer, no `COLD` and no second takeover is shown there.
  What an operator does instead is in the [runbook](../lab/Fence-store.md#f3-has-one-device). It is no proof for a takeover.

**Open idea, nothing is built: the copy on another host.** No variant inside f3 is known that keeps every promise: whatever lies in the one pool goes back with it. A copy on a host outside f3 and outside the guests
could keep them, if it confirms a tombstone only when that is durable, is read and compared at each check, keeps every other broker out, and is itself never put back unseen. The received replica on f2 is none of
that. It would lose: availability (no stop and no launch while that host or the network is away) and simplicity (a credential on f3, a protocol, a lock across hosts, and a new safety review). It stays
[deferred](#external-tombstone-copy).

## Reading beside the broker

`filestore.Read` is for every process that is not the broker, such as the launch guard and the takeover side.

- It takes no lock: even a shared one would keep a starting broker out.
- It writes nothing and does not repair what a killed broker left.
- It returns one moment of store and copy, never parts of two. It reads everything until two reads in a row are equal. The broker never puts a record back to an earlier content, so nothing changed
  between them.
- It tries 20 times, 10 ms apart. Then a store that kept changing is an error, and a store and copy that still differ are an incident. That is about 190 ms: a copy whose sync takes longer looks the
  same. So this incident counts only if it is still there with the broker stopped. Until then it refuses.
- All checks on owners, modes, paths, allowlist and copy are those of `Open`.

**Limit.** The answer is as old as the read, and its newest record may not be durable yet. A process that acts on it must keep the broker from writing from before the read until it has acted, as the
[launch guard](#launch-guard) does.

**Permission.** Only nil from `PermitLaunch` permits a launch, and the guard's `RecordStart` asks it; the broker's `CheckLaunch` is the same function. It demands a VM of the allowlist and a launch of that VM's node, records that agree, no
open operation, and either no tombstone or the newest confirmed grant for exactly that launch. A readable guard (`ReadGuard`) or agreeing records (`CheckRecords`) permit nothing.

**`hfs-fence broker-show`** reads this way: it takes no lock, writes nothing and opens no key. It lists the open operations, what a run of `broker-end` would do, and which launches of each guest a broker could prove over; [the
runbook](../lab/Fence-store.md#what-is-open) has its exit statuses.

## Launch guard

Task mb5, 2026-12-24; code and fakes only, **off**, never run on FreeBSD.
`hfs-fence launch -store DIR -copy DIR -name NAME`, as root on f3, starts one
enrolled guest or refuses. `DIR` can only be the installed
`/var/db/homelabfs-fence` and `/var/db/homelabfs-fence-copy`: a copy of both from
before a fence agrees with itself and has locks of its own.
`internal/fencebroker/launchguard` has this order:

1. Take the helper's `lock`, waiting up to 5 s: no helper call runs meanwhile.
2. Take the exclusion, `filestore.Exclude`: the exclusive locks of a broker on
   store and copy. A running broker refuses the launch, and none can start until
   the guard lets go. Taking it syncs every directory, as `Open` does, so what is
   read next is durable.
3. Look at the host with the helper's `inspect`: the guest is `Stopped`, Rocky is
   stopped, UUID, configuration, datasets and disks are the enrolled ones, there
   is no vmm context of the guest, no process but the guard names it, and its
   configuration is [closed](#closing-the-open-paths). After
   `vm start`, `vm list` says `Stopped` until the boot loader runs, so a start that a
   killed guard left shows only as a process. A `doas` or `ssh` command line with
   the guest's name refuses as well: type a launch in a root shell.
4. `filestore.Read`, then `RecordStart`: `PermitLaunch`, and the [record of the start](Takeover/04-rc14-rc15-rc04-accept-loss.md#the-host-boot-route-as-built)
   with the boot of the host. A launch [behind which another one was started](Takeover/04-rc14-rc15-rc04-accept-loss.md#a-later-start-of-the-guest) is refused for good. Only its nil permits. The VM UUID comes from the allowlist, so nobody can mistype it.
5. Make the permit file, `vm start NAME`, and wait until `inspect` reports the PID
   of a bhyve.
6. Remove the permit file, then let go of both locks.

Any error in steps 1 to 4 refuses, and nothing was started. Without `-launch`
and `-incarnation` the launch gets fresh random UUIDs, which a VM with a
tombstone never permits: a recovery launch must be named.

**From step 5 on there is no error and no time limit (decision).** A guest that
comes up late must not come up after a broker was let in. If no bhyve appears,
also after a failed `vm start`, or if the permit file cannot be removed, the
guard keeps both locks and says so every minute or so. Until then no stop, grant
or other launch is possible. It catches every signal that it can, `Ctrl-\`
(SIGQUIT) included: SIGKILL ends it, and on FreeBSD a signal from 33 on, which
only a `kill` by hand sends. The guest gets no descriptor above 2 that the guard got from
its parent, for example a shell's lock; if they cannot be marked, nothing starts. The
[runbook](../lab/Fence-store.md#a-launch-that-does-not-end) has the way out.

**The switch.** `launch_guard=off` stands with the same lines in each script that
starts a guest; `off` runs `vm start` as before. It is a constant that a reviewed
commit changes, not an option or a file on f3 that could be missing. It, and
`GUARD` of the host helper, may change only together and only when no path below
is open. `paths_test.go` holds all of this.

**The value of `GUARD` when on (decision).** SHA-256 over the guard's sources:
`launchguard/*.go` and `handin/*.go` without tests, `sshexec/launch.go` and the switch's lines. A test
computes it, so a changed guard needs a new value, with it a new helper and new
enrolments. The program cannot be the input, for it contains the helper. So `GUARD`
does not show which `hfs-fence` is installed on f3; the
[runbook](../lab/Fence-store.md#one-window-for-all-of-it) compares that file.

### Launch paths

The scan covers all tracked kinds of files except tests, fakes and frozen
records. It reads text: a command put together at run time can escape it.

| Path | State |
|---|---|
| `vms.sh`: `start-guest0`, `start-lab` | through the switch |
| `guest-vm-host.sh`: `start-lab` (hfs-test1) | through the switch |
| `launch.go` (`hfs-fence launch`) | the guard itself |
| `vms.sh`: `start-rocky`; `three-nodes.sh`, `transactions.sh`, `suite-vms.sh`, `takeover.sh`, `rows.sh`, `canary.sh` | Rocky by its literal name; QEMU VMs of the machine the script runs on (`tools/cloud/vm.sh`). No fence targets |
| `fence-host.sh`, `power-cut-host.sh`; dry-run texts of the two scripts above; `canary_rehearse.py`, which refuses such words for f3 | only text or help |
| `restart-pair-rocky.py`: `systemctl reboot` in a local Rocky VM; `cl5_cuts.py` and `package-vm.sh`: a start or restart by `tools/cloud/vm.sh` | an NFS client, no fence target, and the script refuses a lab host; a throwaway VM under QEMU, and `vm.sh` reaches no lab host |
| `Fence-store.md`, the runbook | hfs-test0, typed once by a person to see that it ends without a guest |
| `guest-vm-window.sh`: `shutdown -r now` in hfs-test0 | **open until f3 is changed.** Then hfs-test0 stays down, and the case starts it through `vms.sh` |
| not in the repository: any other reboot from inside, `vm restart` typed on f3 | **open until f3 is changed** |
| not in the repository: `vm start` typed on f3 | **open until f3 is changed** |
| not in the repository: start of f3 (`vm_list`) | names only Rocky today, and `inspect` refuses autostart of a guest; **open until f3 is changed** |

Client, text and QEMU exceptions require the exact reviewed path and line. While any
path is open the guard proves nothing, `GUARD` stays `none` and `sshexec.New` refuses.

### Closing the open paths

Slice 5b, 2026-12-24: the code is there, **f3 is not changed**. All of it is in the
guests' own configuration files. vm-bhyve, `rc.conf` and Rocky stay as they are.
Each of the three guests gets two lines, exactly so and once:

```sh
on_restart="shutdown"
bhyve_options="-k /var/db/homelabfs-fence/permits/permit-hfs-test0"
```

- **The permit file.** vm-bhyve hands `bhyve_options` to bhyve, whose `-k FILE` reads
  a configuration file. Without the file bhyve ends with status 4 before it opens
  the VM, so the guest's kernel runs no instruction; vm-bhyve then stops. Only the
  boot loader (`bhyveload`, a program of f3) runs; it opens the guest's system disk,
  also for writing, and never the data disk. The
  guard makes the file, with the [launch for the guest](Takeover/11-broker-process.md#how-a-guest-learns-its-launch) in it, just before its `vm start` and removes it once the
  bhyve is visible. bhyve has read it by then: it takes the title that `vm list`
  looks for only at the end of its preparation.
- **`on_restart`.** Without it vm-bhyve runs bhyve again after a reboot from inside.
  That bhyve would find no permit either; the line covers a permit left by a
  killed guard.

| Path | What closes it |
|---|---|
| Reboot from inside | `on_restart`: the guest stays `Stopped`. Someone starts it through the scripts |
| `vm restart` typed on f3 | vm-bhyve runs bhyve once more, without a permit: it ends |
| `vm start` typed on f3 | No permit: the boot loader runs, bhyve ends |
| f3's own start | The same, also if `vm_list` names a guest |

**Nobody has to remember it.** `inspect` reports `closed=yes` only for exactly these
lines and no `on_fault`. Else the guard refuses to start the guest, and the helper
enrols it with `launch_guard=none`, whatever `GUARD` says. The digest of the
configuration is in the allowlist and in every enrolment. After a later change the
guard, `arm` and `stop` refuse, and `observe` denies `no_replacement`; with a guard
enrolled it also demands `closed` itself. A change after a proof was given stays
possible, so the runbook forbids the way back from then on.

**A permit that stays** after SIGKILL of the guard opens the paths again for that guest, `vm restart` included. `arm` and `stop` then
refuse, so no guest is stopped in vain, `observe` denies `no_replacement`, the broker calls no launch over [by a restart](Takeover/04-rc14-rc15-rc04-accept-loss.md#the-host-boot-route-as-built),
and the next guard removes the file before anything else. **No permit outlives a power cut:** `permits` has to be a tmpfs of its own, as bhyve takes any
path, and the guard starts nothing without it. A boot empties it.

**The order in `observe` and `inspect`:** permit and configuration first, then the processes, the
contexts and `vm list`. With no permit and a closed file at the first look, no later
start succeeds, and an earlier one names the guest in the process table. Read
last, they would miss a start between the two looks whose permit is gone again. A
second look at the end closes nothing more: only root by hand could have made a permit
in between, and could as well do it just after the answer.

**What this rests on.** The sources of vm-bhyve 1.7.5 and of bhyve in FreeBSD's
releng/15.1, and a run of the real vm-bhyve loop on Linux with a fake bhyve. Reported
from FreeBSD 15.1 in a VM: `bhyve -k` with a missing file exits 4 and makes no
context, and a context that `bhyvectl --create` made before stays after that exit. So
vm-bhyve has to destroy the one of `bhyveload`; if it does not, everything refuses
until [a person does](../lab/Fence-store.md#a-vmm-context-that-stays). Nothing ran
on f3. The [step for a person](../lab/Fence-store.md#close-the-guests-configurations)
has the test that shows it there.

**Not closed, by decision:** root on f3 who types a `bhyve` command, makes a permit
file or edits a configuration. No file on f3 stops root. The
runbook forbids it, and `observe` still sees such a guest's process.

### Limits

- SIGKILL of the guard, or its crash, frees the locks at any moment. A `vm start`
  it began goes on. What is left then is the helper's own look: a process that
  names the guest denies `no_replacement`.
- Beside a broker nothing starts. So the broker process must not run for good;
  the default for its slice is one operation per run.
- An old clone mounted at the installed paths is believed.
- One grant can start its launch again after it has ended, in the same boot of the host. The helper's
  supervision is tied to the process and refuses the second one, so there is no
  attestation nor a [later start](Takeover/04-rc14-rc15-rc04-accept-loss.md#a-later-start-of-the-guest), but nothing enforces "one identity, one process" here. The guard only says it.
- The UUIDs of a launch are recorded, printed and [told to the guest](Takeover/11-broker-process.md#how-a-guest-learns-its-launch),
  if its service is on. Which daemon ran in it says the
  [join record](Takeover/11-broker-process.md#the-join-record-at-the-nodes)
  of the nodes, and nothing here.
- Go's `flock` and FreeBSD's `lockf` exclude each other: shown on FreeBSD
  15.1-RELEASE-p8 in a VM (reported to review 1), where SIGKILL freed the lock at
  once and a detached child did not keep it. Open: f3's ZFS paths and the guard's
  own binary.

## Installation check

`hfs-fence store-check -store DIR -copy DIR`, run as root on f3, reports each
point as `ok` or `FAIL` and exits non-zero after any failure. It only reads,
takes no lock, installs and repairs nothing, and can run beside a broker. It
demands:

- root-owned directories above both places; exact modes: 0700 for directories,
  0400 for `allowlist.bin` and `key/attest.ed25519`; one link each;
- for store and copy each an own ZFS dataset mounted exactly there, outside the
  container of the running root dataset (`pool/ROOT`), with `sync=standard`,
  `canmount=on` and `readonly=off`; and two different pools; in the store a tmpfs of its own at `permits`;
- a readable store and copy with the same valid allowlist; for each enrolled VM
  records that agree and an equal copy; no tombstone of another VM;
- the installed helper, if there is one, is the one of the running `hfs-fence`.

It also prints the SHA-256 of both installed programs. Nothing else compares them after
the installation, so [compare them](../lab/Fence-store.md#replace-the-programs) by hand.

It never opens the attestation key. The broker compares the key with the
allowlist when it starts. The check cannot see whether the store's dataset, and
so the key, is replicated to another host; the runbook has that step.

## Collateral inventory

Task mb5, slice 6, first half, 2026-12-24, all-origin volumes 2026-12-31; written by [two commands](Takeover/11-broker-process.md#who-writes-the-inventory).
A stop interrupts everything in the guest, so the broker refuses a plan that does not
name every role there. `internal/fencebroker/collateral` tells it which roles these are.

f3 cannot look into a guest, and a fence has to work while the guest, its network and
etcd answer nothing. So the roles come from two files on f3 that were made **while the
guests ran**. The broker reads them anew at [each look](#looks-and-ends):

- **The static cluster file of the daemons.** The guest counts as sequencer, partner **and**
  replica of each volume in it, whatever its configured role is: A and B move with every
  takeover, and nobody can be asked then. The plan has to name all three, with
  what the stop means for the quorum. A guest outside a volume is refused as a whole,
  because it could still be the origin of writes there, and no role says that.
- **One inventory document,** `homelabfs.fence-collateral/2` (never `/1`): strict JSON, every field
  once. It has `schema`, `run`, `allowlist_sha256`, `stated_by` and for **every enrolled
  guest** `name`, `node`, `incarnation`, `launch`, `cluster_sha256`,
  `loaded_cluster_sha256`, `own_volumes`, `all_origin_volumes`, `etcd_members`, `mounts` (the views), `workloads`
  and `complete`. An empty list is written as `[]`; a missing one is an error.

**Three things that no file says** are therefore written down by a person; without them the
broker refuses:

- `loaded_cluster_sha256`: the digest of the cluster file that every daemon of the guest
  loaded. A daemon reads it once, at its start, so the file in the guest
  (`cluster_sha256`) may be another by now. A daemon with `all_origin_takeover` says it
  since 2026-12-31 (`takeover.loaded`), and `fence-statement` compares. For any other daemon
  whoever looks compares its start with the last change of the file.
- `own_volumes`: every volume that a daemon serves by its own configuration (`volume_id`, as `nfs-serve` does), whether the cluster file names it or
  not. It counts as sequencer, partner and replica too. A takeover of one that is not in the cluster file is refused.
- `all_origin_volumes`: the volume of **every configuration** of `replication-serve` there (`volume_id`), also if its daemon is down or was never let in
  again; `[]` only if there is none. The cluster file has an empty `volumes`, so only this list says it. It counts whole too, and it **can** have a takeover.

`stated_by` is the person who answers for this: a short name in lower case. The audit record of **each stop** names the SHA-256 of the
inventory and of the cluster file, this person and the authorization. The document itself is not copied into the store: whoever writes
it keeps it in the run's evidence folder, or the digest leads to nothing.

**Refused,** with no role returned and nothing stopped:

- a file that is missing, damaged, not root's or writable by others;
- an inventory of another run, allowlist, node or launch. Its `incarnation` and `launch` are
  compared with those of the request, and these are the guest's. So a daemon that started
  again in the same guest is **not** noticed here (this said the opposite before 2026-12-24);
  that needs the [join record](Takeover/08-rc01-close-and-notes.md#t2-launch-join);
- a `cluster_sha256` or `loaded_cluster_sha256` of **any** guest that is not the digest of
  the cluster file: it runs with other volumes than the broker knows;
- an enrolled guest that is missing, twice in it or not `complete`, or a guest that is not enrolled or has another node than its enrolment;
- one incarnation, launch, etcd member, view, workload or own volume in two guests, or anything
  twice in one. The error names both guests and the identity. Only an all-origin volume, or an own one that the
  cluster file names too, may be in several guests, and no volume is own in one place and all-origin in another;
- an identity that is no UUID in its usual spelling, or no `stated_by`;
- a request for a view that is not among the guest's mounts, or for a volume that is neither in the cluster file
  nor an all-origin one of this guest: its proof would close a view that lives elsewhere. For a stop also: an all-origin volume that the cluster file
  names, that another guest has and this one not, or that an enrolled member of the asked authority (form 2: any guest) has not.

**Decided:** all of this is the narrow choice, and it can refuse a plan that would have been right. A member of etcd is named by a UUID that the
run gives it, because etcd's own ID is none. A node with `all_origin_takeover` has no mount with a view: it refuses a front end, and its NFS export has none. If
something else there has one, write it down all the same: A is stopped, and each later attempt waits ([finding 2](Takeover/11-broker-process.md)).

**Limits.** `mounts`, `workloads`, `etcd_members`, `own_volumes`, `all_origin_volumes`, `loaded_cluster_sha256`
and `complete` are statements of whoever looked into the guest, like `clients_enclosed` of the preflight: f3 cannot check them.
Whatever starts in the same launch after the look is not seen, so the run starts nothing
in between. If an inventory is refused after a first stop was sent, no other is sent, but
the guest may go down by the first.
Neither the quorum nor whether the guest holds the only copy of unsynced history is
computed: that stays with the plan. **Open:** where the two files lie on the host comes with the
broker process.

## Looks and ends

Task mb5, conditions D1 to D3 of the review of 2026-12-24. A **look** asks the inventory
and the Authorizer whether this request is allowed now. A yes that names no document is a
refusal. The end of the caller's context is neither. The broker looks:

| Before | A refusal |
|---|---|
| the request is accepted | writes an audit record only |
| the tombstone | is returned and audited. The operation stays open and its 120 s run on: the same request may ask again in them |
| the first stop | the same, but the tombstone is there, and the launch stays revoked for good |
| the second and third stop | only prevents these. What the first did is still observed |
| **the proof is signed** | is returned and audited. The recorded exit stays open: each further request or `EndExpired` looks again. The first refusal after its [longer 120 s](#looks-and-ends) ends it UNKNOWN without a proof. The guest is down and its launch revoked |

The error says which it was (K1): `ErrOpen` for each refusal inside an accepted operation, and with it
`ErrStopped` if the guest has ended and only the proof is missing. The same request asks again;
another one gets `ErrConflict` until the operation has ended.

**The look before the proof** is there because the proof closes every view of the request.
If a view turned out to live in another guest, its clients go on there, and a proof would
allow two writers. Nothing but the proof is lost: a new request with a new authorization, right
this time, gets it for the guest that is already down, because the helper still shows the exit
that its supervisor saw. That ends with the next start of f3, and with the next launch of this
guest: the inventory then names that one. So an Authorizer must be able
to say yes for a guest that is down. After a kill between exit and proof the broker looks again; only
bytes that are in the store already, after a yes, are completed without a look.

**When an operation ends.** Its 120 s run from the stored start, whether a broker runs or
not; only a refused proof gets longer (below). **A clock that went back ends them at once** (F2): when it shows less than the start, or
less than this broker saw while it worked on the operation, nobody knows how much is left. The result names the clock. No answer
of the host that came meanwhile counts. A broker that started again knows only the start: it can miss
a jump that ends after the start, which lengthens the 120 s by that jump. After them no stop is sent. If the launch was not revoked by then, it **stays
unrevoked**: the state is UNKNOWN with guard revision 0, no tombstone is written, and the guest
can start again. Nobody was allowed to stop it, and nobody did. A build from before
this rule refuses such a state as damaged, so do not go back to one; a store of an earlier
build opens, and what it revoked stays revoked.

**Who ends it.** The same request, sent again, or the broker by itself: `EndExpired` ends every
operation whose time is over, whatever plans are configured. A recorded exit does not wait for that:
its proof is looked at and signed at once, before the authorization runs out. A refusal ends it only after 120 s (J1),
because after a new start of f3 nobody can observe that exit again. **For a recorded exit these count from the
later of the operation's start and the start of the broker process** (decided 2026-12-24), so a long
reboot of f3 does not lose the proof. This only keeps the guest blocked for longer: no stop is sent after an
exit, and everything without a recorded exit keeps the bound from the stored start. Each new start of the
broker gives a refused exit another 120 s. A clock that went back ends it all the same, and a broker
start that is later than now does not count. The [broker process](Takeover/11-broker-process.md) may start only
when the clock is set, and should wait for the inventory and the Authorizer to be readable. It must
call `EndExpired` at its start and then at least every 10 s. Neither
`CheckLaunch` nor `hfs-fence launch` does it: they only read. Two cases stay open, and every launch
of the guest with them: an exit that is recorded but not yet proven, while its plan is not
configured, because its look needs the plan; and records that contradict each other, which
a person has to resolve.

**A recovery launch waits for the proof** (F1). While no stop of the launch that was revoked last
is COMPLETED, whatever the reason, `AuthorizeRecoveryLaunch` refuses with `ErrUnproven`, because the
grant would lose that proof for good. A [later start](Takeover/04-rc14-rc15-rc04-accept-loss.md#a-later-start-of-the-guest) of kind 12 is a proof too, and no grant loses it. Else two things end this:

- a new request about that launch, with the right documents, that ends COMPLETED;
- `GiveUpProof`: a person gives the proof up by name. The audit gets the record *proof given up* with
  the request that revoked the launch and the name. It counts for this launch only, until a new request
  about it is accepted; a grant that was given before that stays valid. It permits no launch by itself, and a takeover that needs the proof then never gets
  it. The broker cannot check the name; the caller has to know the person. [`hfs-fence grant`](Takeover/11-broker-process.md#grant-as-built) calls it.

It is decided from the stored states and not from the reason of the UNKNOWN: a kill can lose that. A grant
that an earlier build recorded stays valid. A build from before this rule refuses a store with
a *proof given up* as corrupt.

**A launch is granted once** (M1, M2). The broker refuses by name (`ErrConflict`) a grant for a launch that shares its
launch UUID or its incarnation with the standing grant, also with one that a kill interrupted, or with any recorded one. A repeat
could end the proof about that launch for good: a kill in it, or another launch between the two, looks in the
[count](#recorded-stop) as if a later launch had been allowed. An interrupted grant that another one replaced leaves no trace;
it never allowed anything. Earlier builds did repeat grants, and the count stays strict in their stores.

## Recorded stop

Task mb5, 2026-12-24, with E1 to E4 and H1 to H4 of its reviews; code only, no command asks for it. A
second attempt cannot stop a launch again, and it takes over no attestation of the first
one. For it the broker signs a **recorded stop**: *guest launch L ended, and its
revocation still stood when you asked.* It is the evidence of the route
[`guard-recorded-stop`](Takeover/04-rc14-rc15-rc04-accept-loss.md#exclusion-after-a-cold-reboot).
It does not make `Current` and the attestation verifier less strict: the first check of a
proof wants the guard exactly as attested, and L's end seen before a later launch was allowed (K2;
[way out](../lab/Fence-store.md#a-proof-that-the-first-check-refuses)). `Current` is told the launch. It refuses a
tombstone that holds a recovery grant, and it counts the grants before (L2, L3).
**The count:** each revision of a tombstone is a grant or a revocation, so the grants up to the attested one are its revision less its revocations. From L's own first grant on, all
of them must be grants of L, by the audit. If L was never granted, it is older than the first tombstone, and there
must be none. So a wrong request before L's stop costs no proof, whatever it revoked, and a later launch counts also if L
was revoked only after it. **What it cannot see** (M3): it counts what was granted, not what ran. So it holds only while every start goes through the
[launch guard](#launch-guard): a guest that was started by hand is not counted. And nothing orders two launches from before the
first tombstone; there only the helper's supervision tells whose end was seen. The recorded stop asks the same, and `launchverify`, which has only a reader,
asks `FirstCheck`, the same function as `Current` (L1).

**L is a guest's launch:** the node, incarnation and launch UUID that the guard drew. A daemon's
launch is another thing with an incarnation of its own. Without a join record of the two, which
does not exist yet, **the answer says nothing about any daemon launch**.

**Bytes.** Kind 4, version 1.0, form 0 (forms [1](Takeover/04-rc14-rc15-rc04-accept-loss.md#the-host-boot-route-as-built) and [2](Takeover/04-rc14-rc15-rc04-accept-loss.md#a-later-start-of-the-guest): also by a restart of the host or a later start) of the
[envelope](Takeover/09-v1-authority-and-fence.md#pinned-fence-artefact-formats-sn18), then
`key_id || signature` as for an attestation, by the same key, over
`HFS native-vm-stop-v1 recorded stop`, NUL and the body. The payload is

- the question: `run:uuid || attempt:uuid || promise_sha256:bytes[32] || nonce:bytes[32] ||
  target:Target || views:array<uuid> || floor_guard:GuardBinding || floor_history:History`;
- the answer: `allowlist_sha256:bytes[32] || guard:GuardBinding || history:History ||
  proof_sha256:bytes[32] || requested:array<uuid> || present:array<Target || array<uuid>> ||
  evidence:blob (1..256)`.

`History = length:u64 || sha256:bytes[32]` stands for the audit records 1 to `length`: it starts
at zero, and each record makes it SHA-256 of `HFS native-vm-stop-v1 history`, NUL, the value
before and the SHA-256 of the record. `guard` and `history` are the present ones. The first
proof is named for the evidence only; nobody has to have it. No time is in it.

**The broker answers** under its lock and only if all of this holds; else nothing is signed:

- its store has the [external copy](#external-tombstone-copy), and both are readable and equal;
- the run is one of its approved plans, and the plan names the VM;
- the records agree, and no incident of this VM was recorded **after** the end of L's stop. One
  before it was settled by then, because the end was seen under records that agreed;
- no operation on the VM is open, and the tombstone revokes L, by itself or by an identity that it shares. A later stop of another launch
  is no obstacle;
- an operation on L is COMPLETED, under the present allowlist and key. L may have been revoked by an
  earlier one, also one with a wrong identity, that ended UNKNOWN; such a one by itself never gets an answer;
- **no later launch was allowed before that end was seen**: the attested tombstone held
  no grant, and the grants before it are [counted](#recorded-stop) as above. A grant that a kill interrupted counts too, although it allowed nothing;
- the records contain the node's floor: the history up to its length, or, if it has none, the
  attestation with that guard;
- the views agree, and the inventory looked at L or at a later launch (next paragraph).

For a recorded stop it asks no host. It asks no Authorizer, stops nothing and does not know whether the attempt or its
promise exists: it repeats them only. Whichever method of the broker meets an incident records it,
once. `hfs-fence launch` records none. A tombstone write that a kill
[interrupted](#external-tombstone-copy) before its copy blocks the guest like an incident until somebody finishes it, but is
recorded as a refusal: nothing relied on it, so L's answers go on afterwards.

**The floor** is the **one** last thing that the node accepted about this guest, as a whole: an answer with its guard and
history, or a first proof with its guard and no history. The guard of one with the history of the other
would hide that the proven stop was lost. Only the two `Floor` methods in `codec` make one.

**Views.** The node says which views it means to close. They must be exactly those of the
stop's request. The broker reads the [present inventory](#collateral-inventory) of the asking run
anew and names for each enrolled guest the launch it was looked at in and its views. If that is still L, the views must
be the same; in any other guest or launch none of them may be. The first difference is refused
by the name of the view: a view that was registered elsewhere or in a later launch has not ended.
Both sides check this. The broker also refuses an inventory that looked at this guest in any launch but L or one that was
granted after L's end: a slip in the name would pass for a later launch, which says little about L.
**An old inventory is believed:** one that still describes L although a later launch has run. So the operator
looks anew after each grant. The views stay the word of a person: the broker compares two statements.

**The node checks** ([its duties](../design/Takeover-in-the-daemon.md#what-the-node-owes-the-brokers-answers)
in one list) key, signature and pinned allowlist, that the whole question is its own, that the guard is the
VM's, that neither revision nor history is below its floor or beside it at the same number, that every
enrolled guest is named, and the views.

**A node may conclude:**

- L ended for good, and the named views with it;
- at some moment after it drew the nonce, no launch with L's identities was permitted, and
  the store still held every answer and proof that the node had accepted before. One thing it named can be
  lost unseen: the revocation of a launch whose stop ended UNKNOWN, if two kills lost both of its audit
  records before the store and copy were put back.

**It may not conclude:**

- that a daemon launch ended (above), or a view that is not named;
- that the guest is down now. A recovery launch may run; the answer is about L only;
- that the tombstone or the views are unchanged since. A later question needs a later answer;
- anything about authority, the pair or the right to serve, or that the attempt is the only one: two
  that ask at once both get a true answer, and etcd decides;
- that L's data is safe or was reported;
- that nobody went around the broker: root on f3 can ([limits](#limits)).

**A store and copy both put back** agree with each other. The floor notices it however long the new
history is, because the lost records are not in it. A node without a floor cannot notice it.

**When there is never an answer,** the attempt is `WAITING(close:<node>)`, and nothing in
the broker ends that. Who does:

| Why | Who ends it |
|---|---|
| a stop still open, no plan, a wrong or old inventory | the operator puts it right, and the attempt asks again |
| the views differ although the inventory is right | the operator starts an attempt whose inventory names the views of the stop. A view that lives on elsewhere needs its own close |
| L's stop ended UNKNOWN and L is down | the operator lets the attempt ask for a new stop; the supervisor may still show the exit |
| a grant before the end was seen; a new allowlist | the start of another launch by the launch guard, which [proves L over](Takeover/04-rc14-rc15-rc04-accept-loss.md#a-later-start-of-the-guest); or the operator, by a restart of f3 and `COLD` with [`host-boot-succession`](Takeover/04-rc14-rc15-rc04-accept-loss.md#exclusion-after-a-cold-reboot). Both off as all of this |
| an incident after the end, other than an interrupted write; the floor is not in the records | nobody by a proof: that route wants a continuous guard too. The owner gives the volume up, and the lab starts with a new store, key and guests |

The broker refuses a grant while the stop of the launch before is UNKNOWN, unless a person
[gives the proof up](#looks-and-ends). Nobody installs a new allowlist while an attempt is open.

**Open:** how question and answer travel (step 7 of
[mb5](Takeover/09-v1-authority-and-fence.md#broker-state-machine-sn19)).
