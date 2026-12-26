# Review: 8m5 K2 part 1, exclusive CREATE as one journal frame

Reviewed: `origin/mc5-excl-one-step` at `8c5aadf8`, commits `ef4914e2` and `8c5aadf8`, against merge base `0a56faef` with `origin/main`. Slice only: the O_EXCL file and its verifier become one CREATE frame, with no new journal format. Other K2 work is out of scope.

Independent tests and this report live on `mc5-excl-review-astra`. No product file was edited. No host was contacted.

## PASS with conditions

The cure holds on this machine: an exclusive CREATE stores the verifier in the CREATE itself, recovery and retry find that file, and the journal CREATE schema is unchanged. One live result note still describes the old two-step gap as current.

| | Condition | Due |
|---|---|---|
| C1 | `docs/NFS3-result.md` still says the verifier is stored “by a Setattr in the same call”, that “If the Setattr returns no attributes”, and “Gap, fail closed: a crash between Create and the Setattr leaves a file without the verifier”. After 8m5 those sentences are false. | before merge of this slice |
| C2 | Integrator: author’s suite, quick set, dependents, btrfs, PIDs over 99999, and a full-volume objects fill into the new 3,549–3,619 window. None of those ran here. | before merge, on EC2 |

Nothing in the product path of this slice is a storage fault. C1 is a false claim in a document the slice edited.

## What the cure does

Until 8m5 the NFS front end created the file, then stored the 8-byte verifier with SETATTR. A kill between those two left a file whose times were not the verifier, so the client’s retry got EXIST for its own name.

Now `createExclusive` puts the verifier seconds on the Create (`internal/nfsfront/durability.go:76-79`). `prepareMutation` writes those times onto the new object (`internal/fsservice/mutation.go:216-220`). Selected metadata of the CREATE frame carries them. Replay takes the after-image as stored (`internal/apply/operation.go:263`). The CREATE wire schema is still `parent, name, object, exclusive, requested_mode, umask` (`internal/journal/record/types.go:255-262`); `git diff 0a56faef..8c5aadf8 -- internal/journal` is empty.

A retry that finds the same verifier commits again and answers OK. Another verifier, or a file left without one by a server before 8m5, still gets EXIST.

## Checks asked for this slice

**ValidateCreation and callers.** `Command.ValidateCreation` (`internal/fsapi/filesystem.go:171-185`) allows atime/mtime only on an exclusive Create, with valid timestamps, and refuses every other Attributes field. Callers: `Service.Dispatch` (`internal/fsservice/service.go:183`), `prepareMutation` (`internal/fsservice/mutation.go:180`), `ControlledCut.planControlled` (`internal/fsservice/controlled.go:201`). The logical planner reaches `prepareMutation`. Independent tests refuse a non-exclusive Create with times, a Mkdir with times, AtimeNow, and a bad nanosecond, and they show Dispatch, the planner, and PlanControlled each refuse rather than drop the times.

**Both syncs before the reply.** After Create, FileDurability of the new file, then DirectoryDurability of the parent (`commitExclusive`). A held Sync of either kind keeps the reply back. Independent NFS tests saw Create with the verifier times, no SETATTR, and that sync order.

**Reservation writes.** A timed exclusive Create still opens the reservation with `O_CREATE|O_EXCL` (`internal/fsservice/reservation.go:161`). The watch on that Open counted a new exclusive reservation. A refused Create with times wrote none.

**Recovery and retry.** After a clean restart, Lookup still shows the CREATE times, and the same exclusive CREATE is answered with the same file. A child killed after the Create completed, and a child killed after the file Sync completed, both recovered to: no file, or the file with its verifier; the same call again got OK; another verifier got EXIST.

**No new format.** CREATE arguments, reader, and journal packages are unchanged. The format note now says a reader takes CREATE times as selected (`docs/spec/Journal-format/01-bytes-frames-schemas.md`). An origin intent still has no field for those times: `intentOf` refuses a CREATE that carries them (`internal/normalnode/client_intent.go:140-141`), so the distributed path cannot make the file without them.

**Guest gate evidence window.** One empty O_EXCL file is now create, client SETATTR, pin, release: four operations. 14,336 / 4 = 3,584; 1 % spare 35; window 3,549 to 3,619. `tools/lab/guestgate_eval.py` and `docs/lab/Guest-gate.md` agree. The old 2,867 lies outside that window. This review did not fill a volume to ENOSPC.

## Findings

**C1, false doc claim.** `docs/NFS3-result.md:56-73`. The slice added a parenthesis that 8m5 stores the verifier on Create, then left the old SETATTR gap paragraph in place. Live notes (`Restart-after-kill.md`, `Guest-gate.md`, `NFS2-result.md`) were updated.

**Non-blocking.** Exclusive Create may carry only one of atime or mtime; the other stays the clock. The NFS front end always sets both. A service that dropped the times would answer IO, and a retry would get EXIST: fail closed.

**Non-blocking.** `ValidateCreation` allows an exclusive Create with only atime. Harmless for this NFS path.

## What ran here

- `gofmt` on the review tests
- `go test -count=1 -timeout 8m ./internal/fsapi ./internal/fsservice ./internal/nfsfront ./internal/normalnode -run 'TestReviewAstra'`
- `go test -race -count=200` of `TestReviewAstraConcurrentCreatesKeepTimes` and `TestReviewAstraReplyWaitsForBothSyncs`, under load
- `python3 -B tools/lab/test_review_excl_astra_guestgate.py`
- `golangci-lint` 2.15.0 `--max-same-issues 0 --max-issues-per-linter 0 --new-from-rev=0a56faef` on the slice packages: 0 issues
- same lint `--new-from-rev=8c5aadf8` on the review tests: 0 issues
- `shellcheck` 0.11.0 installed; this slice changes no shell
- uid 1000, not root; workspace ext4; `dash` is present on the machine, Python tests were run under bash

## Unavailable locally, for the integrator

- btrfs (no `btrfs` tool, workspace is ext4)
- a run with PIDs over 99999
- author’s tests, including `TestExclusiveCreateKilledAtEveryStep` and `TestRemoveOnVolumeFullOfEmptyFiles`
- `python3 tools/quickset.py origin/main` and packages that depend on a changed one
- a real guest-gate fill of empty O_EXCL files
- `crap-check.sh` (script not present)
- K2 kills on a real mount (other K2 work)

## Reviewer card

```text
Review round 1 for 8m5 K2 part 1
Checks run: go test TestReviewAstra (fsapi, fsservice, nfsfront, normalnode) PASS; race 200 of the goroutine tests under load PASS; guest-gate window unit tests PASS; golangci-lint 2.15.0 on the slice and on the review tests, both limits 0, 0 issues; shellcheck 0.11.0 installed, no shell in the slice
BLOCKING: none for the storage cure. C1 docs/NFS3-result.md:56-73 still states the pre-8m5 SETATTR gap as current; see PASS with conditions
NON-BLOCKING: exclusive Create may set only one of atime/mtime; NFS always sets both
Verdict: PASS
```

The card’s PASS is the storage verdict. The report verdict for the slice as a whole is **PASS with conditions**, C1 and C2 above.
