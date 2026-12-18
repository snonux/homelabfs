```text
Review round 1 for task l15
Reviewed: origin/claude/worker-card-task-iaejg9 (commit 4f185dbd), one commit
on merge base 247d51af (origin/main has moved on to 0887ace4; diff taken as
origin/main...branch). The branch path in the review prompt was a scratchpad
file path, not a branch; l15 is claude/worker-card-task-iaejg9 per the
prompt's heading. Host (uname -n): vm. No `ask` CLI and no crap-check script
in the cloud: neither run, neither counted as a blocker.

Checks run:
- go build ./... : ok. go vet admin, daemoncli, recovery/loss: ok. gofmt -l: clean.
- golangci-lint: not run (installed binary built with go1.25, module needs 1.26).
- go test -count=1 on the 30 packages whose deps (go list -deps -test) include
  admin, daemoncli or recovery/loss, frozen 9p controlledruntime and runtimeprep
  included: all ok.
- go test -race -count=1 on the same set minus the frozen 9p packages: all ok
  except replication/simtest, which hit the default 10m timeout under -race;
  rerun alone with -timeout 40m: ok (652 s). Not a branch defect.
- No lost tests: no Test/Fuzz/Benchmark func at the merge base is gone from
  any changed _test.go file; no file deleted.
- Docs: check_readme_size OK (107 lines, 5462 B); check_doc_size OK;
  check_links --live OK (166 files); doc_index check OK (173 lines, 16735 B).
- Mutants (9 run, 7 killed):
  killed: drop the Read-level policy check (TestEmergencyCommandPolicy);
  drop the Recovery-level !allowed check (TestServeEmergencyKey); drop the
  daemon_uid==euid check (TestEW1PolicyLoaderFailsClosed); weaken mode check
  0o022->0o002 (same); drop config.Authorize = p.Authorize()
  (TestServeAdminPolicyNarrowsStatus); drop the Emergency clause in
  Server.handle (TestEmergencyHookServesItsOperations); Policy OR daemon-UID
  in loss.Command.admits (TestCommandInvalidPolicyAdmitsNobody); ignore an
  audit failure (TestEmergencyCommandPolicy).
  survived: see NON-BLOCKING 2 and 3.
- Red-first annotation present (TestCommandPolicyAdmitsOnlyListedRecoveryPrincipal,
  TestEmergencyHookServesItsOperations). Default path: both EW1 keys absent ->
  applyAdminPolicy sets exactly config.Loss as before; TestW1KeysAbsentChangeNothing
  and TestNFSKeysAbsentChangeNothing only gain the two key names; their logic
  is unchanged.
- Scope: no change in internal/storage or internal/index; no v1/E2 golden or
  format change; new keys off by default. Touches Takeover part 4 text only
  (accept-loss authorization); no takeover code, serving or fencing path
  changes, so the NFS Cache domain rule (front end closes before another
  authority serves) is unaffected.
- Functions under 50 lines (longest new: runEmergency, ~42).

BLOCKING:
1. Task scope not met. The task is "Wire emergency activation, local-only
   path, exit, retention and hfsctl emergency into fsservice/normalnode/
   daemoncli/admin"; the plan (REPORT.md on plan-report/20261213-emergency-
   membership-split, EW1 row) lists the fsservice local-only mutation path,
   the normalnode boot gate, host broker registry installation and the lv3
   verifier. The commit wires only the EM24 policy and an emergency command
   that refuses every effect; its own "Gaps" and Administration.md "EW1
   daemon dispatch / Not done" list all of the named deliverables as
   deferred. Deferring is allowed for design questions, not for the task's
   own deliverable. How to see it: git grep -n "emergency/local\|emergency/gate\|
   emergency/activation\|emergency/exit" origin/claude/worker-card-task-iaejg9
   -- internal/fsservice internal/normalnode internal/daemoncli -> nothing
   imports them. Either wire them (off by default) or have the task split,
   with the delivered slice accepted as EW1a and the rest as named follow-ups.
2. False doc claim on reachability. docs/spec/Administration.md:489 says
   "a recovery principal other than root cannot connect yet". The shipped
   client cannot be used by any UID but the daemon's, root included:
   internal/admin/wire.go:194-195 refuses a socket not owned by the caller's
   euid, and internal/admin/loss_serve.go:134-136 (dialPrivate) refuses a
   server whose kernel UID differs from the caller's. Since Validate forbids
   recovery == daemon_uid, no policy-listed recovery principal can reach the
   Recovery path through `homelabfs emergency` or CallLoss at all (root could
   only with a hand-written raw socket client). Consequently
   docs/lab/Emergency-E01-E04-runbook.md:49-53 (E01 steps 2-3: "as the
   recovery UID, send ... Expect ... one denied audit line per Recovery
   request") describes an outcome the window cannot produce: the client
   fails locally with "admin socket must be owned mode 0600" and no audit
   line is written. How to see it: run `homelabfs emergency --status` as any
   UID other than the socket's owner. Fix: state that only the daemon UID can
   use the client today, and rewrite E01 to the reachable negatives (daemon
   UID denied; policy startup refusals; recovery UID refused by the client).

NON-BLOCKING:
1. The commit says "serve hfsctl emergency"; the command is
   `homelabfs emergency`; no `hfsctl` binary exists. Naming only.
2. Surviving mutant: in applyAdminPolicy (internal/daemoncli/emergency.go:95)
   replacing `cmd.Policy, cmd.Authorize = policy, nil` with `cmd.Policy = policy`
   (keeping the Read-only Authorize) passes every test: nothing in daemoncli
   checks that a policy-listed recovery principal is admitted by the wired
   accept-loss command. Fails closed, so not blocking; a direct test on
   acceptLossCommand + applyAdminPolicy with Peer{UID: recovery} would pin it.
3. Surviving mutant: dropping the Recovery serialization in
   internal/admin/emergency_serve.go:43 (`level != Read` lock) passes. No
   effect today (every Recovery op is denied), but it is the ordering
   guarantee for later wiring.
4. loadAdminPolicy checks the file but not its parent directory (owner/mode);
   a writable parent allows a rename swap before startup. Startup-only, the
   config path checks may cover it; worth a line in the spec.
5. Runbook step 6 asks for `control` = "daemon UID or empty"; with an empty
   control list the daemon loses test-fault on the socket. Say which one the
   window uses.
6. golangci-lint could not run in this environment (toolchain mismatch).

Verdict: BLOCKED
```

```text
Review round 2 for task l15
Reviewed: origin/claude/worker-card-task-iaejg9 at 926075df (one fix commit
on top of round-1 commit 4f185dbd). Host (uname -n): vm. Still no ask CLI or
crap-check script in the cloud (not counted).

Checks run:
- go build ./..., go vet (admin, daemoncli, recovery/loss), gofmt: clean.
- go test -count=1 on the same 30 packages (changed + importers, go list
  -deps -test), frozen 9p controlledruntime and runtimeprep included: all ok.
- go test -race -count=1 -timeout 40m on that set minus frozen 9p: all ok
  (simtest included). Runs as root here, so the root-only
  TestEmergencyClientRefusesNonOwnerSocket ran (did not skip).
- Round-1 mutants re-run, plus one new: 12 run, 12 killed. The two round-1
  survivors now die: keep the Read-only Authorize next to the policy ->
  TestApplyAdminPolicyAdmitsRecoveryPrincipalToLoss; drop the Recovery lock
  -> TestEmergencyHookSerializesRecovery. New: drop the socket-owner UID
  check in wire.go privateSocket -> TestEmergencyClientRefusesNonOwnerSocket.
- No lost tests (no Test func removed from a changed _test.go file).
- Docs: check_doc_size, check_links --live, doc_index check (173 lines,
  16747 B), check_readme_size: all OK.

B1 (scope): fixed. The split is stated as EW1a (l15), with the rest as task
e65 (EW1b), in the commit message, in Administration.md "EW1 daemon dispatch"
(Status paragraph and "Not done in EW1a"), in Takeover part 4 (the
no-implicit-daemon-UID bullet), and also in W1-config, the runbook and
emergency.go. The e65 list matches the plan's EW1 row.

B2 (reachability): substance fixed. The text now says only the daemon UID
can use the client. E01 lists only reachable negatives. A test pins the
client's refusal for a socket the caller does not own, with no frame and no
audit line. One false detail remains (below).

BLOCKING:
1. Wrong expected error for a real recovery UID.
   docs/spec/Administration.md:501 and
   docs/lab/Emergency-E01-E04-runbook.md:59 (E01 step 3) say the client
   "fails locally with 'admin socket must be owned mode 0600'". On a real
   layout the control directory (0700) is owned by the daemon UID too.
   privateParent (internal/admin/wire.go:177-178) runs before the socket
   check and fails first with "admin directory must be owned mode 0700".
   A non-root caller may fail even earlier, on reading the private config in
   runEmergency/loadStatusConfig. The new test passes only because it
   chowns the socket and leaves the parent directory owned by the caller.
   How to see it: as root, in an admin test, chown both the socket and
   filepath.Dir(socket) to 4242, then call CallEmergency. The error is
   "admin directory must be owned mode 0700" (checked by a throwaway probe
   test in this review, not committed). Fix: expect "a local client refusal
   (directory, socket or config ownership), no audit line" instead of the
   exact message, or quote the directory message. Ideally the test should
   chown the directory as well.

NON-BLOCKING:
1. TestEmergencyHookSerializesRecovery waits for a fixed 200 ms to show
   that apply is blocked. It is sound but timing-based. It cannot pass
   falsely (a mutant fails it), but on a slow host it could pass without
   testing anything.
2. TestEmergencyClientRefusesNonOwnerSocket skips unless it runs as root,
   so on a non-root CI it proves nothing. Note this where the test is listed.

Verdict: BLOCKED (one doc detail; the code and tests are ready)
```
