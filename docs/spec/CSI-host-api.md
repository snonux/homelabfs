# CSI host publication API

Part of [CSI](CSI.md), whose section "Host API security" it is. **Not in use:**
`internal/csihostapi` is a library that nothing starts. It holds the server and,
since `va5`, the node service's client.

The host API follows [Security](../Security.md#administration-and-etcd):
authenticated service credentials, narrowly scoped to volume publication,
preferably mutual TLS.

Built by task `ra5` as `internal/csihostapi`: a server over a `Backend`
interface, which the daemon does not have yet. The package comment lists its
checks in order and the wire format.

- **Identities.** One client certificate per worker node service, whose
  identity names the worker: exactly one URI name,
  `homelabfs-csi://<cluster-uuid>/node/<worker>`, no DNS, IP or email name, and
  client authentication as its only usage. Its common name is ignored. A dedicated CA issues it. A request never
  names its caller. The controller service has none. Workload pods
  never receive one.
- **Authorization at the host.** A node service may call only its colocated
  host (r0→f0, r1→f1, r2→f2), only for views in the canary allowlist, and only
  `Status`, `Stage`/`Unstage`, `Publish`/`Unpublish`, `ClaimStatus`,
  `RequestExclusion` and `ExclusionStatus`. It is refused admin, emergency,
  membership, snapshot, recovery and replication operations (SEC06). A view
  outside the allowlist gets one answer, whether or not it exists.
  `RequestExclusion` is always refused (`exclusion-unavailable`, D5a), and
  `ExclusionStatus` always answers `none`; neither reaches the backend.
- **What the answers say.** Refusals carry a code and a fixed reason, never
  error text. `ClaimStatus` names the holding worker, its `s` and the number of
  unproven stages, not the holder's view, boot ID or record store. `Status`
  also returns the view's own stage record, for a node that lost its own.
- **Authority in requests.** `Stage`, `Unstage`, `Publish` and `Unpublish` carry
  the export authority that the caller read with `Status`. A call from before a
  restart is refused as `stale-authority`; the caller asks again. `Stage` needs
  exactly the installed authority, in every field, before it takes the claim.
- **What the node service must do.** It runs as root in the guest's root network
  namespace, as [mounting](CSI.md#mount-options) needs anyway, and dials from a source port
  below 1024. Before it repeats a request it closes the connection that
  carried the first one: a `Stage` that is still under way there could otherwise
  run after a later `Unstage` and take the free claim again. That is safe but
  blocks other workers. Closing stops only a request that was not fully sent:
  TCP still delivers what the guest's kernel holds. A reset instead of a normal
  close narrows this. So it also reads `Status` after an `Unstage`, and again at
  its next contact, because the late `Stage` can come after the first look. It
  unstages again only a stage that has its **own** boot ID and that it did not
  ask for. It never ends a stage or publication of another boot.
- **The client** (`csihostapi.Client`) opens one connection per request, from a
  free source port in 512-664, and resets it before it returns, so no request can
  overtake its repeat on an open connection. The kernel's NFS client uses 665-1023.
  At most 3 requests run at once, each for at most 45 s. No answer is
  `host-unreachable` or `host-deadline`: the caller cannot know whether the
  request took effect and repeats it. The client offers `Status`, `Stage`,
  `Unstage`, `Publish` and `Unpublish`; the other operations have no caller yet.
- **Boot ID.** `Stage`, `Unstage`, `Publish` and `Unpublish` carry the caller's own
  boot ID, never one read from `Status`. A current stage of another boot is
  refused before any record or claim changes: `other-stage` for `Stage`
  (`stage-ending` while it is being ended), `other-boot` for the rest. It ends
  when the host itself saw the old VM process end, and stays recorded as
  unproven (K01), unless its `Stage` never completed: nothing was mounted then. A repeat for a generation that has
  ended is a successful no-op, from any boot. This guards an
  honest node service only: the boot ID is the guest's word, so a guest that
  sends the old one can end the stage, as it can lie about any umount.
- **Revocation.** There is no list of revoked certificates. The host revokes one
  by restarting the API with a new client CA, which touches no mount.
- **The API does not protect the export.** NFS calls carry no certificate.
  Reaching the NFS port is what grants data access, hence
  [the port rules](CSI.md#keeping-pods-off-the-port).
- **Kubernetes side.** Node and controller services each run under their own
  service account, with RBAC limited to what the CSI sidecars need (read PVs,
  PVCs, nodes and CSINode; write events). No workload namespace gets access to
  the driver's secrets; the certificate is mounted only into the DaemonSet.
- **Separation.** These credentials are distinct from replication transport,
  etcd and fence broker keys; none grants the rights of another.
- **Bounds.** One admitted client address with source ports below 1024; 8 connections and, apart from them, 4
  unfinished handshakes of at most 5 s; 32 KiB and 30 s per request; 2 min idle.
  Oversize requests are refused before decoding, and anything but the one
  canonical spelling of a request before any action (SEC07). Certificate expiry
  is checked for every request, also on an open connection. It
  fails closed for new requests and never ends a published mount.
- **Deadline and stop.** Neither interrupts a durable step that has begun. The
  reply can be lost; the caller repeats the identical request.
- **Events.** The server's own refusals (connection, certificate, bounds, form,
  view, operation) are logged through `internal/secevent` without file
  contents or credentials ([reasons and tests](../Security.md#sec-coverage-map-em22)).
  A refusal by the backend, such as `claim-held` or not ready, is a normal answer
  that kubelet retries, not a security event: it would crowd out the others.
