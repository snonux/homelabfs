# Status log: Direction and milestones

> **History.** Moved unchanged from the README's Current status (README.md lines 106-351 at commit `0bbb681c`, 2026-12-17, task s55); only relative links were rebased. Not kept current: see the [README](../../README.md), [Progress report](../Progress-report.md) and the [status log index](../Status-log.md).

<!-- moved text below, unchanged except rebased links -->
**Direction (2026-12-14, [details](../Direction.md)):** no new pre-zq3
spec, sim or codec work; zq3 work, and making one run finish, comes first
(harness hardening, resume from the last released test, delta fill reviews);
the first wiring wave (R10 `wy4`, then R11 `xy4`) starts now behind
off-by-default configuration instead of waiting for all of T1-T11; W1 `zz4`
followed R20-R22 on 2026-12-17 (first slice, off by default).

**Milestones:**
- zq3 high-water mark: **T1-T4, T6-T10 and T11 (host-exchange, weaker)**
  ([r40](../lab/results/20261216-zq3-r40/README.md), 2026-12-16): every
  planned step except the deferred T5 ran and held in one run, with T7's
  first pass. The previous mark was r36's T1-T4, T6, T8-T10
  ([r36](../lab/results/20261215-zq3-r36/README.md), 2026-12-15); the
  mark is per run (docs/Direction.md).
  [r39](../lab/results/20261216-zq3-r39/README.md) (2026-12-16) counted
  T11 for the first time, as "K04 (host-exchange, weaker)"; it reached
  T1-T4 and T8-T11 (weaker) in one run but not T6 (unrun after T7 failed
  on R39-1, a harness defect). In r36:
  T1-T4 passed and were released. T6 passed (first time). T9 reached its
  expected classification, T10 FENCED as accepted, and T8 showed the
  guest-side K04 refusal. **T11 ran but was vacuous** (w25, 2026-12-15,
  [correction](../lab/results/20261215-zq3-r36/README.md#correction-2026-12-15-task-w25-t11-was-vacuous)):
  m1's session logged its block line (VIEW_WAIT, exporter ERROR 5) at
  09:04:59Z, 1 s after the FENCED RESTART and 9 s before the after-loss
  probe, so the probe's three `EACCES` were the guest's local refusals and
  never reached the host. **T11 redesign (task 035, 2026-12-15):**
  `correlate.py k04` can now base K04 on m1's own after-loss exchange
  (`k04_basis` `host-exchange`): one m1 `(-112), exporter ERROR 5` block
  line (the host side answered m1's VIEW_WAIT UNAVAILABLE after the loss)
  plus the unchanged raw directory. This is weaker than K04's goal: it
  observes a refused VIEW_WAIT, not a refused guest write reaching the
  host, so a T11 counted on it is "K04 (host-exchange, weaker)"; the
  after-loss syscalls never decide.
  r36's lines have that shape, but its T11 is not re-correlated, so the
  mark stays; the zq3-r38 fill (2026-12-16) re-pins `correlate.py` and
  `p10-dryrun.py`.
  T7 first ran in r38 and failed (R38-1, a harness defect; in r39, R39-1)
  and first passed in r40; T11 has only its weaker host-exchange form
  (r39, r40) and T5 is deferred, so zq3 is not complete.
  [r38](../lab/results/20261216-zq3-r38/README.md) (2026-12-16) did not
  move the mark either. The new candidate `8a8770b9…` (kernel `04b09fb2…`,
  daemon `8c936d1e…`) reached READY and `usable`, and T1-T4 passed and
  were released again (R37-1 did not recur; 0 `eagain-exit` lines). T7's
  first real run failed: podman refused w1's IPC join (non-shareable IPC,
  R38-1, harness) and w0 had a `sit0` link (R38-2). So T6 was unrun. T9
  came out `inconsistent`: m1 timed out behind an ALL-scope recall that
  stayed OPEN with acks=1, most likely missing the blocked m0's ACK
  (R38-3, probably a product defect, not proven).
  The open recall kept `Recall` true, so T10's RESTART was refused and
  T10/T11 were unrun. T8 passed. Rocky was down 28 min 04 s.
  **R38-3 fix (task w35, 2026-12-16, daemon; run on f3 in zq3-r39, fence not exercised):** in
  zq3-r38 T9's blocked m0 still held two leases (kinds not recorded), so
  m1's re-read started an ALL-scope recall that waited for m0 for good and
  T10 was refused. It is timing, not a regression of the r38 daemon. A
  participant silent in RECALL for 60 s that holds only observation leases
  is now fenced and its leases revoked. If r38's two leases were
  observation leases, the recall now completes without m0; a PAGE or
  OBJECT lease (for example a T7 w0 mmap) would still block it
  ([note](../lab/R38-3-recall-blocked-domain.md)). The r39 candidate
  `9cd7f951…` (below) carries it, and zq3-r39 used the 70 s wait before
  T9's re-read; the fence did not fire there, so it is still unexercised
  on the lab.
  [r37](../lab/results/20261215-zq3-r37/README.md) (2026-12-15) did not
  move the mark: READY and `usable` passed in live mode, then T1
  `credentials` failed after 49 s with a guest `EAGAIN` on a
  `create-exclusive` that left no host claim, reportedly about 0.07 to
  0.24 s after an m0 RELEASE recall started (R37-1, probably a product
  defect of the same class as R34-1; timing corrected by r35); Rocky was down 7 min 53 s. Before r36 the mark was T1-T4 (r28 on 2026-11-30,
  r30 on 2026-12-11). r31 and r33 stopped at T2 on harness transport and
  probe defects.
  [r34](../lab/results/20261214-zq3-r34/README.md) (2026-12-14) did not
  move it: T2's case passed and was correlated, but its release failed with
  a guest `EAGAIN` (R34-1).
  [r35](../lab/results/20261215-zq3-r35/README.md) (2026-12-15) did not
  move it either. It stopped in Phase 3, before `stop-rocky`, with no case
  run and Rocky never stopped. The 025 pod preflight found that T7's
  `podman run` argv puts every option after `--rootfs PATH`, so crun tried
  to exec `--read-only` (R35-1, a harness defect). h25 fixes the argv
  (the rootfs path is now the first positional, right before python), drops
  `w0`'s `--dns=none` (podman refuses it with `--network=none`), and stages
  podman's `/etc/mtab` link in the rootfs manifest, checked with real
  rootless podman on the workstation.
  **zq3-r36 filled 2026-12-15, reviewed GO-READY and run the same day** ([filled plan](../lab/results/20261215-zq3-r36-filled-plan/README.md)):
  the zq3-r35 fill refreshed and fixed at pin commit `2eb1b46d`, same
  candidate `9d4d5af8…`, h25's `pod_fixture.py` `682cdfcb…` (expected pod
  rootfs digest `4591e6a2…`, 83 entries), fresh volume, f3 modules
  fusefs 29/fdescfs 30 with a reload on every early stop; starts at T1.
  R34-1 is **not fixed and its cause is
  unproven**. The failing call was the release's payload `stat`, before
  the retention record was consumed (r34 `stdout_events` 12 and the
  published `'sync'` detail). The leading
  candidates are the kernel's silent `-EAGAIN` exits (PM-1). Task 225
  ([note](../lab/R34-1-release-eagain.md)) added diagnostics:
  - an OBSERVE count of daemon `Reserve` `WouldBlock` holds;
  - token-free release failure evidence (syscall, role, `wall_ns`) in
    `transport.json`.

  It also made any release `EAGAIN` stop the run as a finding, with no
  retry. The kernel log line for each silent exit is an r35 obligation
  and needs a guest kernel rebuild.
  e25 (225 follow-ups, from the next fill): release `payload_index` uses
  one order (files, then directories) for the inventory `stat` and the
  `unlink`/`rmdir`; the Reserve hold walk stops at the first holder, so a
  later candidate's decode error no longer replaces `WouldBlock`; `Holds`
  drops `HSt` (always PENDING) and `MaxClaimEvidenceBytes` is 4715.
  The first standalone 025 rehearsal on stock Rocky ([record](../lab/results/20261214-zq3-rehearsal/README.md), 2026-12-14) passed dispatch, the T8-form lock line and the `rocky` hold. The pod, snapshot and phase-probe legs needed a fill's staging; r35 ran the pod leg before `stop-rocky` on 2026-12-15, and it found R35-1. The snapshot and phase-probe legs have still not run on the lab. Rocky labels 9p `nfs_t`, and `container_t` may use it via `virt_use_nfs` (on), so PM-3 is probably not a T7 blocker (525).
  From the next fill a run of the same candidate can resume after the cases
  an earlier run released instead of restarting at T1 (z15). Since
  docs/Direction.md (2026-12-14) the high-water mark is per run: it
  counts only the tests that passed and were released in one run, and the
  record names that run.
  From the next fill `gbudget T7` also charges T9 with T10, so a late T7
  yields to T9-T11 instead of costing them the 3600 s guard (725, PM-4;
  committed `tools/lab/guard-budget.py`, measured budget table in the
  [run plan](../lab/zq3-run-plan.md#guard-budget-for-a-full-matrix-725-r35-pre-mortem-pm-4)).
  R36-1 (t25): r36's real times leave every worst-case charge as it is
  (T9 with T10 took 92 s of 990, but 750 s of the 990 are enforced
  bounds), so the next fill (r37) instead runs T7 right after T4
  (`gbudget T7early`, then T6 under `gbudget T6late`, which yields to T9
  like T7 (until 145)); with r36's times T7 gets GO 163 s early and T9-T11 and T8
  still fit the guard (default under Paul's standing rule; T6 runs only
  after `t7_pass: true` or an unstarted T7; `p10-dryrun.py` now dry-runs
  that order; the fill re-pins `guard-budget.py` and `p10-dryrun.py` and
  reorders blocks 7 and 8).
  T7's pod fixture no longer dies on the test kernel's missing
  `memory.swap.max` (425, PM-2): the kernel has no `CONFIG_SWAP` (checked
  on v6.1.190 and in QEMU), so with `/proc/swaps` absent the fixture drops
  `--memory-swap` and requires the file absent; with swap it still requires
  `0`. The next fill re-pins `pod_fixture.py`.
  T7's pod also needs cgroup BPF (a25, r37 review D2): crun's cgroup v2
  device rules are an eBPF program, and every candidate up to r37 lacks
  `CONFIG_BPF_SYSCALL` and `CONFIG_CGROUP_BPF`, so T7 is expected to fail
  at w0's start on them. `kernel.config` now sets both and
  `CONFIG_CGROUP_DEVICE` (still `CONFIG_SWAP` off), and `kernel.py`
  requires the first two, so `9d4d5af8…` no longer admits. The r38
  candidate below carries the new config, bundled with z25's patch
  changes; the zq3-r38 fill and run used it (T7's pod started its first container). olddefconfig was run
  locally on the pinned 6.1.190 tree and adds exactly the predicted
  options ([run plan](../lab/zq3-run-plan.md#t7-cgroup-v2-device-rules-need-cgroup-bpf-a25-zq3-r37-review-d2)).
  T7's two zq3-r38 harness failures are fixed locally (v35, 2026-12-16; not
  yet run on the lab): `pod_fixture.py` starts w0 with `--ipc=shareable`,
  so podman lets w1 join its IPC namespace (R38-1), and the 025 preflight
  now starts both containers, w1 joined to a held w0, so that class fails
  in Phase 3 before `stop-rocky`. For R38-2 the default was taken, with no
  kernel rebuild: the fixture accepts exactly `lo` plus a DOWN,
  address-less `sit0`, and only when the booted kernel's `/proc/config.gz`
  says `CONFIG_IPV6_SIT=y` or `=m` (r38 has it, the orchestrator read the r38 package's resolved `linux/config` on 2026-12-16, which has `CONFIG_IPV6_SIT=y`, `# CONFIG_IPV6_SIT_6RD is not set` and `CONFIG_IKCONFIG_PROC=y`). The verdict records it. The next fill
  re-pins `pod_fixture.py`
  ([run plan](../lab/zq3-run-plan.md#t7-shareable-ipc-the-two-container-preflight-and-sit0-v35-r38-1-r38-2),
  [r38 follow-up](../lab/results/20261216-zq3-r38/v35-t7-harness-follow-up.md)).
  T9's expected errnos now match the guest (u25, R36-2): the dropped CALL
  fails `EPROTO`, the blocked m0 then fails `EACCES` or `EHOSTDOWN`, and
  `correlate.py` sets `armed_domain_blocked` for either and lists any other
  errno in `errno_findings`; the next fill re-pins `correlate.py`.
  T11's K04 probe now fails closed (w25): `correlate.py k04` counts m1's
  refusals as the host's only with a guest block capture
  (`--guest-blocks`) that has no m1 block line. An m1 block line makes the
  probe `vacuous` (the data probe; see 035 above for the host-exchange
  basis) and no capture leaves it `unproven`, never a pass,
  because a blocked session's local `EACCES`/`EHOSTDOWN` match mapped host
  refusals. The next fill re-pins `correlate.py` and `p10-dryrun.py` and
  adds the capture line before `$CR k04`.
- Harness (task 625, r35 pre-mortem PM-5): every Phase 10 line after T4
  (T6/T8 lock lines, `gbudget` steps, ARM/RESTART argv, three-argument
  `obs`, `lost-reply`, `k04`, `host_snapshot.py`) now runs at fill time and
  in Phase 0 on synthetic state with no host (`tools/lab/p10-dryrun.py`;
  all 40 post-T4 lines of the r34 sheet pass against a stand-in
  `session.sh`; a fill's private one first runs at the next fill), so none is first run in
  the window ([lines](../lab/Run-sheet-passes.md#phase-10-dry-run-past-t4-625-r35-pre-mortem-pm-5)).
- Task 925 (2026-12-14, PM-7): a test pins T10's precondition after T9's
  block. A view lease m0 releases before or after the block leaves `Leases`
  and `Reservations` at 0, and RESTART fences as expected. A lease m0 still
  holds when T9 blocks it is expected to stay: the release exchanges are
  exempt, but the guest's view cleanup worker keeps its leases once the
  blocked session's VIEW_WAIT failed (as zq3-r26 showed). Then T10 and T11
  are unrun, the [run rule](../lab/zq3-run-plan.md) records it as the
  expected PM-7 outcome, and whether the worker should release is a guest
  question for Paul. Test and docs only, so the candidate is not rebuilt.
- Task d25 (2026-12-14, transport fix): `Conn.Send` now returns the
  writer's verdict on a frame. Before, if the peer closed the session in
  reaction to that very frame, `Send` could return `ErrClosed` for a frame
  it had already written. This made the emergency gate's loopback test fail
  about 3% of the time under CPU load (85 of 2700 runs; 0 of 2700 after the
  fix). No binary under `cmd/` links `internal/transport` yet, so the zq3
  candidate is not rebuilt.
- Task wy4 first cut (2026-12-14, R10 wiring, off by default): two library
  parts now run in tests. The sequencer's shared stream allocator lets the
  origin take the owner-origin case (O = A, M = B) on A's one stream when
  `origin.Config.Shared` is set; without it O = A is still refused. A
  sequencer-side READ_REQUEST server answers the six read kinds from the
  committed view with no cache rights; READDIR serves only its first page,
  and ACCESS answers only under the built-in Unix policy. A read behind its
  `AtLeast` returns `ErrReadBehind`. The allocator syncs each grant before
  it is sent, option (a) of open gap G-13, not the spec's delegated choice
  (b).
  No command links either package (a test pins this), so the zq3 candidate
  is not rebuilt. The fsservice adapter followed in task g25.
- Task f25 (2026-12-15, R10 hardening before R11, off by default): the
  allocator now assigns the origin's position under its own lock through an
  encode callback (`StreamAllocator.Place`), so a sequencer install just
  before an origin frame no longer gates the owner origin; a frame at a real
  mismatched position still fails closed. A read behind its `AtLeast`
  returns `ErrReadBehind` with no reply; its gate scope was narrowed by i25
  (below). ACCESS answers only under the
  Unix policy bound to the configured namespace view. A real-planner test
  pins READDIR's 1024-entry page. Still linked into no command. Open for
  R11: the Machine still encodes at `Next` before `Install`, so R11 must
  serialize it with the origin's `Place`; R11 must drop a read session's
  gate when its transport session closes (i25: the gate map grows by one
  entry per gated session), and must record each PUBLISHED in the read
  server's history before (or atomically with) sending it. Open before
  the g25 adapter is wired: kernel READs are handle reads (fsservice answers
  Handle 0 with Stale) but the adapter routes only handle-less reads, so
  wired READs would all be Unsupported; its READDIR results lack the
  `DirectoryRevision` and directory `Attr` of the zp4/R26-1 page contract.
- Task i25 (2026-12-15, R11 read path, off by default): read-gate scope
  settled by the owner decision of 2026-12-15 (the default under Paul's
  standing rule) and implemented in `sequencer.ReadServer`. An `AtLeast` is
  first verified against A's own published history (new required
  `ReadConfig.History`; the R11 caller records each PUBLISHED): an unknown
  serial, a conflicting certificate or another authority or A launch is an
  invalid request with no gate. A read behind a verified `AtLeast` returns
  `ErrReadBehind` and gates only its reader session (sender launch plus
  transport session); the gate lifts once A's committed view reaches the
  highest gating `AtLeast`. One admitted non-owner can no longer stop all
  reads. Still linked into no command.
- Task g25 (2026-12-15, R10 part 2, off by default): the fsservice
  all-origin adapter (`internal/replication/allorigin`) routes admitted
  internal requests and grants to the origin and non-owner reads to A's read
  server. Decided by default: G-07 thin non-owner role, G-08 empty mounted
  domains only, G-09 application writes refused until their grant
  representation exists. Review round 1 added tests for the surviving
  mutants and bounds a READ_REPLY code to fsapi's Errno set (an unknown code
  fails Unavailable). Linked into no command, so the zq3 candidate is not
  rebuilt.
- Task xy4 (2026-12-15, R11 first slice, off by default): `normalnode` builds the replication wiring only when `ReplicationConfig.Enabled` is set (daemon key `all_origin`, absent by default; the disposable daemon refuses to serve with it set), loads the installed authority from a private local installer file only (G-06, default under Paul's standing rule), gates READY on manifest and READY exchange with A (or B for A) where a missing dependency blocks READY, serves reads only on READY sessions, serializes the Machine with the origin's `Place`, records each PUBLISHED before sending and provides the session-close hook that drops a read gate (no read server is constructed or connected to it yet); a three-node sim test (8 seeds, rotated roles) pins no serving before authority and READY. Open for R11: a socket carrier for manifests/READY (G-01), coverage from real role state, constructing the Machine/origin/read server in a running node, the authority installer, G-13 option (b), and the adapter's handle-read and READDIR fidelity gaps. The daemon now links `normalnode`, `sequencer` and `authz` (not `origin` or `allorigin`; x25 adds `origin`); the default path is unchanged and zq3 runs keep their pinned candidate.
- Task v25 (2026-12-15, xy4 follow-ups and R11 next slice, off by default): A's `sequencer.ReadServer` is now built inside `normalnode` from an attached read source (`ReplicationConfig.Reads`, nil by default) on each install naming it the sequencer, before the authorizer sees that authority, bound to it, replaced on re-install and dropped on close; a failed build or refused authority leaves no authority installed anywhere (new `authz.Authorizer.Uninstall`); reads reach it only through the READY gate, and a closed session's read gates are dropped with it (three-node sim, 8 seeds, real baseline view). xy4 review leftovers: an install carrying a finished call's token is refused and the token check now runs with the install under one lock; the authority may not be an ancestor of `volume_dir` or `mountpoint`; the served paths are validated before the all-origin keys and status admission skips the authority parent; `runVolumeCommand` is split without behaviour change. Open for R11: the socket carrier (G-01), coverage from real role state, constructing the Machine and origin (and a production read source) in a running node, the authority installer, G-13 option (b), and the adapter's fidelity gaps. Default daemon path unchanged.
- Task x25 (2026-12-15, R11 next slice, off by default): a running `normalnode` now constructs the role state behind `ReplicationConfig.Roles` (nil by default and refused unless `all_origin` is enabled): on an install of a new authority A builds its committed view from a baseline captured from the real local store (`StoreBaseline`), the sequencer Machine on its real segment journal behind `SerialStream`, the PUBLISHED-first `PublishedLog`, its memory recipient and the read server over that same view (the production read source); every node builds its origin on its first READY session with its memory recipient. A re-install of the identical authority keeps A's closure; another authority, a failed install or `Close` releases it (journal fenced, view closed, budget returned; a view still retaining published claims makes a new authority fail closed with `NO_SPACE`), and every install releases the origin, which is rebuilt on the next READY session. REQUEST, DATA and DURABLE/PUBLISHED reach them only through the READY gate, and session manifests come from role state (A's newest published cut, each origin's unselected grants). A three-node sim (8 seeds, rotated roles) runs an admitted C's create through the real Machine, recipient and origin to publication and serves C's READY read from A's committed view at that cut; nothing is sequenced, handled or served before authority and READY. Defaults (standing rule): no default trust delegate, a nil carrier refuses every send, `Budget` and `Limits` required (no defaults), one closure volume, one origin per install (revoked when its session closes or an install releases it), no restore of existing normal3 history. Review round 1 fixes: re-install tests for A and C, a second create at serial 2, and tests killing the nil-carrier, sender/creator-check, origin-on-M, `Newest`, `Unresolved` and release mutants. The daemon links `origin` through `normalnode` only; `daemoncli` never sets `Roles`, so the default path is unchanged. Open for R11: the socket carrier (G-01), the authority installer and G-13 option (b) (all task y25); CANCEL and BARRIER routing in the node; reconciliation of peers' unresolved grants and retained acceptances in manifests; the adapter's handle-read and READDIR fidelity gaps (carried: no frontend is routed through the adapter yet); the G-09 request-to-command mapping (the caller still supplies the planning input); holding the local store's Capture exclusion while `StoreBaseline` captures (y25 serve path).
- Task y25 (2026-12-15, R11 remainder, off by default): the session carrier (G-01) `normalnode.SessionCarrier` carries manifests, READY and every role message as exact normal 3.0 envelopes (features 3, closure binding) on a caller-supplied `Link` per authenticated session, checked by the normal-role Authorizer in both directions; `Deliver` only queues and one worker dispatches outside every node lock (x25 must-do 2, tested with A's replication, role and stream locks held); a refused inbound message closes its session, REQUEST needs a `Planner` (G-09), no O = A loopback; a three-node test (4 seeds) carries C's create to publication and C's read. The authority installer (G-06) is `homelabfs authority-install --config FILE --authority FILE`: it needs `all_origin`, a canonical source admitting this node and naming its volume, and installs only once (private 0600 file linked into place, read back through the loader). x25 must-dos: a released closure whose view still retains published claims is now held (fenced, reservation counted, retried on every reset) instead of leaking, an authority change then fails closed `BUSY` and `Replication.Close` reports it; `StoreBaseline` requires and holds the store's writer lock (`Exclusive`) across Capture; tests cover fence/revoke after re-install, `Close` releasing roles and the `Stream.Origin` half of the sender check. G-13 stays at option (a) (re-decided as deferred under the standing rule; recorded in the spec). Open for R11: the `Link` over the live socket Endpoint (it speaks protocol 1.0 only), a daemon serve path constructing `Roles` and the carrier, G-13 option (b), replacing an installed authority (R17/R19), CANCEL and BARRIER routing, manifest reconciliation, the G-09 mapping, an O = A loopback and the adapter's fidelity gaps. Default daemon path unchanged: `daemoncli` sets neither `Roles` nor a carrier, and `authority-install` refuses a configuration without `all_origin`.
- Task 135 (2026-12-15, R11 next slice, off by default): the SessionCarrier runs over the live socket. A `transport.Endpoint` with `Config.Normal` (off by default; unset it speaks protocol 1.0 only and offers no normal capability, pinned by tests) exchanges the HFSNCAP features-3 descriptor in a 3.0 control greeting, binds the session with the normal-role Authorizer inside the handshake (so a peer's first frame never meets an unbound session) and carries only 3.0 envelopes afterwards; live and bulk keep the 1.0 handshake. `normalnode.SocketLink` and `SessionCarrier.OpenSocket` open a carrier session on it, start the socket readers only after Open, and close sessions and sockets together; a real-socket test brings A-B and A-C to READY on loopback and carries C's READ_REQUEST to A. y25 review notes: `Open` builds the manifest before registering the link, carrier tests unlock before `t.Fatal`, tests for Deliver's connection/incarnation/destination checks, authz `Negotiate` accepts only a same-launch repeat of an undeclared session, and `authority-install` now requires `--cluster UUID` matching the authority (FIFO and reordered-set sources tested; the crash-leftover temp file is documented in Configuration.md). Open for R11 (updated by task 435, which delivered the daemon serve path and reconnect of an idle normal session): a real committed store and trust delegate for the serve path, a keepalive for idle normal sessions (no PING on 3.0; reconnect only), incarnation and manifest reconciliation, G-13 option (b), replacing an installed authority (R17/R19), CANCEL and BARRIER routing, the G-09 mapping, an O = A loopback and the adapter's fidelity gaps. Default daemon path unchanged; zq3 keeps its pinned candidate. Review round 1: a default acceptor whose Authorizer is a Negotiator is now pinned to refuse a forced 3.0 greeting without calling it; a live/bulk connection on a normal Endpoint fails closed if its control session changed before it adopted 3.0; `Dial` is split under 50 lines; the socket test waits on the transport's check of the peer's manifest instead of a sleep.
- Task 435 (2026-12-15, R11 next slice, off by default): the daemon serve path. `homelabfs replication-serve --config FILE` (needs `all_origin`, `all_origin_cluster` and `all_origin_port`; without them nothing is constructed, pinned by tests) builds the static cluster registry, a fresh lifetime, the `Replication` with `Roles` and its `SessionCarrier` (built by `normalnode.Start`), a `Normal` Endpoint whose Authorizer `Start` supplies, an accept loop pairing control and live connections into `OpenSocket`, and a dial loop that picks up an authority installed while running, dials each dependency it has no session with (so an idle session that expired is redialled under a new session) and logs READY changes. An in-process test brings three daemons to READY over loopback, each building its origin; a reconnect test sees C's expired session replaced and READY again. Defaults (standing rule, recorded in the spec): an empty RAM baseline (no normal volume store; the disposable volume is never opened), a trust delegate accepting only the `Baseline` phase (so nothing is read, sequenced, published or served), no `Planner`, origin journals under `control_dir/normal-journal`, A alone pins the first incarnation of C and never replaces it, of A-B only the smaller node ID dials, no keepalive. `serve`, `mount` and the controlled runtime still refuse `all_origin`; zq3 keeps its pinned candidate. Review round 1: the baseline-only trust delegate is pinned for every other phase, and a read built on a serve-path A under C's READY session (not yet carried from C over the socket) is refused by it; each accepted session opens in its own goroutine; a failed dial backs off (doubling from the tick, capped at 30 s; a down peer is not redialled every tick, tested); tests for the accept pairing and its 16-peer bound, `DialPeers` on an unadmitted node and `InstallAuthority`'s cluster check; the disposable daemon's `all_origin` refusal now names `replication-serve`.
- Task 6z4 (2026-12-17, R20, sim only plus an off-by-default wiring fix): 4r3's acceptance through the real node wiring and the all-origin adapter (concurrent same-volume origins B and C, delayed owner disk, no candidate reads), checked by the concurrent history oracle on 6 seeds; A's Machine now publishes through `normalnode.publishingView`, which records the cut in A's published history before the view shows it (R20-2) and waits for open reads instead of failing `BUSY` (R20-1). Not covered: owner-origin writes, DECLINE, lost receipts, barriers, crashes, handle reads ([spec](../spec/Replication-protocol.md#4r3-acceptance-through-the-node-wiring-r20)).
- Task 7z4 (2026-12-17, R21, off by default, cloud container, no lab use; allowed before zq3 by Paul, Direction item 3): async delivery wiring and admin lag observation. `normalnode.ReplicationConfig.Delivery` (nil by default, needs `Enabled`) starts the R16 sender for one volume in a loop: one pass per `Interval` (1 s), each bounded by `PassTimeout`, so a hung peer delays only its pass and `Close` is not blocked (for a `Dial`/`Peer` that honors its context, as R16 requires); a cut pass retries, is counted (`cut_passes`, `last_pass_cut`) and never counts as converged; a local journal read failure stops the loop for good, is reported and never reads as converged. CURRENT and converged are checkpoint facts, not liveness. `Node.DeliveryObservation` copies the last pass (D6 vector per replica lifetime and held stream) without waiting for peer I/O, and `Node.AdminReplicationLag` serves it as the admin `replication-lag` Read operation when given to `admin.Config.ReplicationLag` (nil by default: the name stays unrecognized, denied and audited as before; status replies unchanged). Tested in-process: an offline replica falls behind while the origin appends, catches up after it rejoins, and the lag read through a real admin socket returns to zero. Review round 1 (BLOCKED on untested stop and cut-pass paths): tests now inject a failing and a blocking held-journal read, Close during a blocked pass, the unready node, observation copies and state names; a stopped loop's observation no longer reads converged (found by the new test); nine mutants killed (M1, M2, M3, M4b, M5, M12, M13, M14, M15). Review round 2 (BLOCKED on a -race flake of the cut-pass test, whose 10 ms deadline cut the catch-up itself): the test now converges under a 300 ms deadline and only the blocked read hits it (30/30 under -race); a cut is now decided by the pass context, so a source's own wrapped DeadlineExceeded stops the loop (red first: 18 562 passes retried as cuts); `PassTimeout` zero is pinned as the interval; the forward-progress floor (deadline above session open plus one batch) is documented. Gaps: no `Dialer` over the normal 3.0 socket and no R15 receiver started by the node; `daemoncli` sets neither `Delivery` nor the admin hook, so no daemon command runs it yet (R22/W1). Default daemon path unchanged; zq3 and d45 keep their pinned candidates ([spec](../spec/Replication-protocol.md#async-delivery-wiring-r21)).
- Task 8z4 (2026-12-17, R22, off by default, cloud container, no lab use; allowed before zq3 by Paul, Direction item 3): readiness gating and the 7r3 sim acceptance. `ReplicationConfig.Readiness` (nil by default, needs `Enabled`) attaches a `ReadinessGate` holding one `recovery.Status` per closure; `Replication.Ready` then also needs the installed closure ServingReady (`ErrNotServingReady` wraps `ErrNotReady`), which closes every inbound path, A's gated reads and `LocalGate` (the local origin's `Submit`/`HandleGrant` and reads to A). Unreported or undefined statuses are never ServingReady; `recovery.Status.Readiness` now fails closed on an undefined phase or hold (red first: an undefined hold under SERVING read ServingReady). With the gate A's READY needs no B (remote O+A continue) and `OwnerOriginReady` gates owner-origin work; the origin's memory recipient is now separate from that dependency set (a defect the new test found in the first draft). `Node.AdminReadiness` serves the admin `readiness` Read operation behind `admin.Config.Readiness` (nil by default: denied and audited as before). `Node.SetDeliveryReplicas` installs a restarted replica's lifetime on the R21 loop. Tests: `TestR22ReadinessAcceptance` (6 seeds; fresh start, O, B and A restarts through the real role wiring, a concurrent reader during O's restart), `TestR22ReplicaRestartCatchesUpWithoutGatingServing`, default-path and fail-closed unit tests, admin off-by-default/read/refusal tests; four mutants killed. Review round 1 (BLOCKED: a stale SERVING status survived the install of a new authority naming a new A incarnation, so C was admitted under the new A with no new report): any install other than the identical authority now forgets the closure's status (red first in `TestNewAuthorityForgetsServingStatus`), and the acceptance installs a new authority after A's restart. Gaps: no daemon command sets the gate, a restart driver or the hook; first-start readiness is undefined with the gate on and fails closed (W1 settles it first: the spec's initial formation, or an explicit recorded one-time initialisation with every member present and proven empty); fsservice unchanged by decision ([spec](../spec/Replication-protocol.md#readiness-gating-r22)).
- Distributed-core parts running in the real daemon: only behind the off-by-default `all_origin`, in `replication-serve` (task 435; exercised in-process over loopback, never yet on the lab): normal 3.0 socket sessions, session READY, the session carrier and the role-state constructors (A's closure over an empty RAM baseline, origins). Nothing is sequenced, published or served there (baseline-only trust, no `Planner`). The R21 delivery loop, R22 readiness gate and W1's formation, promise floor and transition observation are wired in `normalnode` but no daemon command sets them yet, so they do not count. With `all_origin` absent: **none**. All R*, RC*,
  EM* and SN* parts are spec, codec or simulation only.
