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
