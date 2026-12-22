# Review of task 105, first slice, round 1

```text
Review round 1 for 105 (W3 first slice, commit 445581f1, base 620dc365)
Checks run: see "Checks" below
BLOCKING: B1, B2, B3, B4 below
NON-BLOCKING: N1 to N9 below
Verdict: BLOCKED
```

I found no path that unlinks a byte which a surveyed replica, checkpoint, pin,
hold or open transaction still needs. What blocks is the other half of
durability: three ways in which the new loop leaves the node's own origin
journal impossible to open. No frame is lost in them, but nothing in the
repository repairs the B1 anchor case, B2 or B3.

## BLOCKING

**B1. A clean `Close`, or one `ENOSPC`, during the anchor write bricks the own
journal.** `internal/normalnode/retention.go:288` passes the loop's cancelable
context into `retention.Trim`. `Close` cancels it. `writeExclusive`
(`internal/retention/trim_files.go:322`) creates `a<index>.anchor`, then
writes; `vfs` checks the context before the write, so a cancel between the two
leaves a zero-byte anchor. A failed write does the same. `Reopen` then returns
`ErrCorrupt`, poisons the source, and every later `OpenRollingOriginSource`
returns `ErrCorrupt`. `InspectOriginSource` fails too, so the R17 torn-tail
release cannot help.
- How to see it: wrap the test disk; when a file ending in `.anchor` is opened
  with `O_CREATE`, call `Node.Close` and return once the context is canceled.
  Result: `Close` returns nil, 0 unlinks, next open `journal stream corruption`,
  inspection the same. With `WriteAt` returning `ENOSPC` once: `Stopped` is set
  and the next open fails the same way. A full disk is when GC matters most.
- The same cancel during the release frame's append (`.hfsn`) leaves a partial
  tail: the next open fails with `ErrCorrupt`. Inspection does accept that one,
  so it needs the R17 release by A, after an ordinary shutdown.
- It contradicts "A trim cut by a crash or by `Close` is finished by a later
  pass or the next lifetime" and "A restart decides from the files"
  (`docs/spec/Checkpoints-W3-daemon-retention.md`, Failures), and the comment on
  `retentionGC.Close`. The RC20 spec accepts an unreadable anchor after a
  *crash*; it does not cover a clean stop or a write error.
- Direction: stop only between steps (uncanceled context for the release append
  and the anchor write), and make a failed anchor write recoverable, for example
  a temporary name outside the stream directory plus rename.

**B2. The 4097th release bricks the own journal.** Each trim of the own stream
that advances the base adds an anchor and none is ever removed. The opener
refuses more than `maxOriginAnchors` = 4096
(`internal/journal/segment/origin_source.go:310`), and neither the pass nor
`Trim` checks the count before writing. The write succeeds, `Reopen` fails with
`ErrLimit`, the loop stops and no later open works. Streams continue across
lifetimes (R17), so the count only grows.
- How to see it: build with `maxOriginAnchors = 2` and run three releases:
  trims 1 and 2 pass; trim 3 unlinks, then `Stopped: journal segment limit`, and
  the next open fails with the same error.
- Direction: refuse the pass before the release frame when the bound is reached,
  report it, and list anchor compaction under "Not done".

**B3. After an interrupted trim, appends can push the stream past what the
opener accepts.** A remnant is in neither `lower` nor `sealed`, so `rollIfFull`
(`origin_source.go:235`) does not count it, but `discover` (`:306`) counts its
seal. `Reopen` hands exactly such a view back to a live, appending source.
- How to see it: limit 4 instances of 3 frames, 11 frames, checkpoint cut 3;
  let the second unlink fail; append one frame after the release frame (it
  rolls and succeeds). The next pass whose unlink still fails stops with
  `journal segment limit`; after a crash the next lifetime cannot open the
  stream under the same limits. At the default 1024, the hard maximum, no larger
  limit exists.
- Rarer than B1 (it needs a stream one instance below its bound), but that is a
  journal that needs GC.
- Direction: count the remnant's seal in `rollIfFull`.

**B4. False claim: "Copy trims and earlier-lifetime streams are refused"**
(W3 doc, Decisions). `startRetention` (`retention.go:132`) compares only
`Stream.Origin`. A node whose retention stream is another journal of its own
origin, held by the delivery loop, starts without an error (tested). Refuse it,
or correct the text. Copy trims are refused.

## NON-BLOCKING

- **N1. Untested guards.** These mutants survive all `TestRetention*`: dropping
  the open-transaction guard (`len(t.m.Decisions) > 0`, `retention.go:363`),
  which is a deletion guard and should get a test first; dropping the
  cluster/generation/configuration/epoch check in `checkReplicas`; calling the
  trim without `Exclusive`; ignoring `stop`, so the loop runs on after a failed
  `Reopen`; `Reopen` with the cancelable context. No test fails a step other
  than an unlink, which is how B1 stayed hidden.
- **N2. A full stream cannot be trimmed.** The release frame needs an append.
  With every instance in use and the last one full, each pass ends in `ErrLimit`
  and nothing is ever freed (tested: 190 passes, 0 trims). Reserve room or list it.
- **N3. The lease does not bind `Replication.Install`.** The generation is
  checked for the last time before the intent. An `Install` of a changed
  authority during the unlinks succeeded with the lease held, and the trim ran
  to its end (tested). The contract puts the exclusion on the lease holder; item
  1 of "Not done" should say that `Install` and transitions must take it.
- **N4. Lease validity is never rechecked.** `RetentionLease` has no expiry or
  loss signal. The lease is taken before `Maintain` waits for a delivery pass,
  so it can be held for a long time. State that a lease cannot expire, or add a
  check beside the generation check.
- **N5. The archive rule is weaker than E1.** E1 wants the baseline to archive
  frames 1..N. The loop checks the manifest only from the first retained frame
  and leaves the rest to `VerifyArchive` over the "checkpoint chain". Record
  this as a deviation. With a remnant, its remaining frames are below that
  first frame, so only `VerifyArchive` covers them.
- **N6. "Current launch" means "launch the delivery loop was given".** If a
  replica relaunches and `SetDeliveryReplicas` has not been called, the old
  launch's evidence still counts. The release frame limits this: the old launch
  must have discharged it. A relaunch between that check and the unlink is not
  noticed. The replica then needs the archive or a resync, as it would one
  second later. Say so in "What retains".
- **N7. "Not done" is incomplete.** Missing: anchor compaction (B2); room for the
  release frame (N2); the exclusion of `Install` (N3); a `Receiver` on the same
  own stream, which keeps an `OriginCursor` (`receiver/own.go`) that a trim can
  leave below the new base, after which `Flush` fails (from reading, not run);
  and which category keeps this node's latest receiver checkpoints and
  `ReplicaPolicy` frames when they lie in the released prefix.
- **N8.** `retention.go:3` cites a section "W3 daemon retention GC" in
  `Checkpoints.md`; the text is in `Checkpoints-W3-daemon-retention.md`. The
  commit message points to `REPORT-105.md`, which is not in the commit.
- **N9.** When an interrupted trim is finished, `Blocked` is still filled although
  the pass unlinked, against the field's comment.

## What held up

- Order: release frame, discharge, generation check, intent, anchor, unlink. The
  lag used for the discharge predates the pass, so a new release frame never
  discharges itself. Frames appended during a pass lie above the cut.
- Every category not surveyed, an unknown pin position, a missing replica, a
  lagging or offline replica and a mismatched cut all retain.
- Unlinks cut at six points in one lifetime and five across a crash all finish.
- Delivery waits in `Maintain`, rescans from the new base and reports
  `Released` for an empty replica. Shutdown closes the GC before delivery.
- `Reopen` after a trim is not cut by `Close`; a failed one refuses appends.
- Default path: with `Retention` nil nothing is built. The changes there are the
  `partial` flag, the split of `derive`, and a clone of the replica list.
  `internal/daemoncli` is unchanged.

## Checks

- `go build ./...` on linux and freebsd, `go vet`, `gofmt -l`, and
  `golangci-lint` on the four changed packages: clean, 0 issues.
- Docs checks (size, README size, index, links, all live docs): OK.
- Mutants: 36 of my own (`go test -overlay`), 26 killed, 10 survived. Five
  survivors are in N1. `archive-cap`, `required`, `open-bytes` and `stale-hash`
  change nothing observable; skipping the scan in `Maintain` only uses older
  evidence.
- Red first: the commit message says so, without naming a test. Replacing the
  pass, or `GrantFor`, by a stub makes `TestRetentionTrimsDischargedPrefix`
  and `TestGrantForFloors` fail, so the tests do not pass on code that does
  nothing.
- `crap-check.sh`: unavailable, `~/.agents` does not exist here.
- `-race -count=1`, changed packages:

    ok   internal/normalnode  75.148s
    ok   internal/retention  11.010s
    ok   internal/replication/delivery  2.945s
    ok   internal/journal/segment  120.853s
    exit status 0

- Dependent packages: 55 by `go list -test -deps`, the four changed ones
  included (the worker named 53; I did not find out which two differ). Run
  without `-race`:

    none cmd/hfs-controlled-runtime  (no test files)
    ok   cmd/hfs-nfs1-dev  0.074s
    none cmd/hfs-retained9p-operator  (no test files)
    none cmd/hfs-runtime-prep  (no test files)
    none cmd/homelabfs  (no test files)
    ok   internal/apply  15.467s
    ok   internal/checkpoint  7.360s
    ok   internal/checkpoint/closure  0.741s
    ok   internal/controlledruntime  712.752s
    ok   internal/controlledvalidation  29.646s
    ok   internal/daemoncli  26.280s
    ok   internal/emergency/activation  0.176s
    ok   internal/emergency/admit  0.300s
    ok   internal/emergency/exit  0.167s
    ok   internal/emergency/gate  0.039s
    ok   internal/emergency/hostreg  0.469s
    none internal/emergency/hostreg/hostregtest  (no test files)
    ok   internal/emergency/local  0.922s
    ok   internal/emergency/registry  0.196s
    ok   internal/emergency/retain  1.587s
    ok   internal/fsservice  159.608s
    ok   internal/fuseadapter  0.251s
    ok   internal/guestbridge  16.723s
    ok   internal/journal/emergency  0.396s
    ok   internal/journal/segment  17.981s
    ok   internal/metrics  0.251s
    ok   internal/nfsbudget  0.008s
    ok   internal/nfsfront  115.662s
    none internal/nfsfront/nfsdev  (no test files)
    ok   internal/normalnode  18.032s
    ok   internal/recovery  0.355s
    ok   internal/recovery/evidence  0.031s
    ok   internal/recovery/fullrestart  0.165s
    ok   internal/recovery/loss  2.048s
    ok   internal/recovery/placement  0.779s
    ok   internal/recovery/promotion  0.007s
    ok   internal/recovery/rejoin  0.009s
    ok   internal/recovery/selection  0.010s
    ok   internal/recovery/transition  3.059s
    ok   internal/replication/allorigin  0.009s
    ok   internal/replication/delivery  0.286s
    ok   internal/replication/origin  0.227s
    ok   internal/replication/receiver  0.053s
    ok   internal/replication/sequencer  19.054s
    ok   internal/replication/simtest  450.422s
    ok   internal/retained9plab  0.094s
    ok   internal/retention  2.027s
    ok   internal/runtimeprep  1.873s
    ok   internal/sim  91.580s
    ok   internal/snapshot  0.025s
    ok   internal/snapshot/barrier  0.642s
    ok   internal/snapshot/restore  0.468s
    ok   internal/storage/storagecrash  297.036s
    ok   internal/transactions  10.146s
    ok   internal/viewcontrol  219.258s
    exit status 0

  A second, redundant run of `internal/viewcontrol` under a 100 s limit of my own
  timed out; the run above used 60 minutes and passed.

Host (`uname -n`): `vm`
