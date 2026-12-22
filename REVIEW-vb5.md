# Review of vb5 (removal of reservation files), round 1

Review round 1 for vb5

- Reviewed: `a8c5a2a2`, `59b0cecf`, `e62d0284` on `5b210cd8` (m65, not judged here).
- Machine: cloud container, 4 cores, Linux. No lab host.

STATUS: interim. The race run of `fsservice` and the full `nfsfront` run are
still going; everything else below is finished. No blocking finding so far.

## BLOCKING

none

## Found on the way, not from vb5: needs its own task (m65)

**With Trim on, a failed journal write or sync followed by a normal stop can
leave a volume that never starts again.** `Service.Close`
(`internal/fsservice/service.go:240-250`) tells the store that the journal ends
at the last *selected* frame. If the service is blocked because a COMMIT, pin,
release or reclaim frame was written and its sync then failed, that frame is in
the file but not selected. The clean stop then deletes the S6b guard, and the
next start sees a frame without a guard and refuses:

    U1: floored epoch 56 has a suffix of 1 frames that an older binary left

- How to see it: Trim on, small intervals, 40 to 177 one-byte writes, an error
  at the segment point `before-sync`, `Close`, start. 4 of 8 volumes refused.
- Same result, 4 of 8, on `5b210cd8`, so vb5 did not cause it. No reservation
  file takes part.
- The data is still on disk, but a trimmed journal cannot be replayed from the
  start, so the volume stays down. It must be fixed before Trim is used outside
  tests. Likely fix: keep the guard when the service is blocked.

## NON-BLOCKING

- **N1, merge with q65.** `internal/fsservice/reservation.go` conflicts, and
  `types.go` merges without a conflict but does not compile: both branches
  declare `Service.reserved` with different types.
