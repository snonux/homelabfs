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
