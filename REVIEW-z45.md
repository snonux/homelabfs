# Review round 1 for task z45 (default-path review)

Reviewed branch `claude/authenticated-first-start-formation-qbl0s9` at
`575ee8b`. Merge base with `origin/main`: `f34042b`. Host: `vm` (cloud
container, `uname -n`). Focus: the default path only (Direction item 4).

```text
Review round 1 for task z45
Checks run:
  - No `ask` CLI and no crap-check script in the cloud container: neither was
    run. Neither counts as a blocker.
  - Read from disk: AGENTS.md, docs/Direction.md (items 1-6), the
    docs/Test-automation.md rule "No silently lost tests at merge", and the
    diff of the spec files (Normal-format.md, Transport.md,
    Replication-protocol.md).
  - go build ./... : OK. go vet on the 4 changed Go packages: OK. gofmt -l internal/: clean.
  - go test -count=1 for record, normalnode, authz, transport, daemoncli: all ok.
  - go test -race -count=1 -timeout 60m (GOMEMLIMIT=3GiB) on the same 5
    packages at 575ee8b: all ok (record 16.5s, normalnode 21.3s, authz 1.2s,
    transport 3.2s, daemoncli 10.8s).
  - Lost tests: comparing test names at the merge base f34042b with 575ee8b
    finds none missing. The branch adds 11 tests. Ten tests on current main
    (NFS1, merged after the merge base) are missing from the branch only
    because the branch is behind main. `git merge-tree` against origin/main
    merges cleanly, so the merge brings them back.
  - Goldens and formats: no testdata or golden file changed. Control tags
    1-10 and their encodings are unchanged; tag 11 is appended
    (controlKind's loop only widens its upper bound).
  - Mutants. I wrote each one, ran it and reverted it:
      M1 formationVote keeps a vote without gating (r.gate==nil check off)
         -> killed by TestFormationAuthenticatedVoteNeedsReadiness
      M2 the carrier silently ignores kind 11 (return nil)
         -> killed by TestFormationAuthenticated{FreshGroupServes,...}
      M3 the formation store is built by default (node.go `if true`), i.e.
         formation runs by default -> killed by TestW1DefaultPathUnchanged
      M4 the Authorizer always allows FormationVote -> killed by TestFormationVoteRules
      M5 the transport codec class for FormationVote is Live
         -> survives internal/transport's own tests; killed by
            TestFormationAuthenticatedFreshGroupServes ("normal control class")
      M6 kind 11 routed to Replication.Control (pre-z45 routing)
         -> killed by the TestFormationAuthenticated* end-to-end tests
      M7 FormationVote allowed in any direction in authz -> killed by TestFormationVoteRules

Default path, item by item:
  - Changed files: no change in internal/daemoncli, internal/fsservice or cmd/.
    The admin operation set and the status reply are therefore unchanged:
    FormationAttest/Prepare/Announce/Commit are Go methods only, and no
    non-test caller or admin key reaches them (grep).
  - Goroutines, files and the control-directory listing:
    TestW1DefaultPathUnchanged (zz4's proof, unchanged by z45) still passes
    for its three cases (replication off, R11 wiring, serve wiring with
    Carrier). It fails when formation is built by default (M3).
    n.formation is still built only when n.readiness != nil (node.go:95).
  - Changed lines that run on the default path (Go, non-test):
      record/normal_types.go     new const ControlFormationVoteKind=11 and the
                                 type FormationVote; tags 1-10 unchanged.
      record/normal_codec.go     controlPayload(11) decodes FormationVote;
                                 controlKind loop bound 10->11. Only kind 11
                                 is affected.
      record/normal_validate.go  validateControl accepts a valid FormationVote.
      transport/normal_codec.go  FormationVote added to the Control class;
                                 other kinds unchanged.
      authz/rules.go             a FormationVote rule: PREPARED only to the
                                 installed sequencer, COMMITTED only from it;
                                 no READY needed. Other kinds unchanged.
      normalnode/carrier_send.go FormationVote is on the Control class
                                 (sent only from the formation steps, which
                                 need gating).
      normalnode/carrier_recv.go kind 11 goes to repl.formationVote; it
                                 returns errReadinessOff when gating is off,
                                 so the carrier's fail() closes the session.
      normalnode/session.go      new field session.vote, nil unless a vote
                                 arrived with gating on.
      normalnode/formation*.go   reachable only through installedForFormation
                                 (needs readiness and formation) or with gating on.
  - Kind 11 with formation off: main and the branch reach the same end state,
    by different paths (see NON-BLOCKING 1). On main, Conn.Receive's
    DecodeNormalFrame refused kind 11 ("Unsupported normal control kind"),
    readSocket returned, and the session closed and its socket closed. On the
    branch, the frame decodes, is queued, passes or fails the Authorizer, and
    then repl.formationVote refuses it (errReadinessOff); fail() closes the
    session, and the OnSessionClose hook (carrier.forget) closes the link. In
    both cases the session is closed and nothing is kept. Other peer paths
    are unchanged: PeerManifest and PeerReady type-assert their payload, and
    the classes of every other control kind are unchanged.

BLOCKING: none

NON-BLOCKING:
  1. The claim "a vote closes its session as kind 11 did before" (README,
     formation_votes.go comment, TestFormationAuthenticatedVoteNeedsReadiness
     comment) is right about the end state but not about the path. On main
     the transport decoder refused the frame at once. On the branch it now
     passes the transport codec and the Authorizer, is queued behind earlier
     inbox messages, and is refused one layer later. So LastError's text
     differs ("inbound refused ..." or "readiness gating is off" against
     "socket session ended: ... normal control kind"). For an in-process
     Link, Deliver now returns nil and the close happens asynchronously,
     where it used to return the error. Nothing is kept, so this is no
     safety issue. Suggest calling it "refused and closed, as before; one
     layer later" and noting the LastError difference.
  2. Transport.md and the authz rule now let FormationVote through before
     READY for every normal node, whether or not readiness gating is on.
     Only the carrier's errReadinessOff stops it when gating is off. A
     belt-and-braces option is to refuse kind 11 in the Authorizer unless
     formation is configured. Optional; the test pins the current refusal
     (M1).
  3. internal/transport has no test of its own that pins FormationVote's
     Control class (M5 survives there and is killed only by the normalnode
     end-to-end test). A one-line case in the transport codec tests would
     localise it.
  4. The branch is behind main (NFS1). It merges cleanly, but the
     orchestrator's lost-test comparison against current main lists ten
     NFS1 tests until the branch is merged forward.

Verdict: PASS
```
