# Review round 1 for task e65 (EW1b), commits C1 and C2

Reviewed: `2654ee80` (C1, audit lines) and `9e705158` (C2, read-only
registry) on `claude/worker-card-task-q0nu48`, against merge base `7fd67cfe`
(on `origin/main`) and the merged plan `docs/design/Emergency-EW1b-plan.md`.
Host: `uname -n` = `vm` (cloud container, Go 1.26.0, tests run as root unless
stated). No `ask` CLI and no `crap-check.sh` exist here; neither was run and
neither counts as a blocker.

```text
Review round 1 for task e65
Checks run:
  - go build ./... : ok. go vet over the 32 packages that depend on the
    changed packages (go list -deps -test): clean. gofmt: clean.
  - go test -race -count=1 over those 32 packages: 25 ok, 7 without test
    files, exit 0 (controlledruntime 989 s, replication/simtest 656 s,
    daemoncli 19 s, normalnode 22 s). The frozen 9p packages that import the
    change (controlledruntime, runtimeprep, retained9plab) ran inside it.
  - go test -count=1 (no race) over the same 32: 25 ok, exit 0.
  - admin, emergencyadmin, hostreg and daemoncli test binaries run as
    uid 65534 (nobody): all PASS.
  - C1 alone (2654ee80): builds; admin/... and daemoncli pass.
  - golangci-lint: NOT RUN (binary built with go1.25, module needs go1.26).
  - crap-check.sh, ask info: NOT RUN (not in this container).
  - Docs: check_doc_size --base 7fd67cfe, doc_index check, check_readme_size,
    check_links on the three changed docs: all OK. Administration.md is at
    590 of 600 lines, 38,778 of 49,152 bytes.
  - Lost tests: 0 test functions of the merge base are missing; 18 added.
    No testdata, golden, v1/E2 format, Takeover spec or takeover code in the
    diff.
  - Mutants, 29 run in a separate worktree: 25 killed, 1 equivalent
    (strict-decode flag in ValidateEmergencyEventLine; the canonical compare
    covers it), 3 survived (below).
    Killed, C2 wiring: registry not handed to the command; no CheckDirs;
    install error ignored; no LossObserver; recovery request allowed;
    loss preview served; request/plan comparison dropped; Reconcile on a
    pending status; Reconcile in hostreg.Open; transition filter dropped;
    control key no longer needs all_origin_emergency.
    Killed, hostreg: symlink followed; file mode, file owner, directory
    mode, directory owner unchecked; overlap with outside trees and between
    the four directories; noncanonical binding; zero pin digest.
    Killed, C1: validator accepts any line; no canonical compare; validator
    not registered.
BLOCKING:
  1. internal/daemoncli/emergency_control_test.go:374-379, false pass. The
     assertion `hasW1Key(c)` that stands for "serve, mount and nfs-serve
     refuse the key like every W1 key" is always true: `c` is
     `s.configs[0]`, which startSolo (w1keys_test.go:49) has already stored
     with all_origin_admin, the policy and all_origin_emergency set. No
     other test covers the refusal. How to see it: delete
     `|| c.AllOriginEmergencyControl != ""` from hasW1Key
     (internal/daemoncli/w1keys.go:51); `go test -count=1
     ./internal/daemoncli` still passes (18 s), while
     `checkAllOrigin(Config{AllOriginEmergencyControl: "/x/binding.json"},
     false)` then returns nil, so a single-node configuration would accept
     the key and ignore it. The code on the branch is correct (it returns
     "the W1 keys ... require all_origin"); the proof is missing. The C2
     commit message cites TestW1KeysAbsentChangeNothing and
     TestNFSKeysAbsentChangeNothing for this refusal; they only show that
     the default configuration does not name the key and that the key list
     matches. Fix: assert on a configuration with all_origin unset and only
     the control key set that loadConfig (or checkAllOrigin) refuses it.
NON-BLOCKING:
  1. Untested wiring, two surviving mutants: internal/daemoncli/
     emergency.go:155-156. Replacing the `outside` argument of CheckDirs by
     nil, or dropping its control_dir entry, passes the whole daemoncli
     package. hostreg tests the function with trees the test supplies; no
     test pins that the daemon supplies volume_dir, mountpoint and
     control_dir, which Administration "EW1 daemon dispatch" states. Two
     rows in TestEmergencyControlRefusesStart (host_store under volume_dir,
     witness under control_dir) would pin it. Worth doing with the blocking
     fix.
  2. Red first for C2. The commit says plainly that the test first ran
     after a draft of the wiring existed and that red was observed by
     replacing the one line that hands the registry to the command. I
     repeated it: with `cmd.registry, cmd.minor = ...` (emergency.go:115)
     replaced by a no-op, TestEmergencyStatusReportsEnrolledRegistry fails
     at emergency_control_test.go:103 with exactly the quoted message, and
     TestEmergencyControlPendingPublishStaysPending fails too. That is
     sound evidence that the test depends on the wiring, and the order is
     disclosed, so I accept it. It is a mutation check, not a test written
     first; C3 onward should run the test before the wiring exists.
     C1's red (audit_test.go:42, unknown field "transition") reproduces
     with the registration removed.
  3. The six C2 defaults are fail closed in code and tested: no plan source
     (errNoEmergencyPlanner), no coordination reader (hostreg.Open with a
     nil policy, registry.ErrCoordination), loss previews refused,
     recovery principals get errEmergencyReadOnly after one denied audit
     event, reply is the plan document, registry read once. Administration
     records the first four clearly. Two are only implied: "returns the
     plan document" does not say that the reply is the canonical document
     itself and not base64 in a string, and "opened once at startup" does
     not say that a later revision shows only after a restart. One sentence
     each. The seventh default in the commit (control_dir also outside the
     binding's directories) is recorded.
  4. Plan C2 asks emergency-status for "the gates, the witness and the last
     durable progress". C2 reports boot_gate and witness as "not-installed"
     and control_sha256 as the progress. Reasonable before C3 and recorded
     in Administration; C3 must fill them.
  5. The plan's negative "foreign owner" is tested at the loader with
     another expected UID, not through the daemon start (stated in the
     commit). Acceptable; a chown needs root.
  6. C1 has no switch (the plan says none is needed): every binary that
     links emergencyadmin, so the daemon, now accepts a canonical
     EmergencyEvent line at append and reopen whatever its keys. Nothing
     writes one before C5, and the three line kinds cannot be confused (an
     EmergencyEvent has keys a LossEvent lacks, and the reverse). Noted so
     the merger knows the default audit reader is wider by exactly this.
  7. Function length: checkW1Keys is 53 lines (51 on main, both over 50);
     the new production functions are under 50. Six new test functions are
     over 50 lines (TestEmergencyControlRefusesStart 110,
     TestPreviewWritesNothing 92).
  8. Gaps the commit already lists and that C3/C5 must close: the registry
     opens after the node has started (Emergency-format cold start order
     wants it before the listener); Registry.Reconcile needs no signer, so
     C5's resume must keep it behind the Recovery level. Nothing in the
     daemon calls Reconcile today (two mutants that add the call are
     killed).
  9. The comment at internal/admin/audit.go:91-93 runs two sentences on one
     long line; cosmetic.
Verdict: BLOCKED
```

## Scope and rule checks

- **Plan steps.** C1 matches plan 2.2 C1 (validator registered by
  `emergencyadmin`, the three named tests, no switch). C2 matches plan 2.2
  C2 and 2.1 (package `hostreg`, the binding fields and file rules, both
  `VFSStore`s on the OS backend, `registry.Open` with nil signer and nil
  approvals, status, previews through `Registry.Preview`, approve, apply
  and resume as in EW1a, key `all_origin_emergency_control`) and rule 9
  (`registry.LossObserver` in `lossCommand`). All negatives of the plan's
  table are present; "pointer missing", "CURRENT older than the frontier"
  and "pending publish" compare the fixture tree byte for byte.
- **Off by default.** Without the key `installEmergencyControl` returns nil
  before touching a file (`TestEmergencyControlAbsentChangesNothing`: no
  registry on the service, EW1a replies, fixture unchanged). The single-node
  refusal is correct in code but not proven by a test: blocking item 1.
- **No mutation without gates.** `hostreg.Open` passes no signer and no
  approval verifier, so `Registry.CAS` returns "read-only without the
  frontier signer". The daemon calls only `Current` and `Preview`; neither
  writes. Recovery-level requests write one denied audit event and return
  an error with or without a registry. `Reconcile`, the one writer that
  needs no signer, has no caller in the daemon.
- **Direction.** Core wiring, off by default, no new broad spec or codec
  work beyond the binding document the plan names. No 9p, NFS, Takeover or
  format file is touched, so the NFS cache domain rule does not apply.
- **Hard rules.** No lab, production, Rocky, sink or key material involved.
  The fixture's frontier key is a throwaway derived from a fixed string in
  `hostregtest`; no command imports that package
  (`go list -deps ./cmd/...`: 0 matches).

## Review round 2 (partial, paused)

Paused on the orchestrator's usage stop; resumes after the reset. Reviewed so
far: `557b46b3` (review fix), `dbc0a2a4` (C3), `983ba9ed` (C4 boundary, docs)
on `claude/worker-card-task-q0nu48`. Host `vm`. **No verdict yet.**

```text
Review round 2 for task e65 (partial, paused)
Checks run:
  - go build ./..., go vet over the 17 packages that depend on the changed
    packages, gofmt: clean.
  - go test -race over those 17 packages: finished as this was written,
    exit 1. 11 ok (controlledruntime 796 s, normalnode, hostreg, registry,
    gate, ...); daemoncli FAILED once: TestNFSServeReadyDeclaresFailControls,
    nfsfail_test.go:157 "listen tcp 127.0.0.2:41981: bind: address already
    in use". My mutant runs of daemoncli ran on the same host at the same
    time, so this is probably a port collision of mine and not the change
    (the test and NFS code are outside the diff), but it is NOT confirmed:
    daemoncli -race must be rerun alone on resume.
  - Lost tests against 9e70515: 0 missing, 14 added. Links in the five
    changed docs: OK. README size: OK. The size and index checks fail in my
    tree only on REVIEW-e65.md itself (a review-branch file).
  - Item 1 (557b46b3): VERIFIED. Each of the five hasW1Key terms removed in
    turn; each mutant fails its own row of TestEmergencyKeysNeedAllOrigin
    (w1keys_test.go:199 "accepted"). Round-1 blocker closed.
  - Mutants on C3, 41 run: 35 killed, 6 survived.
    Killed, ordering (normalnode.Start): gate error ignored; gate moved
    after Listen; gate moved after startReplication; Install skipped;
    Install after Listen; Active not recorded; InstallAuthority allowed;
    startup installs; decision on a non-Normal endpoint accepted.
    Killed, launch ID: fallback to the incarnation; fallback to node_id in
    the daemon; uppercase accepted; zero accepted; launch key without the
    gate key; gate key without the control key; gate built without its key;
    gate key ignored.
    Killed, other: no guard source taken as revision 1; missing witness
    taken as zero; witness not written; negotiate always; Active false;
    self among the peers; witness owner and canonical checks;
    CurrentObject on a pending registry; boot not in status.
  - Item 3 (983ba9ed): the three C4 questions agree with the code and
    Takeover part 9 (one Target per request, codec/request.go:39; one
    Attestation artifact against OldLaunches, control_launch.go:28,39;
    per-VM guard tombstones, Takeover/09 l.333; Run and Recovery pinned,
    codec/verifier.go:55,124). The verifier refuses by default
    (DefaultLaunchEvidenceVerifier, control_launch.go:116, and a nil
    verifier takes it, :161).
BLOCKING (so far):
  1. internal/normalnode/node.go:146-150, untested criterion. Replacing
     `cfg.Transport.Authorizer, err = boot.Authorizer(...)` by
     `_, err = boot.Authorizer(...)`, so the endpoint keeps the plain normal
     Authorizer and the gate's is never on it, passes all of normalnode,
     daemoncli and emergency/... (go test -count=1). The plan's C3 is "the
     emergency Authorizer installed". Cause:
     TestBootGateHookRunsBeforeListener's hook returns the Authorizer it
     was given (emergency_gate_test.go:111 asserts n.authorizer == saw), and
     in the daemon tests the barred node has no authority, so the normal
     Authorizer refuses anyway. Fix: a hook that returns a distinct wrapper
     and an assertion that the endpoint uses it (or a frame the gate alone
     refuses).
  2. internal/emergency/hostreg/boot.go:98-102, untested safety rule.
     Ignoring WriteWitness's error (boot proceeds, witness not durable)
     passes hostreg, daemoncli and normalnode. The plan says a failed
     witness sync is a Refuse, and the witness must be durable before the
     daemon acts. TestWitnessPersistedBeforeActing exercises WriteWitness
     alone, never Boot. Fix: a Boot test with witnessHook failing that
     expects ErrBootRefused and the old witness.
NON-BLOCKING (so far):
  1. Binding "members" (format change to C2's binding): only hostreg and
     its tests use it; hostreg is not on main; docs name the field. Its
     validation is not pinned: accepting any member count and accepting an
     unsorted list both survive (binding.go:74-80).
  2. WriteWitness without the file sync or the directory sync survives;
     only a crash harness can see it (plan section 4), note for C5 on.
  3. The C3 commit lists the 15 refusal rows as including "uppercase" and
     "control unreadable, corrupt"; the daemon table has neither (it has
     "control pending"; uppercase is in hostreg's TestBootRefusesWithout-
     LaunchID). The count of 15 is right.
  4. RecoveringEmergency is never run through Installed.Boot or Start
     (commit states it). Code treats it as Barred (Active): no authority.
  5. Boot's comment "A refusal writes nothing" and WriteWitness's "any
     failure leaves the old witness" do not hold for a failure after the
     temporary file or after the rename (BOOT.tmp left; new witness in
     place). Fail-safe direction, wording only.
  6. Over 50 lines: Boot 53, Start 56, checkW1Keys 57.
  7. Plan doc at 596 of 600 lines and 48,380 of 49,152 bytes.
Still unchecked:
  - daemoncli -race rerun alone (see above), and a non-root run;
  - the outcome table row by row against gate/boot.go for Normal and
    Barred frames (gate.Authorizer behaviour after Install), and that no
    listener or outbound dial exists before the gate in startReplication-
    Serve (read, looked right, not yet argued in full);
  - default path proof for C3 (TestBootGateAbsentKeepsNormalAuthorizer and
    the absent-key tests read, not mutated);
  - Administration and Emergency-daemon-wiring claims line by line;
  - false-pass read of the C3 tests beyond the mutants above.
Verdict: none (paused); two blocking findings stand so far
```


## Review round 2 (final): 557b46b3, C3, 983ba9ed, C5

Completes the partial round above. Reviewed `557b46b3`, `dbc0a2a4` (C3),
`983ba9ed` (docs) and `5b92be8e` (C5) on `claude/worker-card-task-q0nu48`.
C4, now in work, is not part of this round. Host `vm`; no `ask`, no
`crap-check.sh` (not run, not a blocker).

```text
Review round 2 for task e65
Checks run:
  - go build ./..., go vet over the 18 packages that depend on the changed
    packages (go list -deps -test), gofmt: clean.
  - go test -race -count=1 over those 18: 12 ok (controlledruntime 1012 s,
    normalnode 27 s, hostreg, registry, gate, emergencyadmin, ...),
    daemoncli FAILED once in TestNFSServeRequiresReservedPorts
    (nfskeys_test.go:525, "listen tcp 127.0.0.2:43871: bind: address
    already in use"). daemoncli -race rerun alone three times: ok, ok, ok
    (26-28 s). Three different NFS tests have now failed this way, only
    while another test process ran on the host; the tests and the NFS code
    are outside the diff (freePort in replserve_test.go:57 releases the
    port before it is used). Not caused by this change.
  - emergencyadmin, hostreg, normalnode as uid 65534: PASS. daemoncli as
    uid 65534: one run, same NFS bind failure (TestNFSServeFailForGood)
    while the race run was active; not rerun.
  - golangci-lint: NOT RUN (go1.25 binary, go1.26 module).
  - Docs on the task branch (review file set aside): check_doc_size --base,
    doc_index check, check_links on the five changed docs: OK. The plan is
    at 596 of 600 lines and 48,399 of 49,152 bytes.
  - Lost tests: 0 missing against 9e70515 (27 added in this round's
    commits). No golden, v1/E2 format, Takeover spec or takeover code in
    the diff.
  - 557b46b3: verified (see the partial round); round-1 blocker closed.
  - C3 outcomes against gate/boot.go:115-140 and the plan's table:
    Refuse: every refusal returns before WriteWitness and before
    startReplication and Listen; 15 rows through the real start check the
    dial, the admin socket and the fixture bytes. Normal: witness written,
    listens, three daemons READY. Barred: witness written, listens, no
    authority at startup or through InstallAuthority, no session either
    way. RecoveringEmergency: handled as active, like Barred; not run
    through Boot or Start by any test (stated by the worker).
    Launch ID: only Config.AllOriginEmergencyLaunchID reaches Boot;
    empty, malformed, uppercase and zero refuse "no launch id configured".
    Default path: without the gate key no hook is built and Start is as
    before (two mutants killed).
  - 983ba9ed: accurate (partial round). C5 keeps C4 deferred and refusing.
  - Mutants, C3: 41 run, 35 killed, 6 survived (partial round).
    Mutants, C5: 31 run, 27 killed, 1 equivalent (memory before store: the
    sticky failure hides it), 3 survived.
    Killed, C5: key ignored; apply state without the key; key without the
    gate key; key not a W1 key; a failed "requested" or "denied" audit
    append ignored; unlisted peer allowed; approve served; no Admit; nil
    verifier skipped; nil guard skipped; rejected reported as applied;
    store error not sticky; failed flag unchecked; load error ignored;
    over capacity; contradicting records; last ordinal or transitions not
    loaded; nil store; pointer above the records; misnamed record; no
    exclusive create; directory mode; ordinal written before the record;
    missing ORDINAL read as zero.
BLOCKING:
  1. C3, internal/normalnode/node.go:146-150, untested criterion.
     `_, err = boot.Authorizer(cfg.Transport.Authorizer)` (the endpoint
     keeps the plain normal Authorizer) passes normalnode, daemoncli and
     emergency/... . The test hook returns the Authorizer it was given
     (emergency_gate_test.go:111), and a barred daemon has no authority,
     so the normal Authorizer refuses anyway. Fix: a hook returning a
     distinct wrapper and an assertion that the endpoint uses it.
  2. C3, internal/emergency/hostreg/boot.go:98-102, untested safety rule.
     Ignoring WriteWitness's error, so the boot proceeds on a witness that
     is not durable, passes hostreg, daemoncli and normalnode. The plan
     makes a failed witness sync a Refuse. TestWitnessPersistedBeforeActing
     exercises WriteWitness alone. Fix: a Boot test with witnessHook
     failing that expects ErrBootRefused and the old witness.
  3. C5, internal/daemoncli/emergencyapply.go:147-149, untested gate.
     Removing the VerifyApproval call passes the whole daemoncli package,
     and so does moving Admit in front of it. The only verifier in the
     tests accepts everything (emergency_apply_test.go:29) and
     TestApplyRefusals has no row where it refuses. So nothing shows that
     an approval with a bad signature is rejected, or that it is rejected
     before it is consumed. The commit lists "consume before verifying" as
     a killed mutant; I could not reproduce that. The daemon has no
     verifier today, so nothing is exposed now, but this is the check that
     C6 will rely on. Fix: a refusing verifier row that expects
     "rejected", no effect, and a byte-identical replay state.
NON-BLOCKING:
  1. C3: binding "members" count and order checks are not pinned (two
     surviving mutants, binding.go:74-80). The format change itself
     touches nothing outside hostreg and its tests; hostreg is not on main.
  2. C3 and C5: dropping a file or directory sync survives everywhere
     (WriteWitness; the replay store's are covered only by step hooks).
     Only the crash harness can see these (plan section 4).
  3. C5: the owner check on a replay file survives (replay.go:128); the
     doc lists "foreign-owned" as refused.
  4. C5: a crash between the exclusive create and the file sync can leave
     a torn record, which makes the state unknown for good; the daemon
     never deletes. Fail closed and documented, but there is no described
     repair step for the operator.
  5. C5: with a damaged replay state the daemon answers "no approval
     verifier", since that check comes first (emergencyapply.go:130-136).
     Harmless today; the order matters once a verifier exists.
  6. C3 commit text names refusal rows ("uppercase", "control unreadable,
     corrupt") that the daemon table does not have; the count 15 is right.
  7. Comments: Boot's "a refusal writes nothing" and WriteWitness's "any
     failure leaves the old witness" do not hold after the temporary file
     or the rename. Wording only; the direction is fail safe.
  8. Over 50 lines: Start 56, Boot 53, checkW1Keys 59, Load 50.
  9. The NFS port flake above deserves its own task: freePort hands out a
     port it has already closed.
  10. C5's race run of the frozen 9p importers was unfinished at commit
     time; it passed here.
Verdict: BLOCKED
```

Passed in this round: `557b46b3` and `983ba9ed`. Blocked: C3 (items 1, 2)
and C5 (item 3). All three are missing tests; I found no wrong behaviour in
the code as written.

## Review round 3: C4 (c40f4b18), the round-2 fixes (f3030e74), C1-C5 as a unit

Reviewed on `claude/worker-card-task-q0nu48` at `f3030e7`. Host `vm`; no
`ask`, no `crap-check.sh` (not run, not a blocker).

```text
Review round 3 for task e65
Checks run:
  - go build ./..., go vet over the 13 packages that depend on the changed
    packages (go list -deps -test), gofmt: clean.
  - go test -race -count=1 over those 13: 7 ok (controlledruntime 976 s,
    normalnode, hostreg, launchverify, fencebroker, retained9plab,
    runtimeprep); daemoncli failed once in TestNFSServeRefuseAll
    (nfsfail_test.go:284, "bind: address already in use"), the known NFS
    port flake, a fourth test this time and with no daemoncli mutant
    running. daemoncli -race alone, twice: ok, ok.
  - launchverify, fencebroker, hostreg, normalnode, daemoncli as uid 65534:
    all PASS.
  - Trial merge with origin/main (43 commits ahead of the merge base):
    clean; build and vet clean; daemoncli, emergency/..., normalnode,
    fencebroker, admin/... pass; doc size and index checks pass.
  - Docs on the task branch: check_doc_size --base, doc_index check,
    check_links: OK. Lost tests against 5b92be8: 0 (10 added). No golden,
    v1/E2 format, Takeover or Emergency-format spec, takeover code or
    fencebroker/codec file in the diff; fencebroker gains only
    guardread.go and its test.
  - golangci-lint: NOT RUN (go1.25 binary, go1.26 module).
  - Item 2, f3030e74, each fix checked with its mutant:
    endpoint keeps the plain Authorizer: killed by
    TestBootGateHookRunsBeforeListener (emergency_gate_test.go:126);
    WriteWitness error ignored: killed by
    TestBootRefusesWhenWitnessNotPersisted (boot_witness_test.go:63);
    VerifyApproval removed: killed by TestApplyRefusals "verifier refuses
    the signature" (emergency_apply_test.go:334); Admit before
    VerifyApproval: killed by the same row (:341). All three round-2
    blockers are closed.
  - Item 1, C4. Refusal rows: 32 counted in TestLaunchVerifierRefusals.
    Mutants: 28 run, 25 killed, 2 equivalent, 1 survived (blocking 1).
    Killed: recovery := generation; run pin; attestation count; target
    check removed whole; tombstone against the attested binding; guard
    revision only; guard digest only; artifact length and digest; allowlist
    pin; key pin; policy pin; mechanism; host boot; form-2 binding; request
    domain; evidence union of generations and views; any verifier version;
    incomplete pins; duplicate VM; trailing set bytes; ReadGuard VM;
    ReadGuard revocation; unvalidated binding in hostreg.
    Equivalent: domain.Launch against the old launch (Plan.Validate already
    refuses it, control_plan.go:271); target VM alone (the codec's
    enrolment check ties VM to node).
    Survived but minor: a node with two enrolled targets accepted.
  - Recovery pin, judged against the specs. Takeover part 9 defines the
    request field only as "recovery UUID"; in form 1 it is the attempt
    UUID (Takeover part 5, l.411). Emergency-format part 2 (l.126-139)
    defines the form-2 binding and says nothing about run or recovery.
    The Plan's transition is the emergency's per-attempt identifier, and
    LaunchEvidence carries the same transition, so "recovery = Plan
    transition" is the direct analogue of form 1. The other candidate, the
    Plan's generation, names the result and not the attempt. The choice
    cannot weaken the check: the request also binds the exact Plan
    ObjectRef, and a wrong value refuses (row "recovery is not the plan's
    transition"; the recovery := generation mutant is killed). I accept
    it. It is marked as a delegated default in the wiring spec; a spec
    sentence in Takeover part 9 should fix it when the owner confirms.
  - Off by default: C4 adds no key. No non-test code calls
    Installed.LaunchVerifier, launchverify.New, PlanGuard or ReadGuard
    (grep over internal and cmd). The daemon still has no guard source, so
    every start with the boot-gate key refuses, and apply still has no
    verifier. New with a missing pin or a nil store returns the refusing
    default (TestVerifierComesOnlyFromPins).
  - Broker read API: Getter has only Get; AttestationPath and ReadGuard
    wrap existing unexported helpers and write nothing. ReadGuard refuses
    a missing tombstone, a corrupt one, one of another VM and one that
    does not revoke the launch (TestReadGuard, two mutants killed).
  - Item 3, C1-C5 as a unit. Six keys, all absent by default, each needing
    the one before it and all_origin (TestEmergencyKeysNeedAllOrigin, six
    rows; TestW1KeysAbsentChangeNothing and TestNFSKeysAbsentChangeNothing
    carry all six names). Without keys the start is as on main. With all
    keys the daemon refuses at the guard. Nothing in C1-C5 mutates the
    registry: no signer, no Reconcile caller, apply rejected. Safe to
    merge once the two items below are fixed.
BLOCKING:
  1. C4, internal/emergency/launchverify/verify.go:346, untested rule.
     Replacing `r.Target.Launch != codecLaunch(launch)` by a comparison of
     the node alone passes the whole launchverify package. No row has an
     attestation for the right node and VM but another incarnation or
     launch ID; "one attestation twice" and "another order" both differ in
     the node. Rule 1 of the C4 defaults says the request targets exactly
     old launch i, "same incarnation and launch", and a tombstone revokes
     by incarnation or launch ID (fencebroker/records.go:141), so the later
     checks do not fully stand in for it. Fix: one row, same node and VM,
     another incarnation (and one with another launch ID), expecting
     "attestation covers another launch".
  2. docs/design/Emergency-EW1b-plan.md:16-17, false status. Section 0
     still says "Plan only: nothing here is implemented", and the plan
     nowhere says that C6 to C9 are not written and wait for the broker's
     file store (W9). Only the wiring spec says it
     (Emergency-daemon-wiring.md:150-157). The plan's Q3 and step C6 read
     as if C6 follows with test seams. The plan is at 596 of 600 lines, so
     replace the two lines of section 0: C1-C5 implemented, off by
     default; C6-C9 not written, waiting for W9 (and C9 for plan Q1); link
     to the wiring spec.
NON-BLOCKING:
  1. Guard revision as a sum. It only grows for a fixed set of VMs, but a
     later Plan that fences fewer VMs derives a lower value than an
     earlier one. The boot gate refuses a guard below its witness, so this
     fails closed, but it could block a legitimate later launch. To decide
     before C6 binds this value into the frontier and the witness.
  2. The attestation set is a new small container format, and a
     LaunchEvidence `attestation` Artifact now means a set. It is recorded
     as a delegated default in the wiring spec only; Emergency-format part
     2 still describes one attestation. A cross-reference there belongs to
     the owner's confirmation.
  3. vmOf accepts nothing but exactly one enrolled target per node; the
     "two targets" case is not pinned.
  4. VerifyLaunchEvidence is 66 lines.
  5. C4's red was observed with New stubbed to the refusing default, after
     a draft existed (disclosed). Sound as evidence that the test depends
     on the verifier; again not a test written first.
  6. Still open from round 2 and listed by the worker: binding member
     count and order, sync-drop mutants (crash harness), replay file owner
     check, comment wording, functions over 50 lines.
  7. The NFS port flake now fails about one multi-package run in one. It
     makes every full race run of daemoncli look red; worth a task of its
     own before the merge gate depends on it.
  8. The merger should rerun the race set on the merge result; I ran only
     the near packages without -race on a trial merge.
Verdict: BLOCKED
```

Both blocking items are small: one test row pair and a two-line status
replacement. The round-2 blockers are closed, and I found no wrong
behaviour in C1 to C5.

## Review round 4: the two round-3 items (a975561a)

Reviewed `a975561a` on `claude/worker-card-task-q0nu48`, only against the
two round-3 blocking items. Host `vm`; no `ask`, no `crap-check.sh`.

```text
Review round 4 for task e65
Checks run:
  - Diff f3030e7..a975561: 12 test lines in launchverify/verify_test.go and
    three docs; no production code. go build ./..., go vet and gofmt on
    launchverify: clean.
  - go test -race -count=1 on launchverify, hostreg, fencebroker: ok, ok,
    ok. Importers not rerun (tests and docs only).
  - Item 1: TestLaunchVerifierRefusals now has 34 rows. The two new ones
    sign a request for the right node and VM with another incarnation, and
    with another launch ID; both expect "attestation covers another
    launch". Three mutants at verify.go:346, all killed: node compared
    alone (the round-3 survivor), incarnation unchecked, launch ID
    unchecked; each fails its own row at verify_test.go:398.
  - Item 2: plan section 0 now reads "C1-C5 built, off by default, never
    run on the lab. C6-C9 not written: they wait for the broker's file
    store (W9), C9 also for Q1", with a link to the wiring spec. True
    against the branch. The plan stays at 596 lines (48,459 bytes).
  - Docs: check_doc_size --base, doc_index check, check_links on the three
    changed docs: OK.
  - The commit also adds one sentence to Takeover part 9 (a form-2
    request's run is the Plan's run, its recovery the Plan's transition),
    marked as a delegated default the owner may override, and the wiring
    spec points to it. It defines two request fields only; it touches no
    proof obligation, no authority or fence rule, and nothing the NFS
    cache domain rule depends on.
BLOCKING: none
NON-BLOCKING:
  1. Takeover part 9 and the wiring spec say the recovery pin was
     "accepted in review". That is my reading in round 3, not the owner's
     confirmation; the text does say the owner may override.
  2. Carried over, unchanged: the non-blocking items of rounds 2 and 3
     (guard revision as a sum, to decide before C6; the attestation set
     not cross-referenced in Emergency-format; binding member count and
     order; sync-drop mutants for the crash harness; replay file owner
     check; functions over 50 lines; the NFS port flake; a full race run
     on the merge result).
Verdict: PASS
```

With this, C1 to C5 (and the fixes `557b46b3`, `f3030e74`, `a975561a`)
have no open blocking finding from rounds 1 to 4.

---

# Earlier rounds on this branch: the plan-only phase of e65 (kept unchanged)

Review round 1 for task e65

Reviewed: `origin/claude/worker-card-task-q0nu48` at `5e0c10c` against
`origin/main` at `1c1c1d63` (merge base = main tip). Reviewer host
(`uname -n`): `vm`. Plan-only task, no Go code changed: steps 2 and 4-6 of the
card are skipped; the deliverable is checked against the task.

Checks run:
- No `ask` CLI and no `crap-check.sh` in the cloud: neither was run (not a
  blocker; no Go code changed, so no build, `-race`, mutants or red-first
  apply).
- `git diff --name-status origin/main...`: `A docs/design/Emergency-EW1b-plan.md`,
  `M docs/Index.md` (+1 line), `M tools/docs/doc_index.py` (+1 data line).
  In scope. No test removed, no golden or format touched, no wiring added.
  Takeover.md and takeover code untouched (cache domain rule not applicable).
- `python3 tools/docs/doc_index.py check`: OK.
- `python3 tools/docs/check_doc_size.py --base origin/main`: OK (plan is 561
  lines, 45082 bytes; limits 600 / 49152; summary block present).
- `python3 tools/docs/check_links.py` on the plan and Index.md: OK.
- `python3 tools/docs/check_readme_size.py`: OK.
- `python3 -m unittest discover -s tools/docs`: 62 tests OK.
- Section 1 file:line claims: about 150 references checked with `sed -n` on
  main. All name the stated symbol except two that are one line off (below).
- Spec claims spot-checked and found true: REPORT.md EW1 row (l.616 on the
  plan-report branch); Administration "EW1 daemon dispatch" and the open
  ordinal scope (l.443-452); "No missing-file initialization is allowed on
  boot" (Emergency-format part 2, l.22); verifier_version 2 / coverage_form 2
  (Emergency-format part 2 l.109-112, part 4 l.138); cold start order
  (Emergency-format part 3 l.43); `native-vm-stop-v1`; NFS7 plan §5a and
  phase B; Progress report 12-18 19:55 (fifth attempt stopped at W5b);
  runbook E02-E04; `TestW1KeysAbsentChangeNothing` and
  `TestNFSKeysAbsentChangeNothing` exist.
- Task coverage: all six required sections are present; each of the six wiring
  items has a commit (C1-C9), a red-first test, negatives and a key that is
  absent by default; twelve open questions, each with a default.

BLOCKING:

1. `docs/design/Emergency-EW1b-plan.md:166-176`, `:447-457`, `:471-473`,
   against `internal/emergency/gate/boot.go:115-140` and
   `docs/spec/Emergency/01-scope-interface-control.md:243-254`. The plan
   contradicts itself and the code on what a boot does, and this makes its
   lab claim false.
   - a. C3's red-first test is `TestBootGateRefusesBeforeListen`, "with an
     active Control naming another designated node". `gate.Decide` returns
     `Barred` for that case, not `Refuse` (boot.go:134-135; the spec: "every
     other member boots barred"). The plan's own C3 text says only `Refuse`
     fails `Start`; `Barred` installs the emergency policy and the start goes
     on (and C7 needs a Barred node up to open `admit.OpenPeer`). So the test
     as described asserts the wrong outcome, or the Barred handling is not
     what C3 says. One of the two must change.
   - b. E02-neg case (c) (l.451-455) uses the same Barred case and expects
     "no listener, the named refusal, nothing written". By C3 a Barred boot
     is not refused and persists a witness. And with C3 alone (l.175-176)
     every boot refuses with "unreadable broker" (`checkWitness` checks
     `GuardErr` before the phase), so on the lab case (c) refuses for the
     guard, not for the designated node. It is not "the old peers boot, no
     autojoin half".
   - c. E03-neg "after C7" (l.456-457) applies an admit plan through the
     daemon. The apply key needs the boot gate key (l.110-111); the boot gate
     refuses every start without a guard source; C4 adds only a reader and
     the file store stays W9 (Q3, l.513-516); a refused start opens no socket
     (l.163-164). So before N2 no daemon with the apply key starts on the lab
     and E03-neg cannot send a request. The claims "what a window can show
     before that, with exactly the EW1b code" (l.448-449) and the order
     "NFS8 → E02-neg and E03-neg in one window → (after N1, N2, N4, N5)"
     (l.471-472) are false for E03-neg and for E02-neg (c).
   How to see it: read boot.go:115-140 and :177-184 next to plan l.157-176
   and l.447-457. Fix (doc only): state per outcome whether the endpoint
   listens; rename or re-case the C3 red-first test; say which negatives the
   lab can reach before a guard source exists (only refusals at binding,
   control and guard load), and move the rest behind N2 or name a reviewed
   lab guard source as a need.

NON-BLOCKING:
- Line references one off: `control_launch.go:117` is blank,
  `DefaultLaunchEvidenceVerifier` is at `:116`; `fencebroker/guard.go:52` is
  the lock, `CheckLaunch` is at `:51`.
- "W9" means two things in the plan: the broker work package (l.34, l.197,
  Q3) and the last NFS7 window step (l.463-464). Write "NFS7 step W9" or name
  the broker task differently.
- Rule 17 (l.350-352) says EW1b deletes no witness file, but 4.1 removes pin
  files under `<witness>/pins/` in `ReleasePins`, and the existing
  `VFSStore.CreateObject` unlinks a residue object. State the two exceptions
  in the rule.
- Rule 9 (l.319-323) leaves `acceptLossCommand` untraced. For C2's author:
  `internal/daemoncli/acceptloss.go` does not contain the word `Emergency`
  on main, so the observer is not supplied in that file today.
- Direction, "Current direction": further core wiring (W and EW tasks) runs
  at most two tasks at a time, and item 5 allows no new broad spec or codec
  work. The plan does not mention the first, and it adds a binding file
  format (`homelabfs.emergency-binding/1`) and files a frame-mapping "spec
  and golden" task (Q1). Say how C1-C9 fit the two-task limit and that the
  binding format stays as small as the policy file's.
- Q2 makes the daemon read the frontier signing key from a file once the
  apply key is set. This is a key-custody decision taken as a default; C5/C6
  reviewers should check it against Emergency-format before code.
- The plan is at 561 of 600 lines and 45082 of 49152 bytes. The fix for the
  blocking item and the per-commit updates it promises will push it over;
  move the lab section or the open questions to a part when that happens.
- `TestNoConfigSelectsAVerifier` (C4) is a source scan; a scan can pass while
  a new constructor path exists. Prefer a test on the constructor's inputs.

Verdict: BLOCKED

---

Review round 2 for task e65

Scope: only round-1 BLOCKING 1 (a-c), as fixed in `948921bb` on
`claude/worker-card-task-q0nu48` (one file changed:
`docs/design/Emergency-EW1b-plan.md`, +69 -42). Reviewer host (`uname -n`):
`vm`.

Checks run:
- `git diff 5e0c10c 948921bb`: read in full; the diff against `origin/main`
  still touches only the plan, `docs/Index.md` and `tools/docs/doc_index.py`.
- C3 boot-outcome table against `internal/emergency/gate/boot.go:115-140`,
  `:177-187` and `registry.Active` (`transition.go:86`): every row agrees.
  Refuse: identity, Control or witness failure, guard unreadable or revision 0
  (`boot.go:182-187`), designated node with another launch (`:136-137`),
  zero witness returned, so nothing to write. Normal: phase ENROLLED or
  EXIT_COMMITTED. Barred: active Control, not designated (`:134-135`).
  RecoveringEmergency: exactly `Control.Current`. The guard checks run before
  the phase switch, so "without a guard source no outcome but Refuse is
  reachable, a Normal boot included" is true.
- Against `docs/spec/Emergency/01-scope-interface-control.md:243-254`: same
  four outcomes and the same refusal list; "the caller persists the returned
  witness before acting" is kept.
- 1a: the red-first test is now `TestBootGateBarredAdmitsNoNormalSession`
  (Barred: listens, refuses the normal session, witness persisted); the
  refusal table is a separate negative, `TestBootGateRefuseOpensNoListener`.
  Consistent with C3's table and with C7 needing a Barred node up. Fixed.
- 1b: E02-neg (c) is gone. The early lab steps are load refusals (after C2)
  and the guard-load refusal (after N1 and C4, "unreadable broker", no
  witness written, whatever the Control says); every Barred,
  RecoveringEmergency or gated Normal boot is stated to be behind N2. Fixed.
- 1c: E03's negatives are now steps of E03 itself, with the reason (apply key
  needs the boot gate; a refused start opens no socket). The order line reads
  NFS7 step W9 → NFS8 → load refusals → after N1 the guard-load refusal →
  after N1, N2, N4, N5 the profiles. No lab guard source is taken as a
  default. Fixed.
- `tools/docs/doc_index.py check`: OK.
- `tools/docs/check_doc_size.py --base origin/main`: OK.
- `tools/docs/check_links.py` on the plan and Index.md: OK.
- `tools/docs/check_readme_size.py`: OK.
- `python3 -m unittest discover -s tools/docs`: OK.

BLOCKING: none

NON-BLOCKING:
- The plan is now 588 of 600 lines and 47668 of 49152 bytes. It passes, but
  the next edit will need the split its own section 7 names.
- The same commit also took the round-1 non-blocking items (line references,
  "broker task W9" / "NFS7 step W9", rule 17 exceptions, the accept-loss
  observer, the Direction limits, the Q2 key-custody note, the C4 constructor
  test). Seen in the diff, not re-reviewed beyond reading.

Verdict: PASS
