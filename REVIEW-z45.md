```text
Review round 1 for task z45
Reviewed: origin/claude/authenticated-first-start-formation-qbl0s9 at 575ee8b,
  against origin/main (c50b7c9; merge base f34042bf). Host (uname -n): vm.
Checks run:
  - No `ask` CLI and no crap-check script in the cloud container: `ask info z45`
    and step 6 were not run (not counted as blockers). Criteria were taken from
    the task text in the review prompt.
  - Read AGENTS.md, docs/Direction.md "Current direction" (item 5 names z45's
    new message as the allowed exception), and the new spec section
    Replication-protocol.md "Authenticated formation (W1, z45)".
  - go build ./... and go vet on the 4 changed packages: OK (go1.26.0).
  - go test -count=1 on internal/{normalnode,journal/record,replication/authz,transport}: all ok.
  - go test -race -count=1 -timeout 60m (16 GB ulimit -v, GOMEMLIMIT=6GiB) on
    the changed packages plus their importers daemoncli and
    replication/simtest: normalnode, record, authz, transport and daemoncli
    ok; simtest ok too (see RACE).
  - Mutants (run in a separate worktree), 18 applied, 17 killed:
      M1  authenticated() -> nil              KILLED (...PartlyInitialisedNeverServes)
      M2  vote phase ignored                  KILLED (...ReplayRefused)
      M3  non-A takes COMMITTED from any peer KILLED (...CommitOnlyFromSequencer)
      M4  A skips missing PREPARED votes      KILLED (...PartlyInitialisedNeverServes)
      M5  formation UUID ignored              KILLED (...ReplayRefused)
      M6  session-header check removed        KILLED (...ReplayRefused)
      M7  readiness-gate check removed        KILLED (...VoteNeedsReadiness)
      M8  formationVotes ignores the authority hash   SURVIVED (see NON-BLOCKING)
      M9  prepared.json scheme check removed  KILLED (TestFormationPreparedSchemeChecked)
      M10 manifest hash ignored               KILLED (...ReplayRefused)
      M11 authz PREPARED to any receiver      KILLED (authz TestFormationVoteRules)
      M12 authz COMMITTED from any sender     KILLED (authz TestFormationVoteRules)
      M13 validator accepts a zero manifest hash      KILLED (record TestFormationVoteControlKind)
      M14 non-A checked as if it were A       KILLED (...FreshGroupServes)
      M15 Announce sends nothing              KILLED (...FreshGroupServes)
      M16 carrier drops inbound votes         KILLED (...FreshGroupServes)
      M17 A sends no COMMITTED votes          KILLED (...FreshGroupServes)
    (The first M10 attempt did not compile and is not counted.)
  - Test inventory: every Test* in formation_test.go at the merge base still
    exists. TestFormationLostMemberDoesNotReachServing and
    TestFormationPartlyInitialisedGroupDoesNotReachServing have unchanged bodies
    (git diff shows only context lines near them).
  - Goldens: no testdata or golden file changed. Control tags 1-10 and their
    encoding are untouched; tag 11 is appended (controlPayload/controlKind loop
    bound extended). The record test pins kind 11's exact bytes.
  - fsservice: the diff touches no file under internal/fsservice, so the j55
    flake (TestPrivateControlNamespaceReservationAndExistingConflict) is
    outside z45.
  - Function length (awk over the changed .go files): one new function is
    over 50 lines, the test TestFormationVoteControlKind (65). The other two
    hits (validateNormal 67, validateNormalRecovery 56) were already that long
    on main and z45 does not change them.
  - Takeover.md / takeover code: not touched, so no Cache domain rule check
    applies.

Protocol review (origin proof):
  - Origin: the vote has no member field. Replication.formationVote stores it
    only if c.Header == reversed(session header), so the sender launch,
    receiver, session and authority hash must all match. It is kept on that
    session under s.peer, the peer launch the session was negotiated with.
    Before that, the Authorizer's snapshot binds the frame's source and
    destination to the session peer, the cluster and the negotiated session.
    view.control binds the header to the frame and the installed authority.
    Replication.Open keeps one session per peer node. A vote therefore cannot
    be produced in another member's name (header check; M6), and the tests
    cover replaying it on another session or after the session closed.
  - Replay across launches or authorities: votes live only on sessions.
    Install and reinstall drop every session (dropAllLocked), and a restart
    means a new launch. A vote counts only when its formation UUID, manifest
    hash and phase match (M2, M5, M10), and the manifest names every member's
    exact launch.
  - Direction: authz admits PREPARED only with receiver == installed
    sequencer and COMMITTED only with sender == installed sequencer (M11,
    M12). authenticated() also requires the exact phase: A takes PREPARED
    from every other manifest member, and every other member takes COMMITTED
    from authority.Sequencer only (M3, M14).
  - Readiness gating: with r.gate == nil the vote returns errReadinessOff and
    the session closes (M7; the over-the-wire close is tested). On main,
    kind 11 did not decode, so the session closed there too.
  - Lost disk, second initialisation, old scheme: prepared.json is
    write-once, so formed peers cannot prepare or vote for a new manifest.
    FormationAnnounce reads prepared.json, so it always announces the
    member's one old manifest. A pins the member's first incarnation.
    unauthenticated-v1 and any other scheme are refused for both commit and
    announce (M9).
  - SERVING: reported only after every check passes, through
    ReportReadiness under the installed hash. Every refusal returns before
    the report.
  - Changed tests: each change is justified in its comment.
    FreshStartRecordsButStaysClosed now stops before the commit, and the full
    formation is in ...AuthenticatedFreshGroupServes.
    SecondInitialisationRefused now expects the first formation to keep
    serving, and ...AuthenticatedSecondInitialisationNeverServes covers a
    group that never served. PreparedSchemeChecked adds the old scheme and
    the announce path and keeps the restored-record positive control.
    Coverage is not lost.
  - Default path: TestW1DefaultPathUnchanged, the default-start tests and
    admin TestDefaultAdminOperationSetUnchanged were not edited and pass.
    The only default-reachable change is that kind 11 now decodes, and with
    gating off its session closes, as before.
  - Doc claims checked against code: the Normal-format row and tag note, the
    Transport class table and Authorizer bullet, the spec steps and
    fail-closed list, and the README paragraph. All match the code. The
    README claim that the -race run on fcccfd3 covers the final code holds:
    fcccfd3..575ee8b changes no .go file.

RACE: all 6 packages ok, exit 0 (normalnode 40.1s, record 26.1s, authz 1.6s,
  transport 3.4s, daemoncli 14.1s, replication/simtest 2343.9s).

BLOCKING: none
NON-BLOCKING:
  1. internal/normalnode/formation_votes.go:52 - mutant M8 (drop `r.hash != hash`
     from formationVotes) survives. It is effectively equivalent: every
     install drops all sessions, and ReportReadiness checks the hash again.
     The check is still worth pinning (for example, call formationVotes with
     a different hash and expect an empty map) so it is not lost as dead
     code.
  2. internal/normalnode/formation.go:253-265 - on A, FormationCommit reports
     SERVING before it sends the COMMITTED votes. If a send fails it returns
     an error although A is already serving. The spec covers recovery ("a
     repeated commit re-checks and re-sends"), but an operator reading the
     error may take it as a refusal. Consider a distinct error, or say in the
     doc comment that A may be serving when a send error is returned.
  3. internal/journal/record/formation_vote_test.go:14 -
     TestFormationVoteControlKind is 65 lines, over the 50-line guideline.
     It could split the layout golden from the invalid-vote table.
  4. internal/replication/authz/rules.go:139 - PREPARED is admitted from
     any admitted launch (a reader or witness too) to A. This is harmless
     because authenticated() counts only manifest members, but the comment
     says "from a member".
  5. Replication-protocol.md race paragraph: the phrase "files no `.go` file
     names" is garbled. It presumably means "changes no .go file".
Verdict: PASS
```
