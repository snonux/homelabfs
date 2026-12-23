# T5 speed profile, Part A (task b45)

> **History since 2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md).
> 9p, the custom kernel and zq3 are frozen. Start no new work from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.


Status: measured 2026-12-16 in a cloud container (`uname -n`: `vm`, 4 CPUs,
15 GiB, root on ext4 mounted `nobarrier`). **Every time in this note is a
cloud-container rig time, not a lab time.** No product code changed, no
fill changed, no lab access. Part B (r40's lab timings) is a separate
note, now on main (`docs/lab/T5-lab-timing.md`).

## Short answer

- **The cost per page follows the payload, not the page count.** At the
  same 16 pages, a 4 MiB canary cost **980 ms per page** and a 64 KiB one
  **115 ms**. At a fixed 4 MiB, 16, 64 and 256 pages cost 980, 1015 and
  1033 ms per page.
- **Each page costs about 11 controller saves, and every save rewrites the
  whole ledger value.** With the 4 MiB canary that value averages
  **13.2 MB per save** (max 28.4 MB, min 5.7 KB). bbolt allocates about the
  same number of bytes per save (13.3 MB), so the whole value goes to disk
  each time. That is about **143 MB written and fdatasync'd per page**.
- **The guess is half right.** Every save does rewrite the whole ledger.
  But the ledger is not always about 29 MB. That is its peak, with up to 5
  retained source cuts of 4 MiB (about 5.6 MB each as JSON base64). The
  cuts are held only during a batch's recall. Between batches the ledger is
  5.7 KB. So the mean is 13.2 MB.
- **The rig is CPU-bound, not fsync-bound.** Process CPU is 1.34 times wall
  time. Encoding the ledger in `save` alone costs 31.5 ms per save, **34% of
  wall time**. bbolt's write plus fdatasync costs 8.2 ms per save (9%),
  and fdatasync is only about 5.5 ms of that (6%). This disk is ext4
  `nobarrier`, so a lab disk's fsync will cost more. GC from these
  allocations takes about 21% of CPU.
- **Per recall phase (issue to reply), the rig's host time is 267 ms per
  VIEW_ACK with 4 MiB, and 15.5 ms with 64 KiB.** Each VIEW_ACK saves twice.
  A recall's five ACKs cost 1.33 s of host time with 4 MiB and 77 ms with
  64 KiB.
- **No fixed delay of about 1 s paces recall phases** in the view
  controller, the bridge, the providers or the guest kernel patches (search
  results below). The one 1000 ms constant in the guest,
  `HFS_RETIRE_KICK_MS`, limits unforced VIEW_RETIRE kicks, not phases.
- **Cause found in the save path, so a fix is possible.** Keep the source
  cuts out of the ledger value that each save rewrites (see "Proposed fix").
  This is a product change. It needs its own task (c45) and a new
  candidate. It does not make T5 fit 240 s by itself: Part B's lab recalls
  alone come to about 900 s for 256 rounds. So T5 needs the fix **and** a
  deadline (or fewer recalls).

## What the rig does and does not run

The rig is 945's `TestT5ScaleDirtyDrainRetirement`: the real view
controller, bridges, providers and controlled-view service, all in one
process, with the guest kernel modelled. It **does not** run:

- the guest kernel (page faults, writeback, VIEW_WAIT polling), 9p or the
  bridge transport, or any guest VM. The rig's guest answers each event at
  once, so the rig's "issue to ack" time is **host handling time only**;
- the SSH admission probe (`controlledruntime` `producer.go`, `refreshFor`
  then `a.Refresh` for a VIEW_ACK whose bytes are not yet observed,
  zq3-r8 R8-1). The orchestrator's note names it as a candidate for the
  lab's about 1 s per phase. Part B checks it from r40's evidence. This
  note does not try to reproduce it;
- the real daemon's `controlledruntime.Facts`. The rig uses the test's
  `primitiveFacts`. The real `Facts.CheckPhysical` (called with the full
  ledger on every VIEW_ACK, every VIEW_RETIRE and each observation release) decodes the
  whole ledger once more (`Facts.ledger`) and, through
  `VerifyRetainedSources`, decodes it again and checks every retained
  source against the service. So the lab pays **more** per-ledger-byte work
  per phase than this rig, not less;
- a lab disk (f3's ZFS) and its fsync cost, separate processes, or
  `guest.py`'s 240 s request deadline.

So the rig's save-path cost is a **separate cause that adds to** whatever
the lab's probe and guest round trips cost. It does not replace them.

## Method

New test-only code. No product file changed.

- `internal/viewcontrol/t5_profile_test.go`: `TestT5SpeedProfile`, opt-in
  with `HFS_T5_PROFILE=1`, which skips by default. It reuses 945's
  workload (`newT5Scale`, `round`, `readBack`) and adds:
  - **save count**: through the existing `state-protected` failpoint,
    which `Controller.save` reaches only after its bbolt update committed;
  - **bytes per save**: the committed `state` value's length, read back
    from bbolt inside that failpoint (no extra encode);
  - **bbolt TxStats deltas**: pages allocated, write calls, and
    `WriteTime` (pwrite of the dirty pages plus both fdatasyncs per
    commit);
  - **encode sample**: on every 16th save, a timed `rawState()` of the
    same state. Its time is subtracted from the reported wall time;
  - **per-op host time**: every rig request from issue to reply, keyed by
    op (VIEW_ACK by phase, CALL by opcode), with the saves it caused;
  - **process CPU** (getrusage user+sys) and `/proc/self/io` wchar;
  - knobs: `HFS_T5_PAGES`, `HFS_T5_PAYLOAD` (the ftruncate size) and
    `HFS_T5_NOSYNC=1`. The last sets bbolt `NoSync` **in this test only**,
    to separate fsync time. It is a measuring knob, not a proposed setting.
- `internal/viewcontrol/controller_test.go`: the rig gets an optional
  `observeExecute` hook, which is nil in every other test.
- pprof CPU and block profiles of 945's unchanged test at 64 pages
  (`-test.cpuprofile`, `-test.blockprofile`).

Each run used `ulimit -v 12000000` and `timeout 1500`, one at a time on an
otherwise idle container. Example:
`HFS_T5_PROFILE=1 HFS_T5_PAGES=16 HFS_T5_PAYLOAD=65536 go test -run 'TestT5SpeedProfile$' -count=1 -v ./internal/viewcontrol/`.

## Results (cloud container, not lab times)

| Run | Pages | Payload | ms per page | Saves per page | Mean bytes per save (max) | Encode ms per save | bbolt write+fdatasync ms per save | Host ms per VIEW_ACK | Host ms per recall (5 ACKs) | CPU / wall |
|---|---|---|---|---|---|---|---|---|---|---|
| a64 | 64 | 4 MiB | 1014.8 | 10.86 | 13,186,336 (28,388,743) | 31.5 | 8.2 | 266.7 | 1333.6 | 1.34 |
| a64ns (NoSync) | 64 | 4 MiB | 855.9 | 10.86 | 13,186,335 (28,388,751) | 23.6 | 2.7 | 215.7 | 1078.6 | 1.36 |
| b16 | 16 | 4 MiB | 980.5 | 11.00 | 13,079,120 (28,345,026) | 17.5 | 8.2 | 219.0 | 1095.0 | 1.30 |
| c16 | 16 | 64 KiB | 114.8 | 11.00 | 442,571 (819,878) | 1.1 | 0.5 | 15.5 | 77.4 | 1.41 |
| d64 | 64 | 256 KiB | 176.4 | 10.86 | 1,063,582 (2,174,342) | 2.3 | 1.0 | 28.3 | 141.6 | 1.44 |
| f256 | 256 | 1 MiB | 381.0 | 10.82 | 3,535,610 (7,592,494) | 8.4 | 2.4 | 73.0 | 364.9 | 1.38 |
| e256 | 256 | 4 MiB | 1032.9 | 10.82 | 13,251,692 (28,564,027) | 34.8 | 8.3 | 262.5 | 1312.3 | 1.34 |

bbolt pages allocated per save were within 1% of the mean value size in
every run (for example 13,281,766 B in a64), with 4 write calls per save.
Process wchar matched the saved bytes: 9,285 MB written for 9,165 MB saved
in a64.

### Saves per page

There are 10.8-11.0 saves per page in every run, independent of payload and
page count. Per batch of 4 pages, the counts are (a64, per op):

| Op | Count (64 pages) | Saves per op | Host ms per op |
|---|---|---|---|
| CALL DRAIN_WRITE | 64 | 1 | 250.0 |
| VIEW_RELEASE | 64 | 1.25 | 118.0 |
| DIRTY_FREEZE | 64 | 2 | 82.4 |
| DIRTY_RESERVE | 64 | 2 | 46.2 |
| VIEW_ACQUIRE | 64 | 1 | 65.3 |
| VIEW_ACK STOPPED | 16 | 2 | 69.4 |
| VIEW_ACK INSTALLED_DRAIN | 16 | 2 | 373.5 |
| VIEW_ACK DRAINED | 16 | 2 | 300.2 |
| VIEW_ACK INSTALLED_FINAL | 16 | 2 | 293.7 |
| VIEW_ACK REOPENED | 16 | 2 | 296.9 |
| VIEW_POLL | 16 | 1 | 204.7 |
| VIEW_QUERY | 16 | 1 | 162.9 |
| VIEW_RETIRE | 32 | 1 | 47.2 |

The per-op host times add up to the run's wall time. DRAIN_WRITE is the most
expensive op although it saves only once. Each DRAIN_WRITE reads the
persisted ledger back from bbolt and JSON-decodes all of it in
`ValidateDrain` and `CheckFrozenBinding` (`recall.go:187-227`). Each decode
costs as much as the stored ledger, 4 MiB cuts included.

### Payload versus ledger

Time per page grows with the mean ledger bytes per save, not with pages. A
straight line through the four payload sizes gives about **85 ms per page
fixed plus about 70 ms per page per MB of mean ledger**. That is a rough
fit for these runs only. 945's 1.33 s per page at 1024 pages is above the
1.03 s measured here at 256 pages. This note did not repeat the 23-minute
1024-page run, so that difference is not explained (receipts add only 137 B
per DRAIN_WRITE, so the catalog cannot explain it).

### fsync against CPU

- Process CPU is 1.30-1.44 times wall time in every run. The rig is
  CPU-bound.
- a64 against a64ns: bbolt `WriteTime` 5.70 s against 1.85 s, so
  fdatasync is about **3.85 s, 5.5 ms per save, 6% of wall time**. Wall
  time drops 16% without sync. Part of that drop is noise between runs and
  less GC pressure, not fsync alone.
- This disk is ext4 with `nobarrier`, so its fsync is cheaper than a real
  barrier. **On a lab disk fsync will cost more.** 143 MB of synced writes
  per page means about 147 GB for 1024 pages. At an assumed 500 MB/s, that
  write alone is about 290 s. This is arithmetic, not a measurement. It
  would still not fit 240 s, whatever the CPU cost.

### CPU profile (945's unchanged test, 64 pages: 75.2 s CPU in 61.2 s)

| Where | CPU | Share |
|---|---|---|
| `Controller.save` (encode plus bbolt Update) | 26.7 s | 35% |
| of which the bbolt `Update`/commit | 7.2 s | 10% |
| GC background marking | 16.0 s | 21% |
| SHA-256 | 9.0 s | 12% |
| of which `viewcontrol.hash` of source state (`target`, `sourceKey`) | 3.5 s | 5% |
| of which `storage.(*Store).hashPayload` (`Export`) | 2.8 s | 4% |
| `json.Unmarshal` (61% `ValidateDrain`, 26% `CheckFrozenBinding`) | 6.75 s | 9% |
| the test's own `recycleRun.observe` encode | 0.9 s | 1% |

`runtime.memmove` (17%) and `memclrNoHeapPointers` (17%) are the flat-time
leaders: buffer growth for the encode and fresh multi-MB allocations. The
block profile shows only channel waits (the service's run loop). It shows no
lock contention or blocking I/O.

## Timer and poll search (orchestrator request)

Search: `time.Sleep`, tickers, timers, `time.After`, and constant
durations in the non-test Go of `viewcontrol`, `guestbridge`,
`controlledvalidation`, `fsservice` and `controlledruntime`. Also
`msleep`, `usleep_range`, `*_timeout`, delayed work and `HZ` in
`tools/integration/linux9p/patches/*.patch`. This was a grep. Not every line
of the guest patches was read.

- **viewcontrol, fsservice, controlledvalidation:** no sleep, ticker or
  poll interval on the request path. The only constants are bolt open
  timeouts (100 ms) and `BlockedACKBound` (30 s).
- **guestbridge:** `retryTick` 10 ms (`worker.go`).
- **controlledruntime (real daemon, not in the rig):** `admissionReuse` 5 s
  and a 10 s `Prepare` bound (`producer.go`). `probeRetryPause` 200 ms,
  `probeRetryMinimum` 5 s and `phaseProbeTimeout` 10 s
  (`probe_retry.go`). Admission staleness is 15 s (`guest_observer.go`).
  Bootstrap and session tickers are 10-25 ms. The 200 ms retry pause and the
  SSH probe are the only per-request delays found. Neither is 1 s.
- **guest patches:** an EMPTY VIEW_WAIT re-polls after 10 ms, a busy
  refusal retries every 10 ms (`HFS_POLL_BUSY_RETRY_MS`), event and
  drained work is re-queued at 10 ms, and reply waits loop with
  `usleep_range(10000, 12000)`. `HFS_RETIRE_KICK_MS` 1000 ms limits only
  **unforced** VIEW_RETIRE kicks while a retirement pass is blocked. A
  recall's REOPENED kick is forced and not limited. `HFS_PRESSURE_HOLD_MS`
  5000, `HFS_RETIRE_BUSY_SLICE_MS` 200 and `HFS_BLOCKED_BACKOFF_MIN_MS` 50
  belong to pressure and retirement, not recall phases. The 30 s values are
  deadlines, not paces.

**No fixed delay of about 1 s per recall phase was found.** If the lab's
about 1 s per phase is mostly a wait for the guest's ACK, the candidates are
those the rig does not run: the SSH probe per first-send VIEW_ACK, the 9p
round trips, and the real `Facts` ledger checks. The host's own save and
decode cost per ACK, 0.27 s at 4 MiB in this rig, adds to them. It counts
inside "waiting for the ack" when the ACK's reply waits for the host's two
saves. How large it is on the lab's T1-T4 depends on how many retained cuts
and payload bytes their ledgers held. Part B can check that against r40's
ledger sizes if they were recorded.

## Proposed fix (not implemented; a later task with a new candidate)

**Keep the retained source cuts out of the ledger value that each save
rewrites.**

1. Store each retained cut once, under its own key in a second bbolt
   bucket, keyed by its existing `sourceKey`
   (`digest(Through) + hash(State)`). Write it **in the same bbolt
   transaction** as the save that first retains it (`remember`). Delete it
   in the same transaction as the save that prunes it (`pruneSources`,
   `dropUnpinnedSources`). The ledger JSON keeps only the keys, and the
   metadata it already compares (`Journal`, `Through`, `Visibility`,
   `Applied`).
2. Then a save rewrites kilobytes, not 0.4-28 MB. The `ValidateDrain`,
   `CheckFrozenBinding` and `CheckEarmarkClosure` decodes get as cheap,
   because they decode the ledger value only. Real `Facts.ledger` and
   `VerifyRetainedSources` would read the cuts by key.
3. Smaller, optional: cache each cut's `hash(State)` when it is retained
   (`observe` already caches the observable digest), so that `target` and
   `sourceKey` stop re-hashing 4 MiB per op.

Expected effect, from the payload fit above (an estimate, not a
measurement): about 85-115 ms per page in this rig instead of about
1015 ms, close to the 64 KiB run. The disk writes per page fall from about
143 MB to about 11 small commits.

**Durability:**

- Nothing is weaker, **provided the restart binding below also covers the
  cuts**. bbolt commits one transaction atomically, with fdatasync of the
  data pages and then of the meta page. The cut and the ledger that names
  it commit together, and a prune deletes both together. No crash point can
  leave a ledger that names a missing cut, or keep a cut that no ledger
  names.
- **The restart handoff must bind the cuts too.** `Controller.Restart`
  (`viewcontrol/restart.go:46-48`) compares `rawState()` byte for byte with
  the stored `state` value. It sets `Restart.digest = hash(raw)` (`:54`),
  and `CheckCut` (`:70-75`) checks "the full original protected controller
  state" against that digest. Today that digest covers every retained cut,
  because the cuts are inside `raw`. Once the cuts move to their own
  bucket, `hash(raw)` no longer covers them, and a restart could pass
  `CheckCut` with different cuts. The fix must make the restart digest
  cover the cut bucket as well. For example, hash the ledger value and then
  each cut in key order, and compare the stored cuts as well as the value
  in `Restart`. On reopen, `RestoreCurrentSources`
  (`viewcontrol/controller.go:459-464`) reads `state.Sources` and replaces
  each with the recaptured current source. It must read and rewrite the cuts
  from their bucket under the same rule. **Without this, the claim
  "nothing is weaker" does not hold.**
- The number of saves, their order and their failpoints
  (`state-protected`, `earmark-closing-protected` and so on) do not change.
  Every protected point stays durable before its reply. **Merging or
  skipping saves is not proposed.** That would change what is durable
  before a reply, and it is the riskier lever.
- Load must check each cut's key against its content (`sourceKey`), as
  `validateLedger` checks today, and must refuse a missing or extra cut.
- `LedgerBytes` must keep counting the cut bytes. The signed floor
  (`3 × SourceBytes × Sources`) and `len(raw) > LedgerBytes` refer to the
  ledger with its cuts. A cut-free value would silently loosen that bound.
- The layout changes, so `LedgerSchema` needs a bump. Today an older layout
  is refused, not migrated (`loadLedger`). That is fine for disposable lab
  volumes, which enroll fresh.
- Other readers of the raw `state` value must change in the same task
  (`grep -rn '[]byte("state")' internal/`):
  - product: `viewcontrol/restart.go` (the `rawState()` byte compare,
    `Restart.digest` and `CheckCut`, see above), `viewcontrol/controller.go`
    (`loadLedger` and `RestoreCurrentSources`), `viewcontrol/recall.go`
    (`ValidateDrain`, `CheckFrozenBinding`, `CheckEarmarkClosure`),
    `viewcontrol/evidence.go` (the protected copy), `view_processes.go`,
    and `controlledruntime/facts.go` (`Facts.ledger`,
    `VerifyRetainedSources`);
  - tests that read or write the bbolt `state` value directly:
    `controlledruntime/family_ledger_test.go`,
    `viewcontrol/reply_paths_test.go`, `viewcontrol/domain_fence_test.go`,
    `viewcontrol/release_crash_test.go` and
    `viewcontrol/family_retirement_helpers_test.go`;
  - callers of the in-memory encoding `rawState()` (`controller.go`), whose
    JSON goes to `VerifyRetainedSources` or `Facts`: `receipt_source.go`,
    `terminal.go`, `admission.go` (via `CheckRecovery`) and the
    `CheckPhysical` callers in `tickets.go`, `recall.go`, `retirement.go`
    and `observation_release.go`. `Facts` receives only a
    `json.RawMessage` and has no bbolt handle
    (`controlledruntime/facts.go`), so the fix (task c45) needs a way to
    hand the cuts across that interface (b45 review round 2).

Alternatives considered:

- **Raw bytes instead of base64 JSON:** saves about 25% only.
- **Fewer saves per op:** a durability change, not chosen.
- **Only raising guest.py's deadline:** the task annotation rules that out
  as the only answer.

## Decisions taken (Paul's rule of 2026-12-15: safest default, recorded)

- **No product change.** The task forbids one.
- **The fix alone cannot make T5 fit 240 s, so T5 needs the fix and a
  deadline (or fewer recalls), not one or the other.** Part B
  (`docs/lab/T5-lab-timing.md`, on main) measured lab recalls of 3.51-9.41 s
  (median 6.39 s over 22 samples) even with nothing to drain. T5's 1024
  pages need 256 recall rounds, and 256 × 3.5 s is about 900 s before any
  save cost. The save-path cost measured here comes on top of that.
- **Next steps (orchestrator's decision, recorded):** the fix becomes task
  **c45**, a product change with its own durability review (the restart
  binding above included) and a new candidate. Then comes the diagnostic
  lab step **d45**. **No T5 fill until the deadline or recall-count
  decision is made as well.**
- **The profile test is opt-in** (`HFS_T5_PROFILE=1`). It skips in the
  default suite and under `-race`, so the package's run time does not
  change.
- **No 1024-page repeat.** Per-page cost is flat from 16 to 256 pages at
  4 MiB. The 23-minute run would add little, and the 1.03 s against 1.33 s
  gap is recorded as unexplained.
- **The SSH probe is not reproduced** (orchestrator's note). It is listed
  as a lab-path part that the rig does not exercise.
- **Branch.** This cloud session may push only `claude/` branches, so the
  work is on `claude/b45-t5-speed-profile-ygfhmc`, not
  `b45-t5-speed-profile`. It is based on `claude/945-t5-scale-test-rxzyiv`
  (945, not merged yet).

## Checks

- `gofmt` and `go vet ./internal/viewcontrol/` are clean.
- `golangci-lint` could not run here. Its binary is go1.25 and the module
  targets go1.26.0. That is a gap, not a pass (same as 945).
- One full `-race` run of the changed package, on this change's Go files
  (`go test -race -count=1 -timeout 55m ./internal/viewcontrol/`, under
  `ulimit -v 16000000`): **passed**, 1064.9 s. The profile test skips there
  (opt-in), and 945's test ran at its 48-page `-race` size. The Go files'
  checksums were confirmed unchanged after the run.
- Review round 1 fixes: the test now fails if the op table is empty or
  misses DRAIN_WRITEs, which kills mutant M4. It also fails if the canary's
  payload in the source cut is not the requested size, which kills mutant
  M5. Each mutant was re-run by hand and fails. Both assertions pass at
  16 pages with 64 KiB and with 4 MiB.
- `-race` again on the round-1 Go files, same command: **passed**,
  1141.6 s. The Go files' checksums were confirmed unchanged after the run.
- Profile runs a64 through f256 all passed. Each checked that m1 read back
  the dirtied range's hash and that every claim was retired.
