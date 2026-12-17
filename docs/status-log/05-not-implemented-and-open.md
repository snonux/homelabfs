# Status log: Not implemented / open

> **History.** Moved unchanged from the README's Current status (README.md lines 611-789 at commit `0bbb681c`, 2026-12-17, task s55); only relative links were rebased. Not kept current: see the [README](../../README.md), [Progress report](../Progress-report.md) and the [status log index](../Status-log.md).

<!-- moved text below, unchanged except rebased links -->
**Not implemented / open**

- **The distributed filesystem core**: replication, multi-origin commit
  ordering, fencing, read coherence and crash failover are specified but not
  implemented. `internal/replication` holds only the pure delivery-obligation
  derivation (`delivery`, R14), the normal-role authorizer (`authz`, R03), the
  evidence verifier (`verify`, R04), the
  sequencer (`sequencer`, R05), origin (`origin`, R06) and memory-recipient
  (`memory`, R07) state machines, and the replica receiver (`receiver`, R15); `internal/recovery` is a reserved
  package boundary; no node can serve cluster I/O yet.
- **Sequencer (A) state machine (ry4/R05, 2026-12-12, code, sim-only)**: `internal/replication/sequencer` runs one closure's serial grants (fair admission queue → plan on the committed cut → install → grant → R04-verified selection → protected result → publish → next grant) with no timer that frees a slot and NO_EFFECT only from a durable DECLINE; unit traces cover append/append offsets 0/2, chmod-before-write denial, a paused-grant hole and DECLINE→NO_EFFECT; not wired into fsservice, normalnode or the daemon.
- **Replication message schemas (ny4/R01, spec only, 2026-12-12)**: every handshake phase now has a named message. The missing requests, replies and session facts become `HFSNCTL` control bodies on transport tag 22. A makes its grant frame durable asynchronously (G-13). The codec exists since oy4/R02 (2026-12-12): `EncodeControl`/`DecodeControl` for all ten kinds with a Python-built literal vector, tag 22 and the runtime greeting in `transport/normal_codec.go`; no Endpoint, role or runtime uses them yet.
- **R12 async-delivery spec addendum (yy4, 2026-12-12, spec only)**: the stream creator owns and sends each delivery obligation, verified durable copies may forward, replicas keep `replica-v3/` copies, a `NormalFrontier` frame is the receiver checkpoint (kept out of the owed set so delivery settles, and capped at 512 frames / 8 MiB per own-stream instance so origin frames keep the rest; review rounds 1–2), and gaps, duplicates and lag vectors are defined ([addendum](../spec/Replication-protocol.md#async-delivery-obligations-r12-addendum)); R13–R16 implement it.
- **Joint node and replica-set admission spec (o05/EM18, nr3, spec only, 2026-12-13)**: [Takeover.md section](../spec/Takeover.md#joint-node-and-replica-set-admission-nr3) admits a fourth node into S with no serving rights and moves one replica per closure transition (no majority counting, no rebalancing, crash outcome per step); sims M01/F05 defined in Simulation.md; record and policy formats landed in EM20, the model in EM19 and the unwired controller with the sims in EM21.
- **Restart and readiness spec (task 3z4, R17, spec only, 2026-12-12)**: [Takeover.md addendum](../spec/Takeover.md#all-origin-restart-and-readiness-addendum-r17) decides 7r3 scope, readiness mapping, authority discovery, origin torn tails and ledger seals (revised after reviews 1–3). Implemented so far: the two 3.1 kinds `LifetimeReport`/`LifetimeSeal` (9z4/R02b), and the read-only stream inspection, torn-tail classification, sealed torn-evidence release and `HFSNEXA` exclusion-attestation codec (4z4/R18). The restart runtime (`EXCLUDING`…`SERVING`) is not implemented.
- **zq3 matrix completion**: the high-water mark is T1-T4, T6-T10, with
  T11 in its weaker host-exchange form (K04), all in one run: zq3-r40
  (2026-12-16, candidate `9cd7f951…`, [record](../lab/results/20261216-zq3-r40/README.md)).
  T7 passed for the first time there, and T6 passed all ten lock checks
  at 045's 400 s limit. What remains: T5 is deferred and needs a
  re-plan (task 645), and T11 has only its weaker basis. zq3 is not
  complete.
  History: r36 (candidate `9d4d5af8…`) set the earlier mark T1-T4, T6,
  T8-T10 (T9 as expected, T10 FENCED, T11 vacuous because the FENCED
  RESTART had already blocked m1, w25). r37 stopped at T1 on R37-1 (a
  guest `EAGAIN`). r38 showed no `eagain-exit` line, but T7 failed on its
  pod harness (R38-1 IPC join, R38-2 `sit0`; fixed by v35), and T9 came
  out `inconsistent` with T10's RESTART refused behind an ALL-scope recall
  left OPEN (R38-3; w35 added a fence). In r39 v35's fixes held, R38-3 did
  not recur under the new T9 precondition (pre-ARM `Leases` 0), T11 was
  first counted on task 035's host-exchange basis, and T7 failed on R39-1
  (the fixture's 256 KiB raw audit-delta bound, probably exceeded by the
  run's own SSH logins; [r39](../lab/results/20261216-zq3-r39/README.md#findings)),
  fixed by z35. In r40 none of R37-1, R38-3 and R39-1 recurred; w35's
  fence did not fire (`Fenced` null), so it is still not exercised.
- **x35 (2026-12-16), lease kinds in OBSERVE (R38-3)**: the view
  controller's ledger evidence keeps `Leases` and adds a token-free lease
  summary: counts by access kind (`LeaseKinds`) and at most 8 rows of
  session, kind, mode, targeted and active (`LeaseRows`, `LeasesOmitted`),
  so a Targeted DOMAIN READ observation lease can be told from PAGE/OBJECT
  leases. A daemon change: it needs the r39 candidate build. The r39 fill
  prints it before T9's ARM and after T10's quiesce
  ([run plan](../lab/zq3-run-plan.md)); `correlate.py`'s T10 refusal
  prints it too.
- **z25 (2026-12-15), guest patches, in the r38 candidate (first booted in zq3-r38)**: every silent
  guest `-EAGAIN` exit now logs a rate-limited `eagain-exit` line (PM-1),
  and two defects of that class are fixed (a recall landing mid-syscall
  failed the request's view stamp or a new inode's registration with
  `EAGAIN`; both now wait for the recall). The cause of R34-1 and R37-1 is
  still unproven ([note](../lab/R34-1-release-eagain.md#task-z25-the-kernel-line-the-exits-and-two-fixes-2026-12-15)).
  The r38 candidate below carries them; the next zq3 run needs a
  re-pinned, reviewed fill whose block grep includes `eagain-exit`
  (the zq3-r38 fill of 2026-12-16 did this and ran as zq3-r38: no
  `eagain-exit` line appeared).
- **r35 (2026-12-16, docs only)**: R37-1 is very likely, not proven, z25's
  rank 2 (the view stamp during a recall, fixed): the errno reportedly came
  about 0.07 to 0.24 s after recall `7503bb72` started, not 0.1 s after it
  ended (`last_failure.wall_ns` follows the fd cleanup), and m0's ledger
  recycles claims, so rank 3 does not fit
  ([note](../lab/R34-1-release-eagain.md#observer-analysis-2026-12-16-task-r35),
  [r37 correction](../lab/results/20261215-zq3-r37/README.md)).
- **r39 candidate `9cd7f951…` (task y35, 2026-12-16, built and admitted
  offline; first run on f3 in zq3-r39 the same day)** ([evidence](../../tools/integration/artifacts/evidence/xz3-20261216-r39/README.md)).
  Built from `1a9c605b`; only the daemon is new (`597d6ad7…`: w35's
  R38-3 fence, x35's lease summary, 435's off-by-default R11 serve path;
  two forced builds identical). The r38 kernel `04b09fb2…` (booted in
  zq3-r38) and the exporter `4be8a0b9…` are reused byte for byte after
  the kernel checks were rerun. `assemble.py`, `admit.py` and all 26
  `check_candidate.py` controls passed, and the eight short guest suites
  passed, as did `controlled_received --scenario both` (33 of 33
  scenarios, rc 0, 2,876 s). The retained9p and window pins now admit
  it, and `8a8770b9…` is superseded. zq3-r39 (2026-12-16) qualified the
  daemon on f3 (Phase 4 step 1a) and ran it.
- **r38 candidate `8a8770b9…` (task 735, 2026-12-15, built and admitted
  offline; first booted in zq3-r38 on 2026-12-16)** ([evidence](../../tools/integration/artifacts/evidence/xz3-20261215-r38/README.md)).
  It is built from `43fbbcf5`. The guest kernel was rebuilt with a25's
  pod config and z25's `eagain-exit` line (build ID `04b09fb2…`, two
  builds identical). The daemon `8c936d1e…` was rebuilt (e25, plus the
  off-by-default R10/R11 wiring it now links). The exporter `4be8a0b9…`
  is reused. `assemble.py`, `admit.py` and `check_candidate.py` passed,
  and all 26 controls refused as expected. The guest harness suites
  passed; `object-check` needed one retry after a `tree_bytes()` budget
  walk race in `linux9p/build.py`. **`controlled_received --scenario
  both` failed once**: in `et4`, the new z25 assertion `et4_test.inc:685`
  failed; 32 of the 33 scenarios passed. Task c35 showed it was the
  assertion's 1000 ms bound, which also timed the real host LOOKUP
  (about 400 ms unloaded, 1.8 s on a busy host). The assertion is now
  three named asserts, and the bound is 10 s, a third of the recall
  wait. The test file is not in the package, so the candidate stays
  `8a8770b9…`. `et4` passes after the fix, and the clean rerun of
  `--scenario both` passed on 2026-12-16 (33 of 33 scenarios, rc 0,
  2,963 s; see the evidence README). Task 845 then ran the fixed test
  once under load4 on rocky.lan (2026-12-16; a clang build from the r39
  tree's `fs/9p` and `net/9p` sources, see the evidence README): it passed
  at 827 ms against the 10 s bound (509 ms unloaded there). zq3-r38 ran it; r39
  superseded it.
- **R31-1, a host fail-closed path that ends runs**: one failed guest
  phase probe during a VIEW_ACK fences the guest admission for the rest
  of the runtime, the guest sees ERROR INVALID (-EPROTO) for every
  refused cell, and in r31 the probe's stderr was discarded, so the cause
  is unknown ([record](../lab/results/20261212-zq3-r31/README.md#r31-1-t2-failed-on-a-view_ack-the-host-answered-with-an-error)).
  Task by4 (merged) now records the probe's exit status, stderr line and
  class, retries an unstable `installed.py` double read and keeps the
  guest terminal. Task cy4 retries a probe that did not run once (SSH,
  TIMEOUT, START, UNSTABLE) within the caller's remaining deadline: inside
  a bridge `Prepare`'s 10 s bound the VIEW_ACK retries when its first
  failure left at least 5.2 s. A second failure, a refusal or any
  identity change still fences for good.
- **Legacy mode's view-family rows in the `LedgerBytes` floor: decided,
  no term (task 1x4, 2026-12-12).** No budget change (the term would cost
  52 to 60 MiB of host budget the example spec does not have). Live mode
  is the fix: its floor term bounds the rows and their seal copies, and
  the zq3 spec runs live mode (`LiveFamilies` 92). A legacy-mode
  enrollment keeps the documented risk that a low-slack ledger overflows
  `LedgerBytes` before a session reaches its 4096-family bound
  ([decision](../../internal/runtimeprep/README.md#decided-legacy-mode-no-family-term-in-the-ledgerbytes-floor-tasks-uv4-1x4)).
  1x4 also pinned that the family bound refuses before `ticketCapacity`
  and what a reopen does with a ledger above the bound (Go tests), and
  corrected the docs' "zq3-r28 held 70 family rows over a whole run": the
  source (8r4) counted 70 rows in one ledger copy after R28-1's T6 block.
  Task my4 added the live-mode twin of that order test (`LiveFamilies`
  set): a live-only reorder of `ticketCapacity` now fails a test too.
- **Guest clock** (see
  [tools/integration/linux9p/README.md](../../tools/integration/linux9p/README.md)):
  the slow guest jiffies of the periodic test kernel (zq3-r30: 68% of
  nominal under load) are fixed by the one-shot tick config (task 1y4):
  zq3-r31 measured a ratio of 1.0000 on f3.
- **View-family retirement (vv4), enabled in the zq3 spec, never run in the
  lab.** The per-session view-family cap (4096 families, 2048 lease-taking
  processes over a session's life) now holds only in *legacy mode*, an
  enrollment without the optional signed `Bounds.LiveFamilies`; the zq3
  spec on `main` signs `LiveFamilies` 92 since task tx4, and every lab run
  so far was legacy mode. In *live mode* the guest counts the families a session
  holds against L and gets a process's places back with its record, and the
  host keeps at most L + 1 rows per session and drops exited processes'
  retired families when a session needs room
  ([design](../design/vv4-family-retirement.md), with an "As built" list
  of where the code differs from it). Steps S1–S4 are merged: the rig with
  real guest processes (ox4), the signed bound with its `LedgerBytes` term
  and live ledger fields (px4), the host sweep, gates and exit read with the
  fix of the lost exit marker on the recovery path (review note N3; when
  even its fallback merge does not fit, the session stays blocked and has
  to be ended) (qx4), and the guest count with the checked precondition P-G
  (rx4). Step S5 (task sx4, docs only, reviewed) is done: the three retained-9p specs,
  `internal/viewcontrol/README.md` and the guest README describe both modes,
  and [internal/runtimeprep/README.md](../../internal/runtimeprep/README.md#view-families-legacy-and-live-mode-tasks-uv4-vv4)
  says how to choose L (92 fits the zq3 spec's `LedgerBytes` today; 93 and
  above need more; 128 costs 256 KiB of `LedgerBytes`) and what an operator
  sees and does at each bound. Step S6, repository part, is done (task tx4,
  Paul chose L = 92 on 2026-12-11): `internal/runtimeprep/testdata/zq3-spec.json`
  sets `Views.LiveFamilies` 92 at the unchanged `LedgerBytes`, and the
  bootstrap fixture is regenerated from it (its signed enrollment carries
  92; the pre-tx4 legacy enrollment is kept as
  `internal/viewcontrol/testdata/legacy-bootstrap-enrollment.json` for the
  legacy byte-identity pins). S6's lab part is open: the next candidate
  built from `main` runs live mode and needs a rebuilt guest kernel and
  host binaries; the lab candidates r30 and r31 were built from `main`
  before S3 (r31 from `bf7cfd2`), contain neither S3 nor the N3 fix, and
  stay legacy mode (their bundles were generated from the older spec). S3 and S4 also run together
  past the bound in the guest harness (task 5y4, `controlled_received
  --scenario live-bound`, test only): 20 real processes one after another
  under `LiveFamilies` 8 keep the host within 9 rows while it drops 31, and
  both sides' bounds and the refusal of a dropped family's requests are
  shown from the guest. It found that a family beyond the host's bound got
  no error reply (the host retried the cell every 10 ms; the guest blocked
  only after its 30 s deadline, taking it for a lost host). Task 6y4 made
  that refusal final for its cell, as the design says: the guest now gets
  `-EPROTO` at once and blocks; every other NoSpace stays a retried one.
  6y4 also traced the run-to-run `PERMISSION` class of that cell to a
  teardown race in the test (a retry in flight when the test closed the
  transport), harmless and gone with the retries. Task 8y4 (tests and one
  label): a cell that Close interrupts during mapped admission now records
  class `UNAVAILABLE`, not `PERMISSION`. Go tests now pin the bound's
  `NO_SPACE` class in transport.db and that a capacity NoSpace really is
  retried. Task 1x4 decided against a `LedgerBytes` reserve for legacy
  mode's family rows (the item above).
- **Downstream gates**: native FreeBSD adapter readiness, packaging and
  rollout (xz3), canary publication on k3s, distributed integration and live
  Rocky smoke tests.
