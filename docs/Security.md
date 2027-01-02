# HomelabFS security and encryption

> **What:** The security design: trust boundaries, WireGuard, authorization,
> etcd, guest isolation, encryption and the SEC tests. **When:** Before
> changing a trust boundary, credential or security test. **Sections:** Trust
> boundaries; Replication over WireGuard; Membership and volume authorization;
> Administration and etcd; Filesystem and guest isolation; Encryption at rest
> and recovery keys; Security integration tests. This summary is not
> normative; the text below decides.

[Architecture overview](Architecture.md)

> **2026-12-17, aligned by task `c55`:** the guest path is now a local NFS
> mount from the HomelabFS daemon on the guest's own FreeBSD host, with the
> stock Rocky kernel ([plan](NFS-guest-path.md)). 9p, the custom kernel and
> zq3 ended then and their code is removed (tag `last-9p`); zq3 was superseded, not
> passed (best run r40). Text marked
> *Historical (9p)* describes the removed path and stays as record. The NFS front end's
> first slices (NFS1, NFS2) are in `internal/nfsfront`, off by default and
> tested on a loopback kernel client; the guest gate passed
> [on the lab](lab/results/20261223-guest-gate-r9/README.md).

Recommended f3s baseline: reuse the existing direct WireGuard mesh for host-to-host replication, keep persistent application connections over it, and enforce explicit HomelabFS membership and per-volume authorization. This is a proposed security design; network rules, credentials, and encryption settings have not been deployed or audited live.

## Trust boundaries

Trust the admitted FreeBSD storage hosts and their administrators. HomelabFS is not a Byzantine fault-tolerant system: a compromised authorized replica can read data entrusted to it and may falsify protocol state. Encryption does not make a malicious storage host safe. Isolate ordinary workloads from storage journals, backing paths, credentials, and administrative interfaces.

Distinguish four identities: a storage node, a daemon/service credential where used, a Kubernetes volume-management caller, and a Unix file-access user. A valid network identity does not grant ownership of a volume, and file UID/GID ownership does not grant cluster administration.

## Replication over WireGuard

The f3s reference describes direct mesh links between f0/f1/f2/f3, as well as other infrastructure peers. Reuse direct storage-host links. WireGuard provides packet encryption and peer-key authentication; its AllowedIPs configuration constrains the inner source addresses a peer can send. See [WireGuard cryptokey routing](https://www.wireguard.com/#cryptokey-routing).

Recommended HomelabFS replication listener behavior:

- Bind only the designated WireGuard address, not wildcard/LAN/public addresses. Enforce firewall ingress and egress rules as well: binding an address alone does not establish which interface carried a packet.
- Allow only explicitly admitted storage-host addresses on the replication port, for both enabled IP families. Do not allow the entire mesh subnet. VMs, gateways, laptops, and phones are not replication members merely because they are WireGuard peers.
- Map each admitted node UUID to approved WireGuard address(es) and the externally managed peer key. Verify exact host address assignments and routing/AllowedIPs; do not let forwarded/NATed traffic impersonate a storage peer. A broad routed prefix is not an individual node identity.
- Validate a connection's observed peer address against that mapping and require its claimed node UUID and cluster UUID to match. A supplied node name or DNS lookup is not authentication. Restrict replies and outgoing connections to approved peers.
- If WireGuard or the approved route is unavailable, retry or fail safely. Never fall back to cleartext LAN addresses. Keep plaintext application traffic confined to the trusted endpoints and encrypted tunnel.

Under this trusted-host model, WireGuard authenticates the host; any process permitted to originate traffic as that host may share that identity. A normal TCP socket does not expose a WireGuard public key directly. The address-to-key association depends on correct host routing/firewall configuration, which must be validated at deployment. If this assumption is unsuitable, use standard mutual TLS with per-node service certificates over the same WireGuard network. Do not invent a custom challenge-response or share one cluster-wide secret.

Persistent connections are useful with either transport. Use bounded, framed streams with deadlines, reconnect/backoff, protocol negotiation, and resume from verified journal checkpoints. Reauthenticate each new session and reject stale node incarnations. Isolate latency-sensitive replication/control from large snapshot transfers using bounded scheduling or separate connections; do not let bulk catch-up starve synchronous ACKs. WireGuard keepalives maintain NAT reachability when needed; application heartbeats measure service progress, and neither replaces fencing. [WireGuard keepalive behavior](https://www.wireguard.com/quickstart/).

TLS would not require a handshake for every write either: persistent TLS sessions amortize connection setup. Reusing WireGuard is recommended for operational simplicity in f3s, not because TLS inherently requires per-write handshakes or because a performance advantage has been measured. No stunnel service is needed for the proposed replication path.

**What the hosts must do for it** (seen on three FreeBSD VMs on 2026-12-29,
[security suite](lab/Security-suite.md#what-the-hosts-have-to-do)): a filter must keep the tunnel
addresses inside the tunnel, in both directions. Without one, a wrong route to a peer's tunnel address, or a
tunnel that is gone, sends replication **in clear** over another card, and both sides go on. No NAT into
the tunnel on a storage node, and AllowedIPs of one address for each peer. HomelabFS checks none of
these, but for the way out:

### The interface of the replication

Task `pr3`, 2026-12-29, off by default. *Decided under the owner's delegation; the owner may override.*
`all_origin_replication_interface` names the interface that replication has to go by, such as `wg0`:

- The daemon does not start unless that interface is up and has the node's replication address, and
  leaves nothing then.
- It asks the kernel for the way to the other node before it connects, before the first byte it writes on a
  connection, and ten times a second while one is open. If the way is by another interface, or there is
  none, it resets the connections with that node, which drops what the kernel has not sent yet, and tries
  again until the way is back. That holds for a closed connection too, until its last byte is confirmed (at
  most 10 s), and the end of the process resets all. The log says each change, at most one in a second. A node without a connection counts as
  one that is out of reach; no rule of quorum or authority changes.
- FreeBSD puts a segment of data into such a reset. In IPv4 the daemon keeps it off the routes; in IPv6 it can leave in clear.
- **It is the second line, and the filter stays the first.** Up to a tenth of a second of replication can
  leave in clear before the daemon notices ([seen on FreeBSD](lab/Security-suite.md), part `interface-key`). It believes the name: whether the interface is WireGuard, it
  does not ask. It does not look by which interface a packet came in, and it asks for the way of an address:
  rules of the host that send packets by port, mark or user another way escape it.

## Membership and volume authorization

An explicit admitted-node list is an agreed requirement. Default to denying nodes absent from that list; network reachability and possession of a WireGuard key do not enroll a node.

Maintain an explicit admitted-node registry with node UUID, cluster UUID, transport identity, admission state, and recovery generation. Initial bootstrap uses a reviewed member list. Adding a WireGuard peer alone does not enroll it into HomelabFS; normal admission makes the node eligible to originate for every volume under
the installed all-origin authority. This does not authorize arbitrary users:
original filesystem credentials and exact granted scope are checked for every
request. Replica placement and recovery-only permissions remain separate.

For every operation, check locally installed cluster/recovery generation,
registry/admitted-origin set, closure configurations/epochs, sequencer and origin
incarnations, exact grant/intent/credential binding, predecessor slot, source
references and memory-recipient role. Any admitted normal node can originate for
any volume, including outside placement. A alone issues ordered grants; it does
not replace the origin's durable local COMMIT. Remote O+A needs no third host;
owner-origin A+B forbids self-counting. Transport authentication identifies the
current forwarder, which can differ from the immutable origin of historical bytes.
No claimed higher epoch, checksum or source address creates grant authority.

Assigned replicas and explicit recovery receivers may obtain their authorized
history. An outside origin receives only the grant/read/dependency scope needed
for its authorized request; normal admission is not an arbitrary snapshot/export
or admin capability. A checks original numeric credentials and permissions at the
ordered committed logical cut; stale origin metadata is insufficient. Guest
credential mapping remains a publication gate. Exact semantic grants, results,
source references and reader/cache rights are enforced by the normal protocol,
using installed authority without per-write etcd access. Close/revoke sessions on
known discontinuity; delayed old receipts prove past retention, not live RAM.
The successor origin/grant roles require versioned schemas, not permissive v1
primary/reporter checks.

Reject foreign volumes, unassigned requests, stale generations, duplicate identities, malformed frames, unreasonable lengths, and unauthorized checkpoint or snapshot requests. Bound allocation before decoding payloads. Log security events without logging file contents or credentials.

In emergency mode, valid WireGuard keys still do not permit rejoining. The persistent emergency admission policy overrides normal membership. A manually approved peer receives recovery-only access to specified volumes; it cannot serve or become primary before explicit transition. External fencing remains necessary for excluded nodes that cannot see the new policy.

Removal revokes application admission, closes existing sessions, positively
excludes old origin/reader/cache rights and triggers a source-aware transition.
Keep the node in the old grant/source inventory until sealed reports or equivalent
complete durable coverage and grant-frontier proof replace all obligations. Remove or rotate transport credentials as appropriate too; changing a registry without closing established sessions is insufficient. WireGuard key rotation remains owned by existing FreeBSD/network tooling, not by a second key manager in HomelabFS.

## Administration and etcd

Prefer a local Unix-domain administrative socket with restricted ownership/mode and OS peer-credential checks. Remote operators use authenticated SSH to invoke that local interface. Separate status access from destructive actions such as emergency activation, forced recovery, membership changes, and snapshot rollback. Audit the operator and selected recovery generation.

If CSI or another remote control service needs an API, use authenticated service credentials with narrowly scoped volume-publication permissions, preferably mutual TLS. Replication membership must not confer arbitrary administrative privileges. Kubernetes service accounts and RBAC control the Kubernetes side; the host API must also authorize the caller and requested worker/volume association. Do not put host administrative credentials in workload pods.

For the dedicated etcd service, use its existing client/peer TLS authentication and RBAC rather than creating a custom authentication layer. Restrict listeners to the intended network and separate credentials for controllers, daemons, and operators. Grant only the necessary HomelabFS key ranges/actions; keep the ability to change admission or emergency policy out of routine replica credentials. Key-range RBAC cannot validate the semantic correctness of an ownership value, so the trusted coordinator and storage protocol must still enforce transitions. Mutual TLS over WireGuard is acceptable here for service identity even when replication itself uses WireGuard only. [etcd TLS authentication](https://etcd.io/docs/v3.6/op-guide/security/), [etcd RBAC](https://etcd.io/docs/v3.6/op-guide/authentication/rbac/).

Plan certificate/key rotation and expiry monitoring before deployment. Expired credentials or revoked nodes must fail closed and recover after authorized renewal without permitting stale ownership. Never disable verification to recover connectivity. Certificate expiry is a clock-based admission check for new sessions only: it does not end a live session, a paused process or cached reads, and a successor must never treat an old node's expired credential as proof that its serving rights ended. Ending those rights needs a positive close or fence ([Takeover P6](spec/Takeover.md#per-domain-close-handshake-p6)).

### The recovery administrator's entrance

Task `o15`, 2026-12-29, off by default. *Decided under the owner's delegation; the owner may
override.* The [policy](spec/Administration.md#privilege-levels-and-the-recovery-administrator-em24) never
lists the daemon's own user for the Recovery level, and nobody else reaches the socket in the private
control directory. `all_origin_admin_recovery_dir` opens a second listener of the same server, with
the same target, order of controls and audit log:

- **The operator makes the directory**, outside `control_dir`: owner the daemon's user, group one that
  only the recovery administrators are in (and on Linux the daemon's user, if that is not root), mode
  exactly 0750. Every directory above it belongs to root or the daemon's user and nobody else may write
  there, `/tmp`-like ones excepted: who can swap the directory could turn the daemon's `chmod` on another
  file. The daemon makes
  `replication-recovery.sock` in it, with that group and mode 0660. Anything else refuses the start,
  as does a policy without a Recovery principal. A start removes the socket of a dead daemon by itself, as it does with the
  [admin socket](spec/Administration.md#socket-and-authentication); the lock that shows it to be dead is the empty file
  `replication-recovery.lock` (mode 0600) beside it, which stays: do not remove it.
- **The group lets a user knock, and gives no right.** The kernel's UID decides, by the policy: Read and
  Recovery operations as listed, Control never, not even for the daemon's user. Who is not listed is
  refused before a byte is read, with an event and without an audit line. So is a reader who asks for
  more than to read: the audit log is bounded, and a full one ends every control. The entrance has 16
  places of its own, 8 of them for those who may recover. Who knocks without end can still fill the
  kernel's queue and keep others waiting, so let nobody else into the group.
- **The client** is `homelabfs recovery --socket PATH --daemon-uid N (--status | --request FILE)`, run
  as the administrator's user. It needs no configuration, which is private to the daemon. It checks
  the owner and mode of directory and socket, and that the kernel says the server is user N. The file has
  one admin request: an emergency, accept-loss, `backup-release` or Read operation. After `no usable
  answer from the daemon` look at the status before you ask again: it may have been done.
- **What it can do today:** `backup-release` works. Every emergency and accept-loss effect is still
  refused, since the daemon has nothing behind them.

## Filesystem and guest isolation

### NFS guest path (2026-12-17)

From the [NFS plan](NFS-guest-path.md); built in `internal/nfsfront`; its [guest gate](lab/results/20261223-guest-gate-r9/README.md) passed on 2026-12-23:

- The guest mounts NFSv3 over TCP from the HomelabFS daemon on its own host,
  over a private host-only network with no physical uplink and no encryption.
  The traffic never leaves the host. (Inference, not plan text: it is
  therefore not the WireGuard replication path.)
- Credentials are AUTH_SYS: uid, gid and up to 16 groups from the guest. The
  guest kernel is trusted. More than 16 groups are not supported.
- AUTH_SYS lets any admitted client claim any uid, so pods must not reach the
  port. Admission uses one listen address, one client address, reserved source
  ports and filter rules.
- The export is a lab-only listener in the HomelabFS daemon with a disposable
  volume and synthetic data. f0's production NFS server, its exports, stunnel,
  CARP, mount monitors, PVs and consumers are not used, changed, mounted or
  restarted. The port, address and export path must not collide with them, and
  the tools check that before starting.
- When not serving, the daemon answers `NFS3ERR_JUKEBOX`. A guest whose host
  lost authority gets no successful write, and the guest never falls back to
  the directory below the mount point (G10).

Open, see [NFS-guest-path.md](NFS-guest-path.md): the concrete addresses, port
and filter rules (NFS7), and how the export is scoped per volume so the daemon's
journals and backing paths are never reachable through it.

#### Pods and the CSI services

Tasks `ra5`, `sa5`, `sb5`; off by default, never on the lab. A pod must reach neither an
export nor the [host API](spec/CSI-host-api.md). Three things keep it away:

- **The host** admits one client address and reserved source ports only. The host API
  also needs the worker's certificate; NFS has nothing more (AUTH_SYS).
- **The guest's filter rules**, the table `inet homelabfs_csi`
  ([text](spec/CSI-deployment.md#the-guests-filter-rules)). Nothing that is forwarded
  reaches the host-only network, directly or through a Service. The guest itself reaches
  only the host, from its own address there and a reserved port, looked at again after a
  Service's address was translated. Only answers come in.
- **The node service** stages and publishes only while exactly these rules are loaded, no
  chain of another table comes before them, and no user but root can bind a reserved port
  (`net.ipv4.ip_unprivileged_port_start` is 1024 or more). It installs nothing.

Whoever reaches the driver's socket (kubelet, and the registrar's container) can name only
paths in [kubelet's own places](spec/CSI-driver.md#paths). A target is
`pods/<pod UID>/volumes/kubernetes.io~csi/<name>/mount` and nothing else. **No pod can write
on the way there:** kubelet makes these directories as root and closed to other users, and a
container gets none of them, only what is mounted on `mount` itself. What a pod can write,
such as an `emptyDir` on the disk, lies beside them. Every mount has `nosuid` and `nodev`, so
a volume brings no setuid program or device into the guest.

What remains:

- **The targets rest on kubelet.** The driver checks a path and mounts on it later, by name.
  It looks for links and other mounts on the way, not at owners and modes: that only root can
  change those directories is kubelet's doing. A pod that has kubelet's directory as a
  `hostPath`, or is privileged, can change them; the canary namespaces admit none. Path and
  pod UID both come from the caller, so the registrar's container could still name another
  pod's target together with that pod's UID, and an unpublish names no pod at all. Kubelet's
  part is from knowledge of kubelet, not tested here.
- **Kubernetes' own NFS volumes.** For a pod with an `nfs:` volume, or a claim on a
  PersistentVolume with `nfs:`, kubelet mounts as root in the guest's own network namespace,
  from a reserved port. The rules let that through, and such a PersistentVolume can even
  name the port in its mount options. So whoever may create one reaches an export without
  this driver. Pod Security `restricted`, which the canary namespaces enforce, forbids the
  `nfs:` volume in a pod, not the claim. `baseline` forbids neither, and other namespaces may
  enforce nothing. By reading only.
- Root in the guest's own network namespace, so also a root pod with `hostNetwork`, can bind
  a reserved port and reach the host. It is trusted like the guest's kernel. For the host
  API it still needs the certificate; for NFS it needs nothing. The canary namespaces admit
  no such pod.
- The rules are looked at before each stage and publish, not in between. If they, or the
  port number, are changed later, mounts and running pods go on.
- A container has its own copy of the bind mount. Whether a container runtime keeps `nosuid`
  and `nodev` there, for example when it makes the copy read-only, was not tested.
- An unpublish or unstage is not behind the filter check, so that an unmount stays possible.
- kube-proxy in IPVS mode is not supported: by reading the rules hold, but nobody tried it.
- Packets were tested in private network namespaces only (`TestGuestFilterPackets`), not on
  Rocky or with a real kube-proxy.

Delegated default (agent, task c55, 2026-12-17, under Paul's standing rule to
take the safest default; not plan text): the requirements that applied to the
9p share apply to the NFS export too. Unix permissions are enforced with the
workload credentials through the whole path, with consistent numeric IDs. Each
export is scoped to its assigned volume, and path traversal, symlink races or
handle reuse must not escape the volume root. Backing datasets, journals and
control files stay restricted to the storage service and are never exposed
through the export.

### Historical (9p)

*Historical (9p), frozen 2026-12-17*, except for the requirements the delegated
default above carries over to the NFS export.

Enforce Unix permissions using workload credentials through the full 9p/FUSE path, with consistent numeric IDs. Scope each publication to its assigned volume and prevent path traversal, symlink races, or handle reuse from escaping the volume root. Restrict backing datasets, journals, and control files to the storage service. The 9p share must not expose those private paths alongside published data.

The virtio-9p connection is a local VM/host boundary, not a network identity protocol. Explicitly validate credential mapping, root/privileged guest behavior, and the containment provided by bhyve and the share root. A guest administrator is not an untrusted tenant isolated merely by Unix UID ownership. Guest or Kubernetes compromise must not grant access to replication or administrative listeners through an overly broad WireGuard rule.

Paul selected [request-bound guest-kernel delegation](lab/Retained-9p-authorization.md)
on 2026-10-31. The [bridge 1.0 schema](spec/Retained-9p-protocol.md) preserves
actual exporter native FUSE credentials and separately binds full current guest
UID/GID/groups to VM/export/session/generation, opaque capabilities and original
claims. The service rechecks Unix policy against its committed logical view.
Guest root/kernel or a compromised trusted exporter can forge identities within
authorized exports; host per-user protection against that attacker is not
claimed. Cross-volume isolation, all-origin durability and positive all-domain
cache barriers remain required. The extensions, private FUSE control inodes and
delegated admission are unimplemented; stock peers and unknown/mixed features
must fail closed. Selection grants no installation or normal publication.

## Encryption at rest and recovery keys

Use native ZFS encryption for the backing data, journals, and checkpoints where encrypted storage is required, managed by existing FreeBSD tooling. Network encryption and ZFS encryption solve different problems. Ensure snapshots and exported backups retain the intended encryption; a decrypted export needs its own protection. [OpenZFS encryption properties](https://openzfs.github.io/openzfs-docs/man/master/7/zfsprops.7.html).

ZFS keys must be available independently of HomelabFS and its workload volumes so recovery has no circular dependency. Missing keys leave the replica unavailable with a clear diagnostic. Keep recoverable offline key material and test restore using it. Logs, crash dumps, swap, and etcd backups can contain sensitive material and require appropriate access/protection. Encryption at rest does not protect plaintext on a running, unlocked, compromised host.

## Security integration tests

| ID | Scenario | Expected result |
|---|---|---|
| SEC01 | Connect from LAN/public address, VM, gateway, or roaming mesh peer | Replication denied; only approved storage peers can reach and establish sessions |
| SEC02 | Authorized peer claims another UUID, cluster, volume role, epoch, or generation | Mismatch rejected; authenticated transport never overrides protocol authority |
| SEC03 | WireGuard disappears, routes change, or forwarded source impersonates a storage node | No cleartext fallback or identity bypass; writes follow ordinary quorum/authority rules |
| SEC04 | Revoke peer or rotate credentials with existing connections and in-flight work | Old sessions lose access; new authorized sessions resume safely with deduplication |
| SEC05 | Emergency-barred node has valid WireGuard identity; admitted peer is recovery-only | Automatic join/serving denied; only explicitly authorized catch-up allowed |
| SEC06 | Workload or low-privilege control client requests admin action, foreign volume, journal, or traversal | Access denied at the appropriate layer without leaking data |
| SEC07 | Oversized/malformed frames, connection floods, and stalled bulk transfers | Bounded resource use; unrelated groups and control traffic remain serviceable within resource limits |
| SEC08 | etcd certificate expires or role lacks privilege | Access fails closed; recovery after authorized repair never bypasses fencing |
| SEC09 | ZFS key absent; restore encrypted snapshot/backup using offline keys | No fallback plaintext volume; restore succeeds only with correct keys and recovery procedure |
| SEC10 | Alternate IPv6 path, duplicate UUID, credential replay after snapshot restore | Same admission/generation rules enforced; no alternate-path authorization bypass |

### SEC coverage map (EM22)

Gone through row by row on 2026-12-29 (`pr3`). "Shown by" names tests that run without the hosts,
those of the wired daemon first: *daemon* is `internal/daemoncli`, with real `replication-serve` nodes on
loopback, and *VMs* the [security suite](lab/Security-suite.md): three VMs with a real WireGuard mesh and an
encrypted dataset. "Open" must not be claimed from any of them. *Emergency* there means what waits for the
[emergency mode](spec/Emergency.md) in a daemon: `lr3`, `mr3` and the steps C6 to C9 of `e65`.

| ID | Shown by | Open |
|---|---|---|
| SEC01 | *VMs* `outsiders`, `family-six`. *daemon* `TestSEC01ListensOnItsAddressAlone`, `TestSecurityLogKey` (a stranger is hung up on, and told). `transport`, `cluster`: `TestPinnedListenerNeverFallsBack`, `TestSECDualFamilyAddressMapping` (both families of a node), `TestRegistryDefaultDeny`, `TestRegistryRejectsInvalidSnapshots` | f3s: AllowedIPs, filter, the real gateway, VMs and roaming peers |
| SEC02 | *daemon* `TestSEC02FalseGreetingsFromANodesAddress` (UUID, lifetime, cluster, registry revision), `TestSEC02FalseClaimsOnAnOpenSession`, `TestReviewPR3TheEnvelopeAloneIsChecked` (on a session that is READY: node, lifetime, session, authority, role, volume, epoch, generation, configuration, cluster; it ends, is told, and leaves nothing in the journals). `authz`: `TestSECClaimMismatchTable`, `TestDeclaredRolesLimitTraffic`, `TestStaleIncarnationReceiptRejected`. Sequence, in `receiver`: `TestDuplicateFrameIsNoOp`, `TestConflictingFrameIsQuarantined`, `TestGapLeadsToNeed` | none |
| SEC03 | *VMs* `tunnel-loss`, `routes-moved`, `stateful`, `stateful-six`, with the [hosts' filter](lab/Security-suite.md#what-the-hosts-have-to-do); `interface-key`, without it. `transport`: `TestPinned*`; `daemoncli`: `TestReplicationInterfaceKey`; `transport`: `TestSECForwardedSourceRefused`, `TestObservedHostAndClaimMismatch` | f3s: loss and routes on the real interfaces |
| SEC04 | *daemon* `TestSEC04RemovedNodeGetsNoSession` (cluster file changed, daemon started again), the earlier lifetime in `TestSEC02FalseGreetingsFromANodesAddress`. `transport`: `TestRevocationClosesAllClassesAndRegistryReplacement`, `TestRevocationDuringAuthorizationFailsClosed`, `TestRevokeCancelsPendingDial`, `TestSECRotationInFlightThenResume` (resent, delivered once). `authz`: `TestSECRevokeRotateResumeDeduplicated` | **A daemon reads the registry only at its start:** a removal closes the sessions of a running one by its restart alone ([why](spec/Takeover/12-participant-messages.md)); `nr3`, `n15`. f3s: rotation of WireGuard keys |
| SEC05 | *daemon* `TestBootGateBarredAdmitsNoNormalSession`, `TestBootGateRefuseOpensNoListener`, `TestALiveDaemonInAnEmergency` (it begins while the daemon runs; no takeover step is answered). `gate`, over real sockets: `TestLoopbackBarredPeerRefusedAndClosed`, `TestLoopbackGrantAfterEmergency`. `admit`: `TestSEC05BarredPeerWithValidIdentityRefused`, `TestSEC05RecoveryOnlyPeerNeverServesOrAcks`, `TestSEC05RevokedPeerRefused` | *Emergency*: no daemon has a launch guard, so with the gate each start is refused, and none is a survivor or takes a recovery-only peer. f3s: lab E03 under EW1 |
| SEC06 | *daemon* `TestRecoveryCommand` (levels by the kernel's user, audit with the user), `TestServeAdminPolicyAppliesToLoss`, `TestServeAdminPolicyNarrowsStatus`. `admin`: `TestPolicyNeverWidensBeyondListedPrincipals`, `TestEntranceLevelsByKernelUser`, `TestReviewO15NoHandlerForgetsTheLevel`, `TestSocketKernelCredentialsAndReadControlSeparation`, `TestPoisonedAuditDeniesControlsWhileStatusRemainsAvailable`. A workload, in `nfsfront`: `TestForeignHandleAnswersStaleWithoutDispatch`, `TestSubtreeViewRefusesOutsideHandles`, `TestSubtreeRaceDotDot`, `TestAdmission`. `csihostapi`: `TestSECHostAPIOperationSet`, `TestSECHostAPIViewAllowlist`, `TestSECHostAPICertificates`, `TestSECHostAPICertificateExpiresOnOpenConnection`, `TestSECHostAPIExclusionRefused` | *Emergency*: the effects behind the Recovery level. f3s: a real guest |
| SEC07 | *daemon* `TestSEC07StrangersKeepNoNodeOut` (sessions go on in a flood, a lost one comes back), `TestSEC02FalseClaimsOnAnOpenSession` (junk, a frame of 4 GiB, a second greeting; the third node does not notice). `transport`: `TestCodecRoundtripAndPreallocationBound`, `TestSECUnauthenticatedFloodFairness` (three handshakes for each address), `TestSECMalformedAndOversizedHandshake`, `TestSECStalledBulkDoesNotStarveControl`, `TestQueuedWriterCapacityAndRevocation`, `FuzzFrameDecoder`, `FuzzHandshakeInput`. `nfsfront`: `FuzzReadRecord`, `FuzzNFSArgs`. `csihostapi`: `TestSECHostAPIOversize`, `TestSECHostAPIMalformed`, `TestSECHostAPIConnectionBounds`, `FuzzHostAPIRequest` | f3s: the host API behind the guest's filter |
| SEC08 | *daemon*, with a real etcd and its access control: `TestSEC08RepairSkipsNoFence` (held while its certificate has run out or its role is gone; after the repair it installs, but not if etcd has a later grant), `TestProofEtcdDenied`, `TestHeldDaemonFindsEtcdAgain`. `coord`: `TestSEC08WhatEachRoleMayDo` (each role and key range; the daemon's role writes nothing, no role changes roles), `TestSEC08RoleAndCertificateOfAnOpenConnection`, `TestEtcdTLSAndRBAC`. `csirecord`: `TestEtcdClaimContract`, `TestClaimRangeIsSeparate` | f3s: the dedicated etcd, its users and certificates |
| SEC09 | *VMs* `locked-key`. *daemon* `TestARefusedStartLeavesNothing` (the place of a dataset that is not mounted). No HomelabFS code manages ZFS keys | f3s: the key at boot, the real backup |
| SEC10 | *VMs* `replay`, `family-six`, `outsiders`. `transport`: `TestSECAlternateIPv6Path`, `TestSECRegistryRollbackReplay`. `cluster`: `TestSECDuplicateIdentityAcrossNodes`, `TestSECRegistryRevisionIsExplicit`. `promise`: `TestRestoredOlderDisk` | f3s: IPv6 through the real mesh |

An expired certificate ends no connection that is open (`TestSEC08RoleAndCertificateOfAnOpenConnection`), a role that
is taken away ends the next request. The daemon listens on the first address of its registry entry, so it uses
one family at a time.

### Security events (EM22)

`internal/secevent` implements the bounded event of "Log security events
without logging file contents or credentials" above. An event holds only a
typed reason, cluster, peer, peer incarnation, volume (zero when the layer does
not know it), frame kind and direction; it has no string or byte-slice field,
so it cannot hold frame bodies, file contents, error text or credentials. The
`Sink` is a fixed-size ring with a per-interval budget (`Burst` per
`Interval`); suppressed events are counted per reason, not stored.
`transport.Config.SecurityEvents` and `authz.Authorizer.SetEventHook` are
optional hooks, nil by default, called outside the producer's lock; they never change a
decision. `replication-serve` sets both with `all_origin_security_log` (`o15`, off by default) or
`all_origin_takeover`, and writes one line for each reason and node in 10 s at most, with counts:

| Reason | What was refused |
|---|---|
| `transport-source-refused` | a connection from an address of no admitted node, or of a revoked one; closed unread |
| `transport-source-busy` | one more handshake than the three that an address may have open |
| `transport-handshake-refused` | what came in a handshake: malformed, or another node, cluster, lifetime, registry revision or version than fits. With `direction=2` this node had opened the connection, so something else answers there |
| `transport-negotiation-refused`, `authz-negotiation-refused` | a session of a node or lifetime that the authority does not name |
| `transport-stream-denied`, `authz-frame-denied` | a message on an open session, seen by the transport and by the authorizer; the latter knows the volume. The first alone, with `kind=0` or the kind claimed: it does not decode, is too long, or names another node, lifetime or session |
| `takeover-ask-refused` | what no controller sends, on a takeover session |
| `admin-peer-refused` | a local user at the recovery entrance whom the policy does not list, or not for what they asked, with `uid` |

A handshake is named by the node that **has the address** and by `source`, never by what it claimed.
A connection that broke, a time that ran out and two sessions that crossed are no events. After a
restart of a node some `transport-handshake-refused` for its new lifetime are normal until the others
have a new authority; at any other time they mean a copy of the node, or old state of it. Addresses and
users of no node get at most 16 lines together, so that a scan takes no node's line; beyond them only
the count goes on, and a line that was quiet for a round is free for the next. No event is what this
node kept itself from sending, nor the right greeting of a node that has its authority at one that has none yet. Decided 2026-12-13 under the owner's
delegation; the owner may override: events omit the denial's error text, since
error strings are not bounded by type and may grow to name contents later.

The CSI host publication API (`internal/csihostapi`, task `ra5`; started only
by a daemon with [`nfs_csi`](spec/Configuration.md#nfs-csi), off by default, which also
installs a sink) has the same kind of hook, `Config.SecurityEvents`, and eight reasons:
`hostapi-connection-refused`, `-handshake-failed`, `-worker-refused`,
`-credential-expired`, `-request-malformed` (oversize too), `-request-expired`,
`-view-refused` and `-operation-refused`. `Kind` is the operation's number,
`Volume` the one asked for, and the peer is zero: one host serves one worker,
and a name is a string, which an event cannot hold. A refusal by the records, such as a
claim held elsewhere, is not an event ([CSI](spec/CSI-host-api.md)).

These complement the [recovery integration tests](Integration-tests.md). Validate security assumptions on the actual f3s topology before treating WireGuard source addresses as trusted node identities.
