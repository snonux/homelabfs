# Power-cut test: PASS, FAIL and INCONCLUSIVE (o55)

> **Summary (not normative; the text below decides).** What: the rules by which
> `hfs-powercut judge` reads the evidence of [the power-cut test](Power-cut.md); this is its
> section 4. When: before a run, and to read a verdict. Sections: what counts and how many
> samples; FAIL and what a rebuilt block may hold; evidence that is missing, copied or does
> not belong together; the verdicts of `flush`, `full` and `undo`; what is not tested.

## What counts

The rules are code (`internal/powercut/judge.go`, `flush.go`, `full.go`) with
tests against made-up evidence. They are not changed after a run has begun.

**A round counts** only if the log exists and holds no error, all jobs were
ready, the writer fell silent because of the cut, bhyve's PID and start changed,
and **the control lost a frame**. Otherwise the round proves nothing, except that
a loss in it is still a FAIL.

| Case | Samples for a PASS | At least |
|---|---|---|
| write | 16 | |
| checkpoint | 8 | 1 at each of 4 points |
| rotation | 6 | 1 at each of 3 points |
| start | 6 | 1 at each of 4 points |
| tear | 96 streams | 24 of each frame size |
| trim (`--trim`) | 8 | 1 at each of 5 points |
| pace (`--trim`) | 8 | 1 at each of 4 points |
| pointer (`--trim`) | 8 | |
| undo (`--undo`) | 6 | 1 at each of 3 points |

The counts of `--trimmed` and `--daemon` are in
[their run sheet](Power-cut-trim-window.md#4-pass-fail-and-inconclusive).

One job of an opt-in group in the evidence asks for the counts of its whole
group.

**Every volume and every stream that was cut is opened and judged, or the run is
INCONCLUSIVE at best and names it.** For a `left` volume that means the `start`
job of a later round of the same run, or the case `left`
(`TestEveryCutVolumeIsJudged`).

## The rules

- **FAIL:** a volume does not open, or its state is not one of the allowed ones,
  or a synced stream has fewer whole frames than were acknowledged. One is
  enough, in any round. **A `start` or `pointer` job that is refused under the
  recorder counts as well**, also if a later start opens the volume, and also if
  its own round never came to its cut or the cut hit nothing.
- **A round that ended before its cut** is no sample and is named with its error.
  If a start was under way then, nobody knows how it went: INCONCLUSIVE.
- **A start that rebuilds has to say why**, under the recorder and after the cut.
  One reason can be harmless: `redo source sequence N: … payload block checksum
  mismatch: block B`, a block that was written again after the last checkpoint. Damage
  gives the same words, so **the block itself decides**. The tool compares it with all that
  the script ever put there (`block.go`), and the verdict names the commands:
  - harmless, if the rebuilt state is right: a version since the checkpoint, a mix of two
    such at a sector border, or the block as it stood **at the checkpoint**, for its sum is
    synced with each command and the block is not. The last one needs a later command in the
    journal that rewrites the block. The verdict of each case counts the three kinds;
  - FAIL: bytes the script never put there, a version from before the checkpointed one, the
    checkpointed one if nothing rewrote it, and **any version, also one since the
    checkpoint, if a later version of the block had been synced**. A mix is as old as its
    older part;
  - INCONCLUSIVE: a mix with the checkpointed version, a later version of which the evidence
    does not say whether it was synced, or not decidable.

  **A start that was cut before this one excuses only what its redo had written again.** At
  `index opened` that is nothing. At `redo write` it is one frame, the first after the
  checkpoint (a `Reclaim` or an opening writes no file data, as in r4 and r5): its version under a later sync is `not decided`, by that name, and INCONCLUSIVE;
  every other is a FAIL. At `redo committed` and `serving` the redo was committed, so nothing is
  left to excuse; if the cut came before the start stood there, nobody knows how far it was, and
  a version since the checkpoint is `not decided`. A `pointer` volume was closed before its
  start, so its redo writes nothing. The checkpointed version is never excused.

  These volumes sync a block that is written again in one place only: each index commit
  syncs the files of its interval before the index names it (C1, `beforeCommit` in
  `internal/storage/committer.go`). The writer says in which command such a commit had cut
  and **which frame of the journal that cut names as its checkpoint** (`synced.go`): surely at
  `flushed` or `pages`, otherwise with its next command, so a cut in between leaves that sync
  unknown. **The frame decides:** a version whose COMMIT is at or below it was synced, and lost
  it is a FAIL; any other was not, and lost it is harmless. The command alone does not decide,
  for a write first opens its file, and that frame can bring about the cut, before the write
  itself. If the cut fell in the very command that rewrites the block and the evidence has no
  frame, it is `not decided`, by that name, and INCONCLUSIVE.

  (A start with no frame to redo passes `redo write` without a rebuild; that is
  harmless too.) Every other reason, or none, is a `FINDING`: nothing is lost, but
  the case and the whole are INCONCLUSIVE, and the last verdict names it.
- **What is missing is never good.** The tool writes every field, also an empty one. **A file
  that cannot be read, is cut off or lacks a field is INCONCLUSIVE and named**, and everything
  beside it is judged: a loss there is a FAIL all the same, and so is a loss that the text of
  the broken file itself still names. A round without a readable plan is not judged. A count or
  a measurement that is missing is INCONCLUSIVE too (`TestNothingMissingPasses` takes away each
  field and file in turn). Only r2, r3 and r4 may lack the newer fields: their rebuilds stay
  "assumed", and the last verdict counts them as `not explained`. Only r6 may lack how its daemon took the
  kept store, and its verdict says so. `j0` and `bench` have no
  verdict, so `judge` does not read them.
- **The same evidence counts once.** A cut has its own boot and an attempt of `full` its own
  name (run and number) and filler. A second round with the same cut, and an attempt that is
  there before, are named and no sample, which is INCONCLUSIVE; a loss in one is still a FAIL.
  A folder `cut-NN` that holds another round, and a round or an attempt of another run, are
  named and INCONCLUSIVE too.
- **A window that failed is named and can pass.** If `state` says `window failed`, or the window
  began and `finish` ran without an end of it, the verdicts `runs` and `all` both say so; no
  PASS is printed without that line. A `state` that is missing, empty or without an end is named
  the same way. The driver writes `verdict.txt` while its window runs, so that file always has the
  line `no end: it runs yet, or …`; what counts is `judge` over the finished folder. It does not bar the PASS: each volume that was cut has to
  be judged all the same and what is missing is a hole, so an early end hides nothing. If it
  did bar it, one lost connection in `bench` would cost all runs of a build, and the operator
  would do better to leave the folder out, which `judge` cannot see.
- **A round that is not in the evidence:** if a round starts a volume whose own round
  is missing or has an empty folder, or a round has no `acks.json`: INCONCLUSIVE.
- **Runs of different builds** are INCONCLUSIVE together: `judge` compares the sum
  of the FreeBSD binary in each `plan.sha256sums`. A folder without that sum is
  INCONCLUSIVE too, and a run given twice is an error. **A different recorder or different
  scripts are named**, by file, in `runs` and `all`, and lower nothing: the binary that wrote
  and verified is the same. Whoever reads the verdict compares the two versions.
- **A run in a VM** (`power-cut-vm.sh`) says `NOT the lab` in both, and beside a lab run it is
  an error: the two are never counted together.
- **Half a frame** at the journal's end is no FAIL, wherever a start meets it: it
  is counted for 9c5 ([3.1](Power-cut.md#31-a-cut-round)).
- **INCONCLUSIVE:** no FAIL, but fewer than 8 rounds count, or samples are
  missing, or a result is missing after a cut, or fewer than a quarter of the
  kept stores were really reused. (A start rebuilds if a block was rewritten
  after the last checkpoint. That is allowed, but it does not test Reuse, and a
  `start` job that rebuilds never stands at its point. If a point is missing for
  that, a second run adds rounds.)
- **PASS:** everything else.
- `flush`: PASS with at least 200 syncs for 200 appends and at most 20 in the
  control; FAIL below 20 syncs; INCONCLUSIVE between, or with a noisy control, or if
  the guest did not end its appends within the trace.
- `full`: PASS with at least 4 attempts that ran full and opened with every
  acknowledged command; FAIL if one does not open or lost something.
  **It is also a FAIL if the journal ends in half a frame** after the stop or after the
  restart, whatever stage the undo reached or error it returned. An end that nobody
  measured: INCONCLUSIVE.
  **A start on the full dataset that is refused is a FAIL**, also if the volume opens later with
  more room. (It happens after a write that failed between two frames.) Such a start owes a
  truncate, serves reads and refuses writes (Durability, "The undo on a full ZFS dataset"). The
  design names one refusal: a start that has to write payload again and has no room for it. So
  it is INCONCLUSIVE only if the error is want of space **and** the file system of payload and
  index was measured full. In a window that one has a dataset of its own with room.
  The error of the truncate that a start makes itself, `EIO` as well, is recorded
  (`start_error`), named with the attempt, and lowers nothing: no write was acknowledged after it.
- `full inside a frame` is **COUNTED**, like the torn tails, and does not decide the whole: how
  many writes failed inside a frame, which only two measured numbers prove (the file was
  longer than the end of its last whole frame). On ZFS it is rare and needs frames that no
  client sends. Where the undo inside a frame is shown:
  [5.2](Power-cut.md#52-the-undo-inside-a-frame-testzfsfull).
- `undo`: a round is a sample only if its write failed inside a frame, proved the same way;
  otherwise the verdict says where it failed. FAIL if half a frame is there after the
  restart, or refuses it after the undo had been synced.

## Not tested, whatever the verdict says

- **A power cut during a rebuild.** A start that rebuilds passes none of the four
  points, so no round cuts it in its start. The verdict on `start` says how many
  that were: `N of M starts rebuilt and were not cut in their start`.
- **Damage to a block that the redo does not read**, for no start names it. If the redo
  writes over it, nothing is lost. **A start that rebuilds names one block, the first that it
  could not use**, and builds a new store from the journal. If a cut was allowed to take that
  one, a lost sync in another block of the same volume is not seen. So the volumes that were
  reused are the proof, and those that rebuilt prove only their one block.
- **A sync that the writer had not reported when the power went.** The judge then does not
  know of it, so a version lost under it passes as harmless: at most about 4.5 % of the
  volumes that keep writing (review of o55, round 4).
- **A cut in the start of a volume that was trimmed before.** The `left` volume of
  a round has no Trim, also with `--trim`; the `trim` volume is opened after its
  cut, but not cut again.

**So a report says no more than this:** no acknowledged command was lost in N cuts; in the
volumes whose store was reused, everything a client can read was right; in those that were
rebuilt from the journal, the one block that the start named was one that the cut was
allowed to take, and their other blocks were not examined. With the three numbers.

The verdict `runs` names each run that was read, its rounds and its build.
**`judge` cannot know of a folder that it was not given.** So every run that began
goes into the call, also one that ended early.

The driver's own result is another thing: `RESULT PASS window` says that every
case ran and Rocky is back. What the evidence says is in `verdict.txt`. After
`--short` or `--only-cuts` the line goes on with that option and what it left out, and
after a window that ran out of time with `left out for want of time: …`.
