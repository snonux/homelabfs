# Review of task 105, first slice, round 2

```text
Review round 2 for 105 (fix commit 42a8b053 on merge 1b411034)
Checks run: see "Checks"
BLOCKING: B5 (new, from the B1 fix)
NON-BLOCKING: M1 to M5
Verdict: BLOCKED
```

B1 to B4 are resolved and every N1 guard has a test that fails without it.
One new problem comes with the spool: a release frame that replicas already
hold can disappear from its creator.

## Round 1 findings

| Finding | Result | Probe |
|---|---|---|
| B1 | resolved | `Close`, and one `ENOSPC`, after the create and before the write, for the anchor and for the release publication (whose first file is the rolled seal when the open instance is full). `Close` returns nil, nothing stops, the journal opens and the next lifetime finishes. After `ENOSPC` the same loop finishes. No frame, seal or anchor of a trim is created in place any more. |
| B2 | resolved | With the constant lowered to 2, the third release ends in `ErrAnchors` before the release frame; appends and the next open work. |
| B3 | resolved | The append beside the remnant gets `ErrLimit`; the stream opens after a crash. |
| B4 | resolved | A stream of another journal than `RetentionOptions.Journal` is refused, and so is a `Journal` unlike `RoleConfig.Journal`. Without role state the ID is only the caller's word; the doc says so. |
| N1 | resolved | Removing each guard fails a test: open transaction, unresolved grant, volume history, `Exclusive`, stop after a failed `Reopen`, uncut `Reopen`. |

## BLOCKING

**B5. A delivered release frame can be lost at its creator, which then writes
another frame at the same sequence.** `PublishOriginFile`
(`internal/journal/segment/origin_source_publish.go`) renames across
directories. Its own comment says that a crash may undo the rename until both
parents are synced. If the process ends, or a directory sync fails, after the
rename and before the spool's sync, the next `OpenRollingOriginSource` syncs
the frame and the stream directory but not the spool, which it does not know.
It then exposes the frame as durable, against its own rule ("Establish fresh
local durability before exposing this verified prefix").

How to see it (simulator, `NamespaceLoss` left at its default):

1. Let the first sync of the spool, or of the stream directory, after the
   release rename fail. The loop stops, as designed.
2. Restart the node without a machine crash. The source opens with frame 9 and
   delivery converges: both replicas hold 1..9 and have checkpointed it.
3. Crash. The creator now opens with 1..8.
4. The creator appends its own frame 9. Both replicas report `CONFLICT`, and
   GC never runs again.

The same event with the in-place `Append` keeps the frame, in a direct
comparison in `segment` (4 frames exposed after the restart; after the crash 4
with `Append`, 3 with `AppendSpooled`). So this is a regression of the fix. No
injected fault is needed: a killed process between the rename and the second
sync is enough.

Limits of the finding:
- The window closes with the next synced change of the stream directory (tested
  with one append), or with the spool barrier before the unlinks. No byte is
  unlinked because of it.
- The W3 doc relies on ZFS ordering "later synced changes". Here there is no
  later change. I expect a ZFS `fsync` of the stream directory to commit the
  rename as well, but nobody has shown that here and the doc does not claim it.
  The repository's own contract and simulator say the opposite.
- "The files still open: a restart goes on" (Failures) is therefore incomplete.

Direction: sync the spool before anything reads the source in a new lifetime.
Delivery starts before retention, so a barrier in `startRetention` as it stands
is too late, and a lifetime with `Retention` nil has none. Either make it part
of opening such a source, or keep the spool sync out of the durability of the
frame. If you rely on ZFS instead, state that exact property (a sync of one
parent commits the rename), with its evidence, and correct the comment in
`PublishOriginFile`. Add the four steps above as a test.

## The publish path otherwise

- **Crash at each step.** Holds in the worker's step tests and in mine, apart
  from B5, which needs a restart between the failure and the crash.
- **Rename with an unknown outcome.** Tried for seal, frame and anchor, done or
  not done, with and without a crash: 12 cases. Seal and frame poison the source
  and stop the loop; the anchor is settled by the reopen. All finish later.
- **One spool name for seal, then frame.** Safe: the seal is renamed away before
  the frame is created exclusively. If the frame then fails, the view already
  holds the seal and stays usable.
- **A spool left behind.** Nothing reads it, and a fresh lease gives a new name.
  A failed publication removes its own.
- **Failed directory sync, then continued use.** In one lifetime it is safe: the
  frame poisons the source before it is exposed, and the anchor is reopened and
  gets the spool barrier before the first unlink. Across a restart: B5.
- **`TrimResult.Changed`.** Correct on every path I read.
- **Resync install.** Not weaker: same steps, order, failpoints and
  backend mapping, and the source is still poisoned before the first write. Two
  harmless differences: `TempName` is called even if the target exists, and
  errors before the rename also wrap `ErrNotPublished`. It has the same missing
  spool barrier as B5, but had it before this commit.

## NON-BLOCKING

- **M1.** No test covers a rename that happened but returned an error; all fail
  it beforehand. Marking that error `ErrNotPublished` survives the suite, though
  it lets a source go on with a stale view. My 12 cases catch it.
- **M2.** Also without a failing test: the refusal to replace an existing name,
  the comparison in `matchExisting`, the short-write check, keeping a spool file
  that another attempt created.
- **M3.** The comment "Before the rename every error wraps `ErrNotPublished`" is
  not true for `matchExisting`. The behaviour is safe (it poisons).
- **M4.** `ErrNotPublished` says "stream directory unchanged", which is wrong
  when the rolled seal was published and only the frame failed.
- **M5.** The spool is checked only against the two streams of the trim. One
  inside another stream's directory is accepted and would make that stream
  unopenable while a file lies there. Refusing anything below `origin-v3/` and
  `replica-v3/` is simpler.

The other round 1 items (N2 to N9) are fixed or stated in the doc. "Not done" is
complete apart from B5.

## Checks

- `-race -count=1`: `normalnode` 41.5s, `retention` 11.5s,
  `replication/delivery` 1.6s, `replication/receiver` 1.1s, `journal/segment`
  71.9s, `emergency/retain` 11.5s: all ok.
- linux and freebsd builds, `gofmt -l`, `golangci-lint` (0 issues), docs index,
  links and sizes: ok.
- Mutants: 34, 28 killed, 6 survived. Five are in M1 and M2. The sixth, a
  cancelable context for the anchor, leaves a stream that opens and is retried.
- Not run: the dependent packages, since this round asked for the changed ones,
  and `crap-check.sh`, which is not available here.

Host (`uname -n`): `vm`
