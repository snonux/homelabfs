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
