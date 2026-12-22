# Review fb5-2: checkpoint producer, slices 1 to 3

> **Summary.** Independent durability review of the own commits a33263d4,
> 441c515d, 8543630a and 255d0990 of `origin/claude/fb5-checkpoint-producer`.
> Report only: no code changed. Read it before wiring the producer or writing the
> `RetentionLeaser`. Sections: checks, blocking, non-blocking, what holds,
> verdict. Not repeated here: the findings of REVIEW-fb5.md (lease slice) and
> REVIEW-9b5.md.

## Checks

| Check | Result |
| --- | --- |
| `go build ./...`, linux and `GOOS=freebsd` | passed |
| `go vet`, linux and freebsd: checkpoint, normalnode, logicalview, journal, replication, snapshot, daemoncli | passed |
| `golangci-lint run`: checkpoint, normalnode, logicalview, journal | 0 issues |
| `gofmt -l internal cmd` | clean |
| `check_links.py --live`, `check_doc_size.py --base e62cbb55`, `check_readme_size.py` | OK |
| `doc_index.py check` | OK at 255d0990 (checked in an unpacked copy); on this branch it fails only because this file has no index line, as with earlier reviews |
| `tools/docs` unit tests, on this branch | 62 run, 1 failure: `test_committed_index_is_current`, because of this file |
| `go test -race`, changed packages and importers | passed: 60 packages with tests, no failure, no race |
| crap-check.sh | not available here |

Own tests (scratch files put in through `go test -overlay`; not committed):

| Test | Result |
| --- | --- |
| Store, 400 seeds, 14 publications each: at a random step an error, a lost result, a full disk or a crash; random loss of data and names; reopen; trims that trust `VerifyArchive`; an oracle that reads the raw files without the store's code | passed: 3229 published, 2371 failed (775 uncertain, 93 of all failures had moved the pointer), 2448 crashes, 122301 frame proofs |
| Capture at A, 48 seeds, 7 passes each: disk errors, an install at a random step, a barrier's hold, crashes with random loss | passed, also with `-race`: 336 passes, 161 published, 105 failed, 56 installs, 102 crashes |
| Round trip, 24 seeds, about 470 random commands (raw bytes in names and links, hard links, renames, truncates, unlinks, open handles), nine of each run's commands issued while the first capture runs; restore from the disk bytes only | passed, also with `-race`: the restored recovery state and image equal A's at K byte for byte, handles included; 61 later slots replayed, each state equal to A's |
| Real directory (`vfs.OS`): linked root, directory, `CURRENT` and artifact, wrong modes, wrong types, foreign files | links, wrong types and a wrong mode of `CURRENT` refused; see N10 |

Mutants: 62 of the guards, 51 killed by the author's tests, 11 survived (N11).

## BLOCKING

None.

The draft's candidate (more than 4096 new slots stop the producer for good) is
not reachable today; see N5.

## NON-BLOCKING

Before the producer is wired:

- **N1. The gate has no bound while A's own stream is read.** `Drain` bounds the
  drain only. After it, `capture` (`normalnode/checkpoint.go`) reads A's whole
  own stream from the disk with admission closed. Shown: `Drain` 50 ms, the read
  hangs, and admission was still closed when I stopped watching after 700 ms; a
  request got `BUSY`, and an `Install` waited until the disk returned. The normal
  cost was 0.12 ms per frame without `-race` on this machine, so 0.1 s per 1000
  small frames, and it grows with the stream up to the 256 MiB limit. Suggestion: read the durable prefix with admission open and
  only the tail with it closed, and state the bound in the spec.
- **N2. Each pass of the loop that captures answers concurrent requests
  `BUSY`.** `BUSY` is final for a submission (Replication-protocol), and no
  production code consumes a `RequestReply` (`Observe` is only passed through).
  The mechanism is 9b5's, but the loop makes it routine. Decide who resubmits
  before the wiring; the NFS front maps `Busy` to an I/O error.
- **N3. `checkpointer.Close` does not wait for a barrier capture**, though its
  comment says "the capture in flight". Steps: start
  `CheckpointCapturer.Capture`, block its first disk step, call `Close`. It
  returns nil; the capture then ran 39 more disk steps and published. I found no
  damage: the checkpoint is valid. When `Replication` was closed too, the capture
  was refused, and `Replication.Close` reported `BUSY`, which keeps the
  node's lock held. Track barrier captures as well, or correct the comment.
- **N4. The barrier's capture does all its work with the barrier's gate closed**:
  the wait for the lease, the archive, the baseline and the publication. Only the
  caller's context bounds it. The spec's "no write of a checkpoint happens with
  it closed" holds for the loop alone; say so there.

Producer stops for good (each fails closed, no data at risk):

- **N5. 4096 slots.** A manifest with 4097 slots does not encode, and later
  passes cover more. Today a view keeps at most 4096 claims (64 in the
  daemon's limits) and nothing retires them, so it refuses earlier. This becomes
  real with claim retirement: then a long outage of the producer needs a way
  to checkpoint in steps.
- **N6. A copy rebuilt with other instance bounds.** Shown: the same frames,
  cut into instances by other limits, give "instance 0 is archived with other
  bounds" at every pass. The spec's "Not done" lists no way out.
- **N7. A damaged archive artifact that the current checkpoint names** is
  neither read nor written again (from reading). Later checkpoints keep naming
  it although the journal may still hold the bytes; `VerifyArchive` then
  refuses the trim. A repair from the journal would be possible.

For the retention lease and the restore:

- **N8. `VerifyArchive` proves from the chain's `Anchor`, not from 1, and does
  not say from where.** With an anchor above 1 a nil error says nothing about
  lower frames. The trim's own check of its range covers that today. A `from`
  parameter would make it safe by itself. Instances below an anchor without a
  checkpoint chain were not tested.
- **N9. A restore with another view generation is refused when handles are
  open** (22 of 22 cases). The baseline carries the generation, so nothing is
  lost, but A's role state picks a random one. The restore must take the
  baseline's.

Smaller:

- **N10. Directory.** A lost `CURRENT` beside existing `manifest-*` files opens
  as an empty store, and a new chain starts without a word; refusing is safer.
  An existing directory of mode 0777 is accepted. Two open stores on one
  directory: a stale one replaced the newer checkpoint, and the newer one's
  archives left the chain, so `VerifyArchive` refused (closed). The spec forbids
  this, and the node's lock (`cluster.Lifetime`) excludes it for one control
  directory; the store itself has no lock.
- **N11. Guards without a test**, 11 surviving mutants; the code is right in
  each case. Most useful to add: a non-nil but wrong `Predecessor` in `Publish`;
  mode and link count in `read`; a manifest file that holds another valid
  manifest (digest and closure in `load`); lower instances in `Archive`; the
  frame digest in `VerifySealedInstance`; two checkpoints that name different
  frames or archives. The others: size limit in `Put`, short write in `spool`,
  `cloneClaim` in `CheckpointState`.
- **N12. Growth.** Every failed attempt after K moved leaves a baseline (up to
  1 GiB by the limits). The spec says that nothing is deleted; with a
  persistent refusal this is one per pass. In my test five refused passes left
  21 artifacts, archives included. Checking what can be checked before
  `Put` would help.
- **N13. `CheckpointObservation` blocks on a hanging disk**: `open` holds `p.mu`
  over `closurestore.Open` (from reading). Status is then missing just when it
  is needed.
- **N14. No `Red first:` note** in the four commits. For the one behaviour fix
  (255d0990) I checked it: without the new question,
  `TestCheckpointStopsOnAPromise` fails.

## What holds

1. **Publication.** In no history did `CURRENT` name missing, damaged, older or
   mixed bytes. After each failure the old or the new checkpoint was there,
   whole. Nothing but `tmp-*` files of a failed attempt is ever removed.
2. **Baseline.** It held all of the view's state at K and nothing after K, with
   writes and truncates running during the capture: contents, link counts,
   revisions, unlinked but open objects, claims, identities and handles. The
   images left out of the ledgers come back from catalog and payload. xattrs do
   not exist in this view, and locks are not part of it. The decoder checks
   lengths and limits before it uses a section, and digests before it parses.
3. **Archive.** No trim that trusted `VerifyArchive` removed a frame that was not
   durable and whole in the archive. The open instance is never archived; gaps, a
   range past the cut and other frames at a cut are refused.
4. **Capture.** The producer's hold never stayed after a pass, and it never
   removed the barrier's or an install's hold. An install at any step ended the
   capture. No deadlock occurred, apart from waiting for a hanging disk (N1).
   A store ahead of A's view is refused, and the pointer stays.
5. **Default path.** With `Checkpoints` nil there is no store, goroutine or
   hold, and no `daemoncli` code sets it. `inbound.go` asks a nil gate, which is
   never closed. The additions in `logicalview` and `segment` are new functions
   that only the producer calls.

## Verdict

PASS. Nothing blocks slices 1 to 3 while the producer stays off and unwired. Settle
N1 to N4 before the wiring, and N8 and N9 with the lease and the restore.
