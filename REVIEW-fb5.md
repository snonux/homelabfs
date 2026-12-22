# Durability review: task fb5, first slice

Reviewed: code commit 901164a0 on `claude/homelab-cloud-worker-j5qgf5`, against
its merge base with `main`, e62cbb55. Report only; no code was changed.

**Verdict: BLOCKED** by one finding (B1), with a small fix. A cancelled I3 can
still install its authority. The two faults this slice set out to fix are
fixed: I found no way for `Install`, I3 or `AttachReads` to change the authority
inside a pass, and the pins keep exactly what a restarted receiver reads. Nothing
in the daemon turns retention on or builds the transition participant, so no
running system is affected.

N1 and N2 do not block this merge, but must be closed before the loop is wired.

## BLOCKING

### B1. A cancelled I3 installs its authority after its caller gave up

`Send` checks its context once, before `p.mu.Lock()`
(`transition_participant.go`). The I3 that waits for a pass now holds `p.mu` for
the whole wait. `change` does not look at the context when no pass is running
(`authority_lease.go`, `if h == nil`).

**Steps** (`gatedServing` at B, a held lease in place of a running pass):

1. A pass holds the lease. I3 of attempt X waits for it and holds `p.mu`.
2. I3 of attempt Y arrives and blocks on `p.mu`.
3. Y's caller cancels its context. `Send` does not return.
4. The pass ends. X installs. Y gets the lock and installs over X.

Result: the installed authority is Y's, whose caller gave up before the pass
ended. Nothing compares revisions: `Authorizer.Install` asks only the promise
floor. X was answered as installed, and its V1 is then refused as stale.

This contradicts the spec text of this slice: "I3 ends the wait with its
caller's context and has then changed nothing". At the merge base `p.mu` was held
only for the install itself, never for a disk or a peer, so the window was tiny
(from reading). Now it is as long as the pass.

The same lock makes `Answer` and V1 ignore their deadline: `Answer` with a 50 ms
deadline was still blocked after 500 ms.

**Fix:** check `ctx.Err()` again after taking `p.mu`, and in `change` on every
successful return. Better, also wait for `p.mu` under the context. Add the four
steps above as a test.

## NOT BLOCKING

### N1. A quiet foreign stream fills the journal for good (`ErrLimit`)

Yes, `ErrLimit` follows. Instances of 3 frames, at most 8 (24 places), one early
checkpoint of a foreign stream that then stays quiet, everything else archived
and delivered:

| Own stream holds | fb5 alone | fb5 merged with ib5 (3a7b6388) |
|---|---|---|
| no foreign checkpoint | 80 frames written, 19 trims | 80 written, 18 trims |
| one checkpoint at 0 | stops at 24, 0 trims | stops at 21, 0 trims |
| one checkpoint at 4 | stops at 24, 0 trims | stops at 21, 0 trims |

- **It cannot free itself.** When the quiet stream wakes up, the checkpoint that
  would move the pin gets `ErrLimit` too. ib5's reserve does not help: it admits
  only release frames, and no release passes the pin.
- **The real writers gate on it.** `StreamAllocator.place` and `Origin.place`
  treat any append error as an uncertain sync (`REVIEW-ib5.md`, B1).
- **It is a normal workload**, not a rare one: one writing node, others idle. A
  stream whose origin left S is worse, because its checkpoint is never written
  again.
- A restart writes the checkpoints of admitted streams again, but only while a
  place is free (from reading).

It does not block because the merge base "avoids" this only by deleting evidence
it needs, and because a node without retention stops at the same place. The spec
says the stream "holds the journal", but neither that spec nor the report says
that appends then stop. Say it there, and treat "Not done" 10 as **required
before wiring**, not as an optional follow-up. The new checkpoint must be written
well before the bound, or be allowed into the reserve. A stream whose origin left
needs its own rule.

### N2. The same kind of fault remains: a promise does not stop a pass

This answers "does it remain elsewhere": yes, once. An authority also ends when
this node accepts a promise. The promise floor then closes it in the
`Authorizer`, but the pass reads `installedAt()`, which does not ask the floor.

Probe: a floor is bound, and it closes the authority when the pass takes its
evidence lease. The old sequencer is no longer permitted, yet the pass appends a
release frame and unlinks 8 files under the closed authority. Later passes start
as well.

The merge base does the same. The contract of `RetentionLease` ("excludes ...
promotion") and the missing RECOVERY survey are meant to cover this, and neither
exists yet. This node knows of its own promise, though, so it should not depend
on a survey. Suggested: accepting a promise takes `change`, a pass refuses a
closed authority, and the check before the first unlink asks for it too.

I looked for further cases and found none in the loop: R(v) changes only with the
authority, `SetDeliveryReplicas` waits in `Maintain`, and `ExpectIncarnation`
and `pinFirst` change neither.

### N3. The wait of `Install`

- **What waits.** Beside a silent replica with `PassTimeout` 2 s, the longest of
  4 installs took 3.97 s: the delivery loop can take the sender's lock once more
  before the pass gets it. So the spec's bound, one delivery pass, is really two.
- **No bound at all** for a hung disk write, a hung reopen, or a leaser that
  hangs. `RetentionLease.Release` has no context, so "must honor their context"
  cannot hold for it. With `Release` hanging, `Install` was blocked for the 2 s
  of the probe, with the old authority installed and its sequencer permitted.
- **Promotion.** Fencing does not go through `Install`: a node fences by
  persisting a promise, and with the promise floor bound that closes the old
  authority at once. A hung pass then delays I3. I3 goes to every admitted node,
  so one hung node holds up the promotion: availability, not safety. **Without
  the floor** (`Promises` nil, the default) `Install` is what drops the old
  sessions, so the old authority stays permitted for the whole wait. At the
  merge base it ended at once.
- Suggested: refuse `Retention` without `Promises`, give `Release` a context, and
  report a waiting change in the observation.

### N4. A failed I3 is not without effect

If a step after the install fails (tried: the role seeding), I3 returns an error
and keeps no answer, but the successor stays installed. That is so at the merge
base too, and a retry is designed to repeat it. Only the wording is wrong: the
"nothing changed" promise holds for a cancelled wait only.

### N5. Two waiting `Install` calls finish in any order

Both waited for one pass; the earlier call won in 40 and 45 of 300 runs. The
order of concurrent calls was open before too, but a pass now collects them. No
caller in the daemon does this today.

### N6. Gaps in the tests

Six real changes survive the suite:

- `AttachReads` gives the lease back before it uninstalls;
- an unreadable own checkpoint is ignored instead of failing the pass (this one
  would delete evidence);
- a checkpoint that `ValidateCheckpoint` refuses is taken as the latest, so it
  replaces a valid earlier one and lets that go (would delete evidence too);
- a pin one frame too late, for the checkpoint and for the policy. A test needs
  the evidence in the last frame of an instance;
- the canceled pass does not report that the authority is changing, though the
  spec says so.

## The questions

- **Authority change at any step.** Not through `Install`, I3 or `AttachReads`:
  the lease spans from before the read of the authority to after the reopen and
  the release of the evidence lease. Evidence of two authorities cannot mix.
  Through a promise: yes, N2.
- **Deadlock.** None found among `Install`, I3, `AttachReads`, `Close`, the
  delivery pass and the evidence lease; the order is always lease, then
  Replication's lock. With a hung write, `Install` and `Close` both wait and both
  return once the write does. The one real cycle is the documented one: a caller
  of `Install` that holds the lock `Exclusive` takes blocked in 38 of 40 tries
  for as long as it held it. A plain mutex in `Exclusive`, as in the fixture, is
  enough for that. No daemon code does it.
- **I3 without effect.** Cancelled while it waits for the pass: yes. Cancelled
  while it waits for another I3: no, B1. Failed after the install: no, N4.
- **Pinned checkpoints.** Exact. In 300 random own streams (three origins,
  several launches, falling, repeated and zero checkpoints, 1113 pins), reading
  from the lowest pin gave the same latest checkpoint per foreign stream as
  reading everything. The comparison is against my model of
  `receiver.noteCheckpoint`. A stream whose origin left S is pinned as well,
  because the pin skips the admission check; that only keeps more.
- **`ReplicaPolicy` chain.** The pin starts at the first *retained* policy frame
  of any replica, so every chain still whole stays whole. Nothing in production
  writes these frames or verifies a chain from the own stream yet, so this could
  only be checked against `VerifyReplicaPolicyChain`.
- **`ErrLimit`.** Yes, N1.
- **`TestRetentionReinstallRefusesPass`.** It still proves its guard. Without the
  generation check it never sees `errRetentionReinstalled` and runs into the
  limit. It no longer shows that a real `Install` causes the change; the new
  tests do.
- **Default path.** Unchanged except for one uncontended mutex and counter in
  `Install`, `AttachReads` and I3. With `Retention` nil nothing takes the lease.

**My earlier reviews.** Both faults were in task 105, and three rounds of mine
passed it. I had checked the generation guard before the first unlink, but not an
install after it, and I never asked who reads the own stream back. N2 is the
result of asking both questions again here.

## Mutants

32, run through an overlay with the authority, retention, participant and
`AttachReads` tests of `internal/normalnode`: 23 killed, 9 survived.

| Mutants | Result |
|---|---|
| no lease in `Install`, `AttachReads`, I3; early release in `Install`, I3 | killed |
| I3 with a background context; `take` ignoring changes or a holder | killed |
| `change` without cancel, without wait, keeping its count, or succeeding on a cancelled context | killed |
| holder not cleared; lease released at once; pass ignoring the lease's context; no generation check | killed |
| pins unused; last instead of first policy; policy not pinned; first checkpoint only; falling checkpoint accepted; launch ignored; frames of other streams | killed |
| early release in `AttachReads`; read error ignored; checkpoint pin and policy pin one too late; cause not named; invalid checkpoint accepted | **survived**, N6 |
| no creator check | survived; equivalent, the codec already refuses another creator |
| BACKUP instead of RECOVERY as category | survived; same floor, only the reported reason differs |
| pass reported as ended before the holder is cleared | survived; can only refuse one later pass |

Nine kills are the 60 s limit of the run, not an assertion. The same tests finish
within it without a mutant.

## Checks

| Check | Result |
|---|---|
| `go build ./...`, linux and freebsd | ok |
| `go vet ./...`; freebsd vet of `internal/normalnode` | ok |
| `gofmt`, `golangci-lint` on `internal/normalnode` | clean, 0 issues |
| `doc_index.py check`, `check_links.py --live`, `check_doc_size.py`, `check_readme_size.py` | ok |
| `-race`: `normalnode` 60 s, `delivery`, `receiver`, `retention` | ok |
| `-race`: `daemoncli`, `recovery/transition`, `retained9plab`, `runtimeprep`, 4 commands without tests | ok |
| `-race`: `controlledruntime` | **still running** when this was pushed; the result follows in a second commit |

**Merging with ib5** conflicts in two files: the W3 spec and a comment in
`retention_test.go`. With the comment resolved, the retention, authority and
participant tests of both pass together.

## Not checked

- Lint of the whole repository, and the coverage check.
- Installs or promises together with a failed sync in the same trim.
- The participant behind a real transport; none exists.
- Anything on the lab.
