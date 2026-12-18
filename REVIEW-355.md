```text
Review round 1 for task 355
Reviewed: origin/claude/worker-card-task-yzieyc (08c6d18, 209b9ed) against
origin/main (merge base e95fd4a). Host: vm (uname -n), 2026-12-18.
Roles: default-path reviewer and takeover reviewer.

Checks run:
- Cloud run: there is no `ask` CLI and no crap-check script, so neither
  was run (neither is a blocker).
- go build ./... : ok. go vet normalnode daemoncli: clean.
- Importers (go list -deps -test): cmd/homelabfs, cmd/hfs-controlled-runtime,
  cmd/hfs-runtime-prep, cmd/hfs-retained9p-operator, controlledruntime,
  runtimeprep, retained9plab, recovery/transition (direct import).
- GOMEMLIMIT=3GiB GOMAXPROCS=4 go test -race -count=1 normalnode daemoncli
  recovery/transition and the three cmd packages: all ok.
- go test -race -count=1 ./internal/replication/simtest: ok (2265 s).
- Frozen 9p packages without -race (controlledruntime, viewcontrol,
  guestbridge, runtimeprep, controlledvalidation) plus retained9plab and
  hfs-retained9p-operator: all ok.
- Default path, by name: TestW1KeysAbsentChangeNothing,
  TestNFSKeysAbsentChangeNothing, TestServeRestartFlagAbsentRunsNothing,
  TestRunRestartAbsentChangesNothing, TestW1DefaultPathUnchanged: PASS.
  defaultServeOptions.restart is false. Built binary: node-init,
  authority-install, volume-init, inspect, status, mount, serve, nfs-serve
  and nfs-status all refuse --restart ("flag provided but not defined").
  replication-serve --restart without all_origin_readiness is refused before
  anything is built (TestServeRestartFlagRefusals checks the control dir).
- Scope: no file under internal/index, internal/storage, internal/nfsfront
  or internal/fsservice changed; the transition participant is untouched.
  No test func removed; no golden, testdata or v1/E2 format changed.
- Docs: check_readme_size OK; check_doc_size OK; check_links on the 5
  changed docs OK; doc_index check OK. No new Markdown file.
- Mutants (each killed; the test that failed is named):
  M1 Local proves exclusion (ok=true)  -> TestDaemonRestartCollaboratorsFailClosed
  M2 Revoke confirms every asked node -> TestDaemonRestartCollaboratorsFailClosed
  M3 report without the install generation (ReportReadiness)
                                       -> TestRunRestartStopsAfterReinstall
  M4 the current journal included      -> TestServeRestartFlagReportsWaiting
  M5 a non-UUID name skipped, not refused -> TestServeRestartFlagReportsWaiting
  M6 readiness check dropped at start  -> TestServeRestartFlagRefusals
  M7 pass runs without the flag        -> TestServeRestartFlagAbsentRunsNothing
  M8 this lifetime taken as its own predecessor -> TestRunRestartRefusals
- Exclusion safety: recovery.Machine.exclude (machine_phases.go:53-87)
  advances past EXCLUDING only when Excluder.Local returns ok=true;
  unprovenExclusion.Local always returns false, Revoke confirms nobody, and
  there is no flag, key or default that changes either. No reachable path
  past WAITING(exclusion); the gate is never opened and nothing is served.
- Report binding: installedAt reads authority, hash and generation under
  one lock; every report goes through ReportReadinessAt(generation), so a
  re-install of the same authority (A-A) and any A-B-A sequence bump the
  generation and refuse the next report with ErrStaleAuthority.
- Streams: path.Dir(OriginDirectory) of the authority's volumes for the
  previous node only; each entry must parse as a valid UUID in canonical
  form; the current lifetime's journal is skipped by ID.
- NFS "Cache domain rule" (docs/NFS-guest-path.md) against the Takeover
  parts: not broken. The pass never leaves EXCLUDING and the gate stays
  closed, so the NFS front end never replies under this path; the only
  Takeover edit is a deferral note in 04-rc14-rc15-rc04-accept-loss.md.

BLOCKING:
1. internal/normalnode/restart.go:91 (previousLaunch; used at :66) with
   docs/spec/Replication-protocol-W1-config.md:227 ("Restart driver (355)"),
   docs/spec/Simulation/02-r10-promotion-restart-accept-loss.md:257 and
   docs/spec/Takeover/04-rc14-rc15-rc04-accept-loss.md:118. The driver
   runs the 7r3 machine only for a node the installed authority names as
   A or B. Takeover G-12 says the opposite
   (docs/spec/Takeover/01-recovery-unit-and-restart.md:227-243, "Restart
   scope for 7r3"): a restart of A is WAITING(sequencer-transition), of B
   WAITING(partner-transition), and 7r3 covers only a node that is neither.
   internal/recovery/doc.go:3-5 and recovery.ScopeOf say the same thing.
   As a result:
   (a) Three docs state something false: they say the driver "is the 7r3
       restart of a node the authority still names" / "runs the 7r3
       restart machine". The only nodes it accepts are the ones G-12
       excludes from 7r3.
   (b) The admin readiness operation shows the wrong status: a restarted A
       reports EXCLUDING / WAITING(exclusion) instead of
       WAITING(sequencer-transition). The machine applies ScopeOf only at
       DISCOVERING (machine_phases.go:167), which the daemon never reaches.
   (c) There is a hidden trap for the first real Excluder. For A, the
       waitSet is the candidate's sequencer node, which is the successor's
       own node, and that node is removed. So EXCLUDING needs no
       revocation at all, and a future Local proof alone would move A
       through exclusion. This cannot happen today because Local never
       proves, which is why it is not a safety blocker now.
   How to see it: the restartAuthority(asA=true) setup in
   TestRunRestartReportsExclusionWaiting reports Reason "exclusion" for
   node id(2), which that same authority names as Sequencer;
   recovery.ScopeOf(a, id(2)).Path == SequencerTransition.
   Fix (smallest): classify with recovery.ScopeOf before building the
   machine. For A or B, report the scope hold
   (WAITING(sequencer-transition) or WAITING(partner-transition)) under
   ReportReadinessAt(generation), or return ErrNoRestart with that reason.
   Driving the 7r3 machine for plain origins stays deferred, because the
   previous launch is not known (the reason already given). Correct the
   three docs to match and add a test that a restarted A or B reports the
   transition hold.
2. internal/normalnode/restart.go:8: the package comment says
   "replication-serve only with all_origin_restart". There is no such key;
   the switch is the --restart flag, and the docs say so. The card requires
   true comments.

NON-BLOCKING:
- earlierStreams accepts any entry with a UUID name, symlinks and plain
  files included. A symlink with a UUID name that points at the current
  journal is listed under its own name, not as the current journal. Today
  nothing reads through it (Disk.Scan is unwired), but a later Scan would
  follow it. Consider refusing non-directories and symlinks (Lstat type)
  before Disk is wired.
- The doc's "Mutants killed" list could name the test for each mutant.
- TestNFSServeFrontEndSeesFinalRefusal failed once while mutant M8 ran (a
  change unrelated to NFS). It passed 5 of 5 on the clean tree, which
  points to a timing flake under load. Worth watching, but not this task's.
- Doc sizes (for the merger): Replication-protocol-W1-config.md is
  254 lines / 14717 bytes, has a summary block, and is within limits.

Verdict: BLOCKED
```

```text
Review round 2 for task 355
Reviewed: origin/claude/worker-card-task-yzieyc at ef9ca0c (fix 9ec1de3, merge
of main e6a304e) against origin/main. Host: vm (uname -n), 2026-12-18.
Scope: only the round-1 blocking fixes. The review branch merges the task
branch at 7b62ebc.

Checks run:
- go build ./... ok; go vet normalnode daemoncli clean.
- Importers (go list -deps -test): the same set as round 1.
- GOMEMLIMIT=3GiB GOMAXPROCS=4 go test -race -count=1 on normalnode, daemoncli,
  recovery/transition and the four cmd packages: all ok.
- simtest under -race: ok (2250 s). The branch predates main's parallel
  simtest (365).
- Frozen 9p packages without -race (controlledruntime, viewcontrol,
  guestbridge, runtimeprep, controlledvalidation) plus retained9plab and
  hfs-retained9p-operator: all ok.
- Default path and scope: unchanged from round 1. The diff touches no
  internal/index, storage, nfsfront or fsservice file, removes no test and
  changes no golden.
- Docs: check_doc_size OK and check_links OK on the 6 changed docs.
  doc_index check fails only on this review file (REVIEW-355.md, which lives
  on the review branch, not the task branch).
- Mutants: 15, all killed. The test that fails is named for each.
  M1 Local proves exclusion            -> TestDaemonRestartCollaboratorsFailClosed
  M2 Revoke confirms every asked node  -> TestDaemonRestartCollaboratorsFailClosed
  M3 report without the generation     -> TestRunRestartStopsAfterReinstall
  M4 current journal included          -> TestServeRestartFlagReportsTransitionHold
  M5 non-UUID name skipped             -> TestServeRestartFlagReportsTransitionHold
  M6 readiness check dropped           -> TestServeRestartFlagRefusals
  M7 pass runs without the flag        -> TestServeRestartFlagAbsentRunsNothing
  M8 ScopeOf check skipped (A/B go to 7r3) -> TestRunRestartReportsTransitionHold,
                                          TestRunRestartAOrBNeverExcludes,
                                          TestServeRestartFlagReportsTransitionHold
  M9 A/B returned as ErrNoRestart      -> TestRunRestartReportsTransitionHold
  M10 B given A's reason               -> TestRunRestartReportsTransitionHold
  M11 this lifetime as A taken as a restart -> TestRunRestartRefusals
  M12 unknown predecessor driven       -> TestRunRestartRefusals,
                                          TestServeRestartFlagPlainOriginDeferred
  M13 the daemon claims to know the predecessor
                                       -> TestServeRestartFlagPlainOriginDeferred,
                                          TestDaemonRestartCollaboratorsFailClosed
  M14 non-directory entry listed       -> TestServeRestartFlagReportsTransitionHold
  M15 A/B hold reported as Running     -> TestRunRestartReportsTransitionHold,
                                          TestRunRestartAOrBNeverExcludes

Round-1 blocker 1 (A/B against Takeover G-12): FIXED.
- RunRestart (restart.go:75-81) classifies with recovery.ScopeOf before
  building anything. A restarted A or B gets transitionHold: STARTING /
  WAITING with sequencer-transition or partner-transition. The report goes
  through ReportReadinessAt(generation, hash) using the generation read
  under the same lock as the authority (installedAt). No machine is built
  and no collaborator is asked. 7r3 runs only for ScopeOf == Restart (a
  node that is neither A nor B), and only with a known predecessor. The
  daemon's unknownPredecessor always answers "not known", so in the daemon
  the 7r3 path is deferred and logged.
- Trap (c) is covered by TestRunRestartAOrBNeverExcludes. Its Excluder
  proves everything and confirms every revocation; for A and B it is asked
  0 times, no intent is written and the pass stays STARTING/WAITING.
  Mutant M8 shows the test fails when ScopeOf is skipped.
- The ABA binding still holds: a same-authority reinstall refuses the next
  report (M3 is killed). The single A/B report has no window between the
  authority read and the report, so reporting without the generation is an
  equivalent mutant there, as the worker states.
- Docs: 05-w1-wiring.md, Simulation/02-…, Takeover/04-… and the W1-config
  "Restart driver (355)" table now match G-12, recovery/doc.go and the
  code.

Round-1 blocker 2 (false comment): FIXED. restart.go now says
"replication-serve only with its --restart flag". The w1restart.go package
comment matches the code.

Cache domain rule (docs/NFS-guest-path.md): intact. Neither NFS-guest-path.md
nor nfsfront changed. Every path either holds at STARTING/WAITING (A/B) or
does nothing (7r3 deferred, ErrNoRestart). The gate is never opened, so the
NFS front end never replies under this path. The Takeover change is a
deferral note only.

Round-1 non-blocking item taken: earlierStreams refuses any entry that is not
a directory. vfs ReadDir uses fstatat AT_SYMLINK_NOFOLLOW, so symlinks are
refused; M14 is killed.

BLOCKING: none

NON-BLOCKING:
- The W1-config table says "A, named with an earlier incarnation", but the
  code only checks for a different incarnation, since no order is recorded.
  "another incarnation" would be exact.
- Some NFS serve tests failed under heavy load while mutant runs overlapped
  the -race simtest: TestNFSServeFrontEndSeesFinalRefusal,
  TestNFSServeRefusesOtherPeer, TestNFSServeConnectionLimit. Each failed
  under a mutant unrelated to NFS. On the clean tree TestNFSServe* pass.
  This looks like a timing flake under load, not caused by this task.
- For the merger: Replication-protocol-W1-config.md is now 294 lines /
  17313 bytes, within limits, with a summary block. The branch is behind
  main by 7c02c8c (365) and 265; merging those needs a re-run.

Verdict: PASS
```
