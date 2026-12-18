# Review round 1 for task 005

Task 005 (W2, recovery split): evidence report and accept-loss command in
daemoncli/admin, with audit. Branch `claude/worker-card-task-j25alf`, two
commits (`da6842ce`, `2fd79387`) on `origin/main` `567d50db` (the merge base
is main's tip). Reviewed in a cloud container, `uname -n`: `vm`.

The card's fetch line named a scratchpad path, not a branch. I reviewed
`origin/claude/worker-card-task-j25alf`, the branch the card's header names.

```text
Review round 1 for task 005
Checks run:
- No `ask` CLI and no crap-check script in the cloud container (not a
  blocker). Criteria come from the task text and REPORT.md section 2.8 W2
  (origin/plan-report/20261212-recovery-split).
- Read AGENTS.md, docs/Direction.md "Current direction", the Takeover
  part 4 accept-loss text, Administration.md EM24 and the W1-config doc.
- go1.26.0: `go build ./...` ok. `go vet` on admin, daemoncli, recovery/loss ok.
- `go test -count=1` on the 3 changed packages and every package importing
  them, tests included (32 packages from `go list -test -deps`; 23 have
  tests). All pass, simtest (103 s) and the frozen 9p packages
  controlledruntime and runtimeprep included, with one exception:
  normalnode TestW1DefaultPathUnchanged failed once on a goroutine count
  (3 -> 3 -> 2) while mutant runs loaded the CPUs. Alone it passes
  20/20 (`-count=20`). normalnode is not in the diff: a load flake.
- `go test -race -count=1` on the same set without the 9p packages and
  simtest: 21 packages, all pass. I did not run simtest under -race; the
  worker reports it passing (666 s, commit 2fd79387).
- Mutants (7 valid ones, 4 killed):
  KILLED   command.go: drop the ConfirmEvidence comparison -> TestW2TypedBackRefusals
  KILLED   command.go: drop the Store/Lineage nil guard -> TestW2UnwiredCommandRefuses (panic)
  KILLED   audit.go: skip EncodeLossEvent validation of loss lines -> TestAuditRecordsLossLines
  KILLED   w1keys.go: always set Config.Loss -> TestServeAdminSocket
  KILLED   w1keys.go: drop the "needs all_origin_admin" check -> TestW1KeysCombinations
  SURVIVED command.go:220: the "plan must cut this volume" check made always true
  SURVIVED acceptloss.go:36: the daemon builds the command without VolumeID
  SURVIVED loss_serve.go:65: no serialization of the Recovery-level loss ops
  (equivalent, not counted: loss_serve.go serveLoss's Config.Loss==nil
  guard, which handle already checks before it calls serveLoss.)
- Lost tests: no `func Test`/`Fuzz` removed. Goldens/formats: no testdata
  or golden file touched; LossRequest gains two omitempty fields only.
  Scope: nothing in internal/storage or internal/index. Takeover text is
  touched (part 4) but not the NFS Cache domain rule; the change adds no
  cache domain, fence or publication path, so no Takeover proof
  obligation the rule protects is affected.
- Default path: TestW1KeysAbsentChangeNothing, TestNFSKeysAbsentChangeNothing,
  TestServeAdminSocket (now also the six loss names denied and audited) and
  TestLossHookAbsentKeepsAdmin10 pass; the hook is nil unless
  all_origin_accept_loss is set.
- Red-first is in the da6842ce commit message ("undefined: CallLoss",
  "w.cmd.VolumeID undefined", ...).
- Function length: no changed function reaches 50 lines.
- Docs: check_readme_size, check_doc_size --base origin/main, doc_index
  check, check_links on the 4 changed docs, summary_blocks verify
  origin/main: all OK.

BLOCKING:
1. internal/daemoncli/acceptloss.go:36 together with
   internal/recovery/loss/command.go:65. The served daemon command gets
   DaemonUID = geteuid and no Authorize, so a daemon-UID peer is admitted
   at the Recovery level: loss-approve, accept-loss and loss-resume reach
   apply. That contradicts the normative EM24 decision
   (docs/spec/Administration.md:367 "no implicit daemon UID" and :372
   "`recovery` must not list the daemon UID, so a process holding the
   daemon's transport or replica credentials cannot approve or apply
   emergency effects"). The W2 decision list in Takeover part 4 does not
   record or reconcile this. With the key on, Takeover part 4 lines
   381-383 ("Today every operation named here takes that path", i.e.
   `denied`) also become false: the daemon writes requested/rejected
   instead. Today nothing is lost, because Report, Store and Effects are
   absent and everything is refused. But the next task that wires an
   evidence source and effects would inherit daemon-UID approval of data
   loss. How to see it: TestServeAcceptLossKey expects
   "loss-approve:requested"/"rejected" from the daemon's own UID, where
   EM24 gives "denied".
   Fix: fail closed. Give the daemon command an Authorize that refuses
   the Recovery level until EW1 applies the EM24 policy, so the audit
   shows `denied`, and update TestServeAcceptLossKey and the W2 text.
   Alternatively, record a delegated decision that reconciles this with
   EM24 and correct the "Today" sentence.

NON-BLOCKING:
- Typed-back fails open on an empty VolumeID: checkTypedBack
  (command.go:208-210) skips the whole confirmation when
  Command.VolumeID == "", and no daemon test notices the field missing
  (mutant survived; TestServeAcceptLossKey's Plan "{}" fails at DecodePlan
  first). The volume_id key is mandatory in the daemon, so this cannot
  happen today. Suggest: Serve refuses when VolumeID is empty, and
  TestServeAcceptLossKey sends a decodable plan with a wrong typed-back
  value and checks for the typed-back error.
- The "plan must cut this volume" rule (command.go:219-224), which the
  Takeover W2 text states, has no test: the mutant survived. Add a plan
  whose cuts omit the command's volume while the typed-back values match.
- Serialization of Recovery-level loss operations under s.control
  (loss_serve.go:65) is untested (mutant survived).
- With the hook set, every frame on the socket, admin1.0 operations
  included, is read with the 6 MiB bound (server.go:105, :113). admin1.0
  keeps 16 KiB. Administration.md says "loss frames may reach 6 MiB" and
  "every other operation keeps the admin1.0 path", which is only partly
  true. Either apply maxFrame to non-loss operations after reading, or say
  so in the text. Off by default.
- normalnode TestW1DefaultPathUnchanged's goroutine count is load
  sensitive (one failure under parallel load, 20/20 alone). This predates
  the task and is not in its diff.
- Doc sizes are within limits (Takeover part 4 501 lines/35550 B; W1
  config 334/19648; Administration 492/32269; Configuration 361/22537).
  The W1-config "Final check" paragraph is a long status paragraph that
  per the review card belongs in the task or Performance.md rather than
  a design doc.

Verdict: BLOCKED
```

# Review round 2 for task 005

Round-1 fix commit `88b755d6` on `claude/worker-card-task-j25alf`.
Container `uname -n`: `vm`, 2026-12-18.

```text
Review round 2 for task 005
Checks run:
- Diff 2fd79387..88b755d6: daemoncli acceptLossCommand gets
  Authorize readOnly (l == admin.Read); loss.Command.Serve refuses
  unaudited without VolumeID; admin handleLossFrame refuses non-loss
  frames over maxFrame (16 KiB); new tests TestAcceptLossCommandRefusesRecovery,
  TestW2PlanMustCutServedVolume, TestLossHookSerializesRecovery,
  TestLossHookKeepsAdmin10FrameBound; TestServeAcceptLossKey now expects
  "control denied or unsupported" and the audit
  [loss-approve:denied accept-loss:denied loss-resume:denied test-fault:denied].
  Red-first is in the commit message. No test removed.
- BLOCKING 1 verified: from the daemon UID, loss-approve, accept-loss and
  loss-resume are denied, one `denied` event each (TestServeAcceptLossKey
  over the real replication-serve socket; TestAcceptLossCommandRefusesRecovery
  on the command). Takeover part 4 lines 381-387 ("Today every
  Recovery-level operation named here takes that path ...") and the W2
  bullet "No implicit daemon UID (review round 1)" match the code and
  cite EM24 (Administration.md#privilege-levels-and-the-recovery-administrator-em24);
  Administration, Configuration and the W1-config doc say `denied` too.
- go build ./... ok; go vet on admin, daemoncli, recovery/loss ok.
- go test -race -count=1 on the changed packages and every importer
  (21 packages with tests, without 9p and simtest): all pass.
- replication/simtest under -race, alone, -timeout 90m: pass (617 s,
  07:46:17-07:56:42Z).
- Frozen 9p importers without -race: controlledruntime (284 s), runtimeprep: pass.
- Mutants, the round-1 set plus new ones, 13 of 13 killed:
  drop `Authorize: readOnly` -> TestServeAcceptLossKey, TestAcceptLossCommandRefusesRecovery
  readOnly returns true -> same two
  drop the ConfirmEvidence comparison -> TestW2TypedBackRefusals
  drop the Store/Lineage nil guard -> TestW2UnwiredCommandRefuses
  "plan must cut this volume" always true -> TestW2PlanMustCutServedVolume (survived in round 1)
  drop Serve's empty-VolumeID refusal -> TestW2PlanMustCutServedVolume
  daemon command without VolumeID -> TestServeAcceptLossKey, TestAcceptLossCommandRefusesRecovery (survived in round 1)
  skip loss audit-line validation -> TestAuditRecordsLossLines
  no serialization of Recovery-level loss ops -> TestLossHookSerializesRecovery (survived in round 1)
  serialize reads too -> TestLossHookSerializesRecovery
  drop the 16 KiB bound for non-loss frames -> TestLossHookKeepsAdmin10FrameBound
  always set Config.Loss -> TestServeAdminSocket
  drop "needs all_origin_admin" -> TestW1KeysCombinations
- TestLossHookSerializesRecovery is timing based; -count=30 with
  TestLossHookKeepsAdmin10FrameBound: pass.
- Docs: check_doc_size --base origin/main, check_links on the 4 docs,
  doc_index check, check_readme_size: all OK. No changed function
  reaches 50 lines.

BLOCKING: none
NON-BLOCKING:
- TestLossHookSerializesRecovery asserts reads reach a peak of 2 or more
  in flight; this could in principle flake on a very loaded host (it
  passed 30/30 and under -race).
- The W1-config "Final check" paragraph was removed as suggested; the
  results now live only in the commit message.

Verdict: PASS
```
