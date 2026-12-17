# Review round 2 for task e55 (NFS11: volume budget)

Reviewer host (`uname -n`): `vm` (cloud container, Go 1.26.0, no lab, no
NFS kernel client). Reviewed `origin/claude/volume-budget-nfs11-wau2z1` at
`6141587` (round-1 head `cdb6b8c`) against `origin/main` `e7d14bc`
(merge base `208c9ae`). Round 2 checks only the round-1 blocking points, the
observer's additions and the orchestrator's local run. Round 1 is kept
below.

```text
Review round 2 for task e55
Checks run:
- No `ask` CLI and no crap-check script in the cloud container (not a blocker).
- go build ./... ok; go vet (cmd/hfs-nfs1-dev, nfsbudget, daemoncli, nfsfront/...) ok; gofmt -l clean.
- go test -count=1 cmd/hfs-nfs1-dev, nfsbudget, daemoncli, nfsfront/...: ok.
- go test -count=1 -race -timeout 60m cmd/hfs-nfs1-dev, nfsbudget, daemoncli,
  nfsfront/..., fsservice: ok. (A first race run of nfsfront failed only
  because my temporary un-skip of the two known-failure tests was in the
  tree while it compiled; on a clean tree it passed in 72.6 s.)
- Frozen 9p packages, no -race: controlledruntime ok (387 s), viewcontrol ok,
  guestbridge ok, runtimeprep ok, controlledvalidation ok.
- Doc checks on the branch and on the trial merge: check_doc_size,
  check_readme_size, check_links --live, doc_index.py check: all OK.
- Lost tests: no `func Test` removed against origin/main.
- Mutants: m5 (serve ignores --logical-bytes) now KILLED by
  TestServeLogicalBytesBudget ("the opened volume enforces 4194304 logical
  bytes, want 67108864"); m5b (logicalBytes reports a constant 4 MiB
  instead of Statfs) KILLED as well. Statfs capacity is limits.LogicalBytes
  (internal/fsservice/observation.go:104), so the ready line reports what
  the volume enforces.
- Known-failure tests with the skip removed (temporarily, not committed):
  TestExhaustedVolumeReopens FAIL "a volume with 500 acknowledged writes
  does not reopen with the same settings: nfsdev: replay into workspace
  ...: NO_SPACE" (218 s); TestRemoveReleasesBudget FAIL "3 MiB after
  removing 3 MiB: 28"; TestNFS11F1Evidence (HFS_NFS11_F1_EVIDENCE=1) PASS:
  500 acked, 2009 frames, 502 commits, reopen NO_SPACE, source/ unchanged,
  one more workspace kept.
- Throwaway check (not committed): F3 also holds after a restart (3 MiB
  after REMOVE and restart: 28).
- Trial merge with origin/main: 2 conflicts, resolved as below; the merged
  tree builds, vets and passes cmd/hfs-nfs1-dev, nfsbudget, daemoncli,
  nfsfront/... .

BLOCKING: none

Round-1 blocking points:
- B1 fixed. tools/lab/nfs11-budget.sh:229 mounts the criterion with
  soft,timeo=600,retrans=2; every step has its own `timeout` (dd 120/900/300 s,
  mount 30 s, umount 20 s); over-budget passes only on "No space left on
  device" (lines 252-258); EIO or a timeout fails. At 6141587
  docs/NFS11-result.md records the first local run (failed at write-4mib,
  timeo=30) and says that the changed script had not run again; that was
  true at that commit. The orchestrator's new run is below.
- B2 fixed. serve's ready line reports logical_bytes from Statfs on the
  opened service; TestServeLogicalBytesBudget checks 4, 64 and 128 MiB; m5 dies.

Orchestrator's local run on 6141587 (Fedora 45, kernel 7.3.4, real client):
ALL STEPS PASS. write-4mib 7.3 s, fill-63mib 1.3 s, over-budget ENOSPC 0.7 s,
restart 2.9 s, read-back 28.3 s, mmap MS_SYNC 44.5 s; soft-default
(timeo=30) PASSED UNEXPECTEDLY in 7.5 s. The script reports this correctly
("PASS UNEXPECTED ... the known failure did not reproduce") and does not
change the exit status. NFS11-F2 is load-dependent, not gone: the earlier EIO
came while another session's build and tests loaded the laptop, and 64 KiB
WRITEs cost about 0.12 s each on an idle machine and more with stored data
(below), so a 3 s major timeout is only a few times the per-call cost.
Keep soft-default as a known, non-required check until S4.

Read-back 28 s and mmap 44 s: a READ cost finding (new), with the same
root as the write cost, not a restart cost. Reproduced through nfsfront
on an idle container (64 x 64 KiB calls on a 4 MiB file, 64 MiB budget):
  stored         restart  FILE_SYNC write  READ    UNSTABLE rewrite
  4 MiB          no       7.7 s            10.2 s  21.5 s
  4 MiB          yes      7.7 s             9.8 s  20.6 s
  4 + 59 MiB     no       7.7 s            30.5 s  45.7 s
  4 + 59 MiB     yes      7.5 s            28.8 s  45.9 s
The restart changes nothing. READ cost grows with the logical bytes stored
in other files, even sparse ones (the 59 MiB fill is one byte at its end).
These numbers match the local run (read-back 28.3 s, mmap 44.5 s;
write-4mib 7.3 s happened before the fill). CPU profile of 32 READs after
the fill: 98% in fsservice.evaluate, 95% in storage.(*Store).Export ->
hashPayload (75% in SHA-256), and 43% in apply.(*Result).Advance under
fsservice.protect/journalProtected. So each READ exports and hashes a full
store image, including the zero bytes of sparse files, and advances the
apply state. For 065: record it as read cost (READ is not read-only in cost:
O(stored logical bytes) per call), with the same cause as F1 and the write
cost (full image per operation, m55/S4), and measure reads separately from
writes. mmap MS_SYNC is a mix: the client reads the pages, then rewrites
4 MiB at the cost of the "rewrite" column.

Observer additions:
- soft-default: the logic is right. FAIL KNOWN by default, `fail` with
  HFS_NFS11_SOFT_REQUIRED=1, "PASS UNEXPECTED" without changing the exit
  status, values other than 0/1 refused at preflight (line 191). It counts
  "not responding" in the kernel log even when dd succeeds, and fails if the
  log cannot be read.
- TestExhaustedVolumeReopens: the red message is right and names the rule
  ("does not reopen with the same settings") and the count; knownF1 states
  the cause (a full progress image per applied operation, MaxProgressBytes
  after about 500 small writes, the replay at reopen hits the same bound)
  and when to drop the skip (S4). After S4 the test exhausts the logical
  budget on purpose (fill to the budget, then NOSPC), so it still restarts
  an exhausted volume, and it checks every acknowledged byte after the
  reopen. Fair.
- TestNFS11F1Evidence: it proves "not openable, intact and preserved".
  The segment reader checks every frame from sequence 1 to the end;
  502 commits = genesis + CREATE + 500 acknowledged writes; the failed
  reopen is NO_SPACE (not corruption); source/ has the same SHA-256 and the
  journal the same counts afterwards; the failed workspace is kept. It
  does not prove that the acknowledged bytes are recoverable: it counts
  commits but does not decode the 500 write records (offset i, byte i), and
  no code path can replay them today. "Not lost" is fair as "every
  acknowledged write is a checksum-verified committed record in an
  unchanged journal"; recoverable only after S4. See NON-BLOCKING.
- NFS11-F3: TestRemoveReleasesBudget is a fair red test. The two files are
  sparse (one byte at 3 MiB - 1), so the journal bound cannot be the cause;
  only the logical bytes of the orphan can make the second 3 MiB file fail
  on a 4 MiB budget. It fails today with NFS3ERR_NOSPC (28) and must pass
  once REMOVE returns budget. Confirmed also after a restart.

Trial merge with origin/main e7d14bc:
- cmd/hfs-nfs1-dev/main.go: main added --authority-signals (serve gets a
  `signals bool`, optionalSignals/authorityLoop) and moved the trace file
  into openTrace. Keep both: usage comment lists
  `[--logical-bytes N] [--trace FILE] [--authority-signals]` plus the e55
  paragraph; run() keeps the budget parsing and calls
  `serve(ctx, *dir, *listen, *trace, *signals, budget, stdout)`; serve takes
  `(ctx, dir, listen, trace string, signals bool, budget *nfsbudget.Budget,
  stdout)`; keep main's openTrace/closeTrace defer, then
  `v, err := openVolume(ctx, dir, budget)` with a new helper
  (nil -> nfsdev.Open, else nfsdev.OpenWithBudget) so serve stays at about
  50 lines; keep the logical_bytes ready line before main's authorityLoop
  start; keep both helpers logicalBytes and openTrace.
- internal/nfsfront/client_test.go (rig struct): keep e55's `open` field and
  main's auth, recordTimeout, idleTimeout fields; gofmt aligns them.
- docs/Index.md, docs/NFS-guest-path.md, tools/docs/doc_index.py merge
  without conflict. No other file conflicts.

controlledruntime "resource temporarily unavailable"
(TestLiveFamiliesDropExitedLeaseProcesses): environmental. e55 does not
touch internal/controlledruntime (no diff against main). The test is
t.Parallel and starts lease-holder processes; EAGAIN from fork/clone or a
pids limit under load is the usual cause. Here the package passed (387 s,
4 CPUs, ulimit -u 64259). Re-run it alone if it shows again.

NON-BLOCKING:
- docs/NFS11-result.md must record the orchestrator's 6141587 run (all
  steps pass, the times above, soft-default passed unexpectedly under no
  load) and change NFS11-F2 from "known failure" to "load-dependent, did
  not reproduce on an idle machine, kept as a non-required check until S4".
  Its Status paragraph says the script "has not run again". Add the read-cost
  finding (table and profile above). The merger or the next e55 commit does
  this.
- cmd/hfs-nfs1-dev/main.go:48: the no-argument usage string dropped
  `[--trace FILE]` (main has it) and does not list `--logical-bytes`.
  Fix at merge: list `[--logical-bytes N] [--trace FILE] [--authority-signals]`.
- TestNFS11F1Evidence: decode the write records and check that commit k
  holds byte k at offset k, so the test shows the acknowledged data, not
  only a commit count, is in the journal.
- TestRemoveReleasesBudget: check for NFS3ERR_NOSPC explicitly, so a later
  failure for another reason does not read as F3.
- docs/NFS11-result.md "Evidence": "serve works with and without the flag"
  is out of date (the test now checks logical_bytes 4/64/128 MiB); the
  "What was built" list already says so.
- Round-1 non-blocking items: ENOSPC only (done, line 254); F1 as a
  recovery defect (done, NFS11-result.md "It is also a recovery defect");
  the memory estimate (stated as an estimate, budget.go:58-59 and the
  result doc; measure before any gate above 64 MiB); MaxProgressBytes
  pinned (done, daemoncli/nfsbudget_test.go:25-26).

Verdict: PASS
```

---

# Review round 1 for task e55 (NFS11: volume budget)

Reviewer host (`uname -n`): `vm` (cloud container, Go 1.26.0, no lab, no
NFS kernel client). Reviewed `origin/claude/volume-budget-nfs11-wau2z1` at
`cdb6b8c` against `origin/main` (`83a79eb`, merge base `0bbb681`).
Scope: 14 files, +914/-10.

```text
Review round 1 for task e55
Checks run:
- No `ask` CLI and no crap-check script in the cloud container (not a blocker).
- go build ./... : ok. go vet (nfsbudget, daemoncli, nfsfront/..., cmd/hfs-nfs1-dev): ok. gofmt -l: clean.
- go test -count=1 nfsbudget, cmd/hfs-nfs1-dev, nfsfront/..., daemoncli: ok as root,
  and ok as non-root (uid 65534 via setpriv).
- go test -count=1 -race -timeout 60m same packages + internal/fsservice: ok (exit 0).
- Lost tests: no `func Test|Fuzz|Benchmark` removed since the merge base.
- Frozen/unchanged: no diff in internal/controlledruntime, daemoncli/controlled.go,
  daemoncli/initialize.go, any golden or format file.
- Function length: no new or changed function over 45 lines (Apply 38, Check 44).
- Mutants (11 run, 10 killed):
  m1 OpenWithBudget ignores budget (4 MiB dev limits)  KILLED TestDefaultNFSBudgetServesAboveFourMiBAndRestarts (also the red-first proof)
  m2 MaxLogicalBytes bound widened to 1 GiB              KILLED TestNewRefusesOutsideTheBound
  m3 Check: replay >= journal check removed               KILLED TestCheckRefusesMismatchedLimits
  m4 Check: 768 MiB memory ceiling removed                KILLED TestCheckRefusesMismatchedLimits
  m5 serve ignores --logical-bytes (budget never used)    SURVIVED (TestServeLogicalBytesBudget)
  m6 Apply does not set replay bytes                      KILLED (3 tests)
  m7 Check: disposable refusal removed                    KILLED TestApplyRefusesConflictingCallerLimits
  m8 JournalFactor 4 -> 1                                  KILLED (3 tests)
  m9 Check: controlled-views refusal removed              KILLED TestApplyRefusesConflictingCallerLimits
  m10 OpenControlled accepts 64 MiB                       KILLED TestControlledProfileUnchangedByNFSBudget
  m11 serviceConfig logical 4 -> 8 MiB                    KILLED TestControlledProfileUnchangedByNFSBudget
- NFS11-F1 reproduced with a throwaway test (not committed): default 64 MiB budget,
  one file, one-byte FILE_SYNC writes: write 500 -> NFS3ERR_NOSPC (28) after 153 s
  (100 writes 8 s, 400 writes 100 s); reopen -> "nfsdev: replay into workspace ...: NO_SPACE".

BLOCKING:
1. tools/lab/nfs11-budget.sh:169 (and header line 19): the mount uses
   soft,timeo=30,retrans=2. The orchestrator's real-client run (Fedora 45,
   kernel 7.3.4) failed at write-4mib with "dd: fsync failed ... Input/output
   error" and "nfs: server 127.0.0.1 not responding, timed out", with a clean
   server log. With per-WRITE full commits (i55, F1 above) the client's
   parallel 64 KiB WRITEs queue past the ~3 s major timeout, so the
   deliverable script cannot pass on a real client today. See it: run the
   script on any Linux box with an NFS client. Fix: keep the mount soft and
   bounded but use timeo=600,retrans=2 (each step already has its own
   `timeout`), and record the timeo=30 failure separately as a finding for
   G5/G9 (f55/i55/l55/n55). docs/NFS11-result.md line 6 ("it has not run
   yet") must then record the local run.
2. cmd/hfs-nfs1-dev/main_test.go:45 (TestServeLogicalBytesBudget): false pass
   for the opt-in wiring. With `if budget != nil` at main.go:96 disabled, so
   `serve --logical-bytes 67108864` silently serves the 4 MiB dev budget, the
   test still passes (mutant m5). The only kernel-client entry point to the
   budget is therefore untested in Go. Fix: in the flag case, prove the
   budget is in effect, for example a WRITE of a 4 MiB file after one byte
   through nfsfront (NOSPC without the flag, OK with it), or expose and check
   the opened volume's limits.

NON-BLOCKING:
- Script judge (orchestrator question 1): yes. Use timeo=600 for this test and
  keep the soft-mount timeout as a separate finding; it is a write-cost
  finding, not a budget bug. With timeo=600 also tighten over-budget
  (nfs11-budget.sh:11, 190-195): it accepts EIO as a refusal, so a soft-mount
  timeout would count as PASS. Require "No space left on device" (Linux maps
  NFS3ERR_NOSPC to ENOSPC), or at least report EIO as inconclusive.
- NFS11-F1 attribution (orchestrator question 2): the cause is correctly placed.
  internal/apply/advance.go:75-110 exports a full store image after every
  applied entry against MaxProgressBytes (256 MiB per attempt): a full
  catalog copy per commit (m55) whose size grows with history (f55), under
  the n55 design. But the consequence is also a recovery defect, not only
  performance: the service acknowledges FILE_SYNC writes it cannot replay,
  so after a restart the volume is unreadable (NO_SPACE on reopen; the
  journal bound is checked at admission, the progress bound is not).
  Record it as well against durability/recovery (655 or k55) and state that
  acknowledged data becomes unreachable. Pre-existing (same at 4 MiB), not
  caused by e55.
- Memory (question 3): 592 MiB at 128 MiB (512 MiB journal + 131072 x 512 B +
  16 MiB) is arithmetically right and under 768 MiB, and fsservice accepts
  MaxBytes up to 1 GiB and MaxFrames up to 1<<20. It is an estimate, not a
  measurement: 512 B/frame overhead and the in-memory progress image are
  assumptions. On a 2 GiB guest with ZFS ARC it is plausible but tight;
  measure replay RSS at 128 MiB before any gate uses more than 64 MiB.
- TestControlledProfileUnchangedByNFSBudget pins Limits, Segment.MaximumBytes,
  Recovery.Limits, Apply.MaxBytes/MaxFrames and Storage.Limits against a
  constant, but not Apply.MaxProgressBytes (0 today); the before/after
  comparison covers the whole Apply/Segment only within one run. Add
  MaxProgressBytes to the pinned string.
- Check does not upper-bound Segments (only Bytes <= Segments x 1 MiB); the
  memory ceiling bounds the bytes, so harmless.
- README: the e55 entry predates the no-new-README rule; fine to keep, the
  cleanup moves it.

Confirmed (no finding):
- Bounds 4-128 MiB, whole MiB, default 64, zero/negative refused (no implicit
  budget); Apply sets journal 4 x budget in 1 MiB segments, replay bytes =
  journal, frames 131072, progress 256 MiB, storage 16384 ops / 16 MiB, and
  refuses caller values that differ; Check refuses each mismatch, the 768 MiB
  ceiling, non-disposable volumes and controlled views.
- 4 MiB controlled profile byte-identical; OpenControlled still refuses
  64 MiB (m10 killed); internal/controlledruntime untouched.
- Off by default: serve without the flag opens nfsdev.Open (4 MiB);
  daemoncli.nfsServiceConfig has no caller outside its test; nfsdev.Open,
  OpenWithLimits and DefaultLimits behave as before (OpenWithLimits now goes
  through open() with the same single assignment).
- No v1/E2 golden or format change; no test lost; scope matches the task.
- Not applicable: Takeover.md/takeover code untouched; no spec task.

Verdict: BLOCKED
```
