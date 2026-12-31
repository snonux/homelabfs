# Review of ad5: one decode for each frame

> **Summary (not normative; the text below decides).** What: the independent review of the change by which a step of a takeover decodes
> each frame a third as often. When: before work on the journal codec, on `record.PlaceOf` and `DecodeNamed`, on `survey.Pair`, or on
> what `I5` and `V1` read. Sections: Findings, The questions, What ran, Not checked.

Independent safety review of 2026-12-31: d92da4bb5, dfdd0460e, 1af2fafda and 48d8d57be against 319fa8c82, and how the change met `main`
(319f880ff, f2c072fce). Tests and report only, no product code changed. The tests are `review_ad5_onedecode_test.go` in
`internal/journal/record` and `internal/normalnode`.

**Verdict: PASS with conditions.** The change itself is right: no difference to the codec and the survey before it for bytes that a
reader of the disk lets through. The merge with `main` left one test red (finding 1). That is due before the branch goes to `main`.

## Findings

| | Finding | Severity | Due |
|---|---|---|---|
| 1 | Since the merge a fragment is decoded once more in each look, and `TestHowOftenAStepReadsAFrame` fails | medium (a red test, no safety) | before the merge to `main` |
| 2 | Only a comment keeps `PlaceOf` away from bytes that nobody decoded | low | with the next caller of it |

**1.** `factsOf` gets the frame with the grant in it already decoded (`n.Grant`). `phaseSlot(n.Payload)`, which came from `main`, decodes
that grant again, and `slotOf(n.Payload)` behind it once more. So a frame is decoded 5.9 times in an ask (the test allows 5.8) and 7.5 times
where it chooses (it allows 7.5, and the number is a little above). It fails at every step from `S5` to `V1`, at both nodes, alone and
without load. The answers are right. *Cure,* in `takeover_plan_kept.go`: take `n.Grant.Payload` in place of `n.Payload` for both calls if
`n.Grant` is there. Tried with an overlay: 5.6 to 5.7 and 7.3 times, green, and `TestReview7b2OnlyPhasesChangeTheFacts` too. Do not raise
the limit of the test.

**2.** `PlaceOf` takes a frame with a right checksum and header whose payload no decoder takes: 20,874 of 21,294 refused ones in the test.
All seven callers were followed to the reader of their bytes, and each byte was decoded in the same ask:

| Caller | Who decoded the bytes |
|---|---|
| `Find`, `Set.cut`, `Journal.inOrder`, `madeChoice.kept`, `findOwn`, `keptSet` | `framesOf`, by `EachBack`, for every frame of `Journals` |
| `resolved.Survey.frames` | the same, and `ReadSet` for the frames of both reports, also of the one that came from the other node |

`run_recovery.go` gives `Seal` copies from other nodes, but no `Left`, so `inOrder` asks for no place there, and `readFor` decodes each.
For a disk that nobody decoded `Pair` and `Confirm` now take a bad frame behind the report, which they refused before. No code does that.
*Cure:* whoever adds a caller names the decoder there, as these do; better, `survey.Journal` gets its frames only from a function that decodes.

## The questions

- **Does the decoder take, refuse or name anything differently? No.** The codec of 319fa8c82 ran beside the new one over the same bytes:
  580 frames that the tests of the package make and a SEAL made for this, so every kind and minor, `HFSNCTL` and `HFSNOBJ` too, and some
  2 million altered ones (resealed bytes, other minors and kinds, cut and longer ends, pieces moved or taken out with right lengths, the inner frame of
  kind 17 altered and resealed inside and outside). Same record, same reference, same text and kind of error, no panic. Also the 140
  types that go through the codec by themselves, and the encoder with fields set to wrong values (100,000): same bytes or same refusal.
- **Does a record share memory with the buffer, or with another one? Not with the buffer:** it was written over behind each decode.
  The grant of a `NamedFrame` is decoded from `GrantBytes` and has slices of its own. The two reports of `Pair` share what the payloads
  point to. Nobody writes there: the reports were the same before and after a selection.
- **Races in what is kept of the types? No.** Three `sync.Map`; what is in them is never changed, and two that compute the same at once
  store the same. Tags with a bound of one path are not kept, so nothing grows. Under `-race` with empty maps: clean.
- **Does a step miss a change of the disk that the second read caught?** Only one between the two reads of one ask of `I5` or `V1`. No
  text wants that read: part 19 wants all of it held against the disk at each ask, and `V1`'s server reads once more for itself. The time
  between the last read and `KeepActivation` is no longer than before. A copy with another whole frame, a damaged copy, a damaged
  recovery and a missing manifest end both asks, before anything is kept or served, also at `V1` behind a good `I5`.
- **Does `Pair` over one decoding refuse what two refused? Yes.** The survey before the change ran beside it over 200 histories with 40
  changes each (frames gone, doubled, altered, moved, resealed; other statements, sets, lifetimes; names of an earlier report). For all
  that a reader lets through: the same yes or no, reports, digest and class of error. Where both reports are wrong the text can name
  the other node first; that needs a set under another authority, which `ReadSet` refuses before.
- **The merge with `main`:** `factsOf` gives for phases, also in fragments, what `main` gave (its own test, with the frame decoded once). Only
  the cost is wrong (finding 1).

## What ran

The two new test files, also with `-race`: green. `TestHowOftenAStepReadsAFrame` at f2c072fce: **red** both times, with and without `-race`; green with the
cure in an overlay. The comparisons with the old codec and the old survey needed copies of both and were thrown away; they ran about four
minutes in all.

## Not checked

The times and the memory in part 13, FreeBSD, whole takeovers in a daemon, the quick set and the suite. That a disk which changes between
the three reads **inside** one look is found is as before the change, and was not attacked again.
