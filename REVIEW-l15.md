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
