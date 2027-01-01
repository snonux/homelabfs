# Local daemon configuration and lifecycle

> **What:** The daemon's configuration version 1, its lifecycle commands and
> persistent layout. **When:** Before changing the daemon config or its CLI.
> **Sections:** Configuration version 1; Commands; Persistent layout and
> restart; Evidence and open gates; Retained bridge component boundary (sz3).
> This summary is not normative; the text below decides.

> **2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md). Where this
> document speaks of a guest 9p mount or cache, the
> [cache domain rule](../NFS-guest-path.md#cache-domain-rule) applies instead.


Task `tq3` implements `cmd/homelabfs` and `internal/daemoncli`. It initializes and
inspects local disposable volumes and runs a restricted FUSE mount in the
foreground. It is not normal distributed serving, emergency mode, a replication
implementation or production publication. No synthetic partner ACK is supplied.
The [FUSE adapter](FUSE-adapter.md) capability restrictions remain in force.

The separate [normal3 authority representation](Normal-format.md) records all
admitted origins independently of replica placement. Static `CheckOrigin`
eligibility allows admitted nodes outside that placement for a known volume;
it does not install the authority, issue a grant or change either current
configuration version, startup readiness or closed normal publication gates.

*Historical (9p), removed by `d55`:* the retained-9p profile pins the exact
[bridge 1.0 selection and limits](Retained-9p-protocol.md), owned Linux9p/lib9p
patch/build identities, actual exporter/FUSE enrollment, authorized VM/export/
volume sessions, namespace mapping, policy/registry/authority hashes, aggregate
credits and complete reader/dirty-domain inventory in its admission manifest.
Both legs must match; stock, unknown or mixed peers are refused.
Delegated admission, all-origin source/result representation and actual
cache/drain/install evidence remain prerequisites before any normal readiness.

## Configuration version 1

Use a private UTF-8 JSON file, at most 64 KiB, with these required fields and
the optional `enable_test_hooks` boolean (default `false`):

```json
{
  "format_version": 1,
  "node_id": "11111111-1111-4111-8111-111111111111",
  "volume_id": "22222222-2222-4222-8222-222222222222",
  "control_dir": "/disposable/homelabfs/control",
  "volume_dir": "/disposable/homelabfs/volume",
  "mountpoint": "/disposable/homelabfs/mount"
}
```

The UUIDs above are examples. `node_id` must be the UUID returned by `node-init`;
choose a fresh, nonzero canonical lowercase UUID for each new `volume_id`.
All paths must be absolute and clean, have existing real directory parents, and
contain no symlink components. <a id="socket-path-limit"></a>The daemon's unix sockets in `control_dir` (`admin-<volume_id>.sock`; with `all_origin_admin` only `replication-admin.sock`) must fit the system's socket address, 107 bytes on Linux and 103 on FreeBSD: with a longer `control_dir` every command that binds or dials one refuses before it makes anything, with length and limit; commands without a socket (`inspect`, the repair commands) work there, and `volume-init` and `node-init` go on with one warning line (`internal/sockpath`, il5). The three configured paths must be disjoint,
including ancestor/descendant relationships. Configuration and identity files
must be regular, mode 0600, singly linked and owned by the daemon's effective UID.
Field names are exact and case-sensitive, including in node/volume identity files.
Unknown/duplicate fields, trailing JSON, malformed UTF-8, unsupported versions,
invalid UUID spelling and identity mismatches are errors. Values are read once
per invocation; no hot reload exists. `enable_test_hooks:true` explicitly enables
the bounded administrative journal-failure toggle; see [local administration](Administration.md).
The optional `pass_period_ms` (10 ms to one year; 0 or absent selects
24 hours) sets the period of the background checksum pass, which the daemon
always runs (storage step S4a, `m55`); a confirmed mismatch stops serving with
the reason `payload-check-failed`. See [Durability](Durability.md#local-payload-integrity-store-30-task-g55).
The optional `all_origin` boolean (default `false`, absent by default) turns on
the all-origin replication wiring (R11). An explicit `"all_origin": false` is
accepted and means the same as leaving the key out (it was an unknown-key error
before R11; this is intended for the new key). `all_origin_authority`, the path
of the installed authority file, is allowed only with `all_origin:true`. It must
be absolute and clean, outside (and not an ancestor of) `volume_dir` and
`mountpoint` (`control_dir` may hold it), and every ancestor must be an existing
real directory. The file itself must be a private regular file: mode exactly
0600, owned by the daemon's effective UID, singly linked. With
`all_origin:true` this disposable profile refuses `serve`, `mount` and the
controlled runtime: it has no normal node start and can never reach READY
([Daemon wiring (R11)](Replication-protocol.md#daemon-wiring-r11-first-slice)).
`all_origin_cluster` (the path of a format-1 [static cluster](Static-cluster.md)
file) and `all_origin_port` (1-65535, the TCP port every node's first
registry replication address listens on) are allowed only with
`all_origin:true`; the cluster path follows the authority path's rules
(absolute, clean, outside and not an ancestor of `volume_dir` and
`mountpoint`). Both are needed only by
`homelabfs replication-serve --config FILE` (task 435, R11, off by default;
[Daemon serve path (R11)](Replication-protocol.md#daemon-serve-path-r11)),
which refuses a configuration without all three keys before it starts a
lifetime. It runs the normal node start (registry, a normal transport
Endpoint, role state, the session carrier and the accept/dial loops) until
interrupted, writes origin journals under `control_dir/normal-journal`
(created 0700; a fresh stream per lifetime, earlier ones kept), never opens
the disposable volume and serves no filesystem. Its flag `--restart` (task
355, off by default, refused without `all_origin_readiness`) runs one restart
driver pass at start
([Restart driver (355)](Replication-protocol-W1-config.md#restart-driver-355));
it is a flag, not a key, so the configuration schema is unchanged.
The W1 options (task 155, off by default; [W1 daemon configuration](Replication-protocol-W1-config.md))
are further keys allowed only with `all_origin:true` and read only by
`replication-serve`. Absent, they change nothing:
- `all_origin_readiness` (bool): readiness gating (R22) and with it the
  first-start formation steps, which have no key and no daemon command.
- `all_origin_promises` (bool) with `all_origin_promise_generation` (the
  node's recovery generation, a UUID; required with promises and allowed only
  with them): the durable promise floor (RC07).
- `all_origin_etcd_endpoints` (1-16), `all_origin_etcd_ca`,
  `all_origin_etcd_cert` and `all_origin_etcd_key` (all four together, only
  with promises; each path absolute, clean, outside and not an ancestor of
  `volume_dir` and `mountpoint`): the grant client (daemon capability,
  mutual TLS) for the promise floor's reads. Each
  endpoint is an `https` authority (no user, path, query or fragment),
  the key file a regular file (not a symlink) owned by the daemon's
  effective UID with no group or other access; anything else is refused
  (status admission does not look). Without these keys coordination is
  unreachable and no authority is installed.
- `all_origin_etcd_watch` (bool, needs the etcd keys): says in the log and in `replication-lag` when etcd does not answer, has no quorum or names
  another authority. It decides nothing ([what nobody may conclude](Replication-protocol-W1-config.md#etcd-watch-ad5-t1)).
- `all_origin_admin` (bool): the replication-serve admin socket
  `control_dir/replication-admin.sock` and its audit log
  `control_dir/replication-admin.audit.jsonl`
  ([Administration](Administration.md#replication-serve-socket-155)).
- `all_origin_transition` (bool, needs `all_origin_admin` and
  `all_origin_readiness`): the Read-level `transition` operation on that
  socket.
- `all_origin_accept_loss` (bool, needs `all_origin_admin`): the accept-loss
  operations on that socket (W2,
  [W1 configuration](Replication-protocol-W1-config.md#accept-loss-key-w2)).
  No evidence source exists yet, and without a policy no peer has
  Recovery (EM24), so each is refused.
- `all_origin_admin_policy` (absolute path, needs `all_origin_admin`) and
  `all_origin_emergency` (bool, needs both): the EM24 policy applied to that
  socket and the `hfsctl emergency` operations (EW1,
  [W1 configuration](Replication-protocol-W1-config.md#ew1-keys)).
- `all_origin_admin_recovery_dir` (absolute path, needs the policy): [the recovery entrance](../Security.md#the-recovery-administrators-entrance).
- `all_origin_replication_interface` (name): [replication goes by this interface or not at all](../Security.md#the-interface-of-the-replication).
- `all_origin_security_log` (bool): logs [what the node refused](../Security.md#security-events-em22).
- `all_origin_placement` (bool): the placement request counters and the
  exchange of their summaries with the sequencer once a minute; it only shows its proposals (task q15,
  [W6 wiring](Preferred-owner-W6-wiring.md)). In memory only; since `replication-serve` serves no filesystem, every count is zero. Alone,
  set it on the sequencer A's node first: without it A drops the summaries (older software closes the session on one), and a sender stops after two
  without an answer, then tries one an hour. With `all_origin_snapshot_holder`, restart A last: its new install resets the senders.
- `all_origin_snapshot_holder` (1-255 printable ASCII bytes, needs
  `all_origin_admin`): the hold tool's name; it turns the snapshot barrier on
  ([daemon wiring](Backup-policy.md#daemon-wiring-decisions-9b5)). Without
  `all_origin_snapshot_checkpoints`, or `all_origin_retirement` [in its place](Checkpoints-W3-producer.md#a-set-beside-clients), it refuses any request. **Set it on
  every node**: with it, A admits work only once B has exchanged the snapshot
  records ([bb5](Backup-policy.md#records-in-as-stream-and-on-b-bb5)). A B
  without the key, or older than bb5, closes the session on A's first
  ask, and A admits nothing.
  - *Turning it on.* First bring every node to a version with bb5. Then set the
    key and restart all nodes together, or one by one with the sequencer A
    last. If A moves to a node with the key while its B has none, nothing is
    admitted until B has it. With `all_origin_placement` in the same round this
    order holds for both keys: **A restarts last**, although placement alone
    would have A first.
  - *A write to the stream fails.* A logs `a record may or may not be durable
    in A's stream` and admits nothing more. Installing the same authority again
    does not help: it takes a new epoch, that is a new authority.
  - *The stream is full.* A logs `A's stream has no room for a record`. Nothing
    was written. No barrier works until the next install, the same authority
    included, and that needs room: a trim, or a new epoch.
  - *B answers nothing useful.* A logs only that B did not store or returned no
    item. The cause is in B's log, as `snapshot records, as the owner partner
    (fetch|store|decide)`: once, then hourly while it lasts, and at most four
    such lines an hour for each operation. Beyond that an outage gets its first
    line once it has lasted 5 minutes. `suppressed_before` counts the failures
    not logged since the last line. `replication-serve fault ended` follows
    when the operation works again.
  - *Turning it off.* The sequencer A first. No snapshot pins are held then.
  - *No way back.* Once a node has written a record of kind 24 to 26 into its
    stream, a version without these kinds cannot read that stream. That node
    cannot go back to one, with or without the key. A version before ab5 also
    refuses, with the key, a `snapshot-records.log` that ab5 wrote to, and ab5
    writes to it as soon as a pair serves.
- `all_origin_snapshot_signer` (64 lowercase hex digits, needs
  `all_origin_snapshot_holder`): the Ed25519 public key of the recovery-set
  seals. Without it `backup-release` refuses every REPLACE
  ([ab5](Backup-policy.md#backup-ownership-and-release-record-kind-26)).
- `all_origin_snapshot_checkpoints` (bool, needs `all_origin_snapshot_holder` and `all_origin_retention`, excludes `all_origin_transition`):
  A publishes checkpoints in `closure-v3/` of the journal directory, and a barrier can capture ([what it starts](Checkpoints-W3-producer.md#the-key)).
  Beside `all_origin_client_io` a write waits up to 3 s while A captures ([how](Checkpoints-W3-producer.md#beside-clients)). Before the first write a barrier is refused (`nothing is published`). Disposable volumes only: an authority takes at most 63 mutations. After a restart of A or B, or if any node ends inside a write or Sync (a clean stop waits about 5 s for it), it takes no write and no barrier until `ad5`; a restarted C stays out; data is never overwritten ([6a](../design/Core-client-io.md#never-an-empty-volume-over-earlier-data-6a-built)).
  Set it on every node or on none, all of this version: A grants nothing while a node has another key, and older software closes the session. `checkpoint producer` in the log names a failed pass; `WAITING(slot-holder)` a node that keeps a write open. Nothing deletes a checkpoint.
- `all_origin_retention` (bool, needs `all_origin_promises` and
  `all_origin_admin`): rolling journals, every node's stream to every
  replica, copies there, and `replication-lag`
  ([daemon wiring](Checkpoints-W3-daemon-wiring.md)). **It deletes nothing yet**, so
  journals and copies only grow. Set it on every node: one without it gets no
  copies and the others wait for it. Nodes may be restarted one by one. A node
  that writes nothing stops confirming new frames after about 150,000
  checkpoints per lifetime, or 20 hours beside two busy nodes
  ([limits](Checkpoints-W3-daemon-wiring.md#limits)).
- `all_origin_client_io` (bool, needs `all_origin_retention`, beside
  `all_origin_snapshot_holder` only with one of its producers): the client path through the distributed core
  ([design](../design/Core-client-io.md)). Only the lab exports call it. Set it on every node or on none, all of this version.
  A grants the first write once every node of the authority said that its disk holds no earlier data
  (A's log names one without the key), and then serves the others without B. It refuses writes
  behind a node that has held the slot for 5 s (`WAITING(slot-holder)` in its log).
  **After a restart of A or of all three nodes the data is kept, but not served until
  `ad5`.** A new authority over a volume that was written, or whose journals cannot be
  read, is refused by the daemon and by `authority-install`; for disposable data the only
  way on is a new, empty `control_dir` on each node
  ([6a](../design/Core-client-io.md#never-an-empty-volume-over-earlier-data-6a-built)). For disposable data only; an authority takes at most 63 mutations, more with `all_origin_retirement` or `all_origin_nfs_lab_large`.
  **Use fills a volume (64 KiB) for good:** removed files keep space. After 29 saves of a 1 KiB file by rename, or 65 files made and removed: `NO_SPACE`; cure: a new volume or `all_origin_nameless_end`. `all_origin_nfs_lab` with `all_origin_nfs_lab_listen` (address:port) and `all_origin_nfs_lab_client` (address), loopback or private, on all nodes or none: [M1 export](../design/Core-client-io.md#m1-for-one-disposable-volume) for a test client; with `all_origin_nfs_lab_mount` for a [kernel client](../design/Lab-mount.md) (`all_origin_nfs_lab_second_client`: [another](../design/Lab-mount.md#two-guests)); `all_origin_nfs_lab_restart`: [C comes back](../design/Lab-mount.md#node-c-comes-back); `_takeover`: [over a takeover](../design/Lab-mount.md#over-a-takeover); `_partner`: [B serves too, and A's clients go on without C](../design/Lab-mount-without-C.md); `_large`: [512 KiB](../design/Lab-mount.md#a-larger-volume). A node that ran needs restart; checkpoints with [mount and retirement](../design/Lab-mount.md#a-volume-that-goes-on). Excludes readiness (but with these two), emergency, accept-loss, trim; without the mount snapshots too.
- `all_origin_checkpoints` (bool, needs `all_origin_client_io`): while this node is A it
  publishes a checkpoint of the volume after every 16 mutations, looked for once a minute, in
  `closure-v3/` of the journal directory
  ([6b](../design/Core-client-io.md#the-checkpoint-producer-beside-the-clients-6b)).
  **Nothing deletes them yet**, and a restart does not use them. It writes only while more than a [limit](Checkpoints-W3-daemon-wiring.md#the-archive-and-its-limit)
  of the journals' disk is free. A failure is in the log as `checkpoint producer`; clients do not
  notice it, unless `all_origin_retirement` is on ([full disk](#what-a-full-disk-does)). Each node may have it on or off.
- `all_origin_retirement` (bool, needs `all_origin_checkpoints`): while this node is A its
  memory role forgets a finished mutation once it is published and A's own copy on disk has
  the origin's frames ([6c2](../design/Core-client-release.md)), and its view the claims that a checkpoint on
  A's disk holds, with their frames. So 63 bounds only the mutations since the last checkpoint; one too many gets `UNAVAILABLE` (try again) while a checkpoint may
  still make room, and `NO_SPACE` after one that failed or five that could not. The history does not count in the volume's bytes ([6c6](../design/Core-client-receipts.md)). On every other node the origin forgets a mutation once its client has the answer ([6c7](../design/Core-client-release.md#os-memory-6c7)). A copy that contradicts is in the log as `memory role`, and the
  mutation stays in memory; a read of it that hangs, as `memory role release`. A's ledger of operation IDs and objects then takes 32,768 of each, refused
  requests do not fill it, and a full one ends all writing on the volume for good
  ([6c3](../design/Core-client-ledger.md)): the log says so at 50, 75, 90, 95 and 100 %, and
  `replication-lag` has `ledger` and [`retirement`](../design/Core-client-release.md#after-it-the-view-gives-the-claims-up-6c5d). For disposable volumes only. Each node may have it on or off, but
  **once on it stays on**: without it a checkpoint with a retired claim is refused.
  Checkpoints get another format ([6c4](../design/Core-client-retirement.md#checkpoint-and-restore)): each writes the new mutations only.
  Without the key A then publishes nothing over them; the log names the key, and `ledger` says `MISSING(all_origin_retirement)`.
  A restarted A, which refuses its authority, says both too. While A runs it writes damaged files of its newest checkpoint again (`a damaged file is written again` in the log); after a restart it cannot.
- `all_origin_nameless_end` (bool, needs `all_origin_retirement` or [transactions](Transactions/22-removed-files.md); [tg5](../design/Core-client-receipts.md#the-space-of-an-object-without-a-name-tg5)): in A's view a file ends with its last name, and a removed name leaves no trace, so only the ledger fills a volume, after about 10,900 saves by rename.
  **A program in another guest that has the file open gets `STALE`, also for bytes that it saved with `fsync`.** Set it on every node or none, before the volume's first write: it is fixed then, and a checkpoint of the other setting is refused: A's log, also of a restarted A, names the key, and `ledger` says `MISSING(all_origin_nameless_end)`, or `REFUSED(...)` if the key is set and was not. Before the first checkpoint only an authority that [says the setting](Takeover/19-the-successor.md#the-setting-in-the-authority) notices a change: A is not installed then. Older software refuses the checkpoints (version 4).
- `all_origin_replica_inspect` (bool, needs `all_origin_client_io`): the admin socket tells its digest ([what it excludes](../design/Lab-mount.md#inspect-a-replica)).
- `all_origin_replica_resync` (bool, needs `all_origin_retirement`): lets A [send a replica a checkpoint](Checkpoints.md#ask-a-replica-to-resync).
- `all_origin_transactions` (bool, needs `all_origin_client_io`): [transactions](Transactions/17-the-key.md), on every node or none, **for good**; for a volume that may be lost.
- `all_origin_takeover` (bool, needs `all_origin_retirement` or `_transactions`, `all_origin_readiness` and the etcd keys), with `all_origin_takeover_etcd_cert` and `_key`: this node answers the asks of a takeover. **A step stops the volume here: only if it may be lost** ([rules](Takeover/13-building-the-messages.md#the-key-all_origin_takeover)). `all_origin_etcd_gate` (bool, needs these three; on every node or none): **the volume serves only while etcd runs** ([rules](Takeover/13-building-the-messages.md#the-key-all_origin_etcd_gate)). `all_origin_takeover_fence_dir` and `_guest_launch` (need that): [a whole takeover](Takeover/19-the-successor.md#the-keys-of-a-whole-takeover).

### What a full disk does

The disk is the one with the journal directory. Only `all_origin_transactions` trims there. `replication-lag` shows `archive`. No acknowledged write is lost. More disk or a higher quota helps only *before* it is full. The write floor prevents that, unless others fill the disk just then, or the file system counts this node's own writes seconds late. ZFS near its limit does not (at most 0.12 MiB late with 4 to 8 MiB left, FreeBSD 15.1). A shared pool needs a reservation for this dataset, on **every** node. Never delete journals or `closure-v3/`.

| Key | Below the limit (a tenth, at most 16 GiB, at least 57 MiB, or 34 without `all_origin_retirement`) | Below the [write floor](Checkpoints-W3-daemon-wiring.md#the-write-floor), 8 MiB | No byte left in the middle of a write |
|---|---|---|---|
| `all_origin_retention` | nothing stops; `archive` says `FULL`, or `TOO_SMALL` if the whole file system has no more than the limit: a larger one helps, or, on ZFS, room that others in the pool give back | no floor without the next key | the node's own stream ends in half a frame, and its copies of others fall behind. After a restart it writes on, but trims nothing until `journal-repair-tail` |
| `all_origin_client_io` | nothing stops | B or C: its own new writes get `NO_SPACE`, and its copies wait. A: every node's do. Reads go on, no slot stays open, and with room all goes on by itself | a write in flight gets `IO`: in doubt. If it had its grant, **every node's writes get `UNAVAILABLE` for good**, also with room again and after a restart (`WAITING(slot-holder)` in A's log); reads go on. If the full disk is A's, reads stop on every node too, and a restarted A serves no data |
| `all_origin_checkpoints` | A writes no new checkpoint and says so in the log; clients go on | as for client I/O | as for client I/O |
| `all_origin_retirement` | **writing ends:** after up to 63 more mutations every write gets `NO_SPACE`; reads go on. Before that a client can hear `UNAVAILABLE`, until the next pass has failed. It goes on by itself once a checkpoint has room, which takes more disk | as for client I/O | as for client I/O |

### When the checkpoint store stays shut

`closure-v3/` of A's journal directory. If `CURRENT`, the current manifest or the baseline is damaged when A
starts again, the store does not open any more. While A ran it had the right bytes in memory; they are gone.

- **What it means today:** no loss. A restarted A serves no data anyway (until `6e`), and
  every acknowledged write is still in the journals: on its origin's disk, and once published also in A's copy.
  Only a copy in `replica-v3` whose last write was cut off needs the store: it stays closed until the store can be read, and the log says so.
  A client install refused over earlier data also reports failed checks of `CURRENT`, the manifest or the baseline. `zpool status -v` names files with bad blocks.
- **Do not** delete or edit `closure-v3/`, `CURRENT` or the journals, and do not put an older `CURRENT` in place: a
  checkpoint from before would hide the writes after it. Do not take the volume for empty.
- **Do** keep the disk as it is, replace a bad device by ZFS's own means, and let a scrub run. If the file is whole
  again after that, so is the store. If not, there is no tool yet: the volume waits for `6e`.
- `damaged-...` files beside it are kept evidence, four at most, and read by nobody. They may be moved away.
- *A pointer of another closure* in the log means that somebody copied a directory. A never writes over it.

Only `nfs-serve` reads the [NFS front-end keys](../NFS-guest-path.md#nfs5-daemon-configuration) (task `855`, NFS5).
They default off. Setting any excludes `all_origin`, `serve` and `mount`.

- `nfs_listen` (`ADDR:PORT`, required): one private address (RFC 1918 or
  IPv6 unique local, no zone); never the wildcard, loopback, link-local,
  multicast, `255.255.255.255` or a public address. A host-only link is not
  checked (operator's duty). Port 1024-65535, not 2049.
- `nfs_client` (one address, required): the only admitted client, same
  family, not the listen address. Its source ports must be below 1024.
- `nfs_logical_bytes` (required): the volume budget, 4-128 MiB in whole MiB (`nfsbudget.New`).
- `nfs_max_connections` (optional, 1-16, default 4).
- `nfs_unpinned_reads` (optional, default false, task `3d5`) lets LOOKUP and READ skip journaling a pin.
  Reads consume no history ([limits](Durability/04-reads-of-a-full-history.md#step-b-nfs-reads-without-a-pin)).
- Only `nfs-supervise` uses `nfs_ready_timeout_ms` (optional, 1000-86400000, default 120000).
  It sets how long to wait for `nfs-serve` [to be ready](Durability/06-old-workspaces.md#how-long-a-start-takes).
- `nfs_restart_after_kill` (optional, default `false`, needs `nfs_csi`) lets `nfs-supervise` [restart `nfs-serve` once](CSI-supervisor.md#one-restart-after-a-kill)
  after an external kill. Leave it off until the linked prerequisites are met.
  `mkdir`, `ln`, `rm`, `rmdir` and `mv` in the guest can then report an error although they worked, and
  a repeated `rm` or `mv` can hit a name made anew: [calls that are sent again](../design/Restart-after-kill.md#a-call-that-is-sent-again).
- <a id="remove-old-workspaces"></a>`remove_old_workspaces` (optional, default `false`) lets `nfs-serve` [permanently delete earlier workspaces](Durability/06-old-workspaces.md#before-you-set-the-key). Off, it logs what would go.
  - Snapshots retain deleted space. Avoid scheduled snapshots or reserve another workspace per start while any snapshot remains.
    A full dataset can refuse the second start after a snapshot, or the first after both a kill and a snapshot. Even a failed start can erase evidence. The export returns errors until the snapshot is gone or the quota grows.
  - The key excludes `trim`, so startup time grows with the journal. Set `nfs_ready_timeout_ms` to at least twice the measured start time with the longest journal plus 10 seconds.
  - After a kill, [copy the workspace including empty directories](Durability/06-old-workspaces.md#after-a-kill-a-panic-or-a-hang) before the next clean restart.
  - Watch `old_workspaces_removed` and `old_workspaces_kept` in `nfs-status`. If the log says “the journal has lost its end”, copy the workspace before any restart.
- `nfs_csi` (absolute path, optional; needs the keys above): CSI publication, below.
- `nfs_views` needs `nfs_csi`. Optional [extra views](CSI-views.md#several-views-in-one-daemon) have `view`, `port` and optional `read_only`.
<a id="nfs-csi"></a>**CSI publication (`sa5`), off by default.** `nfs_csi` names a
second private JSON file (mode 0600). With it, `nfs-serve` serves the volume only
while a [CSI stage](CSI.md) allows it, and serves the
[host API](CSI-host-api.md); without it, it opens, writes and starts nothing new.
All fields but `read_only` and `guest_vm` are required:

- `format_version` (1), `cluster_id` (UUID), `worker` and `view` (DNS labels). The
  view is the whole volume; there is no key for a subtree (D8).
- `read_only` (optional, default false): the view is read-only, and the front end refuses
  every mutation. It never changes while a stage is recorded: the start is refused
  ([how to switch](CSI-views.md#read-only-views)).
- `dir`: a directory of this daemon alone, outside `control_dir`, `volume_dir` and
  `mountpoint`. `nfs-csi-init --config FILE --disposable-validation` makes it, once,
  with an empty record file; it refuses an existing one. It holds `records/`,
  the lock, `stop` (how the last server stopped), `supervisor.lock` and, only with
  `nfs_restart_after_kill`, `killed.json`.
- `api_port` (1024-65535, not 2049 and not `nfs_listen`'s), on `nfs_listen`'s address; `api_cert`,
  `api_key`, `api_client_ca` (one PEM certificate).
- `etcd_endpoints`, `etcd_ca`, `etcd_cert`, `etcd_key`: the claim store, with a
  [publication identity](Coordination.md#publication-claims-qa5) of its own. Both
  keys must be the daemon's own files, without group or other access; certificates
  must belong to it or to root and be writable by nobody else. All must be regular
  files: a symbolic link is refused.
- `guest_vm` (optional, FreeBSD on amd64 only): bhyve's name of the VM that is `worker`.
  The daemon then [observes its process](CSI-records.md#the-guests-vm-process-xb5), so
  that a guest reboot frees the old stage. It must run outside a jail and see root's
  processes, and `nfs_client` must be IPv4 on a bridge of this host. Every `Stage` needs the
  [proof](CSI-records.md#the-named-vm-is-the-nfs-client-cc5) that this VM is `nfs_client`.
  It cannot see a duplicate or shared address, proxy ARP, NAT or a clone: the operator
  [makes sure](CSI-records.md#when-the-named-vm-is-proved-wrongly) that there is none.
  **Refused at the start** until that proof is released: a wrong VM's name would free the
  stage of a guest that runs.

Missing or foreign records, bad files or a taken export port refuse the start. An
unreachable etcd does not: a recorded stage answers `NFS3ERR_JUKEBOX` until its claim
was checked. An API port that is taken is logged and retried. The ready line adds
`csi_listen` and `csi_dir` (`device` and `inode` of `dir`, whose lock the daemon holds), and `read_only` if it is set;
`drill_hold` is false: SIGUSR2 is ignored. `nfs-supervise` runs this daemon and answers
in its place when it is gone ([supervisor](CSI-supervisor.md)). The volume's claim must
exist before its first stage: [`nfs-csi-claim`](CSI-records.md#provisioning-a-claim-yb5)
makes it, once, through the running daemon.

`metrics` (bool, off by default, with `all_origin` only together with
`all_origin_admin`) serves the read-only `metrics` operation on the admin socket
for `homelabfs metrics` and `homelabfs health`, and adds `history` to the status
([daemon wiring](Observability-daemon-wiring.md)).

<a id="trim"></a>`trim` (bool, off by default; task rc5) lets the journal of a volume
drop what a checkpoint holds, for `serve`, `mount`, `nfs-serve` and `nfs-supervise`,
which read the same file ([Trim](Durability/03-reuse-trim-performance.md#journal-trim-storage-step-s6-task-k55-part-2-2026-12-18),
[runbook](../Trim-runbook.md)). **Do not set it before the check list there is met.**
The ready line then has `trim`. Off, a start is the one described below. On, it goes on
from the workspace that `volume_dir/workspaces/REUSE` names and makes that name durable
before the first trim. Off again after a trim it still starts from that workspace, and
drops nothing more; off again before any trim it removes the name and is as before.
`trim` is refused together with `all_origin`, with `normal-journal` or `incarnations`
in `control_dir` (an earlier replication of any volume of this node), and by the
controlled runtime; `all_origin` is refused for a volume that has `REUSE`, or whose
journal does not go back to its beginning or cannot be read. The check of the
configuration refuses. A start with `trim` looks again under the volume's lock and once
more after it wrote `REUSE`, before the first trim; `replication-serve` looks again
after it made `normal-journal`. So of two that start together at least one stops.
A `REUSE` that is damaged or a link to nothing is refused, with the key on or off.
`status` works with a refused pair of data and key, so that one can still look.

`homelabfs authority-install --config FILE --authority FILE --cluster UUID` is
the local authority installer (G-06, y25). Only for an [ordered formation](Static-cluster.md#the-first-authority-of-an-ordered-formation) it asks etcd (it never
starts, contacts or signals a daemon; a running `replication-serve` with no
authority installed reads the file at its next dial tick, 435) and
refuses a configuration without
`all_origin:true`. The `--authority` file must be a regular file (not a
symlink, FIFO or directory) of at most 1 MiB holding exactly one canonical `NormalAuthority` encoding; the authority must name the `--cluster` UUID (this
configuration names no cluster, and a node start refuses an authority of
another cluster; 135), admit `node_id` and name `volume_id`. It writes `all_origin_authority` once:
an existing file there is refused and left untouched (replacing an installed
authority is the R17/R19 transition, not implemented). **Every new pair of
sequencer and owner partner needs a higher volume epoch than any authority
before it**, also when only a daemon of the pair restarted. The installer sees
one file and cannot check this. With `all_origin_snapshot_holder` a node of the
earlier pair refuses the reused epoch: A admits nothing, and that node logs
`needs an authority with a higher epoch`
([why](Backup-policy/04-how-a-set-ends.md#how-a-set-ends)). The file is written
private (0600, synced) under a temporary name, linked into place without
replacing anything, and read back through the startup loader; it prints the
installed path and the authority hash as JSON. A crash between linking and
removing the temporary name leaves a `.authority-install-*` file next to
`all_origin_authority` and the authority file with two links, which startup
refuses (fail closed); both names stay for inspection, and the operator
removes the temporary name after checking it. A start syncs the directory before it
uses the file, so the daemon must be able to read that directory.

`homelabfs snapshot COMMAND --config FILE --set UUID` (ab5) sends one
[barrier operation](Backup-policy.md#admin-barrier-operations) to the
`replication-serve` socket of that node, which must be the sequencer, and
prints its state as JSON. `barrier` also takes `--closure`,
`--allowlist FILE`, `--plan-sha256`, `--expected-authority-sha256` and
optional `--gate-ms`, `--cut-ms`, `--hold-ms`; `hold-ack` takes `--ack FILE`;
`release` takes `--abort` and then fails unless the set is `ABORTED`; `status`
nothing more. No command waits. `hold` runs on each storage host ([the hold tool](Backup-policy/05-hold-tool.md)). `pack`, `seal`, `key`: [to keep it](Backup-policy/06-pack-and-seal.md). `rollback-preview` takes only `--config` and
[always fails today](Backup-policy/03-stale-clients-restore-sn09-sn10.md#rollback-preview-today). [Bundle](Backup-policy/07-recovery-bundle.md).

Static normal-node membership and the durable node-lifetime API use a separate
[static cluster configuration](Static-cluster.md); they are not wired into this
disposable CLI profile.

Control, volume and mount roots are mode 0700 and owned by that UID. The paths,
their ancestors and contents are administratively exclusive, as required by the
storage/service admission contract. They must not be concurrently replaced,
edited, populated with external mounts or exposed to workloads. These checks
are not a defense against a hostile administrator changing the backing tree.
Workloads must never receive the private source, replay or reservation paths.
The current initializer creates ordinary directories; ZFS dataset provisioning,
mounting, capacity admission and snapshots remain administrator responsibilities.
Creation does not import any existing files or initialize an existing dataset root.

## Commands

Build with `go build -o homelabfs ./cmd/homelabfs`. `homelabfs -version` prints
the application version. Each creation command requires a **new** root; its parent
must already exist. For an explicitly authorized disposable run:

```sh
./homelabfs node-init --control /disposable/homelabfs/control
```

This generates a random node UUID and durably writes `control/node.json` with
`format_version` and `node_id`. Record the returned UUID in your configuration,
set a fresh `volume_id`, and create the empty private mountpoint separately.
Keep the configuration file mode 0600. Then:

```sh
./homelabfs volume-init --config /disposable/config.json --disposable-validation
./homelabfs inspect --config /disposable/config.json
./homelabfs status --config /disposable/config.json # while foreground serving
./homelabfs mount --config /disposable/config.json --disposable-validation --self-client
```

`serve` is an alias for `mount`. Both run in the foreground. They install the
service's built-in Unix permission policy and the matching named disposable
profile. Without both explicit validation flags, serving fails closed before
touching persistent recovery state: the real normal `Protocol`, verified native
credential/ancestor admission, caching and mmap publication gates remain open.
There is no raw-backing fallback, implicit local-only normal mode, `allow_other`,
daemonization, shell command client, PID allowlist or account lookup provider.

The self-client profile admits only this still-running executable, whose
credentials/groups remain fixed. Linux verifies request TIDs inside
`/proc/self/task` against the captured process and filesystem IDs/groups. Foreign
processes, including other processes with the same UID, are rejected. On FreeBSD,
the fixture requires the exact own process PID, UID/GID and captured own groups.
The pinned [FreeBSD request construction](https://raw.githubusercontent.com/freebsd/freebsd-src/96841ea08dcf/sys/fs/fuse/fuse_ipc.c)
passes `td->td_proc->p_pid`, `cr_uid` and `cr_gid` into the header. No arbitrary
foreign process lookup authenticates clients. These deliberately closed fixtures
do not implement changing workload credentials, descriptor transfer or arbitrary
application admission. FreeBSD compilation is not native mount evidence.

`--self-test` additionally runs a bounded built-in client, creating a uniquely
named synthetic file, writing 35 bytes, syncing, reading, renaming and syncing
the root directory, then normally unmounting and exiting. The verified file
remains in the disposable logical volume for later inspection/replay. Each
volume admits at most 4 MiB of logical data; source replay, catalog, handles and
reservations retain the service's independent finite limits. Without
`--self-test`, the process waits for SIGINT/SIGTERM, normally unmounts, drains
adapter references and closes the service and roots. It never force/lazy unmounts
or removes resources after a failure. An uncertain native mount or failed normal unmount returns an error, blocks
workload admission and retains admin status, mount/backing resources and source
writer ownership for inspection until process exit. This also applies when
`daemoncli.Run` is embedded in a longer-lived process; no forced cleanup follows.

Before reporting readiness, mounting requires an empty private mountpoint and
successful native `CheckMount`: filesystem type and exact volume/generation/session
xattr are checked through the same opened directory. Standard output contains
one JSON readiness record with `profile`, `mountpoint`, canonical `volume_id`,
`generation`, `session` and `normal_publication:false`. Logs go to standard error
using `slog` JSON. Readiness describes this restricted connection only; it does
not certify normal workloads or authorize consumer/9p/Kubernetes publication.

`nfs-serve --config FILE --disposable-validation` (task `855`) serves the
volume over NFSv3 to the one `nfs_client` instead of mounting it: no FUSE
mount, the volume opened with the explicit `nfs_logical_bytes` budget, an
NFS serving authority granted epoch 1, the per-volume admin socket, and one
JSON ready line (`profile`, `listen`, `client`, `volume_id`, `generation`,
`logical_bytes`, and `unpinned_reads` if set). It refuses `--self-client` and `--self-test` and a
configuration without the NFS keys. SIGINT or SIGTERM closes the server
(calls in progress answered, connections closed with a FIN, listener
closed), then revokes the authority; only once Revoke reports the front
end's domain closed are the admin socket and the volume closed. Otherwise
admission is blocked and both stay until process exit. `nfs-status --config
FILE` prints the read-only `nfs` admin observation
([Administration](Administration.md#nfs-855)), also [the volume's use and the host](Observability-daemon-wiring.md#what-the-daemon-says-of-its-use-and-its-host).

Hard-mount controls (task `865`, off until used; [NFS7 window
plan](../lab/NFS7-window-plan.md) section 4): `nfs-serve` catches SIGUSR1
and SIGUSR2 for its whole lifetime. SIGUSR1 fails the volume for good
(`BlockAdmission("watchdog")`): every volume call then answers `NFS3ERR_IO`,
also while the authority is held, and the listener stays up. SIGUSR2 is the
drill hold: the authority is revoked without stopping, so volume calls
answer `NFS3ERR_JUKEBOX` until SIGUSR1 or the end. Neither is undone.
`nfs-serve --refuse-all` (with `--disposable-validation` and the NFS keys)
opens no volume, takes no lock and makes no admin socket; it answers NULL
and MOUNT, and every volume procedure `NFS3ERR_IO`. The ready line adds
`fail_for_good`, `drill_hold` and `refuse_all`. `nfs-serve --start-with-less-space` starts once though the disk may be too full: [the start](Durability/05-full-dataset.md#the-start).

`inspect` validates the configured node/volume manifests and private root layout
and prints the volume manifest. It is a metadata inspection, not journal replay,
source repair, current serving-authority evidence or a mount-identity check.

`status` uses the authenticated private Unix socket and an immutable service
snapshot. It checks administrative config/control identity without traversing the
active FUSE mountpoint or backing storage. It reports local state/wait reason,
source/apply positions, separate backing slots and unknown replica positions;
`normal_publication` remains false. Read/control authorization, bounded protocol,
audit behavior and default-disabled test hooks are specified in
[local administration](Administration.md).

## Persistent layout and restart

```text
control/node.json
control/admin-<volume_id>.sock
control/admin-<volume_id>.audit.jsonl
volume/volume.json
volume/source/segments/<volume>/<history-generation>/<configuration>/e.../owner/...
volume/reservations/allocation-<uuid>.hfr
volume/workspaces/<fresh-serving-generation>/data/
volume/workspaces/<fresh-serving-generation>/journal/
volume/workspaces/<fresh-serving-generation>/progress/
```

The immutable versioned `volume.json` binds node, volume, logical root, history
generation/configuration and explicitly labelled fixture peer/incarnation IDs.
The fixture group supplies required journal record shape only; it names no real
partners and grants no replication, fencing or emergency authority. Volume
initialization durably creates the source directory ancestry and a real
`VOLUME_INIT` record before publishing the manifest. Files are created exclusively
and their contents and parent directories are synced. Interrupted attempts remain
preserved; creation never replaces an existing root or retries it as a fresh volume.
Every start syncs the control and the volume directory again before it serves: an
initialization killed before its last sync left names a power cut could still take.

A nonblocking exclusive file lock on the volume manifest prevents two compliant
daemons from opening the same source writer. It remains held through service
close. Each recovery creates a new UUID-named private workspace and replays the
verified genesis history. The logical root/allocation identities survive; old
serving handles and generations do not. All prior workspaces remain, including
failed attempts, but for the key [`remove_old_workspaces`](#remove-old-workspaces). Allocation reservations live outside these fresh workspaces;
one lasts only as long as its create, and a start removes leftovers (task vb5,
[Durability](Durability.md#removal-of-reservation-files-task-vb5-2026-12-22)).
No other cleanup/GC is implicit.

Startup refuses corrupt or torn source history and preserves the original
bytes; no repair, source reset, checkpoint selection or automatic truncation is
configured. For half a frame at the very end:
`homelabfs volume-repair-tail --config FILE --disposable-validation` says what it
would cut and changes nothing, and with `--confirm DIGEST` it makes that cut. It
takes the volume's lock, refuses replication, starts nothing. If
`workspaces/REUSE` names a kept store, it reads that store and never changes it
([operator page](../NFS-guest-path.md#half-a-frame-at-the-end-of-the-journal)). For half a
frame at the end of a *replication* journal of an earlier start there are
`journal-repair-tail` and `journal-witness`, which need `all_origin_retention`
and a `control_dir` without foreign names
([steps](Checkpoints-W3-daemon-retention.md#a-torn-earlier-journal)). An older disk of a third node:
[`disk-fill`](../design/Fill-an-older-disk.md).
The [checkpoint package](Checkpoints.md) is not integrated into this
startup path. **Never trim the CLI volume's genesis source stream by hand**; only
[`trim`](#trim) drops from it, and it changes the workspace rule above. Aggregate
capacity must hold all workspaces, source and reservations;
the 4 MiB logical limit is not a total disk-space limit. Node/volume identity is
local admission metadata, not authentication or a fence.

## Evidence and open gates

Focused tests cover configuration/identity refusals, exclusive initialization,
interrupted-root preservation, exclusive writer admission, persistent reservation
discovery, fresh generation replay and acknowledged bytes after abrupt process
loss. Torn history is refused without modification. These are local syscall and
process-crash results, not power-loss, replica or failover evidence.

The opt-in Linux command is
`GOMAXPROCS=2 HOMELABFS_CLI_INTEGRATION=1 go test ./internal/daemoncli -run '^TestLinuxCLIIntegration$' -v -count=1 -timeout 120s`.
Run it only with explicit authorization. It builds the real binary, initializes
new temporary roots, performs bounded self-client I/O, rejects an external client,
restarts, signals foreground serving with SIGTERM, and checks normal unmount.
Successful resources are removed; failures are preserved. On 2026-10-29 this
passed in 1.38 seconds on local Linux; a final run with an explicit post-shutdown
native non-FUSE statfs assertion passed in 0.98 seconds. Native FreeBSD/ZFS, mmap, 9p, arbitrary
credentials, replication/failover and real consumer publication remain separate
unverified gates. No lab, VM, production or host lifecycle operation ran here.


The explicit `homelabfs behavior` fixture composes the real initializer/service,
pre-enrolled pinned `hfs-behavior` helpers and direct/buffered profiles. Its
[disposable behavior contract](Disposable-behavior.md) defines separate actual
data/journal/control roots, root-owned daemon with genuine fixed unprivileged
helper credentials, evidence and restart. It does not change version 1 normal
configuration or the direct self-client `mount`/`serve` commands above. Native
runtime acceptance remains a separate approved gate.

## Retained bridge component boundary (`sz3`)

Task `d55` removed the bridge (tag `last-9p`); this section is history.

`guestbridge.Config` is an embedding
component contract, not a new configuration-file/CLI serving option. It requires
exact native enrollment, separate guest attestation, protected claims, verified
execution and recall providers plus finite endpoint budgets. A named controlled
profile requires a real local service/journal provider (`f04`) and null bridge
publication. Normal mode requires the actual member history generation, shared
Unix planner and verified public binding/source/barrier execution (`g04` and
normal integration). Neither mode has a built-in runtime provider here.
Native enrollment must bind one actual endpoint to one controller incarnation;
missing prior continuity or an already-issued endpoint refuses fresh enrollment.
RESUME remains BLOCKED until controller-owned ledger reconstruction/install exists;
an opaque provider callback cannot supply it. Unknown or missing providers leave
construction/admission closed. No profile
flag, HELLO, synthetic component verifier or ordinary native mount grants normal
publication, new guest trust, installation or a lab lifecycle window.
