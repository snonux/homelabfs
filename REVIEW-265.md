# Review round 1 for task 265

Branch `claude/worker-card-cache-eviction-7tetn4` at 5390f84, compared with
`origin/main` (merge base fe3f2fe). One commit. Reviewer host: `vm` (cloud).

```text
Review round 1 for task 265
Checks run:
- Cloud run: there is no `ask` CLI (criteria taken from the task card) and no
  crap-check script (exit 1, not run). Neither is a blocker.
- go build ./... OK; go vet on fsservice, nfsfront/..., daemoncli,
  cmd/hfs-nfs1-dev OK.
- go test -count=1 -race -timeout 30m on the 20 non-frozen packages whose
  -deps -test include a changed package (cmd/hfs-nfs1-dev, daemoncli,
  fsservice, nfsfront, nfsbudget, normalnode, fuseadapter, sim,
  replication/{allorigin,origin,sequencer,simtest}, checkpoint/closure,
  emergency/admit, retained9plab, cmds): all ok (fsservice 772 s, nfsfront
  199 s, simtest 1674 s). simtest ran under -race too and passed.
- Frozen 9p packages without -race (controlledruntime, viewcontrol,
  guestbridge, runtimeprep, controlledvalidation): all ok.
- Red first: on origin/main with the Skip removed, TestRemoveReleasesBudget
  fails "3 MiB after removing 3 MiB: 28"; on the branch it passes.
- Default path: TestNFSKeysAbsentChangeNothing and TestW1KeysAbsentChangeNothing
  pass. Only nfs-serve (nfsServiceConfig) and hfs-nfs1-dev/nfsdev get the
  policy; serve, mount, controlled runtime keep Reclamation nil, and with a
  nil policy reap, sweep and startSweep are no-ops.
- Lost tests: only TestNoServerReferenceOutlivesACall is removed. It is renamed
  to ...OutlivesItsRule and explained. The old equation lookups-1 == forgets
  still holds after Close; while serving it becomes forgets+1 with one held
  reference.
- No v1/E2 golden or format file changed. Takeover.md and takeover code are
  untouched.
- Doc checks: check_readme_size, check_doc_size, check_links, doc_index
  check, summary_blocks verify origin/main: all OK.
- Mutants (mine): Server.Holds always false: killed (TestRemoveWithACallInFlight...,
  TestRenameOverDropsReplaced). No profile check in configure: killed
  (TestLocalReclamationOnlyInItsProfile). holds() never marks pending: killed
  (TestRefsPendingReapAfterTheCall). end() ignores unlinked: killed (2 tests).
  Policy ignores active pins: killed (2 tests). startSweep swallows every
  error: SURVIVED, which led to the BLOCKING finding below.
- Reviewer probes under -race (not committed): REMOVE while a READ is held
  before its Open reaches the service (the object's lookup reference already
  LRU-evicted, so only Server.Holds protects it); RENAME over a file with a
  WRITE in flight; idle drops racing LOOKUPs of the same object (2 clients x
  50 lookups against 100 expiries, then exact lookup/forget balance after
  Close, leaked 0); a reclaimed file's handle then answers STALE. All passed.

BLOCKING:
- internal/fsservice/lifetimes.go:182-188 with internal/fsservice/service.go:120-124:
  the start sweep can hide a block. The sweep blocks the service through
  s.block(err) on any policy error other than Busy/WouldBlock, on any
  failure after the first append, and on a store error. startSweep then
  drops the error whenever errors.Is(err, NoSpace|Quota), and New goes on
  to setState(Serving). That overwrites Blocked. The block has already
  invalidated the tail cursor and recorded blockCause, so the service
  serves after a failure that should have stopped it. This is a fail-open
  regression, because main ran no sweep in New. The comment's claim
  "Other errors (a blocked service) still fail it" is false for a block
  whose cause is NoSpace or Quota.
  How to see it: a ReclamationPolicy whose AuthorizeRetirement returns
  fsapi.NoSpace, one orphan left from an earlier open, then New. New returns
  a service in State() == Serving (2), not Blocked. Reviewer probe:
  TestReviewStartSweepDoesNotMaskBlock, kept outside the tree.
  The shipped LocalReclamation never returns NoSpace, so the realistic
  path is a NoSpace from apply or the store after the Reclaim frame was
  appended.
  Fix: tolerate the refusal only when the service is not Blocked, e.g.
  `if s.State() != Blocked && (errors.Is(...NoSpace) || errors.Is(...Quota))`.
  Or tell an admission refusal (admitJournal, before any append) apart from
  a block. Add a test where a blocking NoSpace during the start sweep
  fails New or leaves the service Blocked.

NON-BLOCKING:
- Durability.md (docs/spec/Durability.md, "Known limits of storage step S4a")
  does not name the new default. The default is that an orphan whose pin a
  crash left active keeps counting until a fenced reclaim (S6). Only
  Storage-core-S4-plan.md 5 and NFS-guest-path.md say it. The default is
  fail-safe: no data held by a pin is freed. It does widen the window,
  though. Each kept lookup reference (up to References=1024, for up to
  IdleRelease=300 s) keeps an active journaled HandlePin. A SIGKILL or power
  loss therefore leaves pins on up to 1024 recently looked-up files, and
  any of them deleted later never returns its budget before S6. Before 265
  the window was one call. Suggest a bullet in Durability.md's known
  limits.
- The start-sweep tolerance has no test for a refusal by the journal reserves
  (NoSpace/Quota from admitJournal) at start. The comment and commit message
  claim that the orphan stays and New succeeds. Only
  TestStartSweepKeepsCrashPinnedOrphan covers the Busy path. Suggest a test
  that fills the freeing/service reserve, reopens, and checks that the
  orphan stays, the service serves, and the journal tail has no frame
  (consistent state).
- TestReclaimInterruptedReleaseAndReclaimReplay no longer runs an explicit
  Reap after the restart, because the start sweep now does it. The
  explicit-Reap-after-crash path is still covered elsewhere (TestReapOneObject
  and the sweep tests), but no longer for an interrupted release. That is
  acceptable, and the change is explained in the commit.
- checkUnlinked runs only when the table knows the removed name (at most 4
  names per object, names learned only via LOOKUP/CREATE/LINK/RENAME). A file
  unlinked by a name the table never saw (for example one known only through
  READDIRPLUS) keeps its budget until IdleRelease (300 s). The commit lists
  this as a gap. It is not a safety issue. It is a budget delay that the
  b55 guest gate may notice.
- nfs-serve has no config key for IdleRelease and References (the defaults
  are used). This is recorded as a gap in the commit and is fine for this
  task.

Answers to the focus questions:
- Safety: no path reclaims while something can read the object. Service
  References and lifetimes are skipped in reapOne. Front-end calls in
  flight are counted from argument decoding (begin happens before
  staleHandles), and a refusal they cause is remembered (pending) and
  retried with Reap{Object} when the call ends. LRU, idle and drain never
  touch an entry with a call in flight. The reviewer probes above
  confirm this, and a stale handle of a reclaimed file answers STALE.
- Policy: LocalReclamation is wired only for the NFS volumes (nfs-serve and
  nfsdev). configure refuses it for any other profile (tested). The
  controlled runtime refuses any policy. The policy never fences (Fence nil,
  tested).
- Budget: F3 passes and bytes return at once after REMOVE when nothing
  holds the file. Leftovers return at the start sweep (tested). A journal
  refusal during reap is refused before the first append (admitJournal), so
  it leaves a consistent state. The exception is the masked-block case
  above.
- Default 1 (lookup references only, open handles one call): this is right.
  NFS-guest-path.md G2 requires per-user permission results, and a handle
  kept across calls would skip the open's per-credential check. Keeping
  lookups exposes nothing, because an object with link count 0 answers
  STALE to every NFS client (lifetime.go).
- w45 overlap: this closes w45's "working reclaim path for orphans" for the
  NFS volumes. It adds a policy, triggers on REMOVE, RMDIR, RENAME-over and
  the last front-end drop, and a start sweep. It does not close the fenced
  reclaim of crash-left or earlier-generation active pins (S6), or journal
  trimming.
- Functions are all under 50 lines and the comments are true, except
  startSweep's (above).

Verdict: BLOCKED
```

# Review round 2 for task 265

Branch `claude/worker-card-cache-eviction-7tetn4` at 41fa22d: the fix
41fa22d on top of b97c82d, a merge of origin/main 382d2dc (j55). Reviewer
host: `vm` (cloud).

```text
Review round 2 for task 265
Checks run:
- Cloud run: no `ask` CLI and no crap-check script (not run; not blockers).
- Merge b97c82d: its change on top of main (b97c82d^2..b97c82d) is,
  line for line, the round-1 diff fe3f2fe..5390f84. j55's finish() change
  comes in untouched, with no conflict resolution in fsservice.
  git merge-tree with the current origin/main (d8f479b, m55 S4b part 1)
  is clean too.
- go build ./... OK; go vet on fsservice, nfsfront/..., daemoncli OK.
- go test -count=1 -race -timeout 30m on the 20 non-frozen packages whose
  -deps -test include a changed package (now also recovery/transition from
  main): all ok (fsservice 771 s, nfsfront 189 s, sim 240 s).
- Without -race: controlledruntime, viewcontrol, guestbridge, runtimeprep,
  controlledvalidation, replication/simtest: all ok.
- Doc checks (doc size, links, doc_index check, summary_blocks verify
  origin/main): all OK.
- My round-1 probes, re-run under -race: TestReviewStartSweepDoesNotMaskBlock
  now gets an error from New (previously it served in state 2). The four
  nfsfront probes pass: READ held before Open, RENAME over a file being
  written, idle drops racing LOOKUP, STALE after reclaim.
- The worker's new tests pass: TestStartSweepDoesNotMaskBlock,
  TestStartSweepNoSpaceAfterAppendFailsNew (apply hook answers NoSpace at
  BeforeApply for the Reclaim frame just appended: New fails, cause
  NoSpace), and TestStartSweepAdmissionRefusalKeepsOrphan
  (Operations = receipts: New serves, the orphan keeps its 8 bytes).
- Mutants:
  - Round-1 mutants M1 (Holds false), M3 (no profile check), M5 (no
    pending), M6 (end ignores unlinked) and M7 (policy ignores pins): all
    killed again.
  - New mutants, all killed:
    - R1, no NoSpace/Quota tolerance: AdmissionRefusal fails, so a full
      volume stays openable.
    - R2, no Blocked check: both block tests fail.
    - R3, startSweep swallows every error: both block tests fail. This
      mutant survived in round 1.
    - R4, admitJournal never refuses: AdmissionRefusal fails. The test
      really goes through the admission refusal before any append.

BLOCKING: none. The round-1 finding is fixed:
- startSweep returns an error, with its cause wrapped, whenever the
  service is Blocked. It tolerates NoSpace/Quota only from admission, while
  the service is still not Blocked.
- A NoSpace from apply or the store after the Reclaim frame blocks the
  service and fails New, tested.
- An admission refusal before any append still lets the volume open,
  tested. A full volume therefore stays openable.

NON-BLOCKING:
- TestStartSweepAdmissionRefusalKeepsOrphan's "a frame was appended" check
  reads s.selection.Through after New has already returned, so it cannot see
  what the sweep did. The kept orphan and mutant R4 still prove the path.
  Compare with the journal position before the reopen, or drop the check.
- Durability.md now lists the crash-pinned-orphan window. Its numbers
  (References 1024, IdleRelease 300 s, no fence before S6) match the
  code.
- origin/main has moved on to d8f479b (m55 S4b part 1). The branch merges
  cleanly; the merger re-runs the tests after merging.

Verdict: PASS
```
