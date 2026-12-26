# CSI host publication API

Part of [CSI](CSI.md), whose section "Host API security" it is. **Off by
default:** only a daemon with [`nfs_csi`](Configuration.md#nfs-csi) starts it.
The package also holds the node service's client (`va5`), which only the command
[`homelabfs-csi`](CSI-deployment.md#state-of-the-command) uses; nothing starts that.

The host API follows [Security](../Security.md#administration-and-etcd):
authenticated service credentials, narrowly scoped to volume publication,
preferably mutual TLS.

Built by task `ra5` as `internal/csihostapi`: a server over a `Backend`
interface, which is `internal/csihost` in the daemon (`sa5`). The package comment lists its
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
  `Stage` and `Publish` of a subtree view are refused too, and so is a mode that is not of
  the [view's kind](CSI-views.md#read-only-views), read-only or not.
- **What the answers say.** Refusals carry a code and a fixed reason, never
  error text. `ClaimStatus` names the oldest holder, its `s` (zero after an
  unproven end) and the number of unproven stages. For occupied shared claims
  it adds `Readers`, the total slots retained (admin field `readers`). It
  omits views, boots and record stores. `Status`
  also returns the view's own stage record, for a node that lost its own, and
  `ReadOnly` if the export refuses every mutation.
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
  close narrows this, and the server never stops a request because its caller has
  gone. Hence two rules for requests that arrive late. In both, the node service
  touches only what has its **own** boot ID, never another boot's.
- **Late `Unstage` and `Unpublish`: mount only what has a live record.** The node
  service never mounts a stage, nor binds a publication, that the host reports
  but its own durable records do not hold as live (`Retiring` and ended ones are
  not live). It ends that generation first and asks for a new one. It sends
  `Unstage` or `Unpublish` only for a generation without a live record. So a late
  one always names a generation that is never mounted again, and is a no-op by
  the time a new one exists. This also covers a crash between the host's answer
  and the node's record: the generation has no record, so it is ended. A first
  record whose write failed is removed before anything else is asked, because it
  could otherwise come back as live after a driver restart.
  **The claim's safety rests on this rule**, for `s` and for `g`: without it, and
  without the next one, a late `Unstage` frees the claim under a live mount.
- **At the host: a repeat moves the authority** (`sa5`). It holds the claim against a
  node service that breaks the rule above. A `Stage` or `Publish` that finds its
  generation already recorded revokes the front end, takes a higher epoch, readopts
  the records and grants, and only then answers; a complete stage's claim is read
  first (also for a first `Publish`), and an unreachable store changes nothing. Every end of a stage takes a higher
  epoch too. An older `Unstage`, `Unpublish` or `Stage` is then `stale-authority`. Not
  so after an `Unpublish`, because each ending pod would then disturb all others:
  a `Publish` that comes later leaves a record without a mount. That blocks
  `Unstage` until the node service retires it, and never ends a live publication.
- **What a move costs.** Pods on the mount lose the connection, wait on
  `NFS3ERR_JUKEBOX` and repeat their calls: no `NFS3ERR_IO`, no lost write. As at a
  daemon restart, the duplicate request cache does not outlive the epoch. So a
  RENAME, REMOVE, MKDIR or the like that is under way at that instant can be
  carried out and yet be reported as failed (`ENOENT`, `EEXIST`). kubelet repeats
  a finished stage or publication mostly after its own restart. If a call does not
  leave the service within 5 s, the answer is `export-not-closed` and the
  export waits until it has.
- **A lost reply does not move it without end.** A request moves the authority only
  if it names the current one, so once; a copy is `stale-authority`. The caller reads
  `Status` and asks again until it gets an answer.
- **Late `Stage`: write the intent first, look at every contact.** Before a
  `Stage` of a view is sent, the node service has durably noted that it asks for
  it under this boot and authority. It reads `Status` after each `Unstage`, and again at
  its next contact for any volume, also if the first look found nothing and also
  after a driver restart. It ends a stage of its own boot that no record
  explains. If a `Stage` got no answer, or `records-failed`, which does not say
  whether the stage was recorded, it looks at every contact until `Status`
  reports another **incarnation**: the daemon that had the request is then gone,
  and `Status` shows what it had recorded. Another epoch of the same incarnation
  is not enough. The host refuses a request that comes in under the old epoch,
  but a `Stage` that has already passed that check goes on, and the backend
  readopts its stage under the new authority.
  **Limit:** a node that gets no CSI call at all does not look. Until its next
  one, the late `Stage` holds the claim and other workers get `claim-held`; no
  data is at risk. Any CSI node call that names a volume ends it, and so does the
  end of the VM process, which the host sees itself. With
  [several host APIs](CSI-driver.md#interrupted-calls) there is one exception: for a minute after a
  slow look, a call ends only leftovers of its own volume. If no call follows, the others stay.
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
  service account in the driver's own namespace. Neither has any right, because
  no sidecar needs one ([manifests](CSI-deployment.md#decisions)). The
  certificate is a file on the guest that only root can read, not a Secret, and
  no pod mounts it.
- **Separation.** These credentials are distinct from replication transport,
  etcd and fence broker keys; none grants the rights of another.
- **Bounds.** One admitted client address with source ports below 1024; 8 connections and, apart from them, 4
  unfinished handshakes of at most 5 s; 32 KiB and 30 s per request; 2 min idle.
  Oversize requests are refused before decoding, and anything but the one
  canonical spelling of a request before any action (SEC07). Certificate expiry
  is checked for every request, also on an open connection. It
  fails closed for new requests and never ends a published mount.
- **Deadline and stop.** Neither interrupts a durable step that has begun. The
  reply can be lost; the caller reads `Status` and repeats the request.
- **Events.** The server's own refusals (connection, certificate, bounds, form,
  view, operation) are logged through `internal/secevent` without file
  contents or credentials ([reasons and tests](../Security.md#sec-coverage-map-em22)).
  The daemon gives the API a sink of its own and logs at most one line of them in
  10 s, and at most 10 internal errors a minute.
  A refusal by the backend, such as `claim-held` or not ready, is a normal answer
  that kubelet retries, not a security event: it would crowd out the others.
