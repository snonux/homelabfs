# Review of vb5 (removal of reservation files), round 1

Review round 1 for vb5

- Reviewed: `a8c5a2a2`, `59b0cecf`, `e62d0284` on `5b210cd8` (m65, not judged here).
- STATUS: interim. Tests and probes are still running; no verdict yet.

## BLOCKING

none so far

## NON-BLOCKING

- **N1, merge with q65.** `internal/fsservice/reservation.go` conflicts, and
  both branches declare `Service.reserved` with different types (q65 a set of
  operations, vb5 a map to `reservation`). Whoever merges second must join
  them by hand; q65's `TestTrimDropsOperationIDs` then has to expect no
  reservation ID left.
