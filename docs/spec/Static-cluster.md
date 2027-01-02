# Static cluster membership and node lifetimes

> **What:** Static cluster membership (configuration versions 1 and 2) and
> durable node lifetimes in internal/cluster. **When:** Before changing
> cluster configuration or node identity. **Sections:** Configuration version
> 1; Configuration version 2 (EM20 addendum); Exclusive durable local
> lifetime, including a directory that a rollback has shut, first formation on one host, across three and ordered, and the first authority in etcd, and Local verification and remaining gates. This summary is not
> normative; the text below decides.

Task `0r3` implements `internal/cluster`: an immutable, default-deny registry,
a separate static JSON configuration loader, and a durable exclusive local node
lifetime API. This is configuration and identity admission, not replication,
serving authority, a fence, readiness, emergency admission or a normal daemon.
The [local CLI configuration](Configuration.md) remains a disposable
validation profile. With `all_origin`, `replication-serve` uses the separate
static cluster file. A fixture's immutable source creator incarnation remains
fixture history, separate from a transport lifetime.

## Configuration version 1

`cluster.Load(ctx, cluster.JSONFile{Path: name})` loads one complete snapshot
through the small `Loader` interface. Future coordination loading can implement
that interface. The registry makes no etcd calls, has no mutation/hot-reload API,
and copies all input/output slices. Concurrent policy checks use the same
installed snapshot. Replacing a configuration file does not revoke established
sessions or safely reconfigure a group; those transitions remain external work.

The separate UTF-8 JSON file is at most 1 MiB, regular, singly linked, owned by
the effective daemon UID and exactly mode 0600. Its path is clean and absolute,
with no symlink ancestors or final symlink. Administrative ownership/exclusivity
of the path and ancestors is required; these checks do not defend against a
hostile administrator replacing the tree. Every field below is required, names
are exact and case-sensitive at every nesting level, and duplicate/unknown
fields, nulls, trailing values and unsupported versions are errors.

```json
{
  "format_version": 1,
  "cluster_id": "11111111-1111-4111-8111-111111111111",
  "registry_revision": 1,
  "nodes": [
    {
      "node_id": "22222222-2222-4222-8222-222222222222",
      "admission": "admitted",
      "replication_addresses": ["192.0.2.1"]
    },
    {
      "node_id": "33333333-3333-4333-8333-333333333333",
      "admission": "admitted",
      "replication_addresses": ["192.0.2.2"]
    },
    {
      "node_id": "44444444-4444-4444-8444-444444444444",
      "admission": "admitted",
      "replication_addresses": ["2001:db8::3"]
    }
  ],
  "volumes": [
    {
      "volume_id": "55555555-5555-4555-8555-555555555555",
      "generation": "66666666-6666-4666-8666-666666666666",
      "configuration": "77777777-7777-4777-8777-777777777777",
      "epoch": 1,
      "coordinator_term": 1,
      "members": [
        {"node_id": "22222222-2222-4222-8222-222222222222", "role": "primary"},
        {"node_id": "33333333-3333-4333-8333-333333333333", "role": "sync"},
        {"node_id": "44444444-4444-4444-8444-444444444444", "role": "async"}
      ]
    }
  ]
}
```

These UUIDs and documentation addresses are examples, not a deployment. IDs must
be nonzero canonical lowercase UUIDs. Revision, epoch and coordinator term are
positive unsigned integers. A snapshot has 1–4096 nodes and 0–4096 volumes; an
empty volume list permits bootstrap and grants no volume placement.

Each node has 1–16 unique canonical numeric host addresses. Addresses are globally
unique across all records, including pending/removed nodes; neither DNS, prefixes,
ports, zones, mapped IPv4-in-IPv6 spelling, unspecified nor multicast addresses
are accepted. Admission is exactly `admitted`, `pending` or `removed`. Only the
first state passes admission. Duplicate node/volume IDs and reuse of cluster,
node or volume identities across these identity classes are rejected.

Each volume has exactly three distinct admitted members, with one each of
`primary`, `sync`, and `async`. No unassigned node acquires a role by joining the
cluster. The full typed `History` includes generation, configuration, epoch and
coordinator term. `CheckAssignment` requires exact history and role equality;
a larger supplied epoch/term never installs authority or silently substitutes a
partner. Initial fixed placement does not implement live group reconfiguration,
emergency recovery-only roles, automatic promotion or historical-history grants.

`CheckPeer` compares the claimed cluster/node with its approved observed host
address on each new connection. Deployment must independently authenticate the
WireGuard host/address/key mapping, AllowedIPs, firewall and route assumptions
from [Security](../Security.md). The registry cannot discover the WireGuard key
from a TCP socket. `CheckAssignment` supplies a second, per-volume placement
check. Neither function validates current incarnations, sessions, promises,
sequence, retention or readiness. The zero-value registry denies all peers.

## Configuration version 2 (EM20 addendum)

Task `q05` (EM20, 2026-12-13, pre-zq3) adds `cluster.JSONFileV2.LoadV2`,
`EncodeConfigV2`, `NewV2` and `AdmitV2` (`internal/cluster/config_v2.go`).
Format 2 has the same file and strict-schema rules and the same root fields
as version 1 except that `format_version` is 2 and there is no `volumes` key:
it lists registry admission only and never a replica set
([Coordination, policy format 2](Coordination.md#policy-format-2-em20-addendum),
decided 2026-12-13 under the owner's delegation; the owner may override). Each
loader refuses the other format. Version 1 loading is unchanged and pinned by
a test. Nothing loads format 2 at daemon start yet.

## Exclusive durable local lifetime

After validating the registry and local node admission, future normal-node
startup must call `cluster.Start(ctx, controlDir, clusterID, nodeID)` **before
opening any replication or administrative socket**. `Start` requires the private
mode-0700 control root and the existing mode-0600 `node.json` produced by
`node-init`; it never creates or replaces that node identity. Paths have the
same clean absolute/no-symlink/administrative-exclusivity restrictions above.

`Start` validates the exact node manifest and holds a nonblocking exclusive
`flock` on that manifest's open descriptor and, since 2026-12-31, on the control directory, so that a restored
manifest frees nothing. Different volumes do not permit two
normal daemon lifetimes for the same control directory. The lock is local to
that directory/inode on the host; it cannot fence a remote host, a cloned control
directory or an old owner. Administrative replacement/copy/rollback of identity
state requires its own recovery/fencing policy.

```text
control/node.json
control/cluster.json
control/incarnations/<fresh-incarnation-uuid>.json
```

The `cluster.json` of version 1 records `format_version`, `cluster_id`
and `node_id`, binding this control directory to its cluster. It is written under
`cluster.json.tmp`, synced and renamed, and is durable before `incarnations` is
made. An existing corrupt, foreign or incorrectly private binding is refused and
preserved, with one exception (task 7d5): versions before it could leave the file
empty or short after a power cut in the first start. Such a file is finished
without a human only if its bytes are the beginning of exactly what this start
would write, `incarnations` does not exist and every other directory in the
control root is empty. A missing binding beside `incarnations` is refused: the
node ran before, and must not join whatever cluster is configured now. Each
refusal names the file and what to do; `node.json` is never made again. An interrupted
but complete matching binding is resynced before use.

**Version 2** has the same fields and says one thing more: the journals of this
directory may hold phase slots of transactions (`MarkPhaseSlots`). It replaces
version 1 in the same way, a power cut leaves one of the two whole, and nothing
turns it back. A build from before it refuses it with "belongs to another
cluster/node", although it is the same cluster: start a build that knows the
version, and never put an older copy of `cluster.json` in its place. Any other
version is refused by its number. No daemon writes version 2 yet
([why it is there](Transactions/06-one-order-joining.md)).

Each version-1 incarnation
file adds `incarnation_id` to those fields. UUIDs come from the OS cryptographic
random source, files are created with exclusive creation, contents and modified
parent directories are synced, and no identity is returned before all required
barriers succeed. A collision fails rather than resuming or overwriting an old
attempt. Write/sync/close/cancellation failures preserve attempted files; retry
allocates a new UUID. No incarnation history cleanup or other implicit repair exists.

The returned typed `Identity` names cluster, node and fresh incarnation. The
caller must keep `Lifetime` open until all services and sockets using that
identity have stopped and drained, then call `Close`. Close is idempotent and
releases the local lock without deleting history. Abrupt process loss releases
the OS lock; the next start persists a fresh incarnation. Inspection and volume
initialization must not call `Start`. This API is implemented but has no normal
daemon startup consumer yet; transport/startup integration belongs to `1r3` and
normal protocol/service integration to `4r3`.

Every new lifetime begins RECOVERING in the eventual protocol. A fresh UUID is
not evidence that an older owner is fenced or that accepted volatile history
was absent. The registry contains no authoritative current remote incarnation;
the [replication handshake](Replication-protocol.md#session-establishment-and-reconnect)
must authenticate and bind both endpoints, sessions and current incarnations,
reconcile history, and establish readiness before fresh acceptance/serving.
The [restart addendum](Takeover.md#all-origin-restart-and-readiness-addendum-r17)
defines how a restart proceeds after `Start`. It covers the phases; positive
exclusion of the old lifetime, which comes before any read of the old journal
that feeds reconciliation
(this lock is one of its facts: it proves no live `Lifetime` holds it, not that
the old process is gone); authority discovery; and how the new lifetime
continues the old journal stream after reconciliation.

Historical journal creator incarnations remain unchanged in `record.Header`
and `record.Authority`. A current authenticated forwarding node's `Identity`
is separate from those immutable bytes. Catch-up must validate original history
and creator authority as well as the current forwarder's permitted transfer;
it must not compare them for unconditional equality, rewrite an old header or
turn a historical ACCEPT into fresh current-incarnation retention evidence.

### A directory that a rollback has shut

A [rollback](../design/Rollback-in-the-daemon.md) of an all-origin volume leaves each old control directory where it is and shuts it for good. Beside
`node.json` lies `rolled-back.json` with the transition, the plan and the old text of `node.json`; `node.json` itself is written over
in place and is no identity any more, for a build of any age. Every start and every command that opens such a directory refuses at once and names the
mark, `node-init` too. A start that had opened `node.json` before the shut reads it again behind its lock and refuses as well. Three offline
commands work there. Each takes the lifetime lock and the journals' lock, so a daemon that runs refuses it, and writes one new private file outside of the directory:

- `homelabfs rollback-state --config FILE [--set UUID] --out FILE`: the statement of all that the directory has, before or behind a shut. It changes nothing
  there. What it cannot read whole is an error that names the file.
- `homelabfs rollback-shut --config FILE --order FILE --out FILE`: shuts it, if its statement is still the one that the order names. Again after a crash it goes on.
- `homelabfs rollback-retire --config FILE --order FILE --out FILE`: retires the promises of each authority that the loss record of the order names, in a directory that is shut.

Keep the configuration, with the files that it names, for as long as the old directory: all three commands need it.

### First formation on one host (M1)

For a disposable validation run, start three fresh `replication-serve`
processes under one UID. Use one format 1 registry with three admitted
nodes, distinct addresses and an empty `volumes` array. Use the same
replication port, new volume ID and promise generation in all three configs.
Enable `all_origin_client_io` and its prerequisites. Leave readiness,
checkpoints, emergency operations, accept-loss and trim off. Start without
an installed authority or a populated local volume. Keep the processes
running and the private administrative trees unchanged during formation.

Run `homelabfs authority-first --disposable-validation --a CONFIG_A --b CONFIG_B --c CONFIG_C --output FILE`.
Use an absolute new file in a private directory (0700) outside all three
trees. The command checks each local replication admin socket's node ID,
the sole incarnation manifest and the journal birth record. Earlier journal
entries or another start refuse formation. It writes one canonical source
with A as sequencer, B as owner partner and all three as admitted replicas
of one fresh volume at epoch 1. The first lineage hash binds the three
launches. This gives no evidence of fencing an earlier owner.

For each config run `homelabfs authority-install --config CONFIG --authority FILE --cluster UUID`
using that same file and the printed `cluster_id`. Compare the three
`authority_hash` results with the builder's. Installation on disk leaves
the startup promise checks to the running daemons. Without reachable
coordination the install waits. A also needs all three earlier-data reports
before the first write. This procedure provides no restart or replacement.

### First formation across three hosts (M1)

The conditions are those above, with one daemon on each host. The three
configs may name the same paths. Copy the same registry to every host. Run on
each host, beside its live daemon and under its UID:

`homelabfs authority-first-identity --disposable-validation --config CONFIG --output FILE`

It checks the node as `authority-first` does and writes one new private file
(0600, never replaced; strict JSON): format version, cluster ID, registry
revision and hash, volume, promise generation, replication port, whether
`all_origin_nfs_lab` is on, node ID and incarnation. The file has no path,
address or secret. The registry hash is over the content, not the file's bytes.

Bring the three files to one host, keep them private (0600, owned by the user
of the next command; `scp -p` keeps the mode), and run there:

`homelabfs authority-first --disposable-validation --from-identities --a FILE_A --b FILE_B --c FILE_C --output FILE`

It requires the three to agree on everything but node and incarnation and to
name three distinct nodes. Since each found itself admitted in the same
registry of three, these are all of its nodes. Copy the one source to every
host and go on with `authority-install` as above. Never build a source twice
for one formation: each build draws new IDs.

The command reaches no daemon and does not check that the three still run;
its output says so. Nor can it keep its output away from a daemon's trees.
A node that started again after it wrote its file cannot write another. If
that is A, nobody gets ready; if it is B, A grants no write. If it is C, the
three form: the authority names no launch of C, and C's new launch looks at
its disk for earlier data before it installs. With `all_origin_nfs_lab` no node starts twice.

### A fourth node

`--d CONFIG_D` (or `--d FILE_D`) adds a node that takes writes and keeps no copy of the
volume ([A fourth node](../design/Fourth-node.md)). The registry has to have four nodes then,
and the steps above are done on four hosts. Each identity file says by its format (3, or 4 with
`--ordered`) that it is of such a registry, so three of them alone are refused. For trials only: a
mount, a takeover, transactions, retirement and checkpoints are refused beside it, and no node
can start a second time. With `--ordered` all four nodes give their attestation and receipt, and
`authority-register` writes the four nodes and the three copies to etcd.

`--spare NODE` in place of `--d` only prepares the place of a fourth node, with both `authority-first` and
`authority-register`: the registry has four nodes, the authority admits A, B and C, and `takeover-start --admit NODE`
can take that node in [later](../design/Fourth-node.md#slice-5), and `--copy-to NODE` gives it a copy. A daemon whose registry has four admitted nodes does not
start with a key that such a volume cannot have.

### The first authority of an ordered formation

The daemons of an [ordered first launch](Replication-protocol-W1-config.md#ordered-first-launch) need
`all_origin_readiness`, which both commands above refuse. **`--ordered`** makes them build for such a formation
(`ad5`), and for no other. Start the three with `--ordered-formation-dir`, and with `--ordered-restart-port` unless they have
`all_origin_takeover` ([below](#daemons-that-can-be-taken-over)), then:

1. On each host: `homelabfs authority-first-identity --disposable-validation --ordered --config CONFIG --output FILE`.
2. On one host: `homelabfs authority-first --disposable-validation --ordered --from-identities --a FILE_A --b FILE_B --c FILE_C --output FILE`.
   If all three daemons are on one host, leave out step 1 and `--from-identities` and name the configs.
3. `authority-register` once ([below](#the-first-authority-in-etcd)), **before** any install. The output of step 2 says so (`next`).
4. `authority-install` on each host, then the attestations and receipts of the ordered first launch.
   Beside an ordered launch with the etcd keys, `authority-install` asks etcd first, with the daemon's certificate. It installs nothing
   if etcd does not answer or has no authority of the volume, or another one. So the wrong order costs nothing: run step 3, then this again.

`status` of each daemon says whether it has formed, and else what it waits for (`ordered_formation`).

For a volume that goes back to a snapshot set, `rollback-check`, `rollback-plan`, `rollback-approve`, `rollback-run` and `rollback-install` stand
in the place of steps 2 to 4, and `node-init --node-id` gives the new directories the old IDs: [the commands in order](../design/Rollback-in-the-daemon.md#the-commands-in-order).

Instead of the keys for a client path the flag requires readiness, promises, the etcd keys, no trim, and what a
daemon requires of its keys to start in this way. It also requires the record that this one launch is an ordered one, and that
its status names a formation that still waits, the same one on every node: a daemon without the directory, with one of another
name or whose formation ended never serves, and the file then costs the cluster ID. All else is refused as without the flag: a populated volume, an
installed authority, a journal that is more than a fresh birth record, or the birth of another node or launch, a second launch, a daemon that does
not run, a registry with other nodes or volumes.

An identity file for an ordered formation is of format 2, any other of format 1, and neither is taken for the other. Both say
`all_origin_retirement` and `all_origin_nameless_end`, format 2 also `all_origin_takeover`, `all_origin_etcd_gate`, `all_origin_restored`, `all_origin_transactions` and the ID of the
formation. All three nodes need the same of each, and the authority says whether a file ends with its last name
([the setting](Takeover/19-the-successor.md#the-setting-in-the-authority)). A file without one of its fields, of a build that was
never released, says nothing of the setting and is refused: write it again.

#### Daemons that can be taken over

With `all_origin_takeover` a daemon takes `--ordered-formation-dir` alone. `--ordered-restart-port` stays refused: it is for the
[return of C](Replication-protocol-W1-config.md#restart-driver-355), which replaces a launch beside the steps of a takeover. So such
a cluster forms once, and a node that starts again is no member any more. Client I/O, checkpoints and retention may be on. Each step
of the formation also looks for an attempt that has reserved the volume and for a promise of this node. With either no node
goes on, and it says why. **`all_origin_etcd_gate` has to be there from the first start,** on every node: without it no takeover
begins (`NO_ETCD_GATE`), and no later start brings it. `authority-first` refuses three nodes that differ in it. If none has it the
file is built, and the output says so (`warning`), while only the launches are lost. With the key turn on etcd's access control
before clients write: the gate stays closed without it.

### The first authority in etcd

A takeover needs the first authority in etcd (`ad5`, T17). Run once for each formation, on one node, **after
`authority-first` and before the `authority-install` of each node**:

`homelabfs authority-register --config CONFIG --authority FILE --cluster UUID --etcd-cert FILE --etcd-key FILE [--also FILE]...`

It takes the endpoints and the trust root from the configuration (`all_origin_etcd_*`), and the certificate of an
etcd user with the rights of `coord.Permissions` for the operator and the controller. The daemon's certificate
has no right to write this and is not used. In etcd it creates the policy if there is none, then in one
transaction the grant and the activation ([rules](Coordination.md#the-first-authority)). It writes no file and
asks no daemon. It prints the volume, the authority's hash, its epoch and the two revisions as JSON.
Run it under the daemon's UID, as the configuration names private files. So the daemon can read that key while it
is there: bring it for this command and take it away afterwards.

- **Before the installs,** as each node takes the grant into its promise floor when it installs. The other way
  round an ordered formation never begins: it is for a first launch, no floor gets the grant while the daemons run,
  and after another start A is not the A of the file. `authority-install` refuses that order now; whoever finds the file installed
  first all the same does not register it, as that only spends the cluster ID too. Without an ordered formation the daemons serve as before, and a
  node takes the grant at its next start.
- **One cluster ID takes one file for each volume, for good.** If the formation fails after this command, or the file is lost, a file
  that is built again is refused, and so is a volume that the policy lacks ([several volumes](#several-volumes-in-one-cluster)). The way out is a new formation with a new cluster ID
  and new control directories. Nothing raises a stored policy yet.
- **For an ordered formation** build the file with [`--ordered`](#the-first-authority-of-an-ordered-formation).
- **The same file again is no error** and changes nothing, so repeat the command after a lost answer. Give it
  `all_origin_authority` itself if the source is gone.
- **Refused before etcd is asked:** another cluster, node or volume; an authority that is not the first (manifest
  version 1, one volume, epoch 1), or of another recovery generation; a promise at this node that closes it; a
  static cluster file with other nodes, another revision or volumes; another
  authority installed at this node, or a stored successor beside it.
- **Refused by what etcd has:** another authority, grant or attempt for the volume; another policy. Nothing is
  replaced, and there is no switch for it.
- **Not a repair** for an etcd that was set up anew: after a takeover the first authority is history.

### Several volumes in one cluster

A daemon serves one volume. Several volumes on the same three nodes are several daemons on each node, each with its own
configuration, control directory, journal, sockets and `all_origin_port`. Each volume has its own authority, so it can have another
node as its A, and a takeover of one leaves the others alone.

- **One cluster ID and one ID for a node, in all volumes,** if the volumes are to be taken over: the allowlist of the fence broker knows one
  node and one cluster for each guest. Make the first control directory with `node-init --control DIR` and each further one of that node with
  `--node-id ID`. Two directories of one node **for one volume** must never both run. Nothing notices it, as each directory has its own
  lock: that is on the operator.
- **The first registration names all.** The policy in etcd takes no volume later. So build the first authority of every volume, then register
  each, before any install. The first `authority-register` gets `--also FILE` once for each of the others; it puts them into the policy and
  registers only its own. The later ones need no `--also`. If one was forgotten or has to come later, if its file is built
  again after that, or if it never forms, only a new cluster ID helps.
- **The broker's plan names every volume of a guest,** with the roles sequencer, partner and replica, as a stop of the guest ends all its daemons. A takeover of one volume
  therefore stops the old A's guest also for the volumes that are healthy there: they lose that node, as in a power cut.
- **Memory.** A daemon with the keys for the takeover fence limits itself to 5/8 of the system's memory. With several, give each a `GOMEMLIMIT`.
- **The broker's own [inventory](Fence-store.md#collateral-inventory)** names each volume of a guest in `all_origin_volumes`, and refuses a stop while
  the guests differ in that. So configure a new volume at all three nodes before a takeover can be needed. All daemons of a guest load the same
  cluster file, byte for byte. [Two commands](Takeover/11-broker-process.md#who-writes-the-inventory) write that document, and compare the volumes with those in etcd: give `fence-statement` the configuration of every volume.

*Decided 2026-12-31 under the owner's delegation; the owner may override:* one daemon stays with one volume, and a policy is not raised.
Tried in VMs, also with clients at full speed, by the row `ThreeVolumes` ([run sheet](../lab/Native-suite.md#8-rows-in-vms)).

## Local verification and remaining gates

Unit tests cover strict nested schema refusals, identities/addresses, default
denial, exact histories/roles, immutable concurrent reads and unassigned admitted
nodes. Real local process tests verify exclusive lock refusal in a second
process and fresh persisted identity after abrupt owned-process termination.
Fault tests inject uncertain incarnation writes, file sync, file close and parent
directory sync, verify preserved bytes, reject UUID reuse and allow a fresh
attempt. These are local syscall/process-failure checks, not a power-loss,
replication, fencing, mount, guest, lab or deployment result. Normal serving
and all disruptive/infrastructure validation remain separately gated.
