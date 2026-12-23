PASS with conditions

# Review of the power-cut evidence r2, r3, r4 (o55)

Reviewed on 2026-12-23: `origin/main` at `0c9f6066`, runs r3 and r4 built from `2cebb90d`, r2 from
`15ed0ecf` (its `commit` file; not `2cebb90d`). No lab host was contacted, no full suite was run.

**In short.** The 26 power cuts are real and no acknowledged write is missing. The case `full` did
not test what it claims: no write failed inside a frame, so by the document's own rule `full`, and
with it the whole plain run, is INCONCLUSIVE and not PASS. The reason of the rebuilds is plausible
for each, but assumed and not shown.

**Conditions**

1. `--trim` may run with the same build, once there is room (section 7).
2. `--undo` waits until F1 is dealt with: as it is, two of its three points will probably never be reached.
3. `full` is repeated with a write that really fails inside a frame. The cut rounds need no repeat.
4. Before the volumes of the 20 rebuilds go, their blocks are read out (F2, section 7).

## Findings

| # | Finding | Blocks |
|---|---|---|
| F1 | `full`: 0 of 5 attempts failed inside a frame; `judge` counts 5. The undo's truncate returned an error in all 5 | `--undo`, and the PASS of the plain run; not `--trim`, not the deletion |
| F2 | "All for the harmless reason": assumed. Damage to such a block gives the same words and passes | deletion of the volumes named in section 7; the text |
| F3 | 20 starts rebuilt, not 15; the 5 `start` jobs are not among the 15 | text only |
| F4 | `commit-pages` stops before bbolt writes a page, so no point lies inside an index commit | text only |
| F5 | "None of the 208 smaller streams tore" is a small sample, not a property | text only |
| F6 | r3 and r4 share the scripts of rounds 1 and 2 | text only |

### F1. `full` never failed inside a frame

- Every `attempt-K.json` has `size_at_failure` 401437 and no `frame_at`. `Inside()` (`full.go`) is
  `SizeAtFailure > FrameAt`, so a missing `frame_at` counts as 0 and any size is "inside".
- 401437 is the end of a whole frame: the MUTATION of command 742 is [335373, 401437), its COMMIT
  would be [401437, 401932). The COMMIT's write failed and left no byte in the file.
- With `"frame_at": 401437` put into a copy of the five files, `judge` on r3 and that copy says
  `INCONCLUSIVE full … 0 with a write that failed inside a frame` and `INCONCLUSIVE all`, exit 4.
- `frame_at` is missing because the stage `undo-truncated` was never reached. By `Writer.undo` that
  happens only if `Truncate` returned an error. So on ZFS at its quota the undo of gc5 failed 5 times
  of 5. Here it did no harm, as there was nothing to cut. Whether it cuts a real half frame there is
  open; if it does not, the volume will not start. The evidence does not hold the error's text.
  On tmpfs `TestFillTmpfs` shows the normal case: size 180224, `frame_at` 134319.
- **Effect on `--undo`:** the job runs the same script against the same 48 MiB, so it will probably
  fail at the same border: nothing to undo at `before-undo`, and `undo-truncated` and `undo-synced`
  not reached. That is INCONCLUSIVE at best.
- **To do:** `Inside()` must require that `undo-truncated` was reached; keep the undo's error; shift the
  border per attempt (another quota or a filler file); try the truncate at the quota on a disposable
  ZFS dataset. If the guest binary changes, the document's rule asks for a new plain run.

Reproduce: put this into `internal/powercut` of a scratch copy (imports `path/filepath`, `testing`,
`nfsdev`) and run `go test ./internal/powercut -run TestBoundary -v`. It prints 335373, **401437**, 401932, 402162.

```go
func TestBoundary(t *testing.T) {
	j := FullJob(filepath.Join(t.TempDir(), "v"), 1)
	if err := nfsdev.Init(t.Context(), j.Dir, 0o700); err != nil { t.Fatal(err) }
	n := 0
	c, err := openVolume(t.Context(), j, nfsdev.GateOptions{SegmentStage: func(s string) error {
		if n >= 742 && s == "after-append" { t.Logf("a whole frame ends at %d", openSegmentSize(j.Dir)) }
		return nil
	}})
	if err != nil { t.Fatal(err) }
	s := j.script()
	for n = 1; n <= 742; n++ {
		if err := c.run(s.Next()); err != nil { t.Fatal(err) }
	}
	_ = c.v.Close()
}
```

### F2. The rebuilds: plausible for each, shown for none

- **What the code says.** A command writes its payload block in place, without a sync, and puts the
  block's new sum into the index, which is synced. A cut can keep the sum and lose the block. The redo
  then meets a mismatch where it has to merge. The journal has everything, so nothing is lost.
- **What fits.** I ran the script of all 20 volumes again up to the state that was found. Each time
  the named frame is the COMMIT of a write or truncate that covers exactly the named block in part,
  and it is the last or nearly the last command before the cut.
- **What does not follow.** That holds for every mismatch the redo can meet, whatever its cause. I held a
  commit, copied the volume as a kill leaves it, and flipped one bit in one block at a time (61
  blocks, 4 volumes). 43 were refused, a FAIL; 4 were written over by the redo; **14 gave exactly the
  harmless words, and the state was right after the rebuild.** The judge would pass them.
- **A harmful case** is a block with bytes the script never put there, or a version older than the last
  checkpoint, whose sync was promised. Only the block itself tells: harmless if it is one of the
  versions since the checkpoint. It is in the snapshots in the guest, not in the evidence.
- **How much it matters.** Without Trim no data is at risk. A general fault would also hit blocks
  that the redo does not merge: 71 further starts after a cut took the kept store as it was, and all
  their bytes were read against the sums without an error. With Trim and a floor set there is no
  rebuild, so an unaccepted mismatch refuses the start and is a FAIL. It cannot hide there.

Reproduce: in the test above use a `reuse` job of round 2 (seed 202, 64 KiB, 16 KiB), arm
`storage.commit-flushed` with `writer.hold` after 148 to 155 commands, let it run until it stands, copy the
directory, flip a bit in a `payload` file, call `verifyVolume` and `harmless`.

### F3 to F6. Text

- **F3.** 15 is right for the 130 starts after a cut. The 5 `start` jobs rebuilt earlier, under the recorder
  (r4 rounds 7, 12, 14, 16, 23), and are 5 more: 20 of 154. "Therefore" is wrong. Reproduce: `fallback` in
  `verify.json` and `left.json`, against `missed` in `acks.json`; no job is in both.
- **F4.** The hook runs inside the bbolt transaction (`committer.go`, `commitIndexAfter`), and bbolt writes
  only when that returns; `commit-meta` comes after its sync. On disk `flushed` and `pages` are the same state.
  A cut between bbolt's data pages and its meta page is hit by chance or not at all. The comment in
  `failpoint/names.go` ("follows C4's page writes") says otherwise.
- **F5.** Of the 104 streams of 66,000 bytes, 61 had a next frame that crosses a 128 KiB record, so they could
  have torn as well. No case in 104 still allows about 3 %. The two torn frames, 384 and 768 KiB, are whole
  records, which fits the explanation.
- **F6.** Seeds depend on round and job only: 19 of 239 scripts ran twice. The cuts differ, so they stay samples.

## Answers

**1. Count.** My own script reads `acks.log`, not `acks.json`. No difference to `judge`; its output on r3 and
r4 is identical to `judge-r3-r4.txt`, exit 0.

| Rounds | write / checkpoint / rotation / start | tear | starts after a cut | rebuilds | torn | flush |
|---|---|---|---|---|---|---|
| 26 of 26 | 52 / 26 / 26 / 19 | 312 (104 per size) | 130 | 15, and 5 under the recorder | 2 of 1 MiB | 204 and 4, in r3 and in r4 |

Per point: commit flushed 7, pages 7, meta 6, reread 6; rotation 9, 9, 8; start index-opened 5, redo-write 6,
redo-committed 4, serving 4. r2: no round, 0 syncs of the image. Its FAIL is right.

**2. Lost without anybody seeing it?** No sign of it.

- In all rounds `acks.log` has no gap and equals `acks.json`; each volume was found 0 or 1 command after the last
  logged one (47 and 83), each synced stream 0 or 1 frame (82 and 230).
- In each of the 130 volumes the last acknowledged command changes the state, so its loss would have shown.
- Followed from the log to what was read (r4 round 4 leaves `left` to round 5):

| Round | plain | reuse | commit | rotate | start | tear1m.0 to .3 | control |
|---|---|---|---|---|---|---|---|
| r3 2 | 184→185 | 156→156 | 139→140 | 460→460 | 133→134 | 42→43, 43→44, 36→37, 43→44 | 87→69 |
| r4 4 | 187→188 | 158→159 | 147→148 | 457→458 | 141→142 | 41→41, 42→42 and a part, 40→41, 41→41 | 102→71 |
| r4 12 | 292→293 | 236→236 | 138→139 | 454→454 | 147→148 | 43→44, 48→48, 43→43, 44→44 | 110→104 |
| r4 16 | 304→305 | 246→247 | 145→146 | 450→450 | 147→147 | 53→54, 55→56, 54→55, 54→55 | 141→128 |
| r4 20 | 185→185 | 159→160 | 139→140 | 454→454 | 144→144 | 44→44, 45→45, 42→43, 43→43 and a part | 118→102 |

- The recorder did not miss the end: after the request 178 to 401 more acknowledgements came in, with no pause
  over 97 ms, and then all jobs fell silent together. No writer's stream ended by itself, no round has an error, no
  volume was left unopened. What the guest had said and the network had not yet delivered cannot be judged;
  that is a few milliseconds, and by the test's definition not acknowledged.

**3. A real cut each time?** Yes. 26 different processes; each cut names the process started after the cut before;
`power is off` 26 times and no failed call; the control without fsync lost 3 to 49 frames in every round. Every held
job had reported its point before the request and stood there for at least 217 ms. The proof of the new boot is
bhyve's PID and start on f3, not the guest's own boot time; that is enough.

**4.** F2.

**5. The other claims.**

- 5 `start` jobs without a cut: the number is right and they are not counted as samples; the link is wrong (F3).
- 5 identical `full` attempts: "one case, not five" is right, and "opened with all 741" too. The PASS is too much (F1).
- Streams: none reached 128 MiB and none met the quota, so all 312 count. For the smaller frames see F5.
- The numbers of `j0`, `bench` and the times agree with the files.

**6. What a reader could wrongly take from it**

- That a volume opens after its journal ran full inside a frame (F1).
- That power loss of f3 is covered. It is not, and the document says so.
- That Trim, pace, pointer or undo were cut, or that Reuse can be switched on.
- That normal settings were tested: segments were 64 KiB and intervals 16 KiB, volumes lived for seconds and
  about 130 to 460 commands, without a mounted client.
- That a cut hit a rebuild (the document says no) or the inside of an index commit (F4).

Go on: `--trim` yes, `--undo` not yet.

**7. The volumes**

| Run | Answer |
|---|---|
| r2 | **May be deleted.** Only the two append files of `flush`; the evidence has all of it |
| r3 | **Keep** `vol/r02-reuse@r02` and `vol/r02-left@r02` until read out. The rest may be deleted |
| r4 | **Keep** the 18 below until read out. The rest may be deleted: `j0-64`, `j0-1024` (2 GiB), `bench`, `full`, `fullws`, `frames`, `undo`, `undows`, the other volumes |

r4, state before the start that rebuilt: `reuse` of rounds 2, 8, 9, 10, 12, 16, 19, 23 and `commit` of 2, 6, 14, each
at its own round's snapshot; `r04-left@r05`, `r12-left@r13`; `r06-left@r06`, `r11-left@r11`, `r13-left@r13`,
`r15-left@r15`, `r22-left@r22`. Each needs its journal (in `vol`, same snapshot) and its workspace dataset.

Copy those 20 out (journal, `index.db`, payloads) and compare the named block with the script's versions; then
all three runs may go. What is kept is small: about 17 MB of file length per workspace, most of it the empty part of `index.db`.
**If nobody wants the proof,** the text says "assumed, not shown" instead, and all three may be deleted at once:
nothing else in them is missing from the evidence. After the deletion check that the pool has 11 GiB free; I could not.
