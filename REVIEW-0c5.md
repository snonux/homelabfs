# Review of task 0c5 (a blocked stop keeps the S6b guard), round 1

Durability review, report only. Commit a52ee290 on
`origin/0c5-guard-on-blocked-close`, base main 47494423.

**Status: early draft.** Reading done; mutants and runs follow.

## Scope read

- `internal/fsservice/service.go` (`Close`, `cleanEnd`, `run`, `block`,
  `journalProtected`), `types.go`, `trim.go`.
- `internal/journal/segment/writer.go` (`End`, `Append`, `seal`, `create`,
  `flush`, `fail`, `Close`), `recovery.go` (torn tail).
- `internal/storage/s6b_guard.go`, `blocks.go` (`Close`), `redo_l0.go`
  (`checkGuard`).
- The new tests `blocked_close_test.go`, `storagecrash/blocked_stop_test.go`
  and the doc changes.
