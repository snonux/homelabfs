# Report fb5, first slice: authority lease and own-stream evidence

- Branch `claude/homelab-cloud-worker-j5qgf5`, code commit `901164a`, on main
  `e62cbb5`. This report is the last commit; drop it at merge.
- **fb5 is not finished.** The lease half and 105 "Not done" 10 are done. The
  checkpoint producer (archives, publication, survey) is not started.
- Needs an independent durability review before merge.
- Host (`uname -n`): `vm`

## What changed

All in `internal/normalnode`, plus `docs/spec/Checkpoints-W3-daemon-retention.md`.

1. **Authority lease** (`authority_lease.go`). A GC pass holds the installed
   authority from before it reads it until after its last unlink, the reopen
   and the release of the evidence lease. `Replication.Install`, the transition
   participant's I3 (install, role seeding and readiness report as one change)
   and `AttachReads` (it uninstalls on failure) stop the pass between two steps
   and wait until it has ended. No pass starts while a change waits or runs.
2. **Own-stream evidence** (`retention_own.go`). The loop pins the latest
   receiver checkpoint per foreign stream, and the `ReplicaPolicy` chain from
   its first retained frame, as RECOVERY floors.

Both were real defects in the merged loop, which is off by default. With a
successor installed at the second unlink, the old pass went on and unlinked all
8 files. A trim also deleted the checkpoint a restarted receiver needs to tell
LOST from merely short.

## Red first

Lease type present but not taken by `Install`, I3 and `AttachReads`:

```text
--- FAIL: TestRetentionInstallAtAnyStep/steps/22/true
    Install returned inside the trim it met at "rename origin-v3/.../a00000000000000000002.anchor"
--- FAIL: TestRetentionSuccessorStopsUnlinks
    Install returned inside the trim it met at "unlink origin-v3/..."
    1 unlinks, then 8: {Passes:6 Trims:1 Reclaimed:2 Through:6 ...}
--- FAIL: TestTransitionParticipantTakesLease
    I3 beside a retention pass: <nil>
--- FAIL: TestAttachReadsTakesLease
    uninstalled beside a retention pass: ...
--- FAIL: TestRetentionInstallCancelsEvidence
    retention observation never matched: {Passes:0 ...}
```

Pins computed but not used: all 10 cases of `TestRetentionKeepsOwnEvidence`
failed, for example `only checkpoint in the first instance: 8 unlinks, 1 anchors`.

## Proof

| Command | Result |
|---|---|
| `go test -race -count=1 -p 3 -timeout 60m` on `normalnode`, all its importers, `retention`, `receiver`, `delivery` | exit 0: 9 ok, 4 commands without tests; `normalnode` 86s, `controlledruntime` 1459s |
| `go test -race -count=8` on the new tests, beside that run | ok, 80.7s |
| `go build ./...`, `GOOS=freebsd go build ./...`, `GOOS=freebsd go vet ./internal/normalnode` | ok |
| `golangci-lint run ./internal/normalnode/...` | 0 issues |
| `golangci-lint run ./...` | 10 issues, none in a changed package (as P4 of review 3) |
| `doc_index.py check`, `check_doc_size.py --base origin/main`, `check_links.py`, `check_readme_size.py` | ok, run before this report was added |

- **Crash and failed sync.** `TestRetentionInstallAtAnyStep` installs at every
  step of a trim and its reopen, live and with a crash before the next open.
  The existing failed-step, failed-sync and `Close` tests pass unchanged. An
  install and a failed sync in the same trim are not tested together.
- **Mutants.** 16, all killed in the end. "Install releases the lease early"
  survived at first and led to `TestInstallHoldsLease`. "No generation check"
  did not compile at first and was run again. Several kills are the 40 s limit
  of the mutant run, not an assertion.
- **Default path.** With `Retention` nil no goroutine, file or state is added.
  `Install`, `AttachReads` and I3 take one uncontended mutex and counter. The
  existing default-path tests pass; `daemoncli` and `cmd` are unchanged.
- **Not run:** `crap-check.sh` (not in this checkout); anything on the lab.

Two existing tests changed. `TestRetentionReinstallRefusesPass` called `Install`
from inside a pass, which would now deadlock, so it moves the generation itself
and still covers that second guard. `gcWait`, a failure deadline only, went from
5 s to 2 min so that a slow machine does not fail a test.

## Decisions taken

- **`Install` waits, without a timeout.** The bound is the delivery pass in
  flight, one write or sync, and the reopen. The old authority stays installed
  meanwhile. I3 gives up with its caller's context and has then changed nothing.
- **A change stops the pass** instead of being refused.
- **Evidence is pinned, not re-homed.** A quiet foreign stream, or one whose
  origin left S, holds the journal from its last checkpoint on. That retains too
  much, never too little.
- **RECOVERY** carries these pins, so `internal/retention` is unchanged and
  stays free for ib5.

A reviewer should look hardest at the unbounded wait of `Install` and at the
deadlock rule: `RetentionLeaser`, `Exclusive` and `VerifyArchive` must honor
their context and must not install an authority.

## Remaining slices of fb5

1. **Archive.** Write a stream's sealed instances as artifacts, publish them
   durably, implement `VerifyArchive` on them.
2. **Baseline artifact** of A's committed view with catalog, payload and ledger
   digests. Its format is not defined, so this starts with a short decision.
3. **Capture and publication at A.** Capture gate, `closure.Capture` over A's
   stream and copies, durable object and root pointer, authority lease held.
4. **Survey.** A real source for every E4 category, including RECOVERY for a
   transition between its promise and V1. Until each exists it must stay out of
   `Surveyed`, and nothing is trimmed.
5. **A real `RetentionLeaser`** over 1 to 4. For creators other than A it also
   needs the checkpoint transport (105 "Not done" 3).

Follow-up, not needed for safety: a receiver that writes a quiet stream's
checkpoint again near the tail, so that it stops holding the journal.
