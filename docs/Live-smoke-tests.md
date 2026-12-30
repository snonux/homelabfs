# Stage 2: live f3s end-to-end smoke tests

> **Summary (not normative; the text below decides).** What: the live smoke checks L01 to
> L10 and what they require. When: before planning a live smoke run or changing a check.
> Sections: entry conditions, isolation and preflight, smoke matrix, after a failed run,
> the digest of the replicas (L08), a volume on three nodes, what the daemon says, the last look (`collect`), completion and escalation.

[Stage 1 native integration](Integration-tests.md) · [Approval and automation](Test-automation.md) · [Deployment compatibility](Deployment-tests.md)

> **2026-12-17, aligned by task `c55`:** the guest path is now a local NFS
> mount from the HomelabFS daemon on the guest's own FreeBSD host, with the
> stock Rocky kernel ([plan](NFS-guest-path.md)). 9p, the custom kernel and
> zq3 ended then and their code is removed (tag `last-9p`); zq3 was superseded, not
> passed (best run r40). Text marked
> *Historical (9p)* describes the removed path and stays as record. What has run on the lab is in the
> [README](../README.md) status.

The [Stage 2 runner](Live-smoke-runner.md) implements local planning, a pinned
deployment-adapter protocol, bounded Rocky probes, evidence validation and
failure preservation. Deployed management/inspection APIs and their adapter
remain required inputs; no live execution is implied. Every step can pass for a
[volume on three nodes](#a-volume-on-three-nodes), in VMs and with all its keys on. No run
on a real host has been made ([what one needs](#what-a-real-run-needs)).

## Entry conditions

Stage 1 must pass for the candidate release. Deploy validated HomelabFS artifacts for dedicated canary volumes on the selected FreeBSD f3s hosts under a separately authorized installation plan. Preserve production workloads, PVs and NFS services; only synthetic canary data is allowed. Then prepare a live smoke plan and obtain **explicit approval for Stage 2**. Deployment finishing does not start tests automatically. Run this stage through scripts, with no LLM in the execution loop.

Test from each participating Rocky VM using its actual deployed kernel, transport, permissions, and mount configuration:

```text
Rocky test process → stock-kernel NFSv3 mount → host-only network → HomelabFS daemon on the same host (NFS front end) → ZFS + configured replicas
```

*Historical (9p):* the path was `Rocky test process → deployed 9p mount → bhyve →
host HomelabFS FUSE → ZFS + configured replicas`.

This complements the native integration suite: it catches wrong packages, unsupported guest kernels, misconfigured exports, credential issues, and publication/readiness mistakes on the real infrastructure. It does not replace the lab's fault-injection tests.

## Isolation and preflight

Provision dedicated run-owned smoke volumes using the real HomelabFS management path. Do not place temporary files in an application's existing volume. Give each participating host a local-primary test volume so normal test I/O follows the intended locality model. Use unique run IDs, quotas, numeric test users/groups, and bounded byte/operation/time limits declared in the approved plan.

Before writing, scripts verify mount identity end to end, expected volume ID and epoch, ServingReady at the guest's colocated host ([CSI decision D3](spec/CSI.md#decisions)), replica readiness, installed versions, kernel capabilities, and space/headroom. A directory existing or `mountpoint` returning true is not sufficient. Fail before writes if the guest path could reach a raw backing tree, empty fallback directory, incorrect volume, or a host that is not ServingReady.

The runner stores its oracle and report outside the smoke volumes. No default reboot, forced unmount, daemon kill, network partition, physical-host shutdown, emergency-mode change, or production-volume ownership transfer is part of live smoke testing.

## Scripted smoke matrix

| ID | Check | Expected result |
|---|---|---|
| L01 | Inventory each real FreeBSD host and Rocky guest; verify the expected NFS path ([what the mount must be](Live-smoke-runner.md#the-nfs-mount-check)) | Approved versions and identities match; another server, export or version, a soft mount and an unavailable mount block testing |
| L02 | Create, write, fsync, reopen, read and checksum in each dedicated local-primary volume | Correct bytes; bounded completion time; no premature readiness |
| L03 | mkdir/rmdir, rename replacement, truncate, hard link, unlink-open | Required filesystem semantics preserved through the deployed path |
| L04 | UID/GID, mode changes, permitted and denied access using the selected test identities | Credentials and permissions preserved; unauthorized access denied |
| L05 | Two test processes contend on flock/fcntl; writable mmap plus flush/sync | Supported lock domain (one guest, `nolock` on the NFS path) and mmap behavior hold on the actual guest mount |
| L06 | Small SQLite DELETE/WAL transactions with FULL sync, close/reopen and integrity check | Committed state and integrity checks pass; no production database touched |
| L07 | Observe received/durable/applied positions for smoke-volume writes and wait for async catch-up | Sync acceptance follows the contract; every configured replica reaches the expected checkpoint within the test budget |
| L08 | Verify replica state through a supported inspection/checkpoint mechanism | Expected content and metadata at a common committed point; do not mount passive replicas for ordinary stale reads |
| L09 | Run a small bounded mix of independent file I/O on the smoke volumes and inspect health metrics | No errors, unexpected cluster degradation, unbounded lag, or resource growth; not a saturating benchmark |
| L10 | Remove run-owned smoke objects/volumes through supported APIs and verify cleanup | No smoke residue; production volume state and service health remain unaffected |

For L07/L08, define the necessary administrative observability API during implementation. Missing replication evidence is a test failure or explicit unsupported gate, not permission to assume replicas are current. Poll with deadlines rather than arbitrary sleeps.

The Stage 2 baseline profile targets real Rocky guests through adapter-managed probes; the controller and pinned deployment adapter run locally. It does not depend on changing any application deployment. Kubernetes smoke profiles are unsupported and rejected by the runner. A future optional profile would need to run a disposable pod using only a smoke PVC, verify the published path, and remove its own resources before it could claim Kubernetes publication coverage.

## After a failed run (slice A5)

Design of 2026-12-24 for L10 with `preserve_failed_data` in the [adapter](Live-smoke-runner.md). Built, and **off** unless
the plan's `live` object has `"failed_run": true`; the key is part of the approved hash and, left out, changes none.
It deletes nothing, on no machine: its only two effects are one normal unmount and one SIGTERM.

**What it may do.** Reads first; each effect needs all before it proven:

1. Controller: every command on the volume has a recorded end, no removal was ever sent, `create`'s record is there.
2. Rocky (`names`): list names, types and sizes in the mounted root and compare them with the records of the steps.
3. Rocky (`unmount`): one `umount -i` of the recorded mount (ID, device, source), only while the recorded daemon
   serves, and with no other view of the export; then look that no mount, copy or superblock is left.
4. f3 (`stop`): when the daemon has no connection left, SIGTERM to the recorded PID if it is this daemon; at most 15 s.
5. f3 (`kept`): no process has the configuration, the volume's lock is free, mark and configuration have the recorded
   digests, `inspect` names the recorded volume; count its files and the disk space they use.
   Measured beside a real daemon on [FreeBSD in a VM](lab/results/20261224-kept-vm/about.txt).

So the volume, `daemon.log`, `config.json`, `run.json`, the control directory and the empty mount point all stay.
If `create` never sent a command for the volume, it only looks that no path of it exists: a proven absence.

**What it refuses**, and then leaves the rest as it is:

- A command with an open end: nothing at all is sent, until a person has looked and recorded the end.
- A volume whose removal began, or a partial `create` without a usable mount record. For the latter, L10
  reports [recorded command outcomes](Live-smoke-runner.md#create-and-l10-slice-a3). A person must check what still runs.
- A mount that is not the recorded one, or in use (one try for each L10), or another view of the export.
- A mounted volume whose daemon does not answer or serve, as after a boot of f3: `umount` could block. Both stay.
- Never: `umount -f` or `-l`, SIGKILL, removing or renaming a file, another volume, starting a daemon again.

A wrong mount option does not stop it: that may be what failed. Names are only judged, never touched: a foreign one
keeps `retained-inventory` open, and the unmount goes on, as it does not harm the file.

**`only_if_cut`.** A step whose probe ended with 0 must have left exactly `files` and `unpredicted`, with their sizes. If it ended
with 10, or a person recorded another end, its directory may be missing, and any of these names and of `only_if_cut` may
be there in any size (`.nfs*` as a pattern). Its `directory` may be a directory; all others are plain files. A name in the
root that is no step's directory, or a step's directory without a record, is foreign.

**After a kill.** The adapter or its connection can die at any point. A read changes nothing. For the rest:

| Killed in or after | What is left | Next L10 |
|---|---|---|
| A step's probe | Its directory with the names above; mount and daemon as before. The probe may still run | Open end: nothing is sent |
| `names`, `views-before` | Everything as before | Starts again |
| `unmount`, no end recorded | Mounted or not; if not, perhaps a superblock until its last write is through. The daemon serves | Open end: nothing is sent |
| `unmount`, end recorded | No mount, an empty mount point, a serving daemon | Does not unmount again; looks for views, goes on at 4 |
| `stop`, no end recorded | A daemon that ends or has ended; the data whole, as after any clean stop | Open end: nothing is sent |
| `stop`, end recorded; `kept` | No daemon; the volume at rest | Only looks (5) |
| `stop` that ended with "no end after 15 s" | A daemon that ends later, or not | If it gives no answer: only looks (5), which refuses while it is there. If it answers: no second SIGTERM, a person ends it |

To record an end, a person writes `smoke-ended.KEY.json` beside `smoke-sent.KEY.json`, with what they saw:
`{"sent": true, "exit": 0, "busy": false, "at": "TIME"}` if the command did its work. Any other exit means that it did
not, and the adapter does not send it again; `"sent": false` allows one new try.
All four members must be there. If one is missing, L10 names it and sends nothing. That the clients are stopped is said only
after a look in the same L10: no connection, or by `kept` no daemon.

Without `daemon_facts` (below) a real L10 fails even if all of this worked: `health-unchanged` and the used bytes of
`retained-inventory` are open. An L10 that finds the mount already gone cannot show it in `nfs` and always fails.

## The digest of the replicas (L08, slice A6)

L08 asks every replica for one SHA-256 over the content and the metadata of the smoke
volume at the checkpoint of L07, and compares it with the digest that the controller
expects. This section specifies the form of that digest, where both sides get the values,
and what an equal digest does not prove.

**State (2026-12-30):** both sides can compute the digest, in tests: the controller from its
records (`internal/smokeadapter/expected.go`), an inspection from a committed view
(`internal/viewdigest`). A daemon answers the [request for it](design/Lab-mount.md#inspect-a-replica), and the adapter
[sends it](#how-the-adapter-asks) in L07 and L08, off by default. [What a real run needs](#what-a-real-run-needs)
is listed at the end.

### Form of the digest

The digest is SHA-256, as 64 lowercase hex digits, over these bytes. Integers are unsigned
and big-endian. A *text* is its length in bytes as u32, then its bytes, unchanged.

| Part | Bytes |
|---|---|
| Form | `hfs-live-tree-v1` and a line feed |
| Volume | The volume's UUID, 16 bytes |
| Checkpoint | u64, not 0: the `checkpoint` of the L07 receipt, the serial of the selected slot |
| Count | u32: number of objects |
| Objects | One after another, ordered by their first name |

An object is a file, a directory or a symbolic link that has a name in the volume. It
appears once, however many names it has:

| Field | Bytes |
|---|---|
| Kind | u8: 1 regular file, 2 directory, 3 symbolic link |
| Mode | u16: permission and special bits (`07777`), no file type |
| Owner | u32 UID, then u32 GID |
| Names | u32 count, then each name as a text, in order |
| Regular file only | u64 size, then the SHA-256 (32 bytes) of the whole content; a hole reads as zeros |
| Symbolic link only | The target as a text |

A name is the whole path from the root of the volume, with `/` between the components and
none at either end. The root itself has the empty name. Order is always that of the bytes
of the whole path: `d`, `d.b`, `d/a`. Names are bytes; nobody normalizes or decodes them.

A listing gets no digest, but an error, if it is not one whole tree: no root, a name twice, a
name whose directory is not listed, a component that is empty, `.`, `..`, longer than 255
bytes or has a zero byte, a directory with two names, a file without a content hash, a
checkpoint of 0, or more than 65,536 names.

Any change of the form gets a new first line, so that two versions never agree by chance.

**Example.** Volume `00010203-0405-4407-8809-0a0b0c0d0e0f`, checkpoint 9; root `0700` 0:0;
directory `d` `0755` 0:0; one file with the names `d.b` and `d/a`, `0640` 21001:21002, content `fi`;
symbolic link `s` to `d/a`, `0777` 0:0. That is 180 bytes with the digest
`6f4c0a3ce9ff871c3fd696f76442a44165f632ff74eef9e36f641a34881b7f45`. The test
`TestKnownAnswer` has the bytes; they were made by a program that shares no code with the package.

### What is left out, and why

The controller must know every value from its own side. What it cannot know is not in the
digest, and so L08 says nothing about it:

- **Times** (atime, mtime, ctime). The owner's clock sets them. Replicas must hold the
  owner's exact values, but a difference stays unseen here.
- **Object IDs, revisions, link counts.** IDs are random. A link count follows from the
  names; the inspection compares the two (below).
- **Objects without a name**, such as a removed file that is still open.
- **Where data lies**: holes, blocks, checksums, compression.

### The expected side

The adapter makes the expected digest in L07, before it asks any replica, and never from a
replica's answer. The volume is new and only this run writes to it, so the tree is known:
the root, and one directory for each of L02 to L06. L09 runs later.

| Value | Source |
|---|---|
| Volume UUID | `smoke-made.VOLUME.json`, written by `create` |
| Root | 0:0 and `0755`, as every replicated volume starts (`EmptyBaseline` in `internal/normalnode`). A volume of `volume-init` has other values, but no replicas |
| The steps' directories | Name from the record; 0:0; `0700` as the probe makes them, `0755` for L04, which changes its own |
| Files of L02 to L05 | Name, size and SHA-256 from the record of the step, written before the probe is sent |
| Their owner and mode | The record where the probe sets them (L02 owner; L04 both), else 0:0 and `0644` |
| The two SQLite files of L06 | Name from the record; 0:0 and `0644`; size and SHA-256 as below |

The bytes of a SQLite file are not determined by the plan. The only outside witness is the
client: after the last close the probe reads both files back from the server, not from its
cache, and reports size and SHA-256. The adapter takes them only if the owner's journal,
which it replays itself in the same step, has the same. Then it writes them down in
`smoke-seen.VOLUME.STEP.json`. A missing or different value fails L06; L07 then never runs. For these two
files L08 therefore proves that a replica has what the client read, not what a plan foretold.

Anything else in the volume, a `.nfs*` name too, is not in the expected tree and makes L08
fail. No name is ever skipped on either side.

### The inspected side

The inspection of a replica must do the following. `viewdigest.Inspect` meets 2 to 5 for a view
that it is given; 1 is for the daemon that builds the view, and 6 for its answer.

1. **read this replica's own applied state** from its own disk, with its block checksums checked. Not the
   owner's memory, not another node, and no digest that it was sent or has stored;
2. **be of exactly the asked checkpoint.** A replica that is behind, or that can no longer
   show that state because it went on, gives an error, not the digest of another state;
3. **see one state**: names, metadata and content of the same cut, whatever is applied meanwhile;
4. **give the whole tree or an error.** An unreadable block, a file or link whose link count
   is not its number of names, a kind it does not know or a limit it reaches ends the
   inspection without a digest;
5. **change nothing**: no mount, no atime, no repair;
6. answer with node, volume UUID, checkpoint, its received, durable and applied positions
   and the digest. The numbers of objects and content bytes come along for a person who
   looks for a difference; they decide nothing.

The driver compares ([L07/L08 receipts](Live-smoke-runner.md#deployment-adapter-protocol)): every configured
replica, each once, at or past the checkpoint, each digest equal to the expected one. An
unknown request, an old daemon or a lost connection is a missing answer, and so a failure.

### How the adapter asks

Built 2026-12-29 (`internal/smokeadapter/replicas.go`). Off unless the plan's `live` object has
`"replica_inspect": true`; then every volume needs `replica_ssh`, one entry like `host_ssh` for each of
`replicas`, in their order, the owner's too. Left out, both change no hash. The deployment
authorization then names the nodes beside the owner, in `replicas` of the machine:
`{"name", "address", "port", "user", "host_key"}`.

L07 and L08 write nothing. Before they contact a machine they need the expected tree from the
records of L02 to L06, no step with an unknown end, and in the record of `create` the daemon's ID
of every node (`nodes`). Then they look again at the owner, its daemon and the whole mount, and at
the installed binary of every other node. On each node they run
`homelabfs replica-inspect --config HOST_DIR/config.json --volume UUID --slot N`.

| Step | What it does |
|---|---|
| L07, `sync-contract` | Finds the **checkpoint**: the newest slot of the owner, by asking for higher slots until the answer to the very next one is "A has not published this slot". Any other error says nothing about a slot, and is asked again. The owner's digest there must be the expected one: it has every acknowledged write on its own disk, and nothing else that [the digest shows](#what-is-left-out-and-why). Another digest is asked again too, so a foreign change costs the whole time of the step |
| L07, `async-catchup` | Asks every node for the checkpoint, again and again until the step's deadline. It judges the positions only; the digests are for L08 |
| L08 | Makes the expected digest once more; it must be the one of L07. Then it asks every node for the checkpoint of L07 and compares |

- An answer counts only if node, volume and slot are the asked ones, all three positions reach the
  slot, and no name is there twice. An answer about something else is final; an error is asked again.
- A question needs 58 s of the step: the daemon has 30 s for it. With less left it is not sent. An SSH
  connection that is lost gives no receipt, as everywhere. A step of several minutes is sensible.
- `sync-contract` proves what is on the owner's disk when L07 looks, not at the moment of each answer to the client.
- The daemons beside the owner do not say which program they run; only the installed file is compared.

**Tried in VMs** (2026-12-29, `tools/cloud/three-nodes.sh`, `TestLabInspectThreeVMs`): the Rocky kernel mounts
the volume at A, and in a second run at C. The real probe's L02 to L05 pass on it over the adapter's own ssh. Then
the checkpoint is slot 27, C's first change and the 26 of the client, and all three nodes give the digest
that the records give. After one more change (`chmod`) L08 still passes at slot 27, and L07 fails, because the newest slot
is another tree. The trial skips what the steps begin with; [the next one](#a-volume-on-three-nodes) does not.

### A volume on three nodes

Built 2026-12-29 (`internal/smokeadapter/formation.go`). Off unless a volume of the plan has the key
`formation`, which is part of the approved hash and, left out, changes none:

```json
"formation": {"addresses": ["10.0.0.1", "10.0.0.2", "10.0.0.3"], "port": 7640,
  "etcd": {"endpoints": ["https://10.0.0.9:2379"], "ca": "/root/etcd/ca.pem", "cert": "/root/etcd/node.crt", "key": "/root/etcd/node.key"}}
```

The addresses belong to `replicas`, in their order; the owner's is `nfs_server`. The plan then needs
`replica_inspect` and `failed_run`, three replicas, epoch 1, `max_bytes` 65536 or 524288 (`create` then sets
[`all_origin_nfs_lab_large`](design/Lab-mount.md#a-larger-volume) on each node), and at least 300 s each for `create` and L10.

**Before the run a person** installs the candidate on all three nodes, makes `/var/db/homelabfs-smoke` there, and puts the
three etcd files on each. The key must be a plain file of the login user with no access for anybody else. The adapter
checks that from outside and never reads them. The daemons only read in etcd.

`create` follows [the first formation](design/Core-client-io.md#m1-for-one-disposable-volume). The owner is node C, which serves the guest;
the other two are A and B in the plan's order. After a look at all three nodes: directories and `node-init` on each; `cluster.json`,
`config.json` and `replication-serve` on each; the identity that each running daemon says, carried to A;
`authority-first` there; `authority-install` on each; then it waits until C serves, and mounts. The record has the
node IDs (`nodes`), and PID and configuration of the other daemons (`peers`). The control directories are in `/var/db/hfs-smoke`,
not in `/var/run`, because the journals are in them and must survive a boot.

**The steps that write.** L02 to L06 replay the owner's own journal, as on [one node](Live-smoke-runner.md#probes-that-write-slice-a4): for each slot
between the positions of before and after the probe it must have the change, the choice of it and its result, bound to each other and to the slot
before (`internal/smokeadapter/ownerlog`). A slot that is not complete yet is asked again; anything unknown fails the step.

**`replicas-ready` (L01) and `bounded-lag` (L09).** Every node must have the newest slot that the owner's daemon names, with the expected
tree: the empty root in L01, and in L09 what the records of L02 to L06 and L09 give. In L09 all of them must have it within two minutes after the probe.

**The end after a clean run**, with [`daemon_facts`](#what-the-daemon-says-daemon_facts); without it L10 unmounts, fails, and keeps the volume with its daemons.
If every other check of L10 is proven, it stops C, B and A in this order, copies the three logs, and looks on each node with
[the look of one node](Live-smoke-runner.md#create-and-l10-slice-a3). Only if all three looks find exactly what `create` and the daemon made, the removal
goes to A, to B, and last to C, and then all four machines are looked at for residue. What to know of it:

- One doubt keeps all three copies only until the first removal begins. Each removal looks again, so a later node that changed meanwhile
  keeps its copy, although another one's is gone. A later L10 says which removals were sent, and sends none again.
- Daemon A never ends without an error today: it says `A's released closure still retains published claims`, because its peers are gone. L10 wants
  exactly this as its last line. B and C must have noted the ends of their journals (`journal-ends-v1`), which a daemon that crashed at its stop has not.
- The daemon's lock is in the control directory, which goes first. From then on it keeps nobody out: a daemon that a person starts by hand in these seconds would not be noticed.
- A foreign plain file in `normal-journal/` or `incarnations/` goes too: nobody but the daemon knows which files belong there.
- A person who ends a cut-off removal by hand takes the script of that node (`remove-a`, `remove-b`, or `remove` for C) with `config_sha256` and the log's digest of that node.
- The etcd has nothing of the volume, since the daemons only read there. The operator's etcd files stay.

**The end after a failed run.** L10 with `preserve_failed_data` stops all three, the owner first, at most 40 s each, and looks on each node that the
recorded one is at rest with its authority and journals. It deletes nothing. A person removes the directories.

- A daemon that ended by itself is no normal stop: `normal-unpublish` stays open in every later L10, and the data counts as kept.
- After a boot of a node its PID file is still there, so nothing proves that the node is at rest. A person looks, and removes that file.
- **The likeliest failure needs a person:** if A and C lose each other, C stops serving for good. L10 does not unmount from
  a daemon that does not serve, so the mount and all three daemons stay.

**Tried in VMs** (2026-12-29, `tools/cloud/three-nodes.sh`, `TestLabSmokeThreeVMs`), with 512 KiB and an empty etcd without a policy: `create` as a
whole step in about 70 s; L01; the probe's L02 to L06 and then L07 and L08 as [above](#how-the-adapter-asks), at slot 102; a clean
L10, which keeps the volume; and the preservation, after which no daemon runs. There the steps between L01 and L10 are not whole ones.

**A whole run in VMs** (2026-12-30, `TestLabWholeThreeVMs` of the same script): the real runner with the built driver and adapter does all
13 steps in about 15 minutes, and all pass. L07 took 3 minutes, `collect` 3.5, the clean L10 one. Afterwards the run's directories are gone from all three nodes, and
those of older runs are still there. In an earlier run the plan's `disk_bytes` was too small: L09 failed, and the runner had L10 keep the volume, without a daemon and without a mount.
The Stage 1 of these runs is **made up**, because no candidate has passed one: they say how the smoke steps work, not that a candidate may go on.
Not tried: a real host, a lost node or a boot in the middle of a run, a removal that is cut off on one of three nodes.

### What a real run needs

Nothing in the adapter keeps a run on three nodes from passing. What a real one needs is outside of it:

- **A passed Stage 1** for the candidate, and an etcd that serves the hosts.
- **Room:** `max_bytes` 524288. On a kernel mount L02 to L05 make 26 changes, L06 makes 75 (SQLite 3.34.1) and L09 some 20; space of removed
  files stays taken, such as SQLite's two `-shm` files of 32 KiB. With 65536 there are 63 changes, and L06 fails.
- **Disk:** `disk_bytes` must also cover the journals. After L09 each node had used about 6 MiB, so 1 MiB failed `health-after` and `bounded-resources`; the trial has 32 MiB.
- **Time:** each question to a node replays all changes. On emulated machines L07 to L09 and `collect` need several minutes each.
- **Hosts:** what [f3 lacks](design/Canary-plan.md), and a jail for the daemon. No run on a real host is planned here.

**The mount options are decided:** a smoke volume has one mount, in one guest. So it takes the deployed
profile (`actimeo=1`, `lookupcache=positive`), as the mount check demands. `noac` and `lookupcache=none` are for two
clients that change one volume. The trial in VMs ran with the deployed profile.

## What the daemon says (`daemon_facts`)

**Off** unless the plan's `live` object has `"daemon_facts": true`, which is part of the approved hash, as is `min_free_bytes`. **With it a clean L10 can
pass, and then it removes the volume.** A plan that sets it without `failed_run` is refused: after a refused clean L10 nothing could preserve the volume. The adapter uses [these members](spec/Observability-daemon-wiring.md#what-the-daemon-says-of-its-use-and-its-host) of `nfs-status`:

| Check | Proven if |
|---|---|
| `health-unchanged`, `health-after` | Since `create`: the same boot, the same run of the daemon, which serves, and at most the plan's `disk_bytes` less free space; at least `live.min_free_bytes` are left, and without that key the check fails. The daemon must have looked at the file system again since; the adapter waits up to 24 s for it. Preflight says already if the host cannot keep that floor |
| `bounded-resources` | Used bytes within the volume's limit, its disk space with the history within its share of `disk_bytes`, the daemon's peak memory within `host_headroom_bytes`. The look at the disk may be up to 3 minutes old, so older than the probe |
| `retained-inventory` | The used bytes, asked after the last client is gone and before the stop, of a daemon that serves. A later L10 cannot ask |

**The daemon does not know**, and the evidence says so under `not_known`: other services of the host, the health of the pool, the
rest of the memory, who used the space, anything before its first start or between the two answers. Of three nodes it says that B runs and is the
right one, not that B still follows: that is `bounded-lag` and `replication-positions`. The boot that preflight noted is only evidence; the comparison begins with `create`. Before `create` there is no daemon to ask: [`health-before`](Live-smoke-runner.md#preflight-and-l01-slice-a2) asks the host itself, for its boot and its pool.

## The last look (`collect`)

`collect` runs once for the whole plan, after L09 or after the step that failed, and before L10. It only reads: it changes nothing
on any machine and writes no record. It needs no key, but `replication-positions` needs volumes with a `formation`, and `health` needs
`daemon_facts`. A doubt about one volume keeps its check open, with volume and node in the reason, and the other volumes are still looked at.

| Check | Proven if, for every volume |
|---|---|
| `versions` | The guest, the owner and with `replica_ssh` the other replicas have what [`preflight`](Live-smoke-runner.md#preflight-and-l01-slice-a2) demands installed. The owner's running daemon says that it runs the candidate and has the recorded volume |
| `checksums` | On the controller are the record of `create`, those of L02 to L06 and L09 with the plan's probe, what the client read back in L06, and the receipt of L07. Each is of this plan, and the records still give the digest of L07. No file with a name of theirs is of another volume or step. The evidence has the SHA-256 of each; for the many files of the ledger it has one, of the output of `sha256sum smoke-ended.VOLUME.* smoke-sent.VOLUME.*` in byte order |
| `operation-history` | Every command has a recorded end and did its work, and each step that writes has its record and one such probe. The runner's journal has no failed or open step before this one. A failed step so keeps the check open; the evidence has all ends and all states |
| `replication-positions` | The owner says its newest slot, which must be later than the checkpoint of L07, because L09 wrote after that. Every replica answers for that slot: received, durable and applied reach it, and the digest is the owner's |
| `health` | What `health-after` says of the volume at this moment ([above](#what-the-daemon-says-daemon_facts)) |

- The records come first and need no time. Then come versions and health of all volumes, and last the replicas: a node that is behind is asked
  again until the volume's part of the time is over. A question to a replica needs 58 s of the step, as [in L07](#how-the-adapter-asks). With too little left nothing is sent,
  and the reason says so.
- If the end of a read is unknown (a lost connection, a machine that is off) there is no receipt, as in every step, and the runner waits for a person.
- Without the owner's daemon nobody knows the newest slot, so no replica is asked. A node without the candidate installed is not asked either.
- `replication-positions` compares the nodes with each other, not with the records: only L08 has an expected digest.
- A volume of one node has no replicas, so its `replication-positions` stays open, and such a plan cannot pass.

**On three nodes** each check holds for every node, and a reason names the node. `create` records what each daemon said and when it was asked.

- Health: each daemon still answers and does its part: C serves the guest, A passes calls on, B says that it has no export. The free space is judged on each node; preflight looks
  only at the owner's. The generation is the authority's there and survives a restart. So the uptime must be at least the time since `create` asked: then the daemon ran
  already at that moment. This trusts the controller's clock not to be set back in between; one set forward fails the check.
- `bounded-resources`: used bytes from A; disk with history, and peak memory, of each node, each within the limits of one node.
- `retained-inventory`: the used bytes that A says after the last client is gone and before any daemon is stopped.

## Completion and escalation

Scripts capture a per-guest/per-volume result, versions, checksums, operation history, replication positions, health before/after, and cleanup status. Success requires all selected checks and cleanup to pass. A failure stops acceptance of that canary profile and preserves evidence; do not automatically repair live storage or restart workloads.

The NFS path gives up the recall of guest caches: another node can briefly read
old data, for about 1 s with the deployed mount options
([NFS6 result](NFS6-result.md)). Smoke checks across guests must not
assume immediate visibility.

Automatic failover under node crashes, stale-mount recovery, emergency mode, and destructive Kubernetes lifecycle scenarios belong to Stage 1 where applicable or to separately approved isolated deployment exercises. Routine live smoke tests demonstrate that the deployed end-to-end path works without proving every failure mode. A planned owner transfer on a smoke volume can be added later as an explicit profile, not silently included in the baseline.

Passing this suite demonstrates only the selected canary profile. Report isolated
[deployment exercises](Deployment-tests.md#deployment-and-physical-host-acceptance)
separately, including untested physical failure properties. Production migration
and NFS retirement are outside this project regardless of test results.

No live deployment or smoke execution is performed by this plan. See [Packaging and rollout](Packaging-and-rollout.md) for distribution of the artifacts that both stages validate.
