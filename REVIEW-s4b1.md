# Review round 1 for task s4b1 (m55 S4b part 1, B1-B3)

Reviewer: s4b1-review-1, 2026-12-18, cloud container, `uname -n`: `vm`.
Branch reviewed: `claude/worker-card-task-bg6o8h` (f3ad67b B1, b81c955 B2,
248d32f B3) against `origin/main` (merge base 1df2963 = S4a parts 1 and 2).
Focus: durability and format, against `docs/design/Storage-core-S4-plan.md`
(sections 2.2, 3 S4b, 4.2, 8) and `docs/design/Storage-core.md` 4.1, 5.3, 6.

```text
Review round 1 for task s4b1
Checks run:
- No `ask` CLI and no crap-check script in the cloud (not counted as blockers).
- go build ./... ok; go vet internal/index internal/storage ok; gofmt -l clean.
  golangci-lint not runnable here: it was built with Go 1.25, the module needs 1.26.
- go test -race -count=1 -timeout 30m on internal/index plus every package
  whose -deps -test include internal/storage (27 packages, the frozen 9p and
  simtest ones left out): all ok except internal/nfsfront
  TestStalledConnectionsReleaseSlots ("connection reset by peer"), which ran
  alongside the frozen suites. Rerun on its own: -count=5 ok on the branch and
  on main, and the whole package under -race ok (177 s). nfsfront is not in
  the diff and the store has no layer by default: a load flake, not this change.
- Without -race: controlledruntime, controlledvalidation, guestbridge,
  runtimeprep, viewcontrol, replication/simtest: all ok.
- Fuzz, 10 s each: FuzzDecodeCheckpoint, Object, Pin, Entry: no findings.
- Goldens: git diff origin/main... -- '*testdata*' '*golden*' is empty. No v1/E2
  format changed. No Test/Fuzz function removed (index_test.go only switches
  two calls to V1.checkFormat / V1.formatValue).
- Default path: the only OpenBolt outside tests (storage/blocks.go:222) passes
  no Layout, so V1 / HFSIDX 1.0. attachLayer has no caller outside
  layer_test.go. With cat nil, merge skips mirror and reloadLayer returns
  (TestNoLayerByDefault).
- Version refusal, my own test (not committed): a populated index (6,000 sum
  puts and deletes in 3 commits, so the freelist is not empty), opened
  twice by the other layout with the store's options (NoSync): ErrVersion each
  time; SHA-256 of the bytes, size and mtime unchanged, both 1->2 and 2->1
  (1.9 MB files). bbolt writes nothing: the freelist is synced, so Open does
  no conversion commit, and the refusal rolls back its Update.
- Mutants I ran (branch tests only, my own tests skipped): 19.
  Killed: Digests.Change skipping the old value; dec.flag accepting 2/3; no
  checkpoint CRC check; present mark of kind 0 accepted; active pin with a
  release accepted; get skipping the closing layer (the "closing layer
  ignored after a cut" mutant); layerRange skipping the closing layer; a
  layer deletion not honoured by get (the "tombstone not honoured" mutant); a
  layer deletion not hiding the index record in scan; closing winning over
  current on a tie; commit dropping deletes; gone object keeping its orph key;
  logical bytes not added; released pin mirrored as active.
  Survived: M1 RecordHash ignoring the value; M11 activePins sign flipped;
  M16 tomb not cleared when a name becomes live again; M18 version checked
  before the CRC. (One more, M10, was a broken mutant and is not counted.)
- Doc checks: check_doc_size OK (plan 582 lines, 41,633 bytes; limits 600
  and 48 KiB); check_links OK; check_readme_size OK; doc_index check OK.
- Functions: none of the new or changed functions is 50 lines or longer.
BLOCKING:
- internal/index/digest.go:49 (RecordHash) and v2_test.go:410 (compareIndexes):
  nothing tests the set digest apart from the code it checks. The running
  digests (Digests.Change) and Recount both call RecordHash, so a shared bug
  hides itself, which is the exact case the task asks about. To see it:
  delete `_, _ = h.Write(value)` from RecordHash. All of internal/index and
  TestLayer* still pass, so the digest is blind to every value change, and
  B7 would then miss any damaged object, pin or receipt whose key is intact.
  Fix (a few lines): add a known-answer test that builds SHA-256 over
  bucket, 0x00, key length (u32 big-endian), key and value without
  RecordHash; and add a case where the same key with another value gives
  another digest.
NON-BLOCKING:
- internal/index/checkpoint_test.go: the order "CRC, then version" is right in
  the code (checkpoint.go:143-148) but no test pins it (M18 survives). Add a
  record with version 2 and a bad CRC that must be ErrCorrupt.
- internal/storage/layer_test.go: the differential does not compare every
  read, though the B3 commit says it does. Pin counts and active pins are
  not compared (M11 survives; Store.index.totals has no pin count to compare
  with). The check runs one way only: an extra pin, pinobj or opid record
  that exists only in the layer goes unseen. And removed names are never
  re-created (randomOperation always picks a new name), so a name that
  ends up in both ent and tomb is not caught (M16 survives). Before B6 and
  B7 use these totals, add a pin count and a check that runs from the layer
  back to the maps, and re-create names that were removed.
- B4 note on the record (plan 2.2: "totals and digest deltas" per layer):
  layered keeps one running totals and digests value across both layers.
  Checkpoint K must hold the values at cut K. If B4 writes l.digests or
  l.totals while the current layer holds changes, C5 and the B7 recount will
  disagree. Snapshot them at the cut, or keep a delta per layer.
- checkpoint.go:66-84: EncodeCheckpoint writes a Mark whose frame is zero but
  whose other fields are not as "present", and DecodeCheckpoint then refuses
  it (TestCheckpointAbsentMarkIsZero shows this). This fails closed (C5
  would block), but the encoder should refuse such a value rather than
  write bytes it cannot read back.
- The two defaults fit B5-B7. Last pass as a timestamp matches the status
  field "last end" of plan section 6. The orphan count next to orphan bytes
  lets B7 check orph against a recount (P4). For S5, think about storing the
  epoch the pass verified as well: a wall-clock time cannot say which
  committed state was checked.
- Design reconciliation for B8: Storage-core.md 4.1 still says `pinobj`
  holds "active pins by object", and its hash input has no separator after
  the bucket name. P17 records both changes in the plan only.
- layer.go: the `blind` test mutant is a field of the production struct, and
  `layer.records` is counted but never read. reloadLayer swaps a
  bolt-backed shadow for a new Model without saying so (fine at B3; B4
  replaces it). Range entries for truncate and reclaim (design 5.3) are not
  here yet; the commit says they come in B4.
- Pin release reference (P5): the codec carries it and refuses an active pin
  that has one. Storage leaves it nil because it does not know it yet
  (acknowledged gap).
- Crash points (4.2): nothing in B1-B3 blocks them. cut refuses while a cut
  is pending (errCutPending), and commit is a single index Update. The only
  dependency is the snapshot-at-cut note above.
- Takeover.md and takeover code are untouched, so the NFS Cache domain rule
  check does not apply.
Verdict: BLOCKED
```

## What holds

- Scope: B1, B2 and B3 only, one commit each; nothing in fsservice,
  nfsfront or daemoncli; no B4-B8 work. The only doc change is the P17
  row in the plan's decision table.
- Format: HFSIDX 2.0 marker `HFSIDX 00 02 00 00`, buckets as plan 2.2
  (`orph` added, `del` still refused as S5). V1 stays the default and
  is unchanged.
- Codecs: decoding is canonical only. Short values, trailing bytes, flags
  other than 0 or 1, lengths and counts past the end, frame flags over 3,
  and an active pin with a release frame are all refused. The fuzz
  property is "re-encodes to the same bytes or is refused with
  ErrCorrupt". The release `FrameRef` field for field matches
  `record.FrameRef`. Storage types convert by plain Go conversion, so the
  compiler catches a field that drifts.
- Set digests: XOR of SHA-256 does not depend on order (tested), and the
  four groups cover every bucket except meta (tested). For finding
  accidents on this node, collision resistance is enough (design V5). It
  is not meant to resist an adversary, and the code comment says so.
- Differential: model and bolt, three seeds, one with 3-record index
  slices. Invalid variants are fed before every operation. Cuts and
  commits are mixed in at random. At the end, Recount equals the running
  digests and the index alone serves every read.

# Review round 2 (s4b1-review-1)

Reviewed 2026-12-18, `uname -n`: `vm`. Head: `4e6ef69`, which merges
`eb6e78e` (main) into `7b2c0e7` (the fixes). Round 2 covers only the
round-1 blocking fix, plus the five notes the orchestrator made required.

```text
Review round 2 for task s4b1
Checks run:
- Fix diff 248d32f..7b2c0e7: internal/index (checkpoint.go, index.go,
  checkpoint_test.go, v2_test.go) and internal/storage (layer.go,
  layer_test.go). Nothing outside the task's scope.
- Merge 4e6ef69: I merged eb6e78e into 7b2c0e7 myself, with no hand
  resolution, and git diff of that result against 4e6ef69 is empty, so the
  merge is clean. main brings nothing into internal/index or internal/storage.
  The set of packages depending on storage is unchanged (32).
- go build ./... ok; go vet internal/index internal/storage ok; gofmt clean.
  golangci-lint still cannot run here (built with Go 1.25).
- go test -race -count=1 -timeout 30m on internal/index and the 27
  non-frozen packages that depend on storage, on 4e6ef69: all ok. This
  includes nfsfront (178 s), which flaked in round 1, and fsservice (697 s).
- Without -race: controlledruntime, controlledvalidation, guestbridge,
  runtimeprep, viewcontrol, replication/simtest: all ok.
- Mutants on 4e6ef69, each failing on an assertion, not on a build error:
  M1 RecordHash ignores the value: KILLED (TestSetDigestKnownAnswer,
    "RecordHash differs from the known answer").
  M1b RecordHash without the 0x00 separator: KILLED.
  M11 activePins sign flipped: KILLED (compareCounts).
  M16 tomb not cleared on re-create: KILLED ("bucket tomb: scanned 1,
    running 1, maps 0").
  M18 version checked before the CRC: KILLED ("version 2, bad CRC").
  New: EncodeCheckpoint without checkEncodable: KILLED. An extra pinobj
    record that exists only in the layer: KILLED. An extra opid record that
    exists only in the layer: KILLED. (These two test the new check from the
    layer back to the maps.)
- Tests lost: TestCheckpointAbsentMarkIsZero is gone. It was added on this
  branch (it is not in main) and is replaced by the stronger
  TestCheckpointEncoderRefusesUndecodable, since the encoder now refuses
  that value. Comparing main with the head, no test is lost.
- Goldens and formats: unchanged. EncodeCheckpoint now returns
  ([]byte, error), but the bytes of a valid record are the same (round-trip
  and canonical tests unchanged).
- Doc checks on 4e6ef69: check_doc_size, doc_index check and
  check_readme_size all OK.
BLOCKING: none
NON-BLOCKING:
- layer_test.go shadowOperation now drops a generated rename when one hard
  link is renamed onto another link of the same object
  (sameObjectTwice). This only filters the test generator; Apply still
  refuses such an operation. randomOperation in apply_local_test.go can
  still produce it, so the generator should be fixed where it lives, in a
  later task.
- The round-1 notes for B4 still apply: take a snapshot of the digests and
  totals at the cut, or keep a delta per layer; add range entries; and
  reconcile design 4.1 with P17 in B8.
Verdict: PASS
```
