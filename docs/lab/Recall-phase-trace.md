# One recall phase, traced in the code (task e45)

> **History since 2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md).
> 9p, the custom kernel and zq3 are frozen. Start no new work from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.


Status: code reading only, 2026-12-17, cloud container (`uname -n`: `vm`).
No code, fill or lab state changed. No lab access, no evidence beyond what
is already in the repo. Base: `origin/main` at `788906f8`. Preparation for
d45.

Every cost below is an **estimate from the code**, not a measurement,
unless it cites r40's numbers from
[T5-lab-timing.md](T5-lab-timing.md) (b45 Part B).

## Short answer

- The phase interval that r40 times (phase `at_us` to the phase's first
  accepted ACK `at_us`, about 1.1 s median; the 0.58 s minimum quoted below is REOPEN's phase length, phase start to next phase start) crosses **five
  stages**: the previous ACK's reply tail, event delivery, guest kernel
  work, the ACK's trip through the host 9p exporter, and the daemon's ACK
  handling with its SSH probe.
- Part A searched the daemon and the guest patches for a 1 s pacer. It did
  not search the **host 9p exporter** (`tools/integration/lib9p/src/hfs9p.c`,
  running inside bhyve on f3). That file has two 1000 ms constants on this
  path: the VIEW_WAIT hold (`e->deadline = _now() + 1000`, line 1256) and
  the guest-order hold (`HFS9P_ORDER_HOLD_MS 1000u`, line 1444). The first
  is harmless by design. The second can add up to 1 s to one ACK and is not
  recorded anywhere.
- The exporter also serializes **every guest 9p packet on one mutex**
  (`pthread_mutex_trylock(&h->mutex)`, line 3107). Its wait worker holds
  that mutex while it reposts a native VIEW_POLL, which includes an
  exporter snapshot write with two fsyncs and the synchronous FUSE write
  into the daemon (one more bbolt commit). A guest SEND or FETCH that meets
  the held mutex gets CAPACITY or AGAIN and sleeps 10-12 ms.
- Ranked for the unattributed ~0.7 s: (1) a probe slower inside a recall
  than OBSERVE's 0.36 s, or two probes in one Prepare; (2) the durability
  and verification work per native cell (about 6 bbolt commits per cell in
  the transport, 2 controller saves per ACK, 4-5 full ledger encodes and
  3 decodes per ACK cell); (3) the previous ACK's reply tail, which gates
  the guest's single event worker; (4) event delivery through the VIEW_WAIT
  repost loop (67 ms cadence); (5) exporter mutex contention; (6) the
  1000 ms guest-order hold, a tail candidate; (7) the STOPPED quiesce wait
  in the guest (RECALL phase only). Details and fields are in the table.
- **c45's fields cover candidate 1 and half of 4.** Missing and important:
  **the per-ACK and per-advance save durations** (b45 asked for them, and
  they are the T5 cost c45 itself changes); **the ACK reply publish and
  read-out times** (stage A, invisible today); **probes per Prepare and the
  `refreshMu` wait**; **WouldBlock retries per ACK cell**; and the
  definition of "bridge receive time" (transport accept or worker start).
  The exporter and the guest kernel have no timestamps at all, and c45
  (daemon code) cannot add them. A daemon-side proxy is listed for each.

## Scope and sources

The phase is one DOMAIN recall phase on the retained-9p path in zq3
(minor-4 mapped protocol, one Rocky guest, one `Admission` with two domains
m0 and m1, m0 the participant). Its interval starts when the controller
advances the recall and ends when the phase's ACK is accepted. The code
read:

| Layer | Files |
|---|---|
| Guest kernel | `tools/integration/linux9p/patches/0001`-`0005` (mostly 0003 transport, 0004 view worker, 0005 provider) |
| Host 9p exporter (C, in bhyve's lib9p on f3) | `tools/integration/lib9p/src/hfs9p.c`, `hfs9p_ledger.c`, `hfs9p_supervisor.c` |
| Daemon transport | `internal/guestbridge/endpoint.go`, `worker.go`, `service_execute.go`, `mapping.go`, `transport_ledger.go` |
| Daemon probe and Facts | `internal/controlledruntime/producer.go`, `guest_observer.go`, `probe_retry.go`, `probe/installed.py`, `facts.go`, `native.go` |
| View controller | `internal/viewcontrol/recall.go`, `ack_reply.go`, `receipt_source.go`, `facts_sources.go`, `controller.go`, `recall_history.go` |
| Service | `internal/fsservice/controlled.go`, `controlled_source_proof.go`, `journal_index.go` |

c45's branch was not on the remote when this was written (`git ls-remote`
shows no `c45` or retained-cut branch). The comparison uses the field list
in the task text. Decision taken under the standing default: compare
against that list and flag gaps, rather than wait.

## The path, step by step

Notation: **[n/phase]** is how often a step runs in one phase of a DOMAIN
recall, at r40's ~1.1 s per phase.

### Stage A: the previous ACK's reply (gates the guest)

The phase starts inside the previous ACK's handling: `acknowledge`
(`ack_reply.go:81`) saves the ACK, then `progress` advances, issues the
next event, saves again and takes the new phase's `at_us`
(`recall.go:538`). The previous ACK's reply is not sent yet. Before the
guest can start the new phase:

1. `respond` → `finishMapped` (`service_execute.go:221, 265`):
   `finishMappingBase` protects the response base (one transport bbolt
   commit, `mapping.go:335`), then `ProduceMapped` → `produce` →
   `ReceiptEvidence` (`receipt_source.go:23`): a third `CheckRequest`, a
   `TryLock` on the controller (WouldBlock sends the whole cell back to the
   retry ring: 10 ms tick, then **the whole `Execute` again**, Prepare
   included), one full ledger encode (`rawState`), `VerifyRetainedSources`
   (one more full decode plus, per retained source, a SHA-256 of its state,
   a `Stat` and a journal index lookup), and one Ed25519 signature. [1]
2. `publishResponse` (`worker.go:173`): one transport commit. [1]
3. The guest's events worker is blocked in `hfs_mmap_ack` (0004 ~5916).
   Its FETCH loop sleeps `usleep_range(10000, 12000)` per AGAIN
   (0003 ~1625). Each FETCH takes the exporter mutex, `pread`s the FUSE
   result file, and the daemon's `Transport.Read` marks the bytes read with
   one more transport commit per newly read range (`coverLocked`,
   `endpoint.go:774`). The exporter reads header and body separately. [1-3]
4. The guest verifies the Ed25519 receipt (Monocypher, 0005 ~1210). [1]

The guest's events queue is single-worker (0004 ~6485). **The next event
is not processed until this reply is in**, however early it was delivered.

### Stage B: event delivery (in parallel with A)

1. Right after the previous EVENT, the guest's poll worker sent a new
   VIEW_WAIT with `after_sequence` of that event (0004 ~6317; the guest op
   is VIEW_WAIT, not VIEW_POLL).
2. The exporter turns one guest VIEW_WAIT into up to 16 native VIEW_POLL
   cells: one now, then a repost each time the previous one answered EMPTY
   and at least 67 ms passed (`e->next_poll = now + 67`, line 3273), until
   1000 ms after the VIEW_WAIT arrived (line 1256). Its wait worker wakes
   every 4 ms (line 3293) and runs `_wait_step` **while holding the
   exporter mutex**. Each repost is `_forward`: an exporter snapshot
   (`_protect_snapshot`, line 1572 → `hfs9p_ledger_protect`: it reads the
   previous ledger back, writes the whole snapshot to a new file, fsyncs
   it, renames it, fsyncs the directory) and a synchronous FUSE `pwrite`
   into the daemon. [m0 and m1 each poll: about 10-14 native polls per
   domain per phase, so 20-28 per phase]
3. Each native VIEW_POLL in the daemon: `Transport.Write` → `commitWrite`
   (1 commit, `endpoint.go:399`), queue on the shared **control** lane,
   `beginJob` (1 commit, `worker.go:161`), `admitMapping` (1 commit,
   `mapping.go:300`), `Prepare` → `refreshIfOlder(5 s)` (a probe
   only if the observation is older than 5 s; during a recall the ACK
   probes keep it fresh), `Execution.Check`, `CheckRequest`, `Exchange`
   (`CheckRequest` again, `TryLock`, `poll` → `pollProgress`, which can
   also advance the recall), then Stage A's receipt and publish steps (2
   commits, 1 encode, 1 decode, 1 signature) and the exporter's read-out
   (1-2 commits). So **about 6 transport commits per native cell**, plus
   the exporter snapshot. [20-28 cells per phase]
4. The repost after the event was issued returns EVENT. The exporter
   finalizes the VIEW_WAIT; the guest's next FETCH (10-12 ms loop) gets it
   and queues the event worker. [1]

Delivery is roughly the wait to the next repost (0-67 ms plus the 4 ms
worker tick) plus one native poll's latency plus one guest FETCH step. A
VIEW_WAIT that reaches its 1000 ms deadline returns EMPTY; the guest waits
10 ms (`msecs_to_jiffies(10)`, 0004 ~6359) and sends a new one. That costs
one more cell, not a second.

### Stage C: guest kernel work

All on the single events worker (`hfs_mmap_process`, 0004 ~6081), after
`hfs_mmap_event_check` (hash and mutex, 0005 ~1283):

- RECALL → STOPPED: `hfs_view_stop` (0004 ~1741) blocks in
  `wait_event(view->wait, !view->active)` **with no timeout** until
  in-flight view users leave, then unmaps, checks cached pages, freezes
  dirty entries and seals the manifest.
- INSTALL_DRAIN / INSTALL_FINAL: `hfs_mmap_install` (0004 ~5613), target
  check, `invalidate_inode_pages2` per mapped inode.
- DRAINED: no host event. The drained worker sends it after INSTALLED_DRAIN
  is accepted and retries every 10 ms while drains are open (0004 ~6184).
- REOPEN: flips the view to LIVE and wakes waiters (0004 ~1941).

No `msleep`, `synchronize_rcu` or writeback wait. No `pr_info` or
timestamp on any normal path: **a normal phase leaves nothing in dmesg**.

### Stage D: the ACK's trip to the daemon

1. `hfs_mmap_ack` sends VIEW_ACK on the shared control tag 65533 (EBUSY
   while another control exchange holds it: 10-12 ms per retry).
2. The exporter SEND (line 3107): `trylock` on the endpoint mutex; on
   contention the guest gets CAPACITY and sleeps 10-12 ms (0003 ~1591).
3. `_forward_candidate` → `_guest_order` (line 1497): if a lower guest cell
   of the same session was never seen or is still incomplete, the ACK
   **waits up to `HFS9P_ORDER_HOLD_MS` (1000 ms)**, retried by its own
   FETCHes and the wait worker.
4. `_forward_protect`: one exporter snapshot (two fsyncs) and the FUSE
   `pwrite`; in the daemon `commitWrite` (1 commit), then the job goes to
   the VIEW_ACK lane. [1 each]

### Stage E: the daemon's ACK handling (until `at_us`)

1. VIEW_ACK lane worker (`worker.go:93`, single worker), `beginJob`
   (1 commit), `admitMapping` (1 commit).
2. `Authenticate`; `Prepare` (`producer.go:93`) loops over the admissions
   (one in zq3). For a VIEW_ACK whose bytes the observation does not hold
   yet (the usual first send) it calls `a.Refresh` (`producer.go:127-130`).
   `refreshSince` takes `refreshMu` (`guest_observer.go:237`): **if a poll's
   probe is in flight, the ACK waits for it and then runs its own**, because
   that probe started before the ACK's `notBefore`. The probe is a fresh
   SSH session per call: hash the pinned `ssh` binary, stage known-hosts and
   key files in `/tmp`, connect (`ConnectTimeout=5`), run `python3 -I` on
   the guest, which reads sysfs up to three times with 50 ms pauses when
   `admission_v1` changes between reads (`installed.py:79-81`). A failed
   probe pauses 200 ms and runs once more (`probe_retry.go`, r40:
   `probe_retries` 0). [1 probe per phase; an ALL recall's second ACK
   usually reuses]
3. `Execution.Check`, `CheckRequest` (`service_execute.go:101`), then
   `Exchange` (`recall.go:38`): `CheckRequest` again, `TryLock` (contention
   with the 20-28 polls → WouldBlock → retry ring, 10 ms, whole `Execute`
   again; the retry reuses the observation), `acknowledge`:
   `fenceBeforeACK`, `c.ack` (one full encode `rawState`, then
   `CheckPhysical`: `Authorize`, a full decode in `Facts.ledger`,
   `CheckEnrollment`, `VerifyRetainedSources` with a second full decode,
   `checkACK`), `c.save()` (one more full encode, one controller bbolt
   commit), `recordAck` → **ACK `at_us`**. `check_us` covers only `c.ack`.
4. After `at_us`: `progress` (advance, `events` with a service-queue
   capture, one more encode and commit, next phase `at_us`), then Stage A of
   the next phase.

### Counts per phase (DOMAIN recall, about 1.1 s)

| Item | Per phase | Where |
|---|---|---|
| SSH probes | 1 (2 if queued behind a poll's probe) | `Prepare` → `Refresh` |
| Native VIEW_POLL cells | 20-28 (both domains) | exporter repost loop |
| Guest VIEW_WAIT exchanges | 1-2 per domain | 0004 poll worker |
| ACK cells | 1 (+ WouldBlock re-executions) | VIEW_ACK lane |
| Exporter snapshots (write + 2 fsync + rename) | 1 per native cell, so about 21-29 | `_forward_protect` |
| Transport bbolt commits | about 6 per native cell, so about 130-180 | write, mapping, begin, base, response, read-out |
| Controller saves (full ledger encode + commit) | 2 (ACK + advance) | `acknowledge`, `progress` |
| Full ledger encodes / decodes, ACK cell | 4-5 / 3 | `rawState` ×3-4, `save`; `Facts.ledger`, `VerifyRetainedSources` ×2 |
| Full ledger encode + decode, poll cell | 1 / 1 each, so 20-28 each | `ReceiptEvidence` |
| `CheckRequest` (with `CheckEnrollment`) | 3 per cell | bridge, `Exchange`, receipt |
| Ed25519 signatures (host) / verifications (guest) | 1 per cell / 1 per guest reply | `produce`; 0005 |
| Guest FETCH steps of 10-12 ms | about 1 per 11 ms of each wait | 0003 `hfs_transport` |

## Ranked candidates for the unattributed ~0.7 s

Ranked by expected share of the median phase at r40's ledger size. The
ranges are code estimates. "c45" says whether a field in c45's list
proves or excludes it.

| # | Candidate | Expected cost per phase | Evidence | Field that proves or excludes it | c45 |
|---|---|---|---|---|---|
| 1 | **Probe slower inside a recall than OBSERVE's**, or two probes in one Prepare (queued on `refreshMu` behind a poll's probe), or unstable re-reads (+50-100 ms) | 0-0.7 s on top of the ≤0.36 s b45 already counts; the main source of variance | Fresh SSH session per probe; guest busy with the T workload; `refreshMu` serializes probes; phase minima 0.58 s leave room for a probe ≤0.5 s | Probe start and duration per accepted ACK; **probes per Prepare (0, 1, 2)**; wait for `refreshMu`; python probe attempts | Probe start/duration and probe-or-reuse: yes. Prepare minus probe gives the queue wait only if one probe ran. **Missing: probe count per Prepare, python attempt count** |
| 2 | **Durability and verification work per native cell** in the daemon: about 6 transport commits, 3 `CheckRequest`, encode/decode, signature; for the ACK cell also 2 controller saves | 0.05-0.25 s on the ACK cell plus the same per delivery poll | r40: a second domain's ACK followed the first by 48-71 ms (CALL_CONFLICT recall; 54-208 ms in T2's ALL recall), which bounds one ACK cell without a probe; advance save 4 ms median; the ACK cell is the same work plus the probe | Bridge receive time vs `at_us` minus Prepare; **per-ACK `c.save()` duration; per-advance save duration**; transport commit count and total per cell | Receive time and Prepare: yes. **Missing: both save durations** (b45 asked for them; they are what c45 changes for T5) |
| 3 | **Previous ACK's reply tail** (Stage A): receipt, base and response commits, guest FETCH steps, guest receipt check, and any WouldBlock re-execution | 0.02-0.1 s typical, more per WouldBlock retry | The guest's single events worker waits for it; the phase clock already runs | **ACK response publish time** (`publishResponse`) **and read-out time** (last byte covered in `Transport.Read`) per accepted ACK | **Missing** |
| 4 | **Event delivery** through the VIEW_WAIT repost loop | 0.04-0.15 s | Repost cadence ≥67 ms + 4 ms tick + one native poll latency + one 10-12 ms FETCH step | Guest poll pickup, defined as the time the native VIEW_POLL that returned EVENT was answered **and** the time the exporter read it out; poll index of that cell | Pickup: yes. **Define it; add read-out time and poll index** |
| 5 | **Exporter mutex contention**: the wait worker holds the endpoint mutex across two domains' reposts (snapshot fsyncs plus FUSE write with a daemon commit); guest SEND gets CAPACITY, FETCH gets AGAIN, 10-12 ms each | 0.01-0.2 s, depends on f3's fsync cost, unmeasured | `trylock` at line 3107; `_wait_worker_cb` holds it in `_wait_step`; 20-28 reposts per phase | Exporter: none. Daemon proxy: per-cell first-chunk `Transport.Write` arrival time and FUSE write duration (shows the exporter's forward rate and hold) | **Missing**; c45 cannot add exporter timing |
| 6 | **Guest-order hold** (`HFS9P_ORDER_HOLD_MS` 1000 ms) on the ACK cell | 0 or up to 1 s; a tail candidate, not the median (phase minima 0.58-0.82 s show it does not fire every phase) | Fires when a lower guest cell of the session is missing or incomplete | Daemon proxy: the mapping's guest cell number and the first-chunk arrival time of each native cell; a gap closed late shows the hold. Exporter-side hold count is the direct field | **Missing** |
| 7 | **STOPPED quiesce wait** in the guest (`wait_event` with no timeout for in-flight view users) | RECALL phase only, 0 to several s | r40: STOPPED median 1.35 s vs 1.07-1.09 s for the other ACKs; RECALL max 4.05 s | Guest ktime around `hfs_view_stop` | **Missing**; a guest change. Daemon proxy: none |
| 8 | Controller `TryLock` contention: the ACK's `Exchange` or receipt meets a poll holding `c.mu` | 0-0.05 s | 20-28 polls per phase hold `c.mu` for `poll` and receipt work | **WouldBlock retries per ACK cell** (the transport retry ring), separate from BLOCKED | **Missing** (BLOCKED count exists, WouldBlock not) |
| 9 | Guest kernel install, drain-install and reopen work | Milliseconds | REOPEN is a flag flip and takes the same ~1.08 s as INSTALLED_FINAL, so the phase time is not guest work | Guest ktime around `hfs_mmap_process` | Missing; low priority |
| 10 | Phase advance (event build, service-queue capture, advance save) | Excluded at r40 size: 1.6-31.9 ms per transition, `issue_us` ≤29 ms | b45 Part B | Advance save duration (T5 size) | **Missing** (same as #2) |
| 11 | BLOCKED resends (ErrNotObserved, 10 ms each) | Excluded at r40: `blocked` 0 on every DOMAIN ACK | Probe sees the ACK the kernel published before sending | `blocked`, `blocked_us` (exist) | Exists |
| 12 | Probe failure retry (200 ms pause + second probe) | Excluded at r40: `probe_retries` 0 | OBSERVE replies | `probe_retries` (exists) | Exists |
| 13 | Journal index overflow (more than 65536 frames → `VerifyRetainedSources` streams the whole journal on every cell) | Excluded unless the journal passes 65536 frames | `journal_index.go:62, 95` | Journal frame count in OBSERVE | Missing; low priority |

Rough sum at typical values: probe 0.3 + ACK cell 0.05 + reply tail or
delivery 0.1 + ACK trip 0.03 + guest 0.01 is about 0.5 s, against a
median of 1.1 s and a minimum phase length of 0.58 s. **The remaining
about 0.5 s of the non-STOPPED median can come from candidate 1,
candidate 5 and the upper ends of 2-4; candidates 6 and 7 can explain only
tails and the STOPPED phase.**
The fields above separate them.

## Comparison with c45's fields

| c45 field (from the task text) | What it splits | Gap |
|---|---|---|
| Per accepted ACK: bridge receive time | Stages A-D from E | Say whether it is the transport accept (`acceptCell`) or the worker start (`beginJob`). Both are wanted: the lane queue and one commit sit between them |
| Per accepted ACK: Prepare duration | Probe and its queue from the rest of E | Fine for one probe |
| Per accepted ACK: probe or reuse, probe start and duration | Candidate 1 | Add the probe count per Prepare (two probes are possible) |
| Per phase: guest poll pickup | Stage B from C + D | Define it (answer time and read-out time); add the poll index |
| OBSERVE: probe count and total | Probe share over a run, including polls' probes | None |

**Missing fields, by importance for d45:**

1. **Per-ACK `c.save()` duration and per-advance save duration.** b45 asked
   for both. At T5's ledger size (13 MB mean, up to 28 MB per save, Part A) the saves are
   the expected main cost, and c45 is the change that should shrink them.
   Without them, d45 cannot show c45 worked. Cheap: two `time.Since` calls
   in code c45 already touches.
2. **ACK reply publish time and read-out time** (Stage A). Today nothing
   shows when the guest could start the next phase.
3. **Probes per Prepare and the `refreshMu` wait.**
4. **WouldBlock retries per ACK cell.**
5. **Per native cell: first-chunk arrival, guest cell number, FUSE write
   duration.** The only daemon-side view of the exporter (candidates 5
   and 6).
6. **Guest ktime** around event receipt, `hfs_view_stop` and the ACK send
   (candidate 7). A kernel change, not c45's; it needs its own task.

With 1-5 in place, a phase splits into: reply tail (A), delivery to
pickup (B), pickup read-out to ACK first chunk (C + D, guest plus
exporter, still joint), ACK accept to Prepare start (lane), Prepare
(probe), check, save. Only C and D stay joint; 5 narrows D.

## Decisions taken (standing default)

- c45's branch was not pushed: compared with the field list in the task
  text.
- Read-only: no code or fill changed. The missing fields are proposals for
  c45 (or a follow-up), not made here.
- The session allows only branch `claude/recall-phase-trace-vsyfu0`, so
  this note is on that branch, not `e45-recall-phase-trace`.
