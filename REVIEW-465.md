```text
Review round 1 for task 465
Host: vm (uname -n). Reviewed: origin/claude/worker-card-task-4s2aua (89e2794)
against origin/main (merge base 3f20c93). One commit; test-only change in
internal/fsservice/commit_tail_test.go (+109/-14).

Checks run:
- No `ask` CLI and no crap-check script in the cloud: criteria were taken from
  the task text; CRAP was not run (not a blocker).
- go build ./... ; go vet ./internal/fsservice ; gofmt -l: clean.
- go test -count=1 -race ./internal/fsservice and every importer outside the
  frozen 9p packages and simtest (daemoncli, fuseadapter, nfsbudget, nfsfront,
  normalnode, allorigin, sequencer, retained9plab, sim, cmd/hfs-nfs1-dev): all ok.
- go test -count=1 ./internal/replication/simtest (no -race): ok (244 s).
- go test -count=1 controlledruntime viewcontrol guestbridge runtimeprep
  controlledvalidation (frozen 9p, no -race): all ok.
- Load proof: fss.test -race -test.count=50 -run TestPrefixCheckUnderSteadyLoad
  with two simtest -race loops in parallel on 4 CPUs (load average 4.35):
  50/50 PASS, both subtests. Damage found after 4-7 pieces (4:4, 5:19, 6:22, 7:5).
- Mutants (each against -race, then reverted):
  M1 guaranteed share removed (yield never returns early): 2/2 runs fail
     BOTH subtests (/passes:709 "no pass completed", /damage:747 "the check
     read nothing in 30s"). Kill kept.
  M2 check rereads only the tail segment: /damage fails (30 s guard).
  M3 load stopped right at the damage: 3/3 fail in 0.4 s at :767 "damage
     not found under load ... last reads under load false". The shares proof
     catches a stopped load.
  M5 segment 0 checked only every third pass: SURVIVES 5/5 (21-23 pieces,
     about 0.46 s, against 4-7 pieces normally). The old wall-time bound
     (2*passBound, about 2.6 s here) also let it through, so this is no
     regression.
- Red first: present in the commit (2/30 failures under -race with simtest
  loops at the old commit_tail_test.go:673 "no commit in the 128 ms ...").
- No test removed; /passes unchanged; no golden, format, spec or production
  code changed; no new wiring; Takeover not touched.

BLOCKING: none

NON-BLOCKING:
1. commit_tail_test.go:758: the pieces bound recomputes p each poll. Under the
   sixteen-writer load the journal grows by about one segment (one piece)
   per commit batch, roughly as fast as the share reads (M2 debug: p rose
   15->58 in 1 s while 7 pieces were read). The bound 2*max(p, pieces)+2
   then grows about as fast as the reads, so a slow or broken check (M2) fails
   only at the 30 s progressHang, never at the bound. The bound is a correct upper
   bound for the spec (the pass running at the damage has <= pieces at its
   start, and the next pass p at its start <= p now). But it is loose by up to a
   pass (M5 survives) and in practice is not what fails a check. Optional:
   freeze p at the first pass start after the damage, or, since the damage
   is in piece 0 of the oldest segment, bound by "rest of the current pass
   + 1".
2. commit_tail_test.go:673-683: if polling is starved, `seen` holds only
   `from`, so lastShared degrades to "any share since the damage". This is
   lenient, not a false failure. Acceptable; could be noted in the comment.
3. Seal-rename race (S4a part 2): no retries were added, so a false block is
   not swallowed in /passes (state != Serving fails). In /damage, a false
   "journal-prefix-check-failed" (for example ErrNotExist from checkSegment) after
   the damage would count as detection, as it did before this change. Optional:
   assert that tail.failure names the corrupted segment / ErrPrefixChanged
   and not a missing file.
4. docs/spec/Durability.md:272-273 still says that with the share removed "the
   corruption was not found within the 3.2 s bound". That is a past
   measurement. The mutant now fails /damage at the 30 s read guard before
   the damage step. Worth one sentence at merge. The doc is not normative
   about the test, so this is not blocking.
5. Mutant /damage now takes 30 s instead of about 2.6 s (stated in the commit).

Verdict: PASS
```
