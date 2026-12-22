# Review round 1 for ab5

First findings; the review is still running. Drop this file at merge.

## BLOCKING

**B1. A release that A reported as done can be undone at the next sequencer.**
Reproduced with three real daemons. `commitRelease`
(`internal/snapshot/barrier/release.go:303`) ignores a failed final `Settle`.

**B2. One failed journal write can close a node for good.** Reproduced with
three real daemons, with the write error injected. `applyRelease`
(`internal/snapshot/barrier/release.go:395`) refuses a second kind 26 record
by the same creator, but `complete` writes one.

## Verdict

BLOCKED so far.
