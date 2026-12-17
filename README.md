# HomelabFS

<img align="right" src="docs/homelabfs-logo.png" alt="HomelabFS logo: three rose-colored angular paths interlock around a central hexagonal volume, forming a geometric knot that represents replication." width="180" height="180">

**Validation phase — the single-node local core is implemented and was tested from a VM over 9p (zq3, best run r40). The way into the VM now moves to a local NFS mount, which is planned, not implemented. Parts of the distributed protocol exist, switched off by default and never run on the lab.**

HomelabFS is a planned distributed filesystem for the f3s homelab. This project implements and validates it using disposable lab and canary volumes only. Production workload migration and NFS retirement are possible future steps in a separate project. It will use local ZFS storage on FreeBSD hosts, with replication and workload failover implemented in Go.

Each workload owns an independent directory/persistent volume. In normal mode, any admitted HomelabFS node may accept reads and writes for any volume, regardless of ownership, subject to permissions, current authority and readiness. Writes originating on different hosts must share a consistent order and commit protocol. A preferred owner receives committed changes in memory and can serve them before its own disk persistence. Ownership is a placement preference, not an exclusive right to write.

Periodically reconsolidate preferred ownership toward the FreeBSD host receiving the most requests for that volume. Pod relocation need not wait for an ownership move: non-owners remain able to accept reads and writes. See the [ownership reconsolidation policy](docs/Cluster-and-ownership.md#periodic-ownership-reconsolidation). These are design requirements; the distributed protocol is not implemented.

## Current status

Last updated 2026-12-17.

**Storage core design written (task n55, 2026-12-17; design only, nothing
implemented):** one design covers file size (g55), Export hashing and fsync
(l55), the catalog copy per commit (m55) and the single-node journal trim (k55).
It recommends a bbolt index for catalog records and per-block checksums, payload
in 4 KiB blocks, a checkpoint record in place of the per-commit catalog image,
checkpoints made in the background so that they do not stall writes, and a
journal trim one checkpoint behind. `fsapi.Filesystem` and the journal format
stay as they are. Revision 4b answers review rounds 1 to 4 and
the observer's decisions: recovery redoes the journal suffix as one interval
with one commit, a full volume can still be freed, and a volume that acknowledged
writes always opens again (acceptance 12). Round 5 confirmed it (2026-12-17); the
design is decided and step S3 (`g55`) starts:
[Storage core](docs/design/Storage-core.md).

**Guest path changes from 9p to local NFS (Paul, 2026-12-17; plan only, nothing
implemented):** Rocky will mount HomelabFS over NFS from its own FreeBSD host,
with its stock kernel. The HomelabFS daemon serves NFS itself, because FreeBSD's
NFS server over FUSE has an open kernel bug. zq3 is superseded, not passed: its
high-water mark stays r40 (T1-T4, T6-T10, T11 weaker; T5 never passed). 9p work
and the custom kernel are frozen; the 9p entries below are history. No NFS gate
has run yet. See the [plan and tasks](docs/NFS-guest-path.md).

**NFS1 ended in GO (task 455, 2026-12-17; code in the cloud container, kernel-client runs on a local Fedora 45 machine, NOT a lab run):** a real Linux NFSv3 client mounted, wrote, fsynced, read back, and read back after a clean server restart (7 of 7 runs, go criterion). FILE_SYNC-after-commit rests on the Go tests; crash durability is G3. Review round 1 found a false pass in the admission test; it now sends a complete NULL call and kills the admission mutants. Open finding NFS1-F1, for NFS3 and G8: a mount that lives across a server restart fails its first umount with EBUSY. `internal/nfsfront` answers NFSv3 and MOUNT v3 over TCP straight over `fsapi.Filesystem`. It uses its own RPC/XDR code, because go-nfs keys handles by path and answers FILE_SYNC without syncing. Handles are stable `ObjectID`s; every WRITE is answered FILE_SYNC only after the service's Write and FileDurability Sync. It is off by default: no existing command imports it, and only the loopback `cmd/hfs-nfs1-dev` serves it. Go tests against a real service cover round trips, FILE_SYNC after commit, the errno map and read-back after restart. The cloud container kernel cannot mount NFS (`No such device`); `tools/lab/nfs1-gonogo.sh` (bounded soft mount, both restart variants) ran the kernel client. Core findings: a 4 KiB write plus commit costs 9.7 / 28 / 76 ms at 64 KiB / 1 MiB / 4 MiB, and the cost also grows with journal history. Through NFS it costs about 3 times as much ([result](docs/NFS1-result.md)).

**NFS4 handles, not-serving and fencing answers (task 755, 2026-12-17, cloud container, Go tests only, NOT a lab run):** `internal/nfsfront` now has a serving `Authority` that implements the Cache domain rule. While not serving, every volume procedure answers NFS3ERR_JUKEBOX before anything reaches the service. `Revoke` stops admission and drops the reply of any call in flight. After a bounded drain (5 s by default) it resets every connection with linger 0, and every other server-side close of a served connection is a reset too, so a client that stops reading cannot keep the domain open and no buffered old reply byte leaves after it reports closed (each way a connection ends is tested). "Closed" covers replies only: `Quiesced()` shows when no old command is left in the service, which NFS5 must also check; `Grant` needs a larger epoch and an empty service. Tests prove that no successful reply leaves after revocation, including for calls held in the service and a stalled reader of a large READ (checked on the wire); review round 1 mutants are killed. Handles keep the NFS1 layout (volume, random 122-bit allocation = object incarnation, not reused in practice; no node or session). Deleted objects (link count 0, still kept as orphans by the service) and foreign-volume handles now answer STALE (both used to answer differently), also as the second directory of RENAME and LINK, and the front end keeps no reference beyond one call. Off by default; nil `Config.Authority` keeps NFS1's fixed authority, and daemon wiring is NFS5. `tools/lab/nfs4-authority.sh` (revoke and grant with a real kernel client) has run only with test doubles ([result](docs/NFS4-result.md)).

**NFS2 namespace and attributes implemented (task 555, 2026-12-17; Go tests in the cloud container; real kernel-client run passed locally, 23 of 23 steps, NOT a lab run):** `internal/nfsfront` now answers SETATTR, READLINK, MKDIR, SYMLINK, REMOVE, RMDIR, RENAME, LINK, READDIR, READDIRPLUS and EXCLUSIVE CREATE over the service's own commands; the service makes every permission decision for the AUTH_SYS credentials (uid, gid, up to 16 groups). READDIR cookies use a bounded table and resume by name when the directory changed, so `rm -rf` of a large directory works. A CREATE whose reference cleanup fails now answers success (the 455 review item); four fuzz targets cover the XDR decoding; the three long NFS1 tests are split. Still off by default. `tools/lab/nfs2-namespace.sh` is ready for a real kernel client (the container cannot mount NFS). Core finding: 290 creates in one directory took 142 s and the 290th hit the 4 MiB budget, so G4 needs `f55` and `e55` ([result](docs/NFS2-result.md)).
**Write cost measured in all four dimensions (task i55, 2026-12-17, cloud
container, tests and counters only, no behaviour change):** the work of one 4
KiB write plus commit grows with every dimension Paul's rule names. From 10 to
1000 earlier commits it goes from 1.0 to 30 MiB hashed and 9 to 260 ms (every
commit reads the whole journal twice, in `segment.Recover` and in
`apply.Advance`); from a 64 KiB to a 4 MiB file, 0.7 to 36 MiB hashed and 5 to
50 ms; from 1 to 1000 files, 56 to 18,038 fsyncs and 6 to 932 ms; from 64 KiB to
32 MiB stored in other files, 1.3 to 289 MiB hashed and 10 to 369 ms (every
file's payload is hashed three times per write). Each commit also writes a whole
catalog image that is never removed, so a volume stops with NO_SPACE after a few
hundred files. Four regression tests with fixed bounds are kept as known
failures (f55, g55, two new tasks proposed); counters are in
`internal/workstats`. Table and causes:
[Performance](docs/Performance.md#measured-per-dimension-task-i55-2026-12-17).

**Documents aligned with the NFS guest path (task c55, NFS9, 2026-12-17, docs
only):** Kernel policy, Deployment tests, Live smoke tests, Packaging and
rollout, Canary volumes, Security, Acceptance profiles and Lab operations now
describe the local NFS mount with the stock Rocky kernel; their 9p text is
marked *historical (9p)*, and run records are unchanged. Decisions the plan
leaves open are marked "open, see NFS-guest-path.md". The observer's sweep the same day updated
the other living documents, both architecture diagrams and the takeover rule for
NFS clients, and marked 9p designs and component READMEs as history. `docs/spec/CSI.md` is left
to task ur3.

**W1 authenticated first-start formation (task z45, 2026-12-17, code only, cloud container, NOT a lab run; off by default):** a fully authenticated formation now reaches SERVING. Proof of origin reuses the transport's authenticated sessions instead of adding keys (the codebase has none, and a self-generated key proves nothing): one new control kind 11 `FormationVote` (Control class) carries PREPARED from each member to A and COMMITTED from A to each member, and its origin is the session's authenticated peer launch, never a field. `prepared.json` now carries the scheme `authenticated-v1`; zz4's `unauthenticated-v1` records are never trusted, only "not empty". New step `FormationAnnounce`; `FormationCommit` reports SERVING only with this lifetime's record, the receipts and the votes (on A every member's PREPARED, elsewhere A's COMMITTED). A lost-disk member, a partly initialised group, a second initialisation, a replayed or wrong-identity vote, an identity change and an old-scheme record never reach SERVING. zz4's forged-receipt probes now see the forgery refused (red first), 16 mutants are killed, and the default path is unchanged in effect (readiness gating off: the Authorizer denies every vote, so a vote arriving on an R11 session ends refused with its session closed, as kind 11 did on main, though by another path). Both reviews passed; their non-blocking items are applied: the Authorizer admits votes only with formation configured, a failed COMMITTED send after A serves returns `ErrCommittedNotSent`, and new tests pin the transport class and the authority-hash check. SERVING is held in the lifetime's gate only (no commit record, a restart stays RECOVERING), and no daemon key exposes the steps ([spec](docs/spec/Replication-protocol.md#authenticated-formation-w1-z45)). Full `-race` of the 70 changed and importing packages on `fcccfd3`: all passed except one load-dependent flake in untouched `internal/fsservice` (`Store.Capture` BUSY), which passed alone and in a full package `-race` rerun. No lab run.

**Cheaper VIEW_WAIT re-sends in the 9p exporter not implemented (task t45, 2026-12-17, code reading only, no code change):** no small, provably semantics-preserving change exists. Each repost takes a new native number and new bytes, and its protected snapshot is what lets a restart replay them exactly. A longer or adaptive period, or fewer response retries, can turn an EVENT into an EMPTY at the 1000 ms deadline. A cheaper protect changes the ledger's durability or format. The reasons are in [D45-3 section 5](docs/lab/results/20261217-d45-recall-timing/D45-3-exporter-holds.md#t45-why-cheaper-view_wait-re-sends-were-not-implemented). zq3's high-water mark is unchanged.

**d45 diagnostic run [zq3-d45-1](docs/lab/results/20261217-d45-recall-timing/README.md) (2026-12-17; diagnostic, not a zq3 run; the high-water mark stays zq3-r40's):** j45's candidate `88f79061…` ran its first window: 6.1 and 6.2 passed, T1-T4 passed and were released (17 recalls, all COMPLETED, 0 `eagain-exit`), but the one `mapped-dirty-16` step failed in the guest at its 4 MiB `ftruncate` with ENOSPC (D45-1: the fixed 4 MiB `Service.LogicalBytes` budget was exceeded by 4,199 bytes of unlinked objects left by earlier cases; provisionally a harness/plan sizing defect, and it bears on T5's 4 MiB file too) and only 3 of 100 daemon rows joined (D45-2), so the join gave `route: none` (insufficient data; repeat the diagnostic after a reviewed step change, never T5); Rocky restored on stock 741.35.1 after about 26.5 min down.
**d45 exporter mutex holds analysed offline (task p45, D45-3, 2026-12-17, analysis only, NOT a lab run):** f45's `long_hold` records each timed hold of the endpoint mutex of 20 ms or more, counted per acquisition since the exporter started (10:01:31Z). The "22,866" is the join's count of ring records overwritten between reads, not the number of long holds: there were 23,058 between p9 and diag. All timed holds took 1,230 s of those 1,266 s, so the mutex was 94.6 % or more busy in every window, idle ones included. Only 28 % of hold time is the parts f45 times (snapshot encode 2.3 %, protect 6.4 % of which fsync 2.4 %, FUSE write and read 19.7 %). The untimed rest, 12-14 ms per native I/O, is most likely the repeated endpoint verification (`_verify`, `begin_io_cb`: `fstat`/`fstatfs` plus a runtime round trip before every chunk); this is inferred from the code, not measured. Recalls are only 5-14 % of T1-T4 case time. Their exporter-attributable wall time, min(summed ACK transport, recall time minus probe), is at most 16.9, about 12.1, about 13.0 and 1.3 s (at most about 5 % of case time); the daemon's SSH probe is about 60 % of recall time. Observer decision (2026-12-17, standing default): no exporter redesign now, since the 9p path is transitional; the findings stand as a known limit and the per-I/O authentication rule stays; only cheaper VIEW_WAIT re-sends are filed (low-priority t45), the probe fix is r45. Ranked causes and the recorded fix scope (time the verification first; drop only the duplicate `_verify` in `_native_begin`, which keeps one check per I/O) are in [D45-3-exporter-holds.md](docs/lab/results/20261217-d45-recall-timing/D45-3-exporter-holds.md). zq3's high-water mark is unchanged.
**D45-1 ENOSPC reproduced off-lab (task n45, 2026-12-17, cloud container, tests and docs only, NOT a lab run):** the d45 diagnostic's 4 MiB ftruncate fails because `Service.LogicalBytes` (pinned to exactly 4 MiB) counts every object's size, and **released files keep theirs**. Unlinked objects stay in the image, and the controlled runtime has no reclamation. T1-T4 leave 4,199 bytes, so after their release a 4 MiB truncate is still refused; on an empty volume it fits exactly. T5 after T1-T4 (option D as written) fails the same way. The d45 record's image (21 objects; nine unlinked objects with no active pin, 4,199 bytes) is reproduced exactly. Under the spec (Handles-and-locks: without a verifier, orphan "payloads and pins remain retained"), these objects should count, so this is not a product defect; the plan and harness must adapt. Default recorded: T5 as the first writer on a fresh volume, with T1-T4 credited by `resumed`. No creditable T1-T4 exists today (zq3-d45-1 is a diagnostic run; r40 ran on a superseded candidate). So an extra VM window comes first: a non-diagnostic run of T1-T4 and T6-T11, with T5 deferred, on the exact candidate, installed manifest, `guest.py` and `fd_attr` the T5 run will use. Under the observer's rule (T5 in its own run, plus T1-T4 and T6-T11 in one other run, on the same candidate and spec), that run also serves as zq3's companion run. A d45 retry sizes its file to fit; that `guest.py` change must land before the credit run. No spec change. New rule: every new lab step is rehearsed off-lab at the exact spec with the preceding cases' files present ([D45-1-enospc.md](docs/lab/D45-1-enospc.md), `internal/fsservice/d45_logical_budget_test.go`). zq3's high-water mark is unchanged.

**d45 diagnostic candidate `88f79061…` built and admitted offline (task j45, 2026-12-17; nothing booted):** all three parts rebuilt from `80288f37`: the guest kernel with f45's recall timing records and `recall_timing_v1` (build ID `eb36cc33…`, two builds identical), the exporter with f45's `forwarder/timing` on f3 (`05d73364…`, two clean builds equal, lib9p native-verify rc 0), and the daemon with c45, g45 and, deliberately, 6z4's off-by-default R20 wiring (`6a367461…`, two builds identical; 6z4's default-path tests pass on `80288f37`); `admit.py` and all 26 controls pass, and the retained9p, window and exporter pins now admit it (`9cd7f951…` superseded). Finding, fixed in j45: on `80288f37` the `controlled` and `controlled_received` guest harnesses did not compile after f45 (the linux9p consumers missed `Hfs9pVerifier.protect_timing_cb`, and `controlled_received`'s userspace build lacked f45's clocks and `hfs_mmap_timing_*` block). With the test-only fix (candidate unchanged) `controlled` and `controlled_received --scenario both` pass on the candidate's tree (33 of 33 scenarios, 3,879 s), the other seven short suites pass, and a new hermetic `linux9p/test_harness_compat.py` guards both drifts ([evidence](tools/integration/artifacts/evidence/xz3-20261217-d45/README.md)).

**d45 finding D45-2 explained (task o45, 2026-12-17, offline analysis of the d45 evidence, NOT a lab run):** 97 of 100 daemon ACK rows lacked transport times because the daemon never recorded them: a donor send (reclaim) is built in the transport's reclaim workspace, which gets no `RequestTiming` (`internal/guestbridge/endpoint.go` `nextCell`, unlike `allocateCell`), so its `recall_timings` row has no `arrive_us`..`read_us` and no guest `cell`; the exporter sends almost every ACK as a donor. The join's keys, fields and filters are correct and unchanged; the plan's stage ranking cannot be made from T1-T4's 17 recalls, and θ is not acceptable (about 43 ms wide even with `recv_us` as a looser lower bound). The single-clock fields put Prepare's probe at about two thirds of each phase (median 0.79 of 1.15 s). Producer fix (one line plus a test) filed, not implemented; it needs a new candidate and another d45 window ([D45-2-join.md](docs/lab/results/20261217-d45-recall-timing/D45-2-join.md)). zq3's high-water mark is unchanged.

**Latest zq3 run ([r40](docs/lab/results/20261216-zq3-r40/README.md),
2026-12-16):** the whole planned matrix ran in one run on the reused r39
candidate (daemon `597d6ad7`): T1-T4 passed and were released, **T7
passed for the first time** (both containers `container_t`, w1 joined w0,
`audit_avc` []; R39-1 did not recur), T6 passed, T9 reached its expected
classification, T10 FENCED, T11 counted as "K04 (host-exchange, weaker)"
and T8 held; 0 `eagain-exit` lines; one CALL_CONFLICT recall in T4 with
no peer re-check line is recorded by rule (R40-1, no effect); T5
deferred, zq3 not complete; Rocky restored on stock 741.35.1 after
33 min 00 s.

**Guest errno times in `transport.json` (task s35, 2026-12-17, lab helper only, cloud container, NOT a lab run; for a fill after d45, not r38; moves `controller.py`'s pin):** `transport.json` now carries `last_failed_reply_monotonic_ns` and `last_failure_monotonic_ns`, the guest `CLOCK_MONOTONIC` stamps of the failed reply and the failure event, so a guest errno can be timed against a recall without opening the token-bearing `ctrl-run` `stdout.log` (observer suggestion after R37-1). Only those two integers are copied, validated as non-negative ints; each is `null` with its reason in `monotonic_ns_absent` when its event or stamp is missing, so the record never invents a time. The change is additive (version unchanged); Phase 11 and the retained9p README say how to use it. zq3's high-water mark is unchanged.

**T6 and T7 time limits raised to 2x (task 045, 2026-12-16; first run in zq3-r40, where T7 took 268 s and T6 about 105 s):** T6's lock probe maximum 240 → 400 s (guard charge 460 s), T7's workload deadline 240 → 390 s and `RUN_SECONDS` 315 → 465 s (guard charge 765 s, sheet tool timeout 570-750 s); at r39's real times plus r36's T6 the whole matrix fits the 60-minute guard, ending by about + 2172 s ([run plan](docs/lab/zq3-run-plan.md#t6-and-t7-time-limits-raised-to-2x-045)). The next fill re-pins `pod_workload.py` (`9415de7d…`), the rootfs manifest digest and the moved tools.

**Guard priority matches the stated one (task 145, 2026-12-16; first run in zq3-r40, every gate GO):** `gbudget T7early` now reserves T6 instead of T9 (latest start + 1474 → + 2004 s), its STOP first offers the new `gbudget T7alone` (T7 alone, + 2535 s; review round 1, after a reviewer's case where a short T6 let T9-T11 run while T7 was skipped) and `gbudget T6late` charges T6 alone (+ 1779 → + 2840 s), so a slow run drops T9-T11 first, then T6, and T7 last, and no path reaches T9 before T7 had its chance; every gate still fails closed. At r36's slower T1-T4 T7early has 542 s to spare (was 12 s) and the matrix ends by about + 2374 s; `T6late`'s latest start is pinned by a test and every gate's margin is stated (charges 0 s by construction; the T7 line cap leaves `T6late` 15 s, the T6 line cap meets the reserve with 0 s) ([run plan](docs/lab/zq3-run-plan.md#guard-priority-t7-and-t6-before-t9-t11-145)). The r40 fill re-pins `guard-budget.py` (`88336df7…`) and `p10-dryrun.py` (`3c59df08…`).

**T5 re-planned on paper (task 645, 2026-12-16, docs only):** a smaller or staged mapped canary would prove a weaker property, and T5 cannot run after T10's FENCED restart; the default taken is a separate T5-scoped run (unchanged full 4 MiB case, T6-T11 not in its plan, about 1850-2045 s before the reserve), which proves T5 but does not complete zq3; full-matrix runs keep T5 deferred ([T5-replan.md](docs/lab/T5-replan.md)).

**Recall timing diagnostic planned (task d45, rounds 1-5 with three review rounds fixed, 2026-12-17, plan only, no lab time, no fill):** one diagnostic window on the first candidate with c45 and f45 (both merged): T1-T4 as in r40 with T5 deferred, then a new diagnostic step `mapped-dirty-16` (16 dirty pages of a 4 MiB mapped file, read back by m1), no T6-T11. The step is a separate request kind that cannot be recorded as T5 or a zq3 pass (not in `CASES`, no token, refused by `next`, `lifecycle`, resume and `correlate.py`; the record is not a `zq3-rN` record). OBSERVE is read only at case boundaries and around the step, planned for c45's bounded `recall_timings` section (newest entries kept, listed oldest first, about 8 three-domain entries; the plan assumes 6, against r40's at most 4 recalls between reads), and every recall whose timings were evicted or missing is named by `seq`; daemon and guest rows join on (session, event sequence) with the guest clock offset bounded from the data; a decision needs 10 unperturbed DOMAIN recalls and 2 dirty recalls. Each e45 candidate has a confirm and exclude rule written beforehand, and the T5 route (fix, T5-only deadline, option D) follows from the projected T5 time, with the guest investigated first if it dominates. Field checks that can fail (stage order, non-negative stages, controller work inside its window) validate the new fields, and the residual after Prepare, check and save, which holds the per-cell transport commit, counts toward that candidate instead of failing a row; a new `diag` guard-budget step charges 425 s; R is per completed dirty round, counting only the RELEASE or RELEASE_RESERVATION recalls that start while the pages are dirtied; k from the held records is a lower bound (evicted seqs are their own class in the completeness count), so the projected T5 time is taken on the safe side, and fewer than 2 dirty rounds is insufficient; g45 is a route input. The harness change is specified for a follow-up task ([D45-recall-timing-plan.md](docs/lab/D45-recall-timing-plan.md)).

**d45 fill refilled on j45's candidate and pinned to main ec0635bc (task d45, 2026-12-17, workstation only, read-only facts, NOT a lab run; Fable fill review GO AFTER C1, with C1 (README line numbers), N9 and N10 applied as docs and facts only):** [the zq3-d45-1 fill](docs/lab/results/20261217-d45-recall-timing-filled-plan/README.md) is zq3-r40's reviewed fill with the smallest d45 change: T1-T4, then one `diagnose --name mapped-dirty-16` behind `gbudget diag` with an OBSERVE before and after, T6-T11 not in scope; the f45 timing reads (`xread`, `gread`) only at quiet points, 6.1/6.2 pre-window checks whose miss is never a stop, Rocky's dnf #82 (glibc, golang) in the facts and the gate, T7's pod lines dropped, OD-1 fixed, and the offline join. Every former `PENDING-J45-<NAME>` placeholder now carries j45's candidate `88f79061…` (daemon `6a367461…`, exporter `05d73364…`, guest kernel `eb36cc33…`), pinned at `493f2414` and merged on main as `ec0635bc` with no pin changed. The fill was refilled on j45's branch first and then re-pinned to `ec0635bc`: the two `tools/` files that moved are not used by the fill, and `hfs-runtime-prep` and the signer stay the builds at `80288f37` (7z4/8z4's new Go, which they would link, is not in the candidate). Every check ran again at both pins: `pending-check` rc 0, the stage build and verify, Phase 0 block 1 (19 pins OK, `fill-helper-pins` requests pass, the d45 dry run on the real fill passes with no finding), the r39 candidate refused in every checker, and run-day comparisons at 08:41Z and 08:49Z with rc 0. The timing reads' reserve risk was rechecked against the slowest recorded T1-T4 (zq3-r36's 1,263 s): far from the reserve on every recorded timeline, up to about 100 s of it on the worst-case path. j45's daemon has never run on f3, so the window's observer check is its first qualification. The high-water mark stays zq3-r40's.

**d45 harness change implemented (task h45, 2026-12-17, lab helpers only, cloud container, NOT a lab run; review round 1 BLOCKED on the route rule and fixed, round 2 PASSED, merged; the d45 fill is not written):** `guest.py` adds the `mapped-dirty-16` diagnostic request kind (`homelabfs-retained9p-diagnostic/1`, a closed key set, its own leaf, no retention or token, terminal `action: "diagnostic"`, `zq3: false`). `controller.py` adds the `diagnostic` plan key (in the digest; requires the T5 deferral; refused with `resumed`) and `diagnose --name mapped-dirty-16`, which runs once after every planned case is released and before any lifecycle intent, with the case deadline shape. After it, `next` and `lifecycle` refuse, `check_resumed` gives no credit, and `zq3_counts: false` is recorded. `guard-budget.py` adds the `diag` step (charge 425 s, latest start + 2875 s; no other step changes). `correlate.py` refuses diagnostic logs and runs. The new offline join tool `recall_timing_join.py` implements sections 2-5 (read checks and gap classes, row classes, field checks, θ, stage table, sign test, candidate verdicts, W/R/P/G and the route) and writes an exclusive 0600 record marked `diagnostic: true`, `acceptance: false`. Each guard has a negative test. Review round 1's fixes: any confirmed candidate (except 12 and 13) now bars the deadline and option D routes (7 or 9: investigate the guest first); an unknown 5, 6, 7 or 9 bars them too; `lifecycle` refuses on any diagnostic plan. Where the spec was ambiguous, h45 took the safe default and recorded it: the leaf's own `mkdir-exclusive`/`open-leaf` labels come first, and DRAINED has no stage B. Its fixtures use c45's and f45's field names but no real reply ([plan, h45 decisions](docs/lab/D45-recall-timing-plan.md#h45-implementation-decisions)). zq3's high-water mark is unchanged.

**Per-op State hashing cut (task g45, 2026-12-17, product code in `viewcontrol`, cloud container, NOT a lab time; review PASSED, merged; needs a new candidate before lab use):** a fresh CPU profile of c45's code put SHA-256 at 40% of CPU at 4 MiB, a third of it the controller re-hashing the 4 MiB `State` of cuts it already retains (about 307 full hashes in 16 pages). A retained cut's state hash now comes from its `Sources` key, which was computed from its real bytes when it was retained or loaded (and is accepted only if it has that cut's shape), and each fresh capture is hashed once per request. Every check of stored or captured bytes still hashes or compares the real bytes (load, `CheckTarget`'s recapture, the store's payload hashes). TestT5SpeedProfile, 16 pages, same host, alternating: 4 MiB 313 → 269 ms per page, 195 → 148 ms per recall; 64 KiB unchanged. The rest of VIEW_POLL's payload cost is `CheckTarget` recapturing the current source to compare it byte for byte, kept. c45 review round 2's test notes are added; the sweep found that a timings budget under 42 bytes got a larger empty section, so `Timings` now refuses it (`NoSpace`) and OBSERVE omits the section ([note](docs/lab/G45-per-op-cost.md)).

**Retained cuts stored once (task c45, 2026-12-17, product code, cloud container, NOT a lab time; DURABILITY review PASSED, code review round 2 PASSED, merged; needs a new candidate before lab use):** each retained source cut is now its own bbolt value under its key, written and deleted in the same transaction as the ledger value that names it, so a save writes the ledger value (about 229 KB in the rig, independent of the payload) instead of every 4 MiB cut again. Saves, their order and failpoints are unchanged (one failpoint added inside the transaction); `LedgerBytes` still counts the cuts; the restart digest covers them (and SUSPEND compares the stored cuts byte for byte); `LedgerSchema` 2 → 4 (fenced 3 → 5) and a pre-c45 ledger is refused, not migrated. TestT5SpeedProfile, 16 pages, same container: 4 MiB about 1.9 s → 0.97 s per page and 2.1 s → 0.69 s per recall (bytes saved 2302 → 40 MB); 64 KiB about 10-15% faster, within the noise of two rounds. The number of fsyncs is unchanged, so on the lab disk (this container is `nobarrier`) a per-save sync floor remains. A second commit adds the timing fields of b45 Part B and e45 as a separate OBSERVE section, `controller.recall_timings` (diagnostics only; review round 1 moved them out of the recall records, which keep their pre-c45 capacity for the correlator and gain a `seq`): each save split into encode, write+fdatasync and bytes, and from the native cell that carried the ACK its arrival, acceptance, worker start, retries, guest cell number, receipt, Prepare, probe decision, probes, refresh-lock wait, and reply publication and read-out ([note](docs/lab/C45-retained-cut-store.md)).

**One recall phase traced in the code (task e45, 2026-12-17, docs only, preparation for d45):** the phase interval crosses the previous ACK's reply (it gates the guest's single event worker), event delivery through the host 9p exporter's VIEW_WAIT repost loop (a native VIEW_POLL at most every 67 ms, 20-28 per phase across both domains), guest kernel work, the ACK's trip through the exporter, and the daemon's ACK handling with its SSH probe. Part A did not search the exporter (`tools/integration/lib9p/src/hfs9p.c`): it serializes every guest 9p packet on one mutex that its wait worker holds across snapshot fsyncs and the synchronous FUSE write into the daemon, and it has a 1000 ms guest-order hold that can delay one ACK and is recorded nowhere. Ranked for the unattributed ~0.7 s: a slower or doubled probe, about 6 transport commits plus receipts per native cell, the reply tail, delivery, exporter contention, the order hold (tail only) and the STOPPED quiesce wait. c45's planned fields cover the probe and part of delivery. Missing and flagged: per-ACK and per-advance save durations (the T5 cost c45 changes), ACK reply publish and read-out times, probes per Prepare, WouldBlock retries per ACK, and per-cell arrival and guest cell number as the only daemon-side view of the exporter. The exporter and guest kernel have no timestamps ([Recall-phase-trace.md](docs/lab/Recall-phase-trace.md)).

**Exporter and guest kernel timing records (task f45, 2026-12-17, code only, cloud container, NOT a lab run):** for d45's attribution of e45's candidates 5-7, the host 9p exporter now keeps bounded, lock-free timing records: endpoint mutex hold times per holder and trylock refusals (with who held it), the guest-order hold (started, ended by gap, expiry or late), VIEW_WAIT duration, repost count and repost lateness, snapshot encode and ledger protect split into load, write, file fsync and directory fsync, and the native FUSE write and read; three small rings keep the latest long holds, order holds and finished waits. The supervisor's heartbeat writes them as a fixed 32 KiB text file `forwarder/timing` (`hfs9p_timing_v1`), which Phase 11's runtime tar already collects. The controlled guest kernel adds `/sys/kernel/homelabfs/recall_timing_v1` (`hfs_recall_timing_v1`): per recall event and drained ACK its arrival time, queue wait, STOPPED quiesce wait, ACK send and reply times and attempts, in a 128-record ring plus four histograms. No locking, ordering, retry or error path changed, and nothing blocks or fails when a record is full. lib9p's verify.sh, the guest view, pressure, requests and mount_hello harnesses and `build.py --module-objects` pass; nothing was built on FreeBSD or booted, so d45 is the first real read-out. The patch series and pins are regenerated, so the next fill needs a new candidate. Review round 1 passed; its notes are applied: six more assertions (late and EMPTY ends, a real timed holder for refusal age and long holds, each ledger split value), and the doc says to read the file with one read of at least 32 KiB, that guest records exist in every build but are readable only in the controlled one, and where holder attribution is approximate ([Exporter-guest-timing.md](docs/lab/Exporter-guest-timing.md)).

**T5 timing against r40's recalls (task b45 Part B, 2026-12-16, evidence reading only):** r40's 22 recalls all COMPLETED but none drained a dirty page (no DRAIN_WRITE, `Reservations` 0 in every OBSERVE), so the lab gives only the cost of the recall mechanism: 3.51-9.41 s per recall, median 6.39 s, about 1 s per phase until the phase's ACK is accepted. That interval holds the guest round trip, the host's SSH probe in `Prepare` for a first-send VIEW_ACK, and the ACK's ledger save, which r40's fields cannot split. T5 needs at most about 0.90 s per round to fit guest.py's 240 s request (r40 admissions 6.9-9.7 s), so the lab is at least 3.9 times over even before any drain, and T5 as an ordinary case request does not fit at r40's speed. The off-lab rig's 5.33 s per round is a different cost (in-process drains and many ledger saves, with no guest or SSH probe), and on the lab the two may add. Bounds from r40: an OBSERVE probe costs at most about 0.36 s median (so, if a probe inside a recall costs the same, at most about a third of a phase), one ACK's check plus save at r40's ledger size about 50 ms, and the phase-advance save within 1.6-31.9 ms per transition. T5's larger ledger is not covered. A T5-only deadline would let T5 run, but it would not settle whether the speed is a product finding ([T5-lab-timing.md](docs/lab/T5-lab-timing.md)).

**tools/lab tests pass in cloud containers (task 245, 2026-12-16, merged after the zq3-r40 window):** the five tests that always failed there now pass or skip on a detected condition. The lock-probe test wrapper compiles its fault action (CPython 3.13 turned a caught SIGINT into a SIGINT exit). The runtime guard's record-failure test no longer relies on a mode root ignores. The pod identity test stands in a task label only where the kernel has none (EINVAL), with a new fail-closed test. The real `ssh -G` check is skipped without `/usr/bin/ssh`, and the r33→r34 fill-delta check without the pinned commits (shallow clone). No fill-pinned file changed.
**One full `-race` run per change (task 445, 2026-12-16, docs only):** intermediate rounds run plain tests plus `-race` on the tests they touch; the final commit gets one complete `-race` run of the changed packages and their importers, recorded with commit id and result, and repeated after any later change except a Markdown (`.md`) file outside `testdata/` whose path no `.go` file names (`git grep -F <file name> -- '*.go'` finds nothing) and Go comments that are neither directives (`//go:` lines, `//export`, `//line`, `// +build`, the cgo preamble) nor example output (`// Output:`, `// Unordered output:`). A change to a data file under `docs/`, `testdata/`, a `//go:embed` file, a file compiled into a package (`.c`, `.h`, `.s`, `.syso`), `go.mod`, `go.sum` or a non-comment Go line (code plus a trailing comment counts) re-runs it; a `go.mod`/`go.sum` change makes the race set `./...`. The merge gate is unchanged ([Test automation](docs/Test-automation.md#one-full--race-run-per-change-task-445)).
**R40-1 read (task 745, 2026-12-16, docs only, no lab time):** zq3-r40's one CALL_CONFLICT recall in T4 (6.3 s, no guest line) was most likely a peer conflict with m1's observation lease from the probe's own admission, whose release was still queued. Not proven: without a recall-history field naming the conflicting lease (deferred) it cannot be told apart from a vj4 self-exemption failure, so the ce4 rule is unchanged and R40-1 stays a finding ([note](docs/lab/R40-1-call-conflict-in-T4.md)).

**T5 scale test off the lab (task 945, 2026-12-16, test only, NOT a lab time):** at the exact zq3 spec values, 1024 dirty reservations and 1024 DRAIN_WRITE claims went through the real view controller and volume code with no refusal, and every claim was retired (peaks: reservations 4/4, unretired claims 25/128, identities 16/64). Receipts cost 136.9 B per DRAIN_WRITE, against the T5 note's limit of about 1,946 B. The rig took 1.33 s per page, but guest.py ends every case request after at most 240 s, so T5 fits only if the lab's cost is at most about 0.23 s per page. That is finding T5-945-1, for the T5 fill ([note](docs/lab/T5-scale-test.md)).

**T5 speed profile, Part A (task b45, 2026-12-16, test only, cloud container, NOT a lab time):** the rig's cost per page follows the payload, not the page count (16 pages: 980 ms per page at 4 MiB, 115 ms at 64 KiB). Each page costs about 11 controller saves, and each save rewrites the whole ledger value, 13.2 MB on average (max 28.4 MB) with the 4 MiB cuts in it. The rig is CPU-bound: encoding is 34% of wall time and fdatasync about 6%. No fixed 1 s phase pacer was found. The proposed fix keeps source cuts out of the rewritten value, for a later task with a new candidate. Part B's lab recalls (3.5-9.4 s each, 256 rounds is about 900 s) mean T5 needs the fix and a deadline (or fewer recalls); the fix becomes task c45, then lab step d45 ([note](docs/lab/T5-speed-profile.md)).

**R20 4r3 acceptance in sim through the real node wiring (task 6z4, 2026-12-17, sim plus an off-by-default wiring fix, NOT a lab run):** three nodes on the R11 wiring (SessionCarriers, A's real Machine on `fsservice.LogicalPlanner` and its committed view, real origins on B and C, each on its own simulated journal disk) run B and C as concurrent origins of the same volume and directory: concurrent creates, an exclusive-create race (one commits, the other is DENIED `exists`), a chmod and a truncate across origins, all writes through `allorigin.Adapter.Submit` and every read through its `Dispatch`. The concurrent history oracle passes on 6 seeds; each read names the exact cut A published, and a rewritten read of the candidate is caught. Delayed owner disk: A's backing store is held and never changes while committed RAM reads succeed; with A's journal blocked no grant leaves A (G-13 option (a), kept) and reads keep answering the previous cut without the staged candidate. No application-write extension was needed (G-07/G-08/G-09 unchanged). Two wiring defects found and fixed in `normalnode` (off by default): a read open during publication made the view refuse `BUSY` and the closure dropped the origin's session (R20-1; publication now waits up to 5 s for reads to drain), and a reader that learnt a new cut from a reply was refused `INVALID` on its next read because A's published history recorded the cut only after the view showed it (R20-2; recorded first now). Reads before A's first publication stay unavailable (R20-3, fail closed). Full `-race` of normalnode and its importers passed on `ed214e4e` (1201 s, 6 GiB cap). The default daemon path is unchanged. The d45 candidate `88f79061…` (task j45) links it deliberately, off by default, after its default-path tests passed on `80288f37`; r39 and earlier zq3 candidates do not ([spec](docs/spec/Replication-protocol.md#4r3-acceptance-through-the-node-wiring-r20)).

**R21 async delivery wiring landed off by default (task 7z4, 2026-12-17, code only, cloud container, NOT a lab run):** `normalnode` can run the R16 sender's catch-up loop behind `ReplicationConfig.Delivery` (nil by default), each pass bounded, and the admin socket can serve its D6 lag vector as `replication-lag` behind `admin.Config.ReplicationLag` (nil by default). An offline replica caught up after rejoin and its admin lag returned to zero in-process. No daemon command sets either yet; the zq3 single-node path is unchanged (pinned by tests).

**W1 first slice (task zz4, 2026-12-17, code only, cloud container, NOT a lab run; both round-1 reviews and the round-2 code review BLOCKED and fixed, round-3 code review PASS, its non-blocking items applied):** first-start formation is settled as an explicit, recorded one-time initialisation (`normalnode` `FormationAttest` / `NewFormationManifest` / `FormationPrepare` / `FormationCommit`, every member of the admitted set present and proven empty, never inferred from missing or unreadable state). **It never reported SERVING (superseded by z45's authenticated formation, above):** the code review showed that attestations and receipts carry no proof of origin, so a member that lost its disk could forge its peers' and re-form alone to SERVING (even a sequencer reached `Ready`). Without a node signing key or a message to collect peer records over an authenticated session, a gated first start stays fail closed, and the authenticated formation is what remains. The review's two probes are now tests (red first), the false "why it holds" claim is gone, and the surviving formation mutants are pinned. Round 2: `FormationCommit` only checks and records nothing (no unmarked `committed.json`), the one record `prepared.json` carries `"scheme":"unauthenticated-v1"`, which every reader checks, and the spec rules that records of that scheme are never evidence of formation for readiness, restart or a later authenticated formation, only "not empty". A restart test kills the review's mutant MC2. Round 3: tests now pin the refusal of an unknown field or a missing scheme key in `prepared.json`, and of a commit of a manifest the node never prepared. R22's stale-status window is closed: statuses are keyed to the authority hash and `Replication.ReportReadiness` refuses any other hash under Install's lock (red first). Wiring slice, all nil by default: the RC07 promise store as the Authorizer's floor with a startup-floor check before every install (`ReplicationConfig.Promises`), and the RC09 transition Status as an opt-in `transition` admin operation (`admin.Config.Transition`, observation only). Default-path proof: with every option off, goroutines, the control-directory listing (now also for the serve wiring with a Carrier) and the admin operation set, including the real `status` reply, equal main's (`2571da5`); fsservice, daemoncli and `cmd/` are not touched. Not done: no daemon key sets any of it, the transition controller drives no readiness, and the R07/RC15 catch-up and launch-exact items stay deferred with recorded reasons. Full `-race` of the 29 changed and importing packages passed on `cf3123a9` (32 min 26 s, 3 GiB cap); after round 3's test-only change, and the restoration of the two required lost-member and partly-initialised formation tests that 664c6fe3 had deleted by mistake, `-race` of `internal/normalnode` passed on `d19ee8af` ([spec](docs/spec/Replication-protocol.md#w1-wiring-first-slice)). zq3's high-water mark is unchanged.

**R22 readiness gating landed off by default, with the 7r3 acceptance in sim (task 8z4, 2026-12-17, code and sim only, cloud container, NOT a lab run):** `normalnode.ReplicationConfig.Readiness` (nil by default) attaches a per-closure `ReadinessGate` fed with the R17 restart statuses (`RunRecovery` steps a `recovery.Machine` and reports each one); then `Ready`, every inbound admission, A's gated reads and the new `LocalGate` (local origin and reads, usable as the all-origin adapter's `Origin` and `Reads`) admit nothing unless the closure is ServingReady. It fails closed: an unreported closure, or an undefined phase or hold, is never ServingReady (an undefined hold under SERVING used to read ServingReady; fixed, red first). With the gate A no longer waits for B: remote O+A work continues while owner-origin completions stay gated (`OwnerOriginReady`). The admin socket serves the states as a `readiness` Read operation behind `admin.Config.Readiness` (nil by default), in the style of R21's lag reply. Installing any authority other than the identical one forgets the closure's status (review round 1 found that a stale SERVING survived a new A incarnation; fixed, red first). Sim acceptance on 6 seeds through the real role wiring: fresh start, O restart (nothing admitted before SERVING, also under a concurrent reader; B keeps writing), B restart (WAITING, A serves C, owner-origin gated), A restart (WAITING, nothing admitted anywhere), a new authority after A's restart (nothing admitted until every node reports again), and a replica restart that is ServingReady while catching up and converges to zero lag. fsservice is unchanged. No daemon command sets the gate, a restart driver or the hook yet, and first-start readiness is undefined with the gate on, fail closed (W1 settles it first); the zq3 single-node path is unchanged (pinned by tests) and the zq3/d45 candidates do not pick this up. Review round 1: BLOCKED on the stale status, fixed; full `-race` of the 32 changed and importing packages passed on `f6640107` (31 min 8 s, 3 GiB cap) ([spec](docs/spec/Replication-protocol.md#readiness-gating-r22)).

**R20 and R21 may start before zq3 completes (Paul, 2026-12-17, docs/Direction.md item 3):** R20 (`6z4`) and R21 (`7z4`) lose their zq3 dependency. They are off by default, the single-node path zq3 tests must not change behaviour, and the pinned zq3 and d45 candidates must not pick them up. Later the same day R22 (`8z4`) and W1 (`zz4`) were added on the same terms (W1 with an explicit default-path proof); W2 onwards keeps the zq3 dependency. No lab use is included.

**Labrunner signal test race fixed (task 545, 2026-12-16, test only):** `TestFaultSupervisorOwnedSignals` failed under `-race` in about 7% of runs ("exited child signalled") because it treated `/proc` `State: Z` of the Go child's group leader as child exit while sibling threads were still dying; it now also waits, without reaping, until `waitid(WNOWAIT)` reports the whole thread group exited. Supervisor unchanged; assertion unchanged.

**tools/lab test waits profiled (task 345, 2026-12-16, test only):** the readiness-driver tests no longer wait out the real 8 s SSH command bound for a fake child that only hangs; the test's injected clock steps past it (file 34.8 -> 17.0 s, about 18 s off the whole suite; whole-suite 426 -> 379 s includes run-to-run noise; 689 tests). The hanging child now sleeps 600 s and each CLI run has a 60 s hard guard, so a driver that stops enforcing its read-loop timeout fails instead of passing (review round 1, M6). The rest of the slow tests run real CPU work or real helper bounds (the lock probe's 10 s report bound, the 1.5 s cleanup bound), which a test-only change cannot shorten; they are listed for follow-up in the task report. No fill-pinned file changed.

**Direction (2026-12-14, [details](docs/Direction.md)):** no new pre-zq3
spec, sim or codec work; zq3 work, and making one run finish, comes first
(harness hardening, resume from the last released test, delta fill reviews);
the first wiring wave (R10 `wy4`, then R11 `xy4`) starts now behind
off-by-default configuration instead of waiting for all of T1-T11; W1 `zz4`
followed R20-R22 on 2026-12-17 (first slice, off by default).

**Milestones:**
- zq3 high-water mark: **T1-T4, T6-T10 and T11 (host-exchange, weaker)**
  ([r40](docs/lab/results/20261216-zq3-r40/README.md), 2026-12-16): every
  planned step except the deferred T5 ran and held in one run, with T7's
  first pass. The previous mark was r36's T1-T4, T6, T8-T10
  ([r36](docs/lab/results/20261215-zq3-r36/README.md), 2026-12-15); the
  mark is per run (docs/Direction.md).
  [r39](docs/lab/results/20261216-zq3-r39/README.md) (2026-12-16) counted
  T11 for the first time, as "K04 (host-exchange, weaker)"; it reached
  T1-T4 and T8-T11 (weaker) in one run but not T6 (unrun after T7 failed
  on R39-1, a harness defect). In r36:
  T1-T4 passed and were released. T6 passed (first time). T9 reached its
  expected classification, T10 FENCED as accepted, and T8 showed the
  guest-side K04 refusal. **T11 ran but was vacuous** (w25, 2026-12-15,
  [correction](docs/lab/results/20261215-zq3-r36/README.md#correction-2026-12-15-task-w25-t11-was-vacuous)):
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
  [r38](docs/lab/results/20261216-zq3-r38/README.md) (2026-12-16) did not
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
  ([note](docs/lab/R38-3-recall-blocked-domain.md)). The r39 candidate
  `9cd7f951…` (below) carries it, and zq3-r39 used the 70 s wait before
  T9's re-read; the fence did not fire there, so it is still unexercised
  on the lab.
  [r37](docs/lab/results/20261215-zq3-r37/README.md) (2026-12-15) did not
  move the mark: READY and `usable` passed in live mode, then T1
  `credentials` failed after 49 s with a guest `EAGAIN` on a
  `create-exclusive` that left no host claim, reportedly about 0.07 to
  0.24 s after an m0 RELEASE recall started (R37-1, probably a product
  defect of the same class as R34-1; timing corrected by r35); Rocky was down 7 min 53 s. Before r36 the mark was T1-T4 (r28 on 2026-11-30,
  r30 on 2026-12-11). r31 and r33 stopped at T2 on harness transport and
  probe defects.
  [r34](docs/lab/results/20261214-zq3-r34/README.md) (2026-12-14) did not
  move it: T2's case passed and was correlated, but its release failed with
  a guest `EAGAIN` (R34-1).
  [r35](docs/lab/results/20261215-zq3-r35/README.md) (2026-12-15) did not
  move it either. It stopped in Phase 3, before `stop-rocky`, with no case
  run and Rocky never stopped. The 025 pod preflight found that T7's
  `podman run` argv puts every option after `--rootfs PATH`, so crun tried
  to exec `--read-only` (R35-1, a harness defect). h25 fixes the argv
  (the rootfs path is now the first positional, right before python), drops
  `w0`'s `--dns=none` (podman refuses it with `--network=none`), and stages
  podman's `/etc/mtab` link in the rootfs manifest, checked with real
  rootless podman on the workstation.
  **zq3-r36 filled 2026-12-15, reviewed GO-READY and run the same day** ([filled plan](docs/lab/results/20261215-zq3-r36-filled-plan/README.md)):
  the zq3-r35 fill refreshed and fixed at pin commit `2eb1b46d`, same
  candidate `9d4d5af8…`, h25's `pod_fixture.py` `682cdfcb…` (expected pod
  rootfs digest `4591e6a2…`, 83 entries), fresh volume, f3 modules
  fusefs 29/fdescfs 30 with a reload on every early stop; starts at T1.
  R34-1 is **not fixed and its cause is
  unproven**. The failing call was the release's payload `stat`, before
  the retention record was consumed (r34 `stdout_events` 12 and the
  published `'sync'` detail). The leading
  candidates are the kernel's silent `-EAGAIN` exits (PM-1). Task 225
  ([note](docs/lab/R34-1-release-eagain.md)) added diagnostics:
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
  The first standalone 025 rehearsal on stock Rocky ([record](docs/lab/results/20261214-zq3-rehearsal/README.md), 2026-12-14) passed dispatch, the T8-form lock line and the `rocky` hold. The pod, snapshot and phase-probe legs needed a fill's staging; r35 ran the pod leg before `stop-rocky` on 2026-12-15, and it found R35-1. The snapshot and phase-probe legs have still not run on the lab. Rocky labels 9p `nfs_t`, and `container_t` may use it via `virt_use_nfs` (on), so PM-3 is probably not a T7 blocker (525).
  From the next fill a run of the same candidate can resume after the cases
  an earlier run released instead of restarting at T1 (z15). Since
  docs/Direction.md (2026-12-14) the high-water mark is per run: it
  counts only the tests that passed and were released in one run, and the
  record names that run.
  From the next fill `gbudget T7` also charges T9 with T10, so a late T7
  yields to T9-T11 instead of costing them the 3600 s guard (725, PM-4;
  committed `tools/lab/guard-budget.py`, measured budget table in the
  [run plan](docs/lab/zq3-run-plan.md#guard-budget-for-a-full-matrix-725-r35-pre-mortem-pm-4)).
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
  options ([run plan](docs/lab/zq3-run-plan.md#t7-cgroup-v2-device-rules-need-cgroup-bpf-a25-zq3-r37-review-d2)).
  T7's two zq3-r38 harness failures are fixed locally (v35, 2026-12-16; not
  yet run on the lab): `pod_fixture.py` starts w0 with `--ipc=shareable`,
  so podman lets w1 join its IPC namespace (R38-1), and the 025 preflight
  now starts both containers, w1 joined to a held w0, so that class fails
  in Phase 3 before `stop-rocky`. For R38-2 the default was taken, with no
  kernel rebuild: the fixture accepts exactly `lo` plus a DOWN,
  address-less `sit0`, and only when the booted kernel's `/proc/config.gz`
  says `CONFIG_IPV6_SIT=y` or `=m` (r38 has it, the orchestrator read the r38 package's resolved `linux/config` on 2026-12-16, which has `CONFIG_IPV6_SIT=y`, `# CONFIG_IPV6_SIT_6RD is not set` and `CONFIG_IKCONFIG_PROC=y`). The verdict records it. The next fill
  re-pins `pod_fixture.py`
  ([run plan](docs/lab/zq3-run-plan.md#t7-shareable-ipc-the-two-container-preflight-and-sit0-v35-r38-1-r38-2),
  [r38 follow-up](docs/lab/results/20261216-zq3-r38/v35-t7-harness-follow-up.md)).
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
  the window ([lines](docs/lab/Run-sheet-passes.md#phase-10-dry-run-past-t4-625-r35-pre-mortem-pm-5)).
- Task 925 (2026-12-14, PM-7): a test pins T10's precondition after T9's
  block. A view lease m0 releases before or after the block leaves `Leases`
  and `Reservations` at 0, and RESTART fences as expected. A lease m0 still
  holds when T9 blocks it is expected to stay: the release exchanges are
  exempt, but the guest's view cleanup worker keeps its leases once the
  blocked session's VIEW_WAIT failed (as zq3-r26 showed). Then T10 and T11
  are unrun, the [run rule](docs/lab/zq3-run-plan.md) records it as the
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
- Task 6z4 (2026-12-17, R20, sim only plus an off-by-default wiring fix): 4r3's acceptance through the real node wiring and the all-origin adapter (concurrent same-volume origins B and C, delayed owner disk, no candidate reads), checked by the concurrent history oracle on 6 seeds; A's Machine now publishes through `normalnode.publishingView`, which records the cut in A's published history before the view shows it (R20-2) and waits for open reads instead of failing `BUSY` (R20-1). Not covered: owner-origin writes, DECLINE, lost receipts, barriers, crashes, handle reads ([spec](docs/spec/Replication-protocol.md#4r3-acceptance-through-the-node-wiring-r20)).
- Task 7z4 (2026-12-17, R21, off by default, cloud container, no lab use; allowed before zq3 by Paul, Direction item 3): async delivery wiring and admin lag observation. `normalnode.ReplicationConfig.Delivery` (nil by default, needs `Enabled`) starts the R16 sender for one volume in a loop: one pass per `Interval` (1 s), each bounded by `PassTimeout`, so a hung peer delays only its pass and `Close` is not blocked (for a `Dial`/`Peer` that honors its context, as R16 requires); a cut pass retries, is counted (`cut_passes`, `last_pass_cut`) and never counts as converged; a local journal read failure stops the loop for good, is reported and never reads as converged. CURRENT and converged are checkpoint facts, not liveness. `Node.DeliveryObservation` copies the last pass (D6 vector per replica lifetime and held stream) without waiting for peer I/O, and `Node.AdminReplicationLag` serves it as the admin `replication-lag` Read operation when given to `admin.Config.ReplicationLag` (nil by default: the name stays unrecognized, denied and audited as before; status replies unchanged). Tested in-process: an offline replica falls behind while the origin appends, catches up after it rejoins, and the lag read through a real admin socket returns to zero. Review round 1 (BLOCKED on untested stop and cut-pass paths): tests now inject a failing and a blocking held-journal read, Close during a blocked pass, the unready node, observation copies and state names; a stopped loop's observation no longer reads converged (found by the new test); nine mutants killed (M1, M2, M3, M4b, M5, M12, M13, M14, M15). Review round 2 (BLOCKED on a -race flake of the cut-pass test, whose 10 ms deadline cut the catch-up itself): the test now converges under a 300 ms deadline and only the blocked read hits it (30/30 under -race); a cut is now decided by the pass context, so a source's own wrapped DeadlineExceeded stops the loop (red first: 18 562 passes retried as cuts); `PassTimeout` zero is pinned as the interval; the forward-progress floor (deadline above session open plus one batch) is documented. Gaps: no `Dialer` over the normal 3.0 socket and no R15 receiver started by the node; `daemoncli` sets neither `Delivery` nor the admin hook, so no daemon command runs it yet (R22/W1). Default daemon path unchanged; zq3 and d45 keep their pinned candidates ([spec](docs/spec/Replication-protocol.md#async-delivery-wiring-r21)).
- Task 8z4 (2026-12-17, R22, off by default, cloud container, no lab use; allowed before zq3 by Paul, Direction item 3): readiness gating and the 7r3 sim acceptance. `ReplicationConfig.Readiness` (nil by default, needs `Enabled`) attaches a `ReadinessGate` holding one `recovery.Status` per closure; `Replication.Ready` then also needs the installed closure ServingReady (`ErrNotServingReady` wraps `ErrNotReady`), which closes every inbound path, A's gated reads and `LocalGate` (the local origin's `Submit`/`HandleGrant` and reads to A). Unreported or undefined statuses are never ServingReady; `recovery.Status.Readiness` now fails closed on an undefined phase or hold (red first: an undefined hold under SERVING read ServingReady). With the gate A's READY needs no B (remote O+A continue) and `OwnerOriginReady` gates owner-origin work; the origin's memory recipient is now separate from that dependency set (a defect the new test found in the first draft). `Node.AdminReadiness` serves the admin `readiness` Read operation behind `admin.Config.Readiness` (nil by default: denied and audited as before). `Node.SetDeliveryReplicas` installs a restarted replica's lifetime on the R21 loop. Tests: `TestR22ReadinessAcceptance` (6 seeds; fresh start, O, B and A restarts through the real role wiring, a concurrent reader during O's restart), `TestR22ReplicaRestartCatchesUpWithoutGatingServing`, default-path and fail-closed unit tests, admin off-by-default/read/refusal tests; four mutants killed. Review round 1 (BLOCKED: a stale SERVING status survived the install of a new authority naming a new A incarnation, so C was admitted under the new A with no new report): any install other than the identical authority now forgets the closure's status (red first in `TestNewAuthorityForgetsServingStatus`), and the acceptance installs a new authority after A's restart. Gaps: no daemon command sets the gate, a restart driver or the hook; first-start readiness is undefined with the gate on and fails closed (W1 settles it first: the spec's initial formation, or an explicit recorded one-time initialisation with every member present and proven empty); fsservice unchanged by decision ([spec](docs/spec/Replication-protocol.md#readiness-gating-r22)).
- Distributed-core parts running in the real daemon: only behind the off-by-default `all_origin`, in `replication-serve` (task 435; exercised in-process over loopback, never yet on the lab): normal 3.0 socket sessions, session READY, the session carrier and the role-state constructors (A's closure over an empty RAM baseline, origins). Nothing is sequenced, published or served there (baseline-only trust, no `Planner`). The R21 delivery loop, R22 readiness gate and W1's formation, promise floor and transition observation are wired in `normalnode` but no daemon command sets them yet, so they do not count. With `all_origin` absent: **none**. All R*, RC*,
  EM* and SN* parts are spec, codec or simulation only.

**Recovery split (2026-12-12/13):** tasks dr3, er3, fr3, gr3 and 8r3 were
split into RC01–RC22 (plus RC02b) and W1–W4. All 23 pre-zq3 parts are merged:
specs for promises and positive domain close, the crash-transition controller,
promotion and returning owner, full restart and accept-loss, and v3 release,
resync and closure checkpoints (RC01–RC05, RC02b); the extended AllOrigin TLA
model (RC06); and Go state machines with sim scenarios F01, F02, F04, R01,
R04, R06–R10, D04 and D05 in `internal/recovery/*`, `internal/retention`,
`internal/checkpoint/closure`, `internal/coord` and `internal/replication/*`
(RC07–RC22). Simulation only: nothing is wired into fsservice, normalnode or
the daemon. The wiring and lab parts (W1–W4) wait for the zq3 gate.

**Layer-3 SN01 (2026-12-13):** Simulation.md now defines the R02, R03, R05 and F03 sim step lists, the role-rotation/three-primary/concurrent-cell matrix and the random runner's seed record and minimised history (spec only; suites are SN03/SN05/SN06/SN07, F05 is EM18).
- SN05 (2026-12-13, sim only): the R05 suite runs C behind a Bulk-only partition through sustained writes and A's crash; A' re-derives C's obligations, and C converges byte-exact against an external record (8 seeds × 3 rotations plus a CC cell); the dropped-obligation, release-owed and install-from-ram negatives are refuted. Not yet modelled: owner-origin slots and writes after the owner change.
- Task j15 (SN03, 2026-12-13, sim only, pre-zq3): simtest R02 (`a2` Lose through the real R19 restart machine, `c1` with rotation and CC cell, `c3` PUBLISHED replay, `c4` lost reply then A crash, remote `b1`) and R03 (RC02b PARTNER backfill, classes none/w-head, 8 seeds × 3 rotations) pass the oracle with their negatives; `a1`, `a3`, `a4`, owner-origin `b1`, `c2`, R03 owner-* classes, `B'=B` and the three-primary cell are owed ([Simulation.md](docs/spec/Simulation.md#r02-kill-before-local-sync-after-one-branch-after-a-lost-reply)).
- SN02 (2026-12-13, sim only): simtest rotates A/B/C and hosts several closures on shared machines/bus; R01/R04 run 8 seeds × 3 rotations, R06 is one three-closure world.
- SN07 (2026-12-13, sim only): `mage simFaults` runs a seeded random-fault runner over the simtest world (hold/drop/duplicate/lost reply/origin crash/ledger pause), writing byte-reproducible `homelabfs.sim-faults/1` records and minimised failing histories; `mage simSuites` runs the deterministic R/F set; CI unchanged (owner's call).
- SN06 (2026-12-13, sim only): F03 runs in simtest (`coordfault.go`, `trace_f03_test.go`): etcd-only then replication-only partition at A, B and C on 8 seeds × 3 rotations plus the three-primary world, with the four negatives refuted; F05 is simulated by EM21.
- SN11 (2026-12-13, sim only): `simtest/trace_s02_test.go` runs S02 over 8 seeds (coord `RestoreRevision` hook, RC17 rollback, floor/authz/namespace refusals, L2 `registry-rollback`, G2 recovery, refuted mutant). The reissue-at-or-above-the-floor gap is closed by v15 (next line); authz still does not bind DATA records to the authority.
- v15 (2026-12-13, pure code + sim, pre-zq3): retirement at kind 19 closes the S02 gap. A node installing a kind 19 writes `retired.hfsr` for each volume of the superseded authority (`promise.Store.Retire`, Takeover.md P1d) and then refuses every authority and promise of that generation over those volumes at any epoch; other closures on the node are untouched. `TestS02ReissueAtOrAboveFloorRefused` passes below, at and above the floor on 8 seeds. Calling `Retire` from the node wiring is W2.
- z15 (2026-12-14, lab tooling, Direction item 2): a zq3 run of the same candidate can resume after the T1-T4 cases an earlier run released: the batch plan's optional `resumed` list pins each case's releasing run (its `plan.json` and `state.json`); the controller refuses a non-prefix, another candidate/installed manifest/probe, or a case not `released` there, dispatches only the remaining cases (none, then straight to T6-T11), and state, `check` and the T9/T11 records say which run released each case; every per-case check, stop rule and the reviewed-fill rule are unchanged ([procedure](docs/lab/zq3-run-plan.md#phase-10-gate-matrix-b-inside-the-window)). Local tests only; the next fill re-pins `controller.py`, `correlate.py` and `fill_plan.py`.
- y15 (2026-12-13, lab tooling, R33-1): the retained9p controller's guest and jump SSH keepalive is now 10 s × 6 (a pause under 60 s survives, loss declared by about 70 s, inside every dispatch bound) instead of 3 s × 1, and every dispatch writes a token-free `transport.json` (exit status and signal, last stderr line, dispatch-to-end and silent seconds, the last stdout event's allowlisted fields) so an uncertain dispatch is diagnosable without reading `stdout.log`; lost transport stays uncertain and is never replayed. Local tests only; the next fill re-pins `controller.py`.
- Task 025 (2026-12-14, lab tooling, Direction item 2): a pre-window dispatch rehearsal, [`rehearsal.py`](tools/lab/retained9p/rehearsal.py). It runs against the running stock Rocky, with no stop and no host change beyond the sheet's own. The dispatch leg sends a `guest.py` request through the controller's own argv and `bounded_child` (f3 jump, keepalive, `transport.json`); the real `guest.py` must refuse it at its boot check. A silent hold must then survive. The phase-probe leg runs on f3 after the Phase 4 observer enrol: the runtime's exact `execProbe` argv and `installed.py` must reach the probe. Any fail blocks `select`/`stop-rocky` (new passes `p1-rehearsal`/`p4-rehearsal`, [procedure](docs/lab/zq3-run-plan.md#pre-window-dispatch-rehearsal-task-025-fills-after-zq3-r34)). It applies to fills after r34 and has run in local tests only, not yet on the lab. Round 2 (r35 pre-mortem) adds, still without a Rocky stop: hold 320 s instead of 150 s, plus the same hold through session.sh's `rocky`; T8's lock-probe line on stock Rocky under its own prefix (rc 10, T8's refusal); an opt-in `pod_fixture.py preflight` (runtime pins, rootfs, one no-op `podman run --rootfs` without the m0 bind) and a read-only `selinux` query (evidence for PM-3); `host_snapshot.py --label rehearsal` on an f3 scratch directory. New passes `p3-rehearsal-lock`/`-pod`/`-hold`/`-snapshot`. The Phase 10 dry run stays with task 625.
- Task 125 (2026-12-14, lab procedure, Direction item 2): delta fill reviews. [`tools/lab/fill-delta.py`](tools/lab/fill-delta.py) `BASE NEW` prints the diff from the last fill that passed review: pins after the run-ID rename, the sheet diff, the facts file names, the tools stat, the plan's procedure diff and its full status-block diff. A full review is still required for a new candidate, a new kernel (custom or stock), a new run scope, a plan change outside the status blocks, a changed "must also" obligation in a status block, or a base fill that is not GO-READY, and whenever the tool cannot decide. The rule and the delta-review checklist are in [zq3-run-plan.md](docs/lab/zq3-run-plan.md#fill-review-full-or-delta-task-125). Every fill is still reviewed before a run. Nothing is pinned by the r34 fill.
- Task d35 (2026-12-15, harness tooling): `tools/integration/linux9p/build.py` `tree_bytes()`, the disk-budget sampler that runs while make writes the tree, now counts a file or directory that make deleted between the listing and the stat as 0 bytes instead of crashing (an r38 candidate object check failed this way once; the retry passed). Other stat errors and a missing budget root still fail closed. No package or pin holds build.py's hash: the r38 candidate is unaffected, and the vz3 evidence hash stays as recorded.
- 825 (2026-12-14, product, r35 pre-mortem PM-8, the R33-1 class in the daemon): the daemon's guest phase-probe SSH keepalive is now 5 s × 2 instead of 2 s × 2, so a guest pause under the probe's 10 s bound no longer fails as `GUEST_PROBE:SSH` (and no longer eats a VIEW_ACK's retry budget); a longer stall still ends at the bound as `TIMEOUT`, timing budget and retry rule unchanged. Local tests only; changes `homelabfs-daemon`, so the zq3 candidate must be rebuilt and re-qualified before r35.

**Replication split (2026-12-12):** tasks 4r3, 5r3 and 7r3 were split into
R01–R22 (plus R02b). All 18 pre-zq3 parts are merged: the specs (R01, R12,
R17), the normal3 control and lifetime codecs (R02, R02b), the OriginSource
rollover, cursor and torn-tail repair (R13, R18), and the role machines and
harness in `internal/replication` and `internal/recovery` (R03–R09, R14–R16,
R19). They are Go and sim tests only; nothing is wired into fsservice or the
daemon. R10 and R11 started behind off-by-default configuration (Direction
item 3); R20 (sim acceptance, task 6z4) passed in sim on 2026-12-17, R21
(task 7z4) and R22 (readiness gating and the 7r3 sim acceptance, task 8z4)
landed off by default the same day; W1 follows.

- **SN10 (task 315, 2026-12-13, pre-zq3):** `internal/snapshot/restore` validates a restored recovery set before anything is offered (seal, `CUT`/`RELEASED` bindings, allowlist, hold-acks, inventory, received GUIDs, gated private targets, closure checkpoint and streams, coordination digest) and routes one stopped replica to catch-up or the whole stopped closure to rollback, refusing a live sibling or an unknown daemon state; the RC17 `RESTORE_BASELINE` entry point (`loss.PreviewRollback`, `restore-baseline` approvals, guarded offer) is implemented; the S01 sim passes on 8 seeds; not wired.
- **SN09 (task 215, 2026-12-13, pre-zq3):** `internal/snapshot` encodes normal3 kinds 24 `SnapshotBarrier`, 25 `SnapshotHoldAck` and 26 `BackupRelease` (golden vectors; HFSNREC union registration deferred), the pin rule and the recovery-set manifest/seal/inventory JSON; `internal/snapshot/barrier` runs B0–B5 (gate, `closure.Capture` cut, `SNAPSHOT` pins, hold-acks under deadlines, release) on a synced `vfs` log, crash-tested at every step boundary on `vfs.Simulator` (no second capture, no early release, aborted sets keep pins), retries a failed gate reopen (review round 1); `internal/admin/snapshot_codec.go` adds the request/allowlist/hold-ack/status codecs; not wired (admin server, I6 gate, kind 26 operation pending).
- **SN08 (2026-12-13):** `docs/spec/Backup-policy.md` specifies the snapshot barrier admin ops (deadlines, restart aborts the gate but keeps pins), hold-ack, recovery-set manifest, allowlist schema and backup-release record (normal3 kinds 24–26), resolves the recursive-parent rule, routes intentional rollback through a `RESTORE_BASELINE` offer into the RC17 steps, reserves the ops unadmitted in `Administration.md`, and writes the S01/S02 step lists into `Simulation.md` (spec only).
- **X01 (2026-12-13):** `docs/spec/Normal-format.md` has a normal3 kind registry reserving 20–23 (lz3), 24–27 (or3), 28–29 (nr3 EM20) and 40–55 (8w3); `internal/retention/category_map.go` maps `retention.Category` to the E4 wire tags explicitly (spec and Go only).
- **Emergency split EM24 (task u05, 2026-12-13, pre-zq3):** decides G8 in `Administration.md` (recovery administrator = a dedicated kernel peer UID listed in the new `admin.Policy`, never the daemon UID; each level admits exactly its listed UIDs) and adds `admin/emergencyadmin/emergency_codec.go`: strict request, plan (wraps the exact EM04 kind-2 object), approval (kind 5 field for field), replay guard and audit codecs for `hfsctl emergency`; codecs only, admin1.0 still denies recovery dispatch (EW1); after review round 1 duplicate and null refusal is tested directly and the spec separates the admin and plan `policy_sha256`.
- **Emergency split EM02 (2026-12-13, pre-zq3):** `internal/journal/emergency` decodes the `HFS2OBJ` envelope, `ObjectRef`, bounded primitives, `Budget` and Approval (kind 5); the spec generator's 25 vectors are committed as testdata. Codec only, nothing wired.
- **SN14 (task 615, 2026-12-13, pre-zq3, spec only):** `docs/spec/Preferred-owner.md` names placement D9 (policy) and D10 (handoff acceptance), pins dedup/credit numbers, a 5 s bucket clock tolerance and verified continuous counters, and defines the control-root attempt record; `Normal-format.md` specifies record kinds 20–21 (placement manifest, owned acceptance) and control kinds 20–22 (summary, transfer request/chunk); no code, no TLA delta.
- **SN16 (task 815, 2026-12-13, pre-zq3, Go only):** `internal/replication/sequencer` exports old A's RAM view (cut K, issued frontier, claim and result tables, holders) and imports it at A' after checking the kind-20 and E6 transfer-image rules; `memory.PlacementVerifier` releases old A's RAM only after the target's durable kind-21 owned acceptance. No codec, controller or wiring.
- **SN17 (task 915, 2026-12-13, pre-zq3, Go and sim only):** `internal/placement/handoff` runs the five-phase preferred-owner handoff (HFSNPLA attempt log, intent before effect, same attempt on resend, verified evidence, RC10 reserve/activate, cooperative-only RC08 close, lost transfer falls through to crash recovery and never reopens); `simtest` hands A to C with W writing throughout, passing the history oracle on 8 seeds × every crash point and an interrupted transfer; review round 1 bound every attempt record to its closure (`Closure` after `Cluster`, checked at load); nothing wired.
- **SN15 (task 715, 2026-12-13, pre-zq3, Go only):** `internal/placement/count` adds host-scoped request counters (identity dedup, 1-minute buckets, participant vectors, credits and incomplete flags), the HFSNCTL kind-20 summary codec and a collector rejecting replayed, old-launch, late and future summaries; `internal/placement/policy` adds the pure D9 rule (128/32/25%, ties keep A, eligibility, outside-R report-only, 3 rounds, tenure, cooldown); nothing wired, no checkpoint file.
- **EM08 (2026-12-13, pre-zq3):** `internal/compat` negotiates exact descriptors (1.0 greeting, `HFSNCAP`, `HFSWIRE2`), refusing downgrade and unknown features, and binds each to one session (a `transport.Negotiator` implementation); `transport/emergency_codec.go` encodes the E2 2.0/2.1 Hello, greeting and messages 1–5 with independent goldens and fuzz. Codec only, Endpoint default unchanged.
- **EM20 (task q05, 2026-12-13, pre-zq3):** normal3 kinds 28/29 (`PlacementTransition` for move/admit/re-install, D's `PlacementReadiness`, minor 3) with goldens and graph rules, static config v2 (admission only, no R), and coord policy format 2 (R mirror of 3–4096 nodes, placement/admit authorization, triggers 4/5); v1 config and policy format 1 bytes pinned unchanged; after review round 1 every graph and policy rule has a negative that fails when the rule is removed, and an admitting D is registry-admitted but outside S before `I4`; codecs only, nothing wired (EM21).
- **SN23 (task f15, 2026-12-13, pre-zq3, Go and sim only):** `internal/origintxn` drives the all-origin transaction phases (kinds 40–53) through the P1–P7 exchange under one closure reservation, with view barrier, cancel and retry dedup; the simtest suite `trace_txn_test.go` mirrors the OriginTransactions traces over 8 seeds × 3 rotations and refutes the Negative behaviours. Not wired into serving; decision takeover is SN24.
- **EM21 (task r05, 2026-12-13, pre-zq3, sim only):** `internal/recovery/placement` is the unwired placement move controller (admit D, move one replica, re-install) on the RC09 controller with the `PLACEMENT`/`ADMIT` step sets, racing on the RC10 reservation (triggers 4/5 now accepted); sims M01 and F05 pass in simtest with a real catch-up at D; review round 1 added the P2 head-hash comparison against D's durable copy, the X-fence assertion after `I4` and re-install over a stuck `ADMIT` attempt ([limits](docs/spec/Simulation.md#em21-implementation-of-m01-and-f05)); no daemon wiring, no lab run.
- **SN24 (task g15, 2026-12-13, pre-zq3, Go and sim only):** transaction closure takeover: `selection.SelectTransactions` gives one verdict per transaction from the recovered cut (a PREPARED but undecided one is aborted in a new term, a selected decision is never reversed), `transition.Discover` is D1's dependency closure, `checkpoint/closure` accepts `Decisions` only through the typed `VerifyTxnGraph` graph, `retention.TransactionPins` derives HOME/TRANSACTION/RESULT pins, and `simtest/trace_txn_recovery_test.go` crashes the controller at every failpoint with a transaction in flight; nothing wired, and no successor engine writes the resumed phases yet (W7).
- **SN20 (2026-12-13):** spec only, unimplemented. Transaction byte layouts are normal3 kinds 40–53 (54 reserved for anchor retirement, which stays fail-closed), with phase rules and a TLA mapping in `docs/spec/Transactions.md`, public 1.1 cross-volume claims, and a new all-origin engine package; legacy `internal/transactions` is unchanged.
- **Emergency split EM06 (2026-12-13, pre-zq3):** `internal/journal/emergency` encodes checkpoint/acceptance, coverage and obligation types and objects 10–20 (checkpoint, archive, snapshot, retrieval, retention, final cut, exit prepare/committed, replacement, publication, migration) in 2.0 and 2.1 plus the major-2 `format.json` marker, with independent fixtures, the spec acceptance/historic-E asserts and fuzz. Codec only, nothing wired.
- **Emergency split EM12 (task i05, 2026-12-13, pre-zq3, sim only):** `internal/emergency/activation` drives PLANNED through EMERGENCY_ACTIVE on the EM11 registry (plan and approval check, LaunchEvidence through the refusing-by-default verifier with continuing guard coverage, all-origin selection into Selection and `E_IMPORT` bodies, resume by transition UUID). Sim E01 covers every refusal leaving all stores unchanged and a crash at every write resuming the same attempt.
- **Emergency split EM03 (2026-12-13, pre-zq3):** `internal/journal/emergency` adds tagged `RecordRef`/`AuthorityRef`/`RequestID2` (2.0 and 2.1 normal3 forms), EmergencyAuthority (kind 1), successor descriptors and the pre-path `MayRegister`/`RouteIdentity` predicates; 2.1 vectors committed. Codec only, nothing wired.
- **SN25 (2026-12-13, pre-zq3):** `internal/txconformance` has 21 multi-mount transaction and alias cases with an external anchored-ID/result oracle; they pass against an in-process fake and refute six planted defective fakes. The `CrossMountPOSIX` EXDEV cases pass on a plain local cross-filesystem baseline only; running them on the Linux FUSE matrix moved to W8 (task u15). The FreeBSD plan `tools/lab/native-txn-plan.md` has not been executed (W8).
- **SN13 (task k15, 2026-12-13, pre-zq3, Go and rules only):** `internal/metrics` derives the Observability.md families from `recovery.Status`, `admin.Status`, frontier records, `retention.Report`/`delivery.Lag` and SN15 rounds/summaries, with a hand-written exposition encoder, strict parser, 16-origin cap, 2048-series budget and 1 MiB reply bound counted in `homelabfs_metrics_dropped_series_total`, plus the bridge merge (`node` label); `docs/ops/alerts/homelabfs.rules.yml` passes `promtool check rules`/`test rules` with a unit test per alert; bridge rejections carry typed faults (review round 1); not wired, not installed.

- **SN26 (2026-12-13, pre-zq3, spec only, owner decisions pending):** `docs/spec/CSI.md` drafts all-origin CSI publication (roles, access modes with RWX independent of the preferred owner, colocated-host ServingReady, generation-scoped publish/unpublish, P2 multi-volume pods, cache-domain (one staged guest 9p mount) and permission generations binding every publication, with only RO views of a UUID sharing a guest before k04/vz3, RWO moves via cooperative release or a fence that only the HomelabFS controller submits, host API mTLS and RBAC scope, K01–K05 handling) with defaults D1–D6 decided under delegation; `Kubernetes-and-migration.md` no longer moves ownership on publication.
- **Emergency split EM13 (2026-12-13, pre-zq3):** `internal/emergency/gate` adds the pure boot decision (designated current launch → `RECOVERING_EMERGENCY`, other members barred, missing/corrupt/rolled-back control or guard refuses) and an emergency `transport.Authorizer` that refuses every normal stream kind, admits only grant-bound transfer/report kinds also listed by the etcd mirror (`coord.Policy.CheckRecovery`) and closes sessions on install by incarnation pins (a later grant can still connect); loopback-tested with a barred peer holding a valid registry entry and with normal → emergency → grant. Installed by nothing yet.
- **Emergency split EM14 (task k05, 2026-12-13, pre-zq3, sim only):** `internal/emergency/local` adds the local-only protection predicate (frames, dependencies, E_PROTECT and a protected witness all synced before a completion; any storage failure or ENOSPC gates without success) and the survivor restart that replays the selected manifest plus the proof chain, never an applied tree or a shorter stream, with sim E02 (`go test ./internal/emergency/local -run E02`); not wired into serving, no lab run.
- **Emergency split EM16 (task m05, 2026-12-13, pre-zq3, sim only):** `internal/emergency/exit` takes an approved exit from EXIT_INTENT through PAIR_DURABLE, NORMAL_REQUIRED and EXIT_COMMITTED: two exact-launch PairReceipts for F, coordination rebuilt as a new coord-memory lineage, normal3 successors installed through `transition.InstallLocal`, a persisted exclusion set, and gates opened only after both nodes durably record EXIT_COMMITTED. Sims E03 (exit half: a crash at every step, one receipt, wrong B incarnation, partial MODE_INSTALL, two closures) and M02 pass (`go test ./internal/emergency/exit -run 'E03|M02'`). Review round 1: multi-closure receipts matched by checkpoint, and the spec decides that an exit publishes no form-2 LaunchEvidence. Not wired, no lab run.
- **Emergency split EM11 (2026-12-13, pre-zq3):** `internal/emergency/registry` is the host-side singleton control registry: exact-predecessor CAS of Control with phase, plan/approval, generation/designated, namespace serial/`deny_v1` and append-only grant/revocation rules, a signed RegistryFrontier that a restored older CURRENT cannot lower (lost continuity blocks for good, no file created on boot), memory and `vfs` stores (the `vfs` store crash-tested at every sync boundary, the memory store by failure injection), the emergency-side `loss_hold`/policy-mode check over `coord`, and a real `recovery/loss.Emergency`; G5 decided in `Emergency.md`. Simulation only, nothing wired.
- **Emergency split EM04 (2026-12-13, pre-zq3):** `internal/journal/emergency` adds the control objects Plan (with the D9 `loss_hold` observation), Selection, Control, Grant, LossIdentity, LaunchEvidence (production verifier refuses), Revocation and RegistryFrontier in 2.0/2.1, plus the 50-byte `HFS2PTR` pointer, with goldens and fuzz. Codec only, nothing wired.
- **SN22 (task e15, 2026-12-13, pre-zq3):** `internal/normalpublic` implements public format 1.1 (`HFSPUB01` minor 1): `Binding.Cross` participant vector and immutable coordinator binding, `Ledger.Bind`, participant-wide dependencies and a fail-closed `Transactions` verifier boundary for kinds 42/43/44/53 until SN21; 1.0 bytes, floors and gaps unchanged; no serving path.
- **Emergency split EM15 (task l05, 2026-12-13, pre-zq3, sim only):** `internal/emergency/admit` turns an admit plan into one plan-derived recovery-only grant on the registry, revokes persist-first (sessions closed, transfer pins kept until explicit reconciliation), revalidates grant and incarnation on reconnect and restart, and gives the peer a receive/report-only session that quarantines divergent old suffixes first and stages baseline (new stage-only `receiver.StageResync`) and suffix privately with coverage from verified durable files; sims `E03Admit*` and `SEC05*` cover a crash at each grant and revoke step. Nothing wired.
- **Emergency split EM17 (task n05, 2026-12-13, pre-zq3):** `internal/emergency/retain` adds the stop-writes ledger (whole-closure completion forecast, refusal before `stop_at`, protected and control reserves, no COMMIT abort), obligation carry checks, complete archive/retrieval verification (reread of every file, live holds and keys) gating `internal/retention`'s trim executor under its lease, and the disk-loss outcome; sim E04 passes with its negatives. Simulation only, nothing wired.
- **Emergency split EM05 (2026-12-13, pre-zq3):** `internal/journal/emergency` adds journal 2.0/2.1 frames (`/v2/` segment paths, mode+AuthorityRef prefix), transformation T for the inherited kinds, emergency kinds 128–133 and `VerifyEmergencyGraph`; v1 Evidence frames decode through the unchanged v1 decoder. Codec and verifier only, nothing wired.
- **SN21 (task d15, 2026-12-13, pre-zq3):** `internal/journal/record/normal_txn*.go` encodes kinds 40–53 in `HFSNREC` 3.3 with golden vectors and a fuzzer, and the separate `VerifyTxnGraph` checks the acyclic typed graph, the P1–P7 protection of each phase grant and G-T1–G-T11, each rule with a graph negative that asserts its own error (every review mutant of rounds 1–2 now fails a test, except the G-T7 `Adopted` ID clause, which needs two transactions in one graph); `VerifyNormalGraph` returns Unsupported for kinds 40–53 (a kind 54 ref fails earlier as unknown), and the grant and `Decisions` refusals are unchanged. Codec only, nothing wired.

**Implemented and under test**

- **Fence artefact formats (SN18, 2026-12-13, pre-zq3)**: `native-vm-stop-v1` UUID, form-1/form-2 request and attestation bytes, allowlist and broker store pinned in Takeover.md; `internal/fencebroker/codec` adds golden-vector codecs and a fail-closed Ed25519 `fence.Verifier` (no broker or lab use yet).
- **Fence broker machine (SN19, 2026-12-13, pre-zq3)**: `internal/fencebroker` adds the resumable `native-vm-stop-v1` broker (allowlist/plan/collateral admission, tombstone before stop, 120 s/10 s/3 budgets, UNKNOWN keeps `fence.ServingGate` shut, rejoin inhibition, audit) with fake-executor tests; the SSH executor and lab use are W9.
- **Local single-node Go core**: shared filesystem types and lifetime primitives,
  the versioned journal codec and verified segments, stable-ID backing storage,
  the apply engine, a bounded local filesystem service (journal-first mutations,
  gated reads, Unix permissions, handles and advisory locks), immutable
  checkpoints, a restricted FUSE adapter, rooted local I/O with a deterministic
  crash simulator, named failpoint injection, authenticated peer transport
  framing, coordination clients (etcd and simulation backends), static cluster
  membership/lifetime validation, commit-decision validation against the
  journal ledger, durable normal-node startup ordering, and the local daemon
  CLI. None of these grant cluster serving authority.
- Task 705 (EM01, 2026-12-13, pre-zq3, spec only): the `Emergency-format.md` EM01 addendum composes emergency mode with normal3 as format 2.1 (normal3 `RecordRef`/`AuthorityRef`, all-origin `History3`, no v2 normal frames, normal3 exit successors with a barred set, kind-10 vs closure-checkpoint roles, Plan-bound `loss_hold` observation, test-double LaunchEvidence verifier for sims), settling plan gaps G1–G4 and G12 with new 2.1 vectors and an options block per decision (review round 1); qw3 goldens unchanged; unimplemented.
- Task f05 (EM09, 2026-12-13, pre-zq3, sim only): `internal/compat/inventory` classifies every on-disk version marker (store `format.json`, `segments/` v1 vs `/v2/` vs `origin-v3/` incl. anchors and preserved torn evidence, checkpoint manifests, CURRENT forms, control bindings) as SUPPORTED/UNSUPPORTED_VERSION/FOREIGN/CORRUPT through a read-only `fs.FS`; a cross-version golden matrix and sim M03 (`internal/compat/simtest`, runs 1–7, pools SHA-256-identical) pass; nothing wired (EW2).
- Task d05 (EM07, 2026-12-13, pre-zq3, spec only): new [Versioning.md](docs/spec/Versioning.md) lists every versioned surface (journal v1/normal3/E2, transport 1.0/3.0/E2 HELLO, `HFSNCAP`, store and checkpoint markers, CURRENT pointers, admin, coord, static config) with reader, accepted versions and refusal, and decides G7 (one listener, dialer's first HELLO picks the family, exact match, no fallback), session readiness binding, import validators, whole-unit upgrade, no downgrade and foreign identity; sim M03 defined in Simulation.md; after review round 1 the E2 HELLO carries the 48-byte layout (registry revision) before `HFSWIRE2`, a handshake refusal is classified only by the side that read the version, and normal3 minors are per kind; round 2 fixes the E2 message cap to min(both `maximum_message`, negotiated limit − 148); unimplemented (EM08, EM09).
- Task p05 (EM19, 2026-12-13, pre-zq3, model only): `spec/tla/Placement.tla` models the nr3 fourth-node admission and one-volume placement move (catch-up, readiness, I6 quiesce, I4 fenced switch checked by replica receipts per epoch, crashes at catch-up and switch, F05 races on the closure reservation); 25 profiles incl. 8 negatives pass under an unpinned TLC build, AllOrigin unchanged ([results](spec/tla/Placement-results.md)).
- Task g05 (EM10, 2026-12-13, pre-zq3, model only): `spec/tla/EmergencyAllOrigin.tla` models all-origin emergency entry (W's unique COMMIT, issued-grant frontier), exit to remote W+A and owner A+B, and the decided emergency-side `loss_hold` check; 14 profiles inside `mage tlaEmergency*`. All 38 pass, but under the current rolling TLC build, not the pinned 1.8.0 jar, which could not be fetched ([spec/tla/README.md](spec/tla/README.md#all-origin-entry-and-exit-emergencyallorigintla-em10)).
- Task x05 (SN04, 2026-12-13, pre-zq3): `internal/recovery/transition` runs `PARTNER` attempts through the 23 RC02b steps (`StepsFor`, `I6`–`I10` codes 102–106, instance-less `I7`, load fails closed on a step outside the trigger set; RC12 actions refuse `PARTNER`), `internal/coord` lets `PARTNER` reserve, and the R10 harness covers `PARTNER` (B lost, A continuous) at all 92 controller and 42 participant failpoints under the oracle; the `WAITING(partner-steps)` hold is withdrawn; real `PARTNER` participant actions wait for W1.
- Task 515 (SN12, 2026-12-13, pre-zq3, spec only): [Observability.md](docs/spec/Observability.md) defines bounded metric names/labels, the five frontiers and origin durable sources, readiness from `recovery.Status.Readiness()`, request and D10 placement counters and alert rules for `Journal-storage.md:113`; listener decided under delegation as an admin-socket `metrics` operation plus node_exporter textfile bridge (no network listener) that merges every volume into one `homelabfs-<node_id>.prom` per node with a bridge-added `node` label (review rounds 1-2), owner answer open; unimplemented (SN13, SN15).
- Task yz4 (RC17, 2026-12-12, pre-zq3): `internal/recovery/loss` implements the accept-loss decision machine (preview plan bound to the evidence report, separate approval token, `L1`–`L7` with intent and completion in a step store, preservation by rename with verified manifests, RC08 fence and RC07 promise at A and B, kind-19 record, namespace set that bars old IDs), `record/normal_loss*.go` the kind-19 codec and graph rules, and `admin/loss_codec.go` the request, plan, approval and audit types; sim R08 blocks with no automatic route, refuses every negative with no change, survives a crash at every step without a second allocation and keeps preserved copies byte-identical; after review round 1 an emergency-active hold ends the attempt and every resume must present the approval persisted at `L1` ([Simulation.md](docs/spec/Simulation.md#accept-loss-scenario-r08-rc17)); simulation only, nothing wired (W2).
- Task vz4 (RC14, 2026-12-12, pre-zq3): `internal/recovery/promotion` implements the RC03 pair choice (eligible set, former B with intact RAM first, preference refused not substituted, PARTNER keeps A), the R01 owner-origin tail plan persisted at A' and B', the R04 fetch plan over `delivery.Derive` and serving gate for a lagging A', and the B-loss head-slot gate and per-closure R06 mapping; `simtest` R01, R04 and R06 sims pass the oracle (sim only, nothing wired; decisions in `Takeover.md` "RC14 promotion decisions").
- Task xz4 (RC16, 2026-12-12, pre-zq3): `internal/recovery/fullrestart` implements the full-cluster cold-restart survey (every node RECOVERING, a report or equivalent from every member of S including outside-R origins, the four cold-reboot exclusion routes, selection only through RC11, RECOVERING/BLOCKED by survey bound), `internal/recovery/evidence` builds the RC04 report and `internal/admin/evidence_codec.go` gives its canonical `homelabfs.recovery-evidence/1` codec (no admin server change); sim R09 (`simtest/trace_fullrestart_test.go`) crashes all five nodes and passes all 120 restart orders with one cut, a delayed A, a restored guard registry and a missing outside origin ([Simulation.md](docs/spec/Simulation.md#full-cluster-restart-scenario-r09-rc16)); simulator evidence only, nothing wired (W1, W2).
- Task tz4 (RC21, 2026-12-12, pre-zq3): `internal/replication/receiver` implements the E5 resync transition: chunked, resumable staging of a pinned closure checkpoint under `replica-gated-v3/`, checked by the RC22 verifier; an install root; install-time seals and RESYNC anchors in the copies (`segment.InstallResync`); an atomic root pointer; then suffix replay through `Ingest`, replacing `StageGatedBase`. Sim D04 (`simtest/trace_resync_test.go`) crashes r at every staging and install boundary under Lose, Keep and Tear and passes the oracle; trim-side D04 steps wait for RC20 ([Checkpoints](docs/spec/Checkpoints.md#e5-resync-transition-and-chunked-resumable-staging)).
- Task 305 (RC02b, 2026-12-12, pre-zq3, spec only): `Takeover.md` RC02 addendum scopes the R10 steps for a `PARTNER` attempt (23 steps; A keeps sequencer rights and domains, only the old B partner right is revoked, no guest stop), adds `I6`–`I10` (quiesce, origin-close, promise, seal, recovery; codes 102–106) so the promise and every frame embedding it come after A quiesces, withdraws the `WAITING(partner-steps)` hold, and (review round 1) amends RC01 P6 for `PARTNER` (close by revocation and by issuer exhaustion, carried views, gate before `V1`); the controller steps and R10 coverage are implemented by SN04 (x05), real participant actions are not.
- Task wz4 (RC15, 2026-12-12, pre-zq3): `internal/recovery/rejoin` implements the returning former A or B (RECOVERING, per-frame REQUIRED_SOURCE/COVERED/DIVERGENT_SUFFIX/CONFLICT classification against the successor cut, quarantine on conflict, catch-up, no failback: A refused, B' only after catch-up) and `segment.QuarantineOriginSuffix` preserves a divergent suffix unchanged under `origin-v3/divergent-evidence/` (crash-safe, stream continues under the new launch); sim R07 (`simtest/trace_rejoin_test.go`) returns A after activation, catches up the predecessor history (binding derived from the successor's predecessor hashes) through the real R15 receiver and R16 sender and passes the oracle; catch-up of successor-configuration streams and post-activation writes waits for W1; with an auto-failback refusal and a conflict-quarantine negative ([Simulation.md](docs/spec/Simulation.md#returning-former-owner-scenario-r07-rc15)); not wired.
- Task uz4 (RC13, 2026-12-12, pre-zq3): `internal/replication/simtest` adds the R10 transition harness: one A crash per run with interleaved origins and the last slot in each of the six seeded boundary classes, the real RC09 controller on a crashable control root with RC10 reservation/activation and RC11 selection, crashes at all 104 controller and 76 participant failpoints for `SEQUENCER` and `COLD` plus a torn controller log at the first step of each phase, checked by `CheckConcurrentHistory`, one reservation/activation/opening of service, no repeated side effect, no lost history and one restart per crash ([Simulation.md](docs/spec/Simulation.md#transition-crash-scenario-r10-rc13)); simulator evidence only, participants are harness glue, nothing wired (W1).
- Task mz4 (RC09, 2026-12-12, pre-zq3): `internal/recovery/transition` implements the crash-transition controller skeleton: HFSNTRX record codec with golden vectors, durable attempts/volumes step logs on `vfs`, the 26-step R10 list over six phase-action interfaces with intent-before-effect, same recovery ID on retry, evidence-checked COMPLETE, re-verification on resume, bounded backoff on the injected clock, and a not-wired admin `Status`; a crash at each of the 104 controller failpoints on `vfs.Simulator` resumes the same attempt without repeating a completed effect; fake actions only, nothing wired (RC10, RC12, RC13, W1).
- Task nz4 (RC10, 2026-12-12, pre-zq3): `internal/coord` implements the closure-wide reservation (`Reserve`/`Activate` over `transitions/`, `reservations/`, `activations/`; one transaction per closure of up to 32 volumes with the common P1a epoch/term for every member, supersession enforced in the client, per-volume `Allocate` refused once reserved) in the etcd and memory backends; the shared contract test shows a racing subset and superset leave exactly one winner; recovery authorization only, not wired to any controller.
- Task kz4 (RC06, 2026-12-12, pre-zq3, model only): `spec/tla/AllOrigin.tla` adds an ordered (A', B') pair choice, the partner-replacement profile, a returning former A, an all-node cold boot with every restart order, and accept-loss with permanent old-ID rejection: 6 positive, 5 witness and 6 negative cfgs. Run with an unpinned TLC nightly (the pinned 1.8.0 jar can no longer be downloaded): 25 positive graphs complete (the 21 old ones with unchanged counts), every negative and witness finds its counterexample, `AllOriginRecoveryOwnerOrigin` and `AllOriginReturn` stopped incomplete at the time cap; pinned runs are pending ([results](spec/tla/AllOrigin-results.md)).
- Task fz4 (RC03, 2026-12-12, pre-zq3): spec only; `Takeover.md` now has the all-origin `fr3` rules (pair choice from every member's R, B loss gates owner-origin work plus every later slot behind an owner-origin slot B had not retained, B' from installed R, per-frame classification of a returning A, failback only via `kz3`), R01/R04/R06/R07 restated with their AllOrigin seeds or planned RC06 cfgs; no code or model run.
- Task gz4 (RC04, 2026-12-12, pre-zq3, spec only): `docs/spec/Takeover.md` defines full-cluster restart (gr3), cold-reboot exclusion routes, the canonical evidence report, the `hfsctl recovery accept-loss` plan/approval/audit sequence, generation-scoped request identity (restore-proof identity namespace set) and the normal3 kind-19 loss record, with R08/R09 sim step lists, revised after review round 1; nothing implemented.
- Task dz4 (RC01, 2026-12-12, pre-zq3, spec only): Takeover.md RC01 addendum fixes the all-origin promise site (control-root `HFSNPRM` promise and etcd-derived `HFSNPRC` counter floors, no stream kind), common transition counters and one promise per predecessor, promise order and rollback rule, `VerifyNormalGraph` promise rules G-P1–G-P5, no revived incarnation rights, the per-domain close handshake and separate F04 detected/fence-completed records; F01/F02/F04 defined as sim scenarios in Simulation.md; unimplemented (RC07, RC08).
- Task lz4 (RC07, 2026-12-12, pre-zq3): `internal/recovery/promise` is the control-root promise store (`HFSNPRM` promise and `HFSNPRC` counter floors, P2 order, P3 startup floor; crash-tested at every sync boundary on `vfs.Simulator`), and `authz.SetPromiseFloor` refuses frames and sessions under an authority below the floor, even after `ExpectIncarnation` and across restart, without ever waiting on a store write or etcd read (review round 1); G-P1–G-P5 graph rules (RC07b) and daemon wiring not done.
- Task qz4 (RC08, 2026-12-12, pre-zq3): `internal/recovery/fence` implements the per-domain close (participant persists the promise through RC07 after stopping and draining its appends/syncs/receipts; controller closes OPEN→CLOSING→CLOSED only on `CLOSED(P_k)` or a verified attestation, else UNKNOWN; mounted views attestation-only until G-08) and the `ServingGate` (detection gates reads and completions; detected/requested/withdrawn/completed records kept apart; quorum return never reopens); a gate rebuilt over its log never reopens an unresolved request (review round 1); sim F01 (with F01-J), F02 and F04 pass `CheckConcurrentHistory` on 8 seeds, the stale-read negatives are refuted by the oracle and the others (including reopen-on-quorum) flagged by the gate check; not wired, successor and broker simulated ([RC08 notes](docs/spec/Takeover.md#rc08-implementation-notes)).
- Task sy4 (R06, 2026-12-12, pre-zq3): `internal/replication/origin` implements the remote-origin (O != A) state machine: own-request grant check, durable `OriginFragment` overlapping the send to M, COMMIT only after PREPARED_ACCEPT, DECLINE only before COMMIT, uncertain sync gates without retry, reply only after verified PUBLISHED; Go traces only, owner-origin (O = A) and wiring not implemented.
- Task hz4 (RC05, 2026-12-12, pre-zq3): spec only — v3 `SourceRelease` record and stream anchor (anchored suffix replaces "contiguous from sequence 1"), release as a union of eleven retention categories, `ReplicaPolicy` resync record re-asserted across promotions, chunked resumable staging, the UNAVAILABLE holder survey, the closure checkpoint field layout, and D04/D05 sim step lists, plus (review round 1) the added-replica rule and the RESYNC-anchor opener and reclaim rules ([Checkpoints](docs/spec/Checkpoints.md#release-anchored-suffix-resync-and-closure-layout-rc05-addendum)); unimplemented (RC18–RC22).
- Task pz4 (RC22, 2026-12-12, pre-zq3): closure checkpoint manifest codec (HFSNOBJ kind 2, golden vector) and `internal/checkpoint/closure` verifier plus capture from a simtest committed view; refuses a manifest missing an outside-R origin's selected fragment (W2 case) and binds every slot to K's sequencer chain (review round 1); Go tests only, no service integration or semantic compaction.
- Task hz4 (RC05, 2026-12-12, pre-zq3): spec only — v3 `SourceRelease` record and stream anchor (anchored suffix replaces "contiguous from sequence 1"), release as a union of eleven retention categories, `ReplicaPolicy` resync record re-asserted across promotions, chunked resumable staging, the UNAVAILABLE holder survey, the closure checkpoint field layout, and D04/D05 sim step lists, plus (review round 1) the added-replica rule and the RESYNC-anchor opener and reclaim rules ([Checkpoints](docs/spec/Checkpoints.md#release-anchored-suffix-resync-and-closure-layout-rc05-addendum)); RC18 implemented by oz4, see the other RC entries for RC19–RC22.
- Task oz4 (RC18, 2026-12-12, pre-zq3): normal 3.2 codec for `SourceRelease` (32) and `ReplicaPolicy` (33) with golden vectors, fuzzing and a policy-chain verifier; `segment.OriginSource` (and so replica copies) opens from an RC05 anchor (346-byte `a<index>.anchor`, RELEASE/RESYNC) with lower runs, boundary and same-stream basis checks, every crash point of the decided per-instance unlink order (review round 1), cursor from the anchored base, and still refuses an unanchored gap; Go tests only, no trim executor (RC20) or resync install (RC21).
- Task zy4 (R13, 2026-12-12, pre-zq3): `segment.OriginSource` rolls into sealed instances past the 4096-frame/64 MiB instance cap (up to 1024 instances), re-verifies every instance on restart and has a forward catch-up cursor that resumes after an exact `NormalRef`; Go tests only, no deletion/GC (8r3), not wired into serving.
- Task ty4 (R07, 2026-12-12, pre-zq3): `internal/replication/memory` is the memory recipient M (A for a remote origin, B for owner-origin): it verifies installed authority/sequencer, role, predecessor/slot, dependencies and each phase's bindings, reserves Memory-pool credits before emitting PREPARED/CHOICE/RESULT `MemoryAcceptance` frames, and releases only on verified durable coverage or a protected transfer; RAM ledger only (G-10 persistence open), Go tests only, not wired to transport or serving.
- Task 1z4 (R15, 2026-12-12, pre-zq3): `internal/replication/receiver` ingests exact foreign frames into `replica-v3/` copies (duplicate no-op, conflict quarantined, hole answered with a need) and writes the R12 receiver checkpoint into r's own stream with the 512-frame/8 MiB budget; Go tests only, not wired into transport or serving.
- Task 0z4 (R14, 2026-12-12, pre-zq3): `internal/replication/delivery.Derive` is a pure derivation of per-replica async delivery obligations (creator-owned, through each stream's owed tail excluding trailing checkpoints), holes, duplicates, conflicts and CURRENT/BEHIND/HOLE/UNKNOWN/CONFLICT/LOST lag vectors with the CHECKPOINT_BLOCKED cause from durable frames, persisted receiver checkpoints and R; RAM receipts never discharge; Go tests only, no sender/receiver (R15/R16) and not wired into serving.
- Task 2z4 (R16, 2026-12-12, pre-zq3): `delivery.Sender` is the catch-up sender: each pass rescans its held journals, collects the replicas' durable checkpoints (PROGRESS) and sends what `Derive` says is owed, one exact original frame per Bulk DATA under a CatchUp admission credit, redialing after a disconnect and resuming at the checkpoint; a restarted sender keeps no queue and recomputes from journal plus checkpoints; it reports the per (replica, stream) lag; a sim test over real Endpoints, the R03 authorizer and the R15 receiver partitions a replica mid-stream, restarts sender and replica and converges to zero lag; not wired into the daemon (R21).
- Task iz4 (RC11, 2026-12-12, pre-zq3): `internal/recovery/selection.Select` is the pure er3 SELECTING function: it verifies the issued-grant frontier, requires a sealed report or an excluded, frontier-proven equivalent per origin lifetime, resolves slots in predecessor order through `recovery.Classify` and returns an ordered cut with source coverage or typed blocks (unknown frontier/report/choice/source/dependency, contradiction quarantine); table tests for worked checks 1–7; no controller, forwarded-report kind (RC02) or transaction rules yet.
- Task ez4 (RC02, 2026-12-12, pre-zq3, spec only): `Takeover.md` crash-transition controller addendum fixes the control-root step record (`HFSNTRX`), the 26-step R10 list with four failpoints each, which v1 controller rows stay normative, and entry from `WAITING(sequencer-/partner-transition)`; `Coordination.md` adds the closure reservation keys (`transitions/`, `reservations/`, `activations/`); `Normal-format.md` adds 3.1 kinds 17 `ForwardedReport` and 18 `TransitionManifest`; `Administration.md` reserves the transition status fields; unimplemented (RC09, RC10, RC12, RC13).
- Task 9z4 (R02b, 2026-12-12, pre-zq3): normal 3.1 codec (minor 1) for the R17 `LifetimeReport` (kind 14) and `LifetimeSeal` (kind 15) with a hand-assembled hex vector, validation, seal graph rules against an explicit installed-authority input and the successor-DECLINE exception; Go tests and fuzz only, no runtime use (R18).
- Task py4 (R03, 2026-12-12, pre-zq3): `internal/replication/authz` is the normal-role `transport.Authorizer` under an installed `NormalAuthority` (origin incl. outside R, sequencer, designated memory M=A/B, historical forwarder, reader), advertises and requires exact `HFSNCAP` features 3 via a new Endpoint `Negotiator` hook, binds both incarnations per session, admits a changed incarnation only after an explicit `ExpectIncarnation` install (A/B from the authority, never by arrival order), rejects every other lifetime and never imports READY; so the R02 control bodies now have a checker, but the Endpoint handshake still sends no normal greeting and nothing is wired into serving.
- Task 4z4 (R18, 2026-12-12, pre-zq3): `segment.InspectOriginSource` verifies an origin stream read-only and classifies a partial final frame as torn evidence (bytes kept in place; a complete final frame, including an uncertain-sync COMMIT, is adopted), `ClassifyTornTail` quarantines on any durable-prefix assertion `>= n`, `ReleaseOriginTornTail` renames sealed evidence into `origin-v3/torn-evidence/` only through an explicit `Authorize` callback, and the `HFSNEXA` exclusion-attestation codec (layout in the Takeover R17 addendum, golden vector) exists; Go tests only, no restart runtime and not wired into serving.
- Task uy4 (R08, 2026-12-12, pre-zq3): BARRIER path for fsync/fdatasync/directory fsync across `internal/replication/{sequencer,origin,memory}`: a barrier enters A's grant queue, captures the visible selected cut plus durable coverage of every origin stream behind it, O syncs the exact `NormalBarrier` frame, M retains it, and A sends DONE before the next grant (conservative closure-wide cut; submission/DONE wire schema still open); Go tests only, not wired into serving.
- Task vy4 (R09, 2026-12-12, pre-zq3, review round 1 fixes): `internal/replication/simtest` composes authz, verifier, sequencer, origin, memory and BARRIER/DONE (R03-R08) on five `sim.Node`s with crashable disks. Messages travel an in-process seeded bus, not `sim.Network` sockets (no wire schema yet; G-09 request glue; REQUEST, BARRIER, the barrier body, the barrier frame and DONE bypass authz, which has no rule for them; the barrier's DURABLE is checked). It checks the dz3 trace families (overlap/append/create/rename/truncate/chmod, hole and DECLINE, outside-R origin with A's disk blocked, lost receipts, origin restart, owner-origin self rejection with late B receipts) and an fsync after an outside-R write that reaches DONE before the next grant, with uncertain and revoked barriers surfacing their error, using `CheckConcurrentHistory` over 8 seeds and negative histories the oracle refutes. Deferred to R19: A restart between phases, a lost reply with same-ID retry, and PUBLISHED replay (a lost PUBLISHED currently leaves the reply unknown). Model-level only, not the lab or serving path.
- Task 5z4 (R19, 2026-12-12, pre-zq3): `internal/recovery` is the per-volume restart reconciliation machine (STARTING through SERVING with WAITING/NEEDS_OPERATOR/QUARANTINED holds): it positively excludes the old lifetime via an `HFSNEXA` attestation, builds `LifetimeReport`s from the verified stream, has A reconcile them against its ledger into `LifetimeSeal`s, classifies in-flight slots into the six boundary classes (unknown A/B/choice waits, never fresh eligibility), installs the successor only through attestation-bound `authz.ExpectIncarnation`, and the sequencer gains `SeedCoverage`/`EndRevokedBarriers`; sim tests restart O between every protocol phase and keep each claim's original result (review-1 follow-up: forged seal replies quarantine, re-exclusion records its intent, equal-prefix coverage seeds must match), but nothing is wired into the real runtime and catch-up after SERVING (R15 receiver, R16 `delivery.Sender`) is not hooked to it yet.
- Task jz4 (RC19, 2026-12-12, pre-zq3): `internal/retention.Calculate` is a pure retention lease calculator (union of origin releases, `delivery.Derive` replica checkpoints, catch-up/transfer/home/transaction/result/snapshot/backup/PITR pins, recovery holds and a safety window; missing progress blocks) reporting oldest retained position/age, per-replica backlog, reclaimable bytes, reasons and an admit/throttle/pause signal; a seeded D05 sim shows backpressure with no dropped update and a bounded queue; deletes nothing (RC20) and is not wired.
- Task rz4 (RC12, 2026-12-12, pre-zq3): normal 3.1 codec for kinds 17 `ForwardedReport` and 18 `TransitionManifest` (hand-assembled golden vectors, `VerifyTransitionManifest` graph rules), `transition.Materialize`/`Install` (M1–M4, I1–I5, V1: distinct A/B from actual incarnations, durable-receipt evidence never applied maxima, no shorter-disk/new-UUID eligibility, successor checks, manifest from recorded evidence, `InstallLocal` with `authz.ExpectIncarnation` and `sequencer.SeedReplacedA` for a replaced A, derived fresh frontend generation); crash-tested at all 104 controller failpoints and six participant-after-persist points against fake participants; not wired; refuses PARTNER requests (SN04 added `I6`–`I10` to the controller).
- Task sz4 (RC20, 2026-12-12, pre-zq3): `delivery.Derive` takes holder retained bases (a trimmed prefix is neither HOLE nor CONFLICT) and the D9 holder survey (UNAVAILABLE OFFLINE/RELEASED), the sender scans from its source's anchor, and `retention.Trim` deletes whole sealed instances under a fresh lease (release frame reuse, discharge gate, reclaim intent, anchor, ordered unlinks with directory syncs); crash-tested at every boundary, its per-instance unlink order pinned operation by operation (review round 1), and end to end with a real sender (offline replica blocks deletion, lag after a trim stays CURRENT/BEHIND); not wired, fsservice keeps its no-trim rule.
- **Retained-9p guest bridge**: a five-patch series against Linux 6.1.190
  (`CONFIG_9P_FS_HOMELABFS`) implementing the controlled guest-kernel 9p client
  (immutable credential capture, retained claims, bounded credits, view leases,
  mmap fault/recall/drain handling), the f3 lib9p extensions, and the host-side
  Go/CGO controllers (`internal/guestbridge`, `internal/viewcontrol`,
  `internal/controlledruntime`, `internal/retained9plab`). See
  [tools/integration/linux9p](tools/integration/linux9p) and the
  [retained-9p protocol spec](docs/spec/Retained-9p-protocol.md).
  Host fix since the last lab run (task tv4, 2026-12-11): a process that
  exited while holding a view lease keeps its credential rows until its view
  tickets are retired, so its lease release is no longer refused. It is
  covered by Go tests only: the zq3-r30 candidate's daemon (`26d1f3a7…`)
  carries it and ran T1–T4 in zq3-r30, but that run's record did not
  look for this path in the evidence.
  Host and guest-tool fix after zq3-r31 (task by4, R31-1, 2026-12-12): a
  failed guest phase probe now carries its exit status and last stderr line
  in its error, and its refused cell records the named class
  `GUEST_PROBE:<reason>` instead of `UNCLASSIFIED:*fmt.wrapError`; the probe
  retries an unstable `admission_v1` double read up to three times (new
  probe pin `a9854c20…`, was `c824b183…`); `guest.py` writes its terminal
  even when a root close raises and records the error. by4 is
  covered by Go and Python tests (reviewed); the kernel harness sweep
  passes with it (22 passed, 2 skipped) but no harness provokes a probe
  failure, and the lab has not run it.
  Task dy4 closed by4's review test gaps (tests and comments only): the
  stderr excerpt bound off the escape grid, one large stderr write, a
  really expired probe context (TIMEOUT) and a successful guest case whose
  root close raises; five surviving mutants are now killed.
  Task cy4 (2026-12-12, decided by the orchestrator under Paul's delegation): a probe that did not complete an
  observation (`SSH`, `TIMEOUT`, `START`, `UNSTABLE`) is run once more after
  200 ms, and only the second result commits through the unchanged checks;
  a second failure fences with class `GUEST_PROBE:<reason>:RETRY`; `REFUSED`,
  `EXIT` and other errors fence at once. The retry runs in what remains
  of the caller's deadline (at least 5 s after the pause, bounded by the
  10 s probe timeout), so inside a bridge `Prepare`'s shared 10 s bound the
  R31-1 VIEW_ACK path retries when its first failure left at least 5.2 s;
  a retry that runs out of time fences as `GUEST_PROBE:TIMEOUT:RETRY`. A
  `Prepare` queued behind a long-deadline refresh can now wait about 22.2 s
  (was 11 s), still under the guest's 30 s rule. A recovered retry shows
  in lifecycle OBSERVE evidence (`probe_retries`, `last_probe_retry`).
  Covered by Go tests (review round 1 found a timing-doc error, fixed);
  the kernel harness sweep passes with it (22 passed, 2 skipped); no lab
  run has exercised it.
- **Replication evidence verifier (task qy4, R04, 2026-12-12)**:
  `internal/replication/verify` implements `logicalview.Verifier` for
  Candidate, Selection (grant + O durable COMMIT/fragment + distinct M's
  COMMIT_ACCEPT; NO_EFFECT only from a durable DECLINE) and Publication
  (protected result + RESULT_ACCEPT, empty domains only until G-08); each
  check covers one slot and trusts the last verified selected cut, so older
  frames are not needed (1100-slot chain tested); unit tests only, not wired
  into fsservice or the daemon.
- **Lab and tooling**: three FreeBSD bhyve guests (FUSE inside each guest on
  its own ZFS pool), the Rocky 9p path, VM lifecycle and run-sheet tooling
  with evidence archiving, and CI running vet, unit tests, cross-builds and a
  real kernel-mount Linux FUSE matrix.
- **zq3 acceptance campaign**: 31 run-sheet rounds on the real lab so far.
  [zq3-r28](docs/lab/results/20261130-zq3-r28/README.md) (2026-11-30) was the
  first run in which T1–T4 passed, were correlated and released; T6 then
  blocked on a guest ordinary-lane charge (R28-1).
  [zq3-r29](docs/lab/results/20261206-zq3-r29/README.md) (2026-12-06, four
  attempts) re-ran on the rebuilt candidate: T1 passed again, but T2 `sync`
  failed (R29-4, msync ETIMEDOUT behind a stuck ALL recall).
  [zq3-r30](docs/lab/results/20261211-zq3-r30/README.md) (2026-12-11) **ran
  partially** on a new candidate (`3b349df5…`, built from `main` `31e7803`:
  guest kernel and daemon rebuilt with every fix merged since zq3-r29, the
  R29-4 daemon fix ou4 among them; exporter reused;
  [filled plan](docs/lab/results/20261211-zq3-r30-filled-plan/README.md)).
  **T1–T4 passed, were correlated and released, T2 `sync` among them**: the
  ALL-scope recall that hung in zq3-r29 completed, so R29-4 is fixed in
  this one run. **T6–T11 and T8 did not run**: a fill defect (R30-1, task
  0y4) made a pinned helper refuse inside the window, so the T6, T7 and T8
  requests were never written. The guest tick rate was measured for the
  first time and is slow: ratio 0.849 before T1, 0.948 after T4 and 0.678
  over the 991 s between them (R30-3, task 1y4). T5 `mapped-pressure`
  stays deferred. zq3 acceptance is not complete. The fill defect is now
  caught before the window: `tools/lab/fill-helper-pins.py` (0y4) checks
  every pin a fill helper embeds against that fill, and the sheet's Phase
  0 runs it
  ([run-sheet passes](docs/lab/Run-sheet-passes.md#helper-pins-before-the-window-0y4-r30-1)).
  The test kernel's config now uses a one-shot tick (`NO_HZ_IDLE`,
  `HIGH_RES_TIMERS`), which computes jiffies from the clock (task 1y4). No
  guest deadline is unsafe at the measured rates
  ([audit](tools/integration/linux9p/README.md#the-test-kernel-computes-jiffies-from-the-clock-1y4-zq3-r30-r30-3)).
  [zq3-r31](docs/lab/results/20261212-zq3-r31/README.md) (2026-12-12, under
  Paul's GO of 2026-12-11 21:19 UTC;
  [filled plan](docs/lab/results/20261211-zq3-r31-filled-plan/README.md))
  ran on candidate `b30c2d27…` (built from `main` `bf7cfd2`, before qx4;
  legacy family mode; the guest kernel rebuilt with the one-shot tick, the
  daemon zq3-r30's bytes, the exporter reused). **T1 passed, was
  correlated and released. T2 `sync` failed** (R31-1): in the run's only
  ALL-scope recall the host refused both sessions' DRAINED VIEW_ACKs, both
  guest sessions blocked with `-71, exporter ERROR 1`, and `msync` got
  EPROTO. The host's transport ledger and code point to a failed guest
  phase probe, which fences the guest admission for good; why the probe
  failed is not recorded. **T3, T4, T6, T7, T9–T11 and T8 did not run**;
  T5 stays deferred. **The guest tick rate is now 1.0000** (1.0000 before
  T1, 1.0001 after T2, 1.0000 across both; zq3-r30 measured 0.68 to 0.95),
  and the guest clock agrees with the workstation's (695.661 s against
  695.791 s). Rocky is back on its stock kernel (PID 9454, new boot ID).
  zq3 acceptance is not complete.
  **zq3-r32 is filled and reviewed (GO-READY after two review rounds); it waits for Paul's GO**
  ([filled plan](docs/lab/results/20261212-zq3-r32-filled-plan/README.md),
  2026-12-12). Its candidate `349e7ec8…` is built from `main` `e3440e6`:
  a new daemon (`b7b884b6…`) with by4's probe diagnostics, cy4's one probe
  retry, qx4 and tx4's live family retirement; the guest kernel and the
  exporter are reused byte for byte from r31. It is the first run planned
  in live family mode (`LiveFamilies` 92): the signing watcher and Phase 8
  stop the run rather than run legacy. The probe retry has never run in
  the lab. Paul's GO decides five questions, listed in the filled plan.
  **zq3-r32 did not run; zq3-r33 replaces it (filled 2026-12-13; fresh review round 1: GO-READY, [review](docs/lab/results/20261213-zq3-r33-filled-plan/REVIEW-zq3-r33-fill.md))**
  ([filled plan](docs/lab/results/20261213-zq3-r33-filled-plan/README.md)): dnf #79 put Rocky on the new stock kernel 741.34.1, Paul approved a reboot, and r33 re-pins what the reboot changed (kernel plan, argv record, `session.sh`, N1 gate, stage tarballs). It reuses the r32 candidate `349e7ec8…` as built and has a new volume; Paul's GO of 2026-12-13 18:07Z answered the five questions yes, and it applies once a fresh review passes and he confirms it for r33.
  **[zq3-r33](docs/lab/results/20261213-zq3-r33/README.md) ran on 2026-12-13 (19:36–20:06Z), the first run in live family mode (`LiveFamilies` 92): T1 passed, was correlated and released; T2 `sync` ended `dispatching-uncertain` when the controller's SSH session to the guest timed out (R33-1: keepalive 3 s × 1; no guest block line, no fence, no failed probe, no open claim), so T3–T11 and T8 did not run; T5 stays deferred.** Tick rate 1.0000; Rocky down 19 min 05 s and back on stock 741.34.1 (PID 18064, boot `209010c8…`); zq3 acceptance is not complete.
  **zq3-r34 filled 2026-12-13; fresh review round 1 BLOCKED on the run-day comparison script and step 4 (B1), fixed on 2026-12-14; round 2 GO-READY** ([review](docs/lab/results/20261213-zq3-r34-filled-plan/REVIEW-zq3-r34-fill.md)) ([filled plan](docs/lab/results/20261213-zq3-r34-filled-plan/README.md)): the r33 fill moved to the new pin commit `207720b0` (y15's R33-1 fix: controller guest SSH keepalive 10 s × 6 and a token-free `transport.json` per dispatch, which Phase 10 now saves on a case failure) and re-pinned for Rocky's restart by zq3-r33's Phase 12 (PID 18064, UEFI vars, argv record, `session.sh`, stage tarballs); candidate `349e7ec8…` and the 968128c-built prep and signer reused; new volume; for a run on 2026-12-14 or later with a scripted run-day comparison; Paul's advance GO of 20:14Z takes effect when the review passes.
  **[zq3-r34](docs/lab/results/20261214-zq3-r34/README.md) ran on 2026-12-14 (06:28–06:57Z) on the y15 pin `207720b0`: T1 passed, was correlated and released; T2 `sync` ran (`msync` case `syscall_success` true, transport kept, R33-1 did not recur) and was correlated, but its release failed with a guest `BlockingIOError` `EAGAIN` on `'sync'` (R34-1: `release-dispatching-uncertain`, transport exited rc 1, no fence, no block line; provisionally a product defect), so T3–T11 and T8 did not run; T5 stays deferred.** High-water mark unchanged (T1–T4, r28/r30); tick rate 1.0000; Rocky down 20 min 40 s and back on stock 741.34.1 (PID 79643, boot `fa5ae449…`); zq3 acceptance is not complete.
  **zq3-r35 filled 2026-12-14; full review (new candidate): GO after B1, fixed** ([review](docs/lab/results/20261214-zq3-r35-filled-plan/REVIEW-zq3-r35-fill.md)) ([filled plan](docs/lab/results/20261214-zq3-r35-filled-plan/README.md)): candidate `9d4d5af8…` from `5ecabfd8` (new daemon `dd18f811…` with 225's Reserve hold evidence and 825's probe keepalive; guest kernel `feefd6ba…` and exporter reused byte for byte) at the pin commit `1a3236fd`, re-pinned for Rocky's restart by zq3-r34's Phase 12 (PID 79643, boot `fa5ae449…`), new volume. It wraps every release in 225's evidence (OBSERVE before and after, clock samples, the Recent-claims rule, a `dmesg` cut; any release failure stops the run, never retried), runs the 025 rehearsal legs before `stop-rocky`, checks Phase 9's 9p label and `virt_use_nfs` (525), records T9's leases and the T10 VIEW_WAIT signature (925), and carries 625's dry run, 725's budget and 425's pod fixture. z15's resume and 125's delta review do not apply (PM-9), so it starts at T1. R34-1 stays unfixed; PM-1's kernel log line and a kretprobe are not available (known gaps). For a run on 2026-12-14 (Phase 5 by 21:25 UTC) or later.
  **zq3-r35 fill refreshed 2026-12-15, reviewed GO-READY** ([refresh](docs/lab/results/20261214-zq3-r35-filled-plan/README.md#refresh-2026-12-15-dnf-80-kernel-split-rocky-reboot)): dnf #80 split the kernel (stock 741.35.1, kernel packages only) and Rocky was rebooted cleanly onto it under the standing approval, so the fill re-pins Rocky (PID 27, boot `fe834313…`, UEFI vars `d37b2504…`), the kernel plan, argv record, bootstrap plan, `session.sh`, four helpers (`FACTS_TOP` #80) and both stage tarballs from read-only facts of 05:32Z; the candidate `9d4d5af8…` is unchanged. All fill checks pass again and a fresh run-day comparison gives rc 0. For a run on 2026-12-15 (Phase 5 by 21:25 UTC) or later.
  **[zq3-r35](docs/lab/results/20261215-zq3-r35/README.md) ran on 2026-12-15 (05:59–06:11Z) and stopped in Phase 3, before `select` and `stop-rocky`: Phases 0–2, the 025 dispatch leg and the T8-form lock line passed, but the 025 pod preflight failed (podman exit 127; crun tried to exec `--read-only` because `pod_fixture.py` `run_args()` puts options after the `--rootfs` path; R35-1, harness defect, T7 would have failed the same way in the window).** No case ran; high-water mark unchanged (T1–T4); Rocky was never stopped (PID 27, boot `fe834313…`, stock 741.35.1, test kernel removed by U2); operator key copy removed; fusefs and fdescfs stay unloaded on f3 after Phase 1a. zq3 acceptance is not complete.
  **[zq3-r36](docs/lab/results/20261215-zq3-r36/README.md) ran on 2026-12-15 (08:14–09:08Z) on pin `2eb1b46d` with candidate `9d4d5af8…` and ran the whole planned matrix except T7.** T1–T4 passed and were released, and T2's release raised no `EAGAIN`, so R34-1 did not recur. T6 passed for the first time (`rc=0`, ten lock checks). T9 was classified `dropped-reply-effect-committed-and-visible` (expected). T10's RESTART returned FENCED (accepted; the first run to reach T10), with the view counts at 0. T11 observed the K04 refusal, and T8 passed with the exact `rc=10` refusal. T7 went unrun: `gbudget T7` said STOP then T9, 35 s late (R36-1). T5 stays deferred. R36-2 records that T9's m0 errnos (71, then EACCES) differ from the sheet's EHOSTDOWN wording. The new high-water mark was T1–T4, T6 and T8–T11 (corrected 2026-12-15 by w25 to T1–T4, T6 and T8–T10: T11 was vacuous, m1 was already blocked; superseded by r40). Rocky was down 32 min 46 s and is back on stock 741.35.1 (PID 32615, boot `2b65781e…`, no relabel, test kernel removed). The window was restored, the operator key copy removed, and fusefs/fdescfs stay loaded on f3. zq3 acceptance is not complete.
  **[zq3-r38](docs/lab/results/20261216-zq3-r38/README.md) ran on 2026-12-16 (07:56–08:44Z) on pin `dcbeb0c8` with the new candidate `8a8770b9…` and ran every block to its written end without the mark moving (T6, T10 and T11 unrun).** The new kernel `04b09fb2…` and daemon `8c936d1e…` passed their first install, qualification, boot (Enforcing, two mounts), READY and `usable`. T1–T4 passed and were released (R37-1 did not recur, and no `eagain-exit` line appeared in the whole guest boot). T7 ran for the first time and failed: w1's IPC join was refused (R38-1, harness) and `sit0` appeared in w0 (R38-2), so T6 was unrun. T9 was `inconsistent`: m1 got `ETIMEDOUT` behind an ALL-scope recall that stayed OPEN with acks=1, most likely missing the blocked m0's ACK (R38-3, probably a product defect, not proven). T10's RESTART was refused (Leases 2, Recall true), so T10 and T11 were unrun. T8 passed. The memory margins were Phase 5 +0.29 GB before the drain and +0.47 GB after it, and Phase 6 +0.42 GB. Rocky was down 28 min 04 s and is back on stock 741.35.1 (PID 71172, boot `d77841a9…`, no relabel, test kernel removed). The window was restored, the operator key copy removed, and fdescfs 32/fusefs 33 stay loaded on f3. The high-water mark stayed T1–T4, T6, T8–T10 at the time. zq3 acceptance is not complete.
  **[zq3-r37](docs/lab/results/20261215-zq3-r37/README.md) ran on 2026-12-15 (11:17–11:45Z) on pin `fe4079d5` with candidate `9d4d5af8…` and stopped at T1.** Phases 0–9 passed (one drain, re-estimate +0.48 GB, Phase 6 bar +0.41 GB; READY about 32 s after the launch with `LiveFamilies` 92 and both signatures by the watcher; `usable` L = 2). T1 `credentials` then ended `dispatching-uncertain` after 49 s: the guest's `create-exclusive` of `group-tail` failed with `EAGAIN`. There was no fence, no guest block line and no host claim for the call, and it came about 0.1 s after an m0 RELEASE recall ended (R37-1, probably a guest-side product defect like R34-1). T2–T4, T7, T6 and T9–T11/T8 are unrun, and T5 stays deferred. The high-water mark was unchanged at the time (T1–T4, T6, T8–T11, w25 caveat on T11); w25's correction later dropped T11 (vacuous), so it became T1–T4, T6, T8–T10 (superseded by r40's T1–T4, T6–T10 and T11 weaker). Rocky was down 7 min 53 s and is back on stock 741.35.1 (PID 52670, boot `d511a499…`, no relabel, test kernel removed). The window was restored, the operator key copy removed, and fdescfs 31/fusefs 32 stay loaded on f3. zq3 acceptance is not complete.
  **zq3-r37 fill (2026-12-15, reviewed GO-READY, run the same day; history)** ([filled plan](docs/lab/results/20261215-zq3-r37-filled-plan/README.md)): the zq3-r36 fill refreshed at pin commit `fe4079d5` (t25, xy4) with t25's T7-early order (T1–T4, **T7, T6**, T9, T10, T11, T8; gates `gbudget T7early` and `gbudget T6late`; T6 only after `t7_pass` exactly `True` or a T7 that never started); same candidate `9d4d5af8…`, no binary rebuilt; fresh volume; re-pinned for Rocky's restart by zq3-r36's Phase 12 (PID 32615, boot `2b65781e…`, new UEFI vars and argv record) and f3's modules fdescfs 30/fusefs 31; pod digest `4591e6a2…` now measured. To move the high-water mark it must run T7 to a result. For a run on 2026-12-15 (Phase 5 by 21:25 UTC) or later.
  **zq3-r38 fill (2026-12-16, reviewed GO-READY, run the same day; history)** ([filled plan](docs/lab/results/20261216-zq3-r38-filled-plan/README.md)): the zq3-r37 fill refreshed on the new r38 candidate `8a8770b9…` (kernel `04b09fb2…` and daemon `8c936d1e…`, both never run on the lab, qualified in Phases 3, 4, 8 and 9 as in the r31 fill) at pin commit `dcbeb0c8` (unchanged in `tools/lab` up to `9d15811c`); the c35 gate is cleared. It adds u25's T9 errno expectation, w25's T11 guest-block capture and `--guest-blocks` flag, 035's "K04 (host-exchange, weaker)" T11 basis, z25's `eagain-exit` / `did not settle before` grep (every `eagain-exit` line a finding) and the R37-1 timing rule (no `stdout.log`; `wall_ns` is not the error time). It rebuilds `hfs-runtime-prep` and the signer at `43fbbcf5`, uses a fresh volume, re-pins Rocky (PID 52670, boot `d511a499…`, dnf #81 with podman 5.8.5-6) and f3's modules 31/32, and keeps the T7-early order T1–T4, T7, T6, T9, T10, T11, T8. Dry run 44 lines pass, all fill and repository checks pass, and a run-day comparison gives rc 0. Reviewed GO-READY (Fable 5.2, medium) and run as zq3-r38 on 2026-12-16 (record above).
  **[zq3-r39](docs/lab/results/20261216-zq3-r39/README.md) ran on 2026-12-16 (14:11–14:42Z) on the r39 candidate `9cd7f951…`: T1–T4 passed and were released, T9 expected, T10 FENCED, T11 first counted as K04 (host-exchange, weaker), T8 passed; T7 failed on its audit-evidence bound (R39-1, harness), so T6 was unrun; Rocky down 30 min 57 s.**
  **zq3-r39 fill (2026-12-16, reviewed GO-READY, run the same day; history)** ([filled plan](docs/lab/results/20261216-zq3-r39-filled-plan/README.md)): the zq3-r38 fill refreshed on the r39 candidate `9cd7f951…` (new daemon `597d6ad7…` with w35, x35 and 435, never run on the lab and qualified in Phase 4 step 1a; r38's kernel `04b09fb2…` and exporter reused) at pin commit `3a1d23e1`, run ID zq3-r39, a fresh volume and sessions, facts of 12:41Z (Rocky PID 71172 after zq3-r38's restore, dnf #81, modules 32/33). New: v35's two-container pod preflight in Phase 3 and `IPV6_SIT` in the T7 verdict; a T9 precondition (default decision for R38-3: no T7 container running, one bounded wait for a normal exit, and the pre-ARM OBSERVE must pass `quiesced()` via the new helper `p10-t9-quiesced.py`, else T9-T11 unrun); x35's lease summaries before T9's ARM and after T10's quiesce; T9's re-read at least 70 s after CALL (w35); zq3-r38's run-log deviations D-1..D-5 fixed. y35's gate is cleared (controlled_received 33/33, cloud review passed). Phase 10 dry run 49 lines, no finding; all fill and repository checks pass; the run follows the fill's review.
  **z35 (2026-12-16, R39-1 fixed in the repository; the next fill re-pins it):** zq3-r39's T7 failed only because `pod_fixture.py` refused an audit-log delta over 256 KiB (451,878 bytes of the run's own root SSH login records, no AVC). The fixture now reads the whole delta in 256 KiB chunks and keeps only the AVC denial lines the old filter kept, failing closed on rotation, truncation, an unreadable log, a read error, a delta over 32 MiB or more than 256 kept lines; one AVC buried in an r39-sized delta still fails T7. `pod_fixture.py` moves `c79847c5…` → `c84d7d23…` for the next fill. Its bounds survey ([run plan](docs/lab/zq3-run-plan.md#t7-audit-evidence-bound-and-the-bounds-survey-z35-r39-1)) finds two wall-clock bounds under 2x that are not changed here (T6's 240 s probe budget against r36's 188 s; T7's 240 s workload deadline against r39's at most about 190 s of containers) and lists them as open items.
  **zq3-r40 fill (2026-12-16, reviewed GO-READY, run the same day; history)** ([filled plan](docs/lab/results/20261216-zq3-r40-filled-plan/README.md)): the zq3-r39 fill refreshed on the same r39 candidate `9cd7f951…` (daemon `597d6ad7…`, kernel `04b09fb2…`, exporter reused byte for byte; prep and signer reused) at pin commit `8eca67b0` (main after z35, 045 and 145; 145's gate is met), run ID zq3-r40, a fresh volume and sessions, facts of 18:09Z (Rocky PID 19070 after zq3-r39's restore, dnf #81, modules 33/34). It pins z35/045's `pod_fixture.py` `56a76ffa…` and `pod_workload.py` `9415de7d…` (pod rootfs digest predicted `f1f26bd3…`), T6's 400 s lock probe (line exactly 460 s), T7's run line 570-750 s, and 145's gates (`T7early` + 2004 s, new "Phase-10 T7alone path" block + 2535 s, `T6late` + 2840 s; a slow run drops T9-T11 first). Phase 10 dry run 49 lines, no finding; the T7alone path, which the dry run does not reach, was checked by hand against Run-sheet-passes.md and guard-budget.py; all fill and repository checks pass; the run follows the fill's review.
  **[zq3-r40](docs/lab/results/20261216-zq3-r40/README.md) ran on 2026-12-16 (19:30–20:03Z) on the reused r39 candidate `9cd7f951…` at pin `8eca67b0`: the whole planned matrix ran in one run. T1–T4 passed and were released, T7 passed for the first time, T6 passed, T9 expected, T10 FENCED, T11 K04 (host-exchange, weaker), T8 held; new high-water mark T1–T4, T6–T10 and T11 (weaker); T5 deferred; one rule-based observation (R40-1); Rocky down 33 min 00 s.**
- **SEC coverage map and bounded security events** (EM22, pr3, pre-zq3): `docs/Security.md` maps SEC01–SEC10 to tests; `internal/secevent` sink plus nil-default hooks in transport and authz, Go tests only, no daemon sink yet.
- **Transport and registry hardening tests** (EM23, pr3, pre-zq3): SEC01–04/07/10 local and simulated tests; unowned sources refused before taking a slot (3 pending handshakes per source), authz refuses fresh claims off the installed volume history; WireGuard parts stay f3s-only.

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
- **R12 async-delivery spec addendum (yy4, 2026-12-12, spec only)**: the stream creator owns and sends each delivery obligation, verified durable copies may forward, replicas keep `replica-v3/` copies, a `NormalFrontier` frame is the receiver checkpoint (kept out of the owed set so delivery settles, and capped at 512 frames / 8 MiB per own-stream instance so origin frames keep the rest; review rounds 1–2), and gaps, duplicates and lag vectors are defined ([addendum](docs/spec/Replication-protocol.md#async-delivery-obligations-r12-addendum)); R13–R16 implement it.
- **Joint node and replica-set admission spec (o05/EM18, nr3, spec only, 2026-12-13)**: [Takeover.md section](docs/spec/Takeover.md#joint-node-and-replica-set-admission-nr3) admits a fourth node into S with no serving rights and moves one replica per closure transition (no majority counting, no rebalancing, crash outcome per step); sims M01/F05 defined in Simulation.md; record and policy formats landed in EM20, the model in EM19 and the unwired controller with the sims in EM21.
- **Restart and readiness spec (task 3z4, R17, spec only, 2026-12-12)**: [Takeover.md addendum](docs/spec/Takeover.md#all-origin-restart-and-readiness-addendum-r17) decides 7r3 scope, readiness mapping, authority discovery, origin torn tails and ledger seals (revised after reviews 1–3). Implemented so far: the two 3.1 kinds `LifetimeReport`/`LifetimeSeal` (9z4/R02b), and the read-only stream inspection, torn-tail classification, sealed torn-evidence release and `HFSNEXA` exclusion-attestation codec (4z4/R18). The restart runtime (`EXCLUDING`…`SERVING`) is not implemented.
- **zq3 matrix completion**: the high-water mark is T1-T4, T6-T10, with
  T11 in its weaker host-exchange form (K04), all in one run: zq3-r40
  (2026-12-16, candidate `9cd7f951…`, [record](docs/lab/results/20261216-zq3-r40/README.md)).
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
  run's own SSH logins; [r39](docs/lab/results/20261216-zq3-r39/README.md#findings)),
  fixed by z35. In r40 none of R37-1, R38-3 and R39-1 recurred; w35's
  fence did not fire (`Fenced` null), so it is still not exercised.
- **x35 (2026-12-16), lease kinds in OBSERVE (R38-3)**: the view
  controller's ledger evidence keeps `Leases` and adds a token-free lease
  summary: counts by access kind (`LeaseKinds`) and at most 8 rows of
  session, kind, mode, targeted and active (`LeaseRows`, `LeasesOmitted`),
  so a Targeted DOMAIN READ observation lease can be told from PAGE/OBJECT
  leases. A daemon change: it needs the r39 candidate build. The r39 fill
  prints it before T9's ARM and after T10's quiesce
  ([run plan](docs/lab/zq3-run-plan.md)); `correlate.py`'s T10 refusal
  prints it too.
- **z25 (2026-12-15), guest patches, in the r38 candidate (first booted in zq3-r38)**: every silent
  guest `-EAGAIN` exit now logs a rate-limited `eagain-exit` line (PM-1),
  and two defects of that class are fixed (a recall landing mid-syscall
  failed the request's view stamp or a new inode's registration with
  `EAGAIN`; both now wait for the recall). The cause of R34-1 and R37-1 is
  still unproven ([note](docs/lab/R34-1-release-eagain.md#task-z25-the-kernel-line-the-exits-and-two-fixes-2026-12-15)).
  The r38 candidate below carries them; the next zq3 run needs a
  re-pinned, reviewed fill whose block grep includes `eagain-exit`
  (the zq3-r38 fill of 2026-12-16 did this and ran as zq3-r38: no
  `eagain-exit` line appeared).
- **r35 (2026-12-16, docs only)**: R37-1 is very likely, not proven, z25's
  rank 2 (the view stamp during a recall, fixed): the errno reportedly came
  about 0.07 to 0.24 s after recall `7503bb72` started, not 0.1 s after it
  ended (`last_failure.wall_ns` follows the fd cleanup), and m0's ledger
  recycles claims, so rank 3 does not fit
  ([note](docs/lab/R34-1-release-eagain.md#observer-analysis-2026-12-16-task-r35),
  [r37 correction](docs/lab/results/20261215-zq3-r37/README.md)).
- **r39 candidate `9cd7f951…` (task y35, 2026-12-16, built and admitted
  offline; first run on f3 in zq3-r39 the same day)** ([evidence](tools/integration/artifacts/evidence/xz3-20261216-r39/README.md)).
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
  offline; first booted in zq3-r38 on 2026-12-16)** ([evidence](tools/integration/artifacts/evidence/xz3-20261215-r38/README.md)).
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
  is unknown ([record](docs/lab/results/20261212-zq3-r31/README.md#r31-1-t2-failed-on-a-view_ack-the-host-answered-with-an-error)).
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
  ([decision](internal/runtimeprep/README.md#decided-legacy-mode-no-family-term-in-the-ledgerbytes-floor-tasks-uv4-1x4)).
  1x4 also pinned that the family bound refuses before `ticketCapacity`
  and what a reopen does with a ledger above the bound (Go tests), and
  corrected the docs' "zq3-r28 held 70 family rows over a whole run": the
  source (8r4) counted 70 rows in one ledger copy after R28-1's T6 block.
  Task my4 added the live-mode twin of that order test (`LiveFamilies`
  set): a live-only reorder of `ticketCapacity` now fails a test too.
- **Guest clock** (see
  [tools/integration/linux9p/README.md](tools/integration/linux9p/README.md)):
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
  ([design](docs/design/vv4-family-retirement.md), with an "As built" list
  of where the code differs from it). Steps S1–S4 are merged: the rig with
  real guest processes (ox4), the signed bound with its `LedgerBytes` term
  and live ledger fields (px4), the host sweep, gates and exit read with the
  fix of the lost exit marker on the recovery path (review note N3; when
  even its fallback merge does not fit, the session stays blocked and has
  to be ended) (qx4), and the guest count with the checked precondition P-G
  (rx4). Step S5 (task sx4, docs only, reviewed) is done: the three retained-9p specs,
  `internal/viewcontrol/README.md` and the guest README describe both modes,
  and [internal/runtimeprep/README.md](internal/runtimeprep/README.md#view-families-legacy-and-live-mode-tasks-uv4-vv4)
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

## Why HomelabFS?

The goal is highly available file storage for my home lab, built on FreeBSD and ZFS, with the POSIX-style file access my Kubernetes workloads require. Learning about distributed filesystems and having fun building one are also goals in their own right. Read [why HomelabFS exists and its design goals](docs/Motivation-and-goals.md), including why GlusterFS, Ceph, and S3 object storage do not fit this setup.

## Architecture

The root Go module contains the daemon scaffold and implemented local packages:
[`internal/fsapi`](internal/fsapi) supplies shared filesystem types and lifetime
primitives, [`internal/journal/record`](internal/journal/record/README.md) supplies
the versioned journal codec, [`internal/journal/segment`](docs/spec/Journal-segments.md)
persists verified streams, [`internal/storage`](docs/spec/Storage-implementation.md)
supplies stable-ID backing primitives, and [`internal/apply`](docs/spec/Apply-engine.md)
rebuilds an explicitly authorized genesis history into fresh roots.
[`internal/fsservice`](docs/spec/Filesystem-service.md) implements a bounded local
filesystem service with journal-first mutations, gated reads, Unix permissions and
local handles/advisory locks; normal commit authority remains external.
[`internal/checkpoint`](docs/spec/Checkpoints.md) supplies immutable local checkpoint
artifacts, and [`internal/fuseadapter`](docs/spec/FUSE-adapter.md) supplies a restricted
disposable direct-I/O frontend. Their validation profiles supply local evidence only.
`internal/transport` implements bounded authenticated peer sessions, `internal/coord`
isolates ownership allocation and admission policy storage with etcd and
simulation backends, `internal/cluster` validates static membership, placement
and node lifetimes, `internal/transactions` validates commit decisions against
the journal ledger, and `internal/normalnode` owns durable normal-node startup
ordering with the `internal/normalpublic` wire codec; none of them grant
serving authority. `internal/replication/delivery` derives async delivery
obligations and lag from durable evidence (R14, pure, not wired into serving);
`internal/recovery` is a reserved package boundary. The distributed
replication, commit, fencing and failover protocol is not implemented. The host side of the retained-9p guest bridge
lives in `internal/guestbridge`, `internal/viewcontrol`, `internal/controlledruntime`,
`internal/logicalview` and `internal/retained9plab`; the guest
side is the five-patch Linux 6.1.190 series under
[tools/integration/linux9p](tools/integration/linux9p).
`internal/failpoint` provides named
fault injection, `internal/vfs` supplies rooted local I/O and a deterministic
crash simulator, and `internal/labrunner` provides the external plan-bound test
controller. The [local daemon CLI](docs/spec/Configuration.md) implements node/volume
initialization, inspection and restricted foreground FUSE validation with its
controlled self-client. Normal distributed publication and replication/recovery
remain unavailable; starting `homelabfs` without arguments returns a usage error.
The separate `tools/poc/` loopback module is a compatibility probe, not the
distributed core.

With Go 1.26.x and Mage installed, `mage build` writes Linux/amd64 and
FreeBSD/amd64 daemon binaries under `bin/`. Build the controllers separately with
`go build -o bin/hfs-lab ./cmd/hfs-lab` and
`go build -o bin/hfs-smoke-driver ./cmd/hfs-smoke-driver`; see the
[lab runner](docs/Lab-runner.md) and [Stage 2 smoke runner](docs/Live-smoke-runner.md)
for their implemented boundaries and missing drivers/adapters. `mage behaviorBuild`
builds the fourth binary, `hfs-behavior`, for Linux/amd64 and FreeBSD/amd64 under
`bin/`; see the [portable behavior runner](docs/Portable-behavior.md) for its
disposable single-node checks and limits.

`mage vet` and `mage lint` provide root-module static checks (lint reports a skip
if golangci-lint is absent). `mage test` runs the root-module unit tests;
`mage fuzzShort` discovers and runs the journal codec's four fuzz targets and
the transport frame decoder target for five seconds each with one worker.
Routine bounded verification is covered by the standing approval in
[AGENTS.md](AGENTS.md); critical or dangerous operations still need explicit
approval. The [CI workflow](.github/workflows/ci.yml) runs on manual dispatch
and pushes to `codex/linux-fuse-ci-20261029`. It runs vet, unit tests and both
cross builds, plus a runner/root [Linux FUSE matrix](docs/Linux-fuse-ci.md)
against actual kernel mounts on disposable runners. The root job also runs
the controlled daemon behavior command. CI never starts the lab.
Local unit tests and the Linux kernel probes recorded in the
[FUSE binding decision](docs/adr/0001-fuse-library.md) do not establish native
FreeBSD adapter readiness, distributed integration or live smoke success; those
validation gates remain open.

![HomelabFS architecture](docs/HomelabFS-architecture.svg)

[Open the SVG diagram](docs/HomelabFS-architecture.svg).

The default deployment has three storage nodes and three replicas per workload. The cluster can grow beyond three nodes; adding a node does not automatically increase every volume's replica count.

For normal writes, the proposed acknowledgement rule is:

- Persist the originating writer's local journal and transmit the complete ordered operation to the preferred owner in parallel.
- Require originating-writer durability and the owner's retained in-memory copy, plus the protocol's commit/visibility conditions, before acknowledging the workload. An owner-originated write requires a distinct synchronous partner's retained memory; the owner cannot count itself twice.
- Deliver every operation to the asynchronous replica, retaining and replaying backlog across disconnects and ownership changes.

An in-memory peer ACK is an intentional durability tradeoff. Losing the originating writer's durable storage together with the required peer's unpersisted memory can lose acknowledged writes. Receipt alone is not commitment. The multi-origin commit, fencing, read-coherence and recovery protocols still need specification and testing.

## Kubernetes and local access

For f3s, Rocky Linux Kubernetes workers run in bhyve VMs on the FreeBSD storage hosts. The selected access path is:

```text
Pod persistent volume
  → Rocky kernel NFSv3 client (stock kernel)
  → host-only network
  → NFS front end in the FreeBSD HomelabFS daemon
  → local ZFS and peer replication
```

This path is [planned, not implemented](docs/NFS-guest-path.md); it replaced
virtio-9p on 2026-12-17. The guest never accesses the raw backing directory. Linux
FUSE remains a separate portability target and is not needed inside Rocky.

When a pod moves to another worker, its requests may use that host before preferred ownership moves. Periodic request-based reconsolidation can later move the preferred owner through a coordinated handoff. Crash failover is a separate recovery operation: affected I/O must wait for valid authority, fencing, authoritative recovery and required peer readiness. Returning nodes do not automatically reclaim ownership. Automatic failover means workload recovery with the same volume, not zero interruption or process-memory migration.

## Operating model

- **Normal operation:** at least two ready replicas per volume, with no silent downgrade to local-only writes.
- **Emergency mode:** explicit activation permits one designated node to serve durable local writes. Excluded nodes must be fenced; rejoin and return to normal operation require manual admission and recovery.
- **Coordination:** etcd is planned for ownership and configuration, outside the normal per-operation I/O path.
- **Networking:** persistent replication connections over the existing WireGuard mesh are proposed, with an explicit admitted-node list and per-volume authorization.
- **Storage:** separate data/journal ZFS datasets are recommended, with checkpoint-based journal cleanup. External FreeBSD tools manage periodic snapshots and retention.
- **Compatibility:** traditional Unix ownership/permissions and POSIX-style behavior for the deployed f3s applications are requirements to validate, not current guarantees.

Routine failures should recover automatically when enough valid history and authority remain. Manual intervention is acceptable for emergency operation, ambiguous history, intentional rollback, or unavailable fencing.

## Test infrastructure

Three FreeBSD bhyve guests on f3 have passed the native FUSE/ZFS PoC checks. Each runs FUSE inside the guest. The separate Rocky 9p/FUSE regression also passed. The retained-9p run-sheet campaign (zq3) ended on 2026-12-17, superseded by the [NFS guest gate](docs/NFS-guest-path.md#guest-gate-replaces-zq3). In it, each round rebuilt a pinned candidate (guest kernel, CGO daemon, f3 exporter), runs a bounded case matrix from the guests against the Rocky VM, and records its evidence under [docs/lab/results](docs/lab/results); see the [zq3 run plan](docs/lab/zq3-run-plan.md) and [lab operations, scripts, results, and current state](docs/Lab-operations.md). The tools/lab Python suites run in a cloud container with 0 failures; each skip states its reason (task 245). Future runs follow [AGENTS.md](AGENTS.md): since 2026-12-13 no per-run GO or approval is needed (Paul's standing approval), and its hard safety limits still apply.

The [deployment readiness prerequisites](docs/Deployment-readiness.md) cover canary isolation, bounded resource budgets, fencing, kernel support, recovery and test acceptance. They do not authorize production migration or NFS retirement.

## Design documents

Start with the [architecture overview](docs/Architecture.md).

| Document | Topic |
|---|---|
| [PoC setup runbook](docs/PoC-runbook.md) | Reproduce the kernel, bhyve, FUSE, and test setup |
| [FUSE and benchmark results](docs/PoC-fuse-and-benchmarks.md) | Combined-path checks and fio comparison |
| [Package distribution](docs/Packaging-and-rollout.md) | Build once and serve validated artifacts through pkgrepo |
| [f3 / Rocky PoC findings](docs/PoC-f3-rocky.md) | Stock-kernel blocker, working ELRepo/9p experiment, and I/O results |
| [Motivation and goals](docs/Motivation-and-goals.md) | Why the project exists and what it aims to provide |
| [Cluster and ownership](docs/Cluster-and-ownership.md) | Membership, placement, and coordination |
| [Replication](docs/Replication.md) | Write path, journals, and failover continuity |
| [Journal storage](docs/Journal-storage.md) | Dataset layout, checkpoints, and housekeeping |
| [Performance](docs/Performance.md) | Bounded concurrency, connection pools, and measurement |
| [Storage core](docs/design/Storage-core.md) | Design (not implemented): index, block checksums, checkpoints and journal trim |
| [Recovery](docs/Recovery.md) | Failure handling and automatic/manual recovery boundaries |
| [Emergency mode](docs/Emergency-mode.md) | Single-node recovery and controlled rejoin |
| [Kubernetes canaries](docs/Kubernetes-and-migration.md) | Canary volume publication, placement and scope boundaries |
| [Filesystem semantics](docs/Filesystem-semantics.md) | File operations, permissions, and workload compatibility |
| [NFS guest path](docs/NFS-guest-path.md) | Plan for the local NFS mount, the guest gate and its tasks |
| [Platform interfaces](docs/Platform-interfaces.md) | Shared Go core, FUSE adapters, and the earlier virtio-9p path |
| [Security](docs/Security.md) | Encryption, admission, and authorization |
| [Snapshots and restore](docs/Snapshots-and-restore.md) | External snapshots and coordinated restore |
| [Test approval and automation](docs/Test-automation.md) | Stage approval and unattended script execution; current standing approval in [AGENTS.md](AGENTS.md) |
| [Disposable FreeBSD lab](docs/FreeBSD-test-lab.md) | Three 2 GiB VMs, memory admission, cleanup, and Rocky restoration |
| [Live smoke tests](docs/Live-smoke-tests.md) | Stage 2 end-to-end checks from real Rocky guests |
| [Deployment compatibility](docs/Deployment-tests.md) | Separate 9p and Kubernetes lifecycle checks |
| [Integration tests](docs/Integration-tests.md) | Failure scenarios and acceptance gates |

Transport PoCs and initial benchmarks are recorded above. The distributed protocol and its fault-injection suite remain to be implemented. Validation has two separately approved, script-driven stages: native HomelabFS FUSE integration in disposable FreeBSD VMs, followed by live end-to-end smoke tests from Rocky after deployment. No distributed fault-test success is claimed.

## License

HomelabFS is licensed under the [BSD 3-Clause License](LICENSE). See [third-party notices](THIRD_PARTY_NOTICES.md) for dependency licenses.
