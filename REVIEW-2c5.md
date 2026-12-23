# Review 2c5: removes on a full volume

Review round 1 for 2c5, commit 5c6985e1 on base 47494423. In progress: the
verdict at the end is the state of this push.

## BLOCKING

### B1. A file with 4096 or more released pins can never be removed (regression)

`internal/fsservice/journal_budget.go:208-217` (`laterFrames`), called by
`mutate` before the commit (`mutation.go:68-71`).

The unlink now encodes the future `Reclaim` frame to learn its size. That
frame cites every release of the object (`PinsReleased`), and the codec takes
at most 4096 entries in an array (`internal/journal/record/wire.go:221`,
default of `rules`). With more, `encodedSize` fails and the error refuses the
unlink itself, before anything is journaled.

- Base 47494423: the unlink is committed, then the reclaim fails. The caller
  gets IO, but the name is gone (the object stays as an orphan).
- 5c6985e1: every unlink answers IO and the name stays. A restart does not
  help with Trim off, because `discover` rebuilds the same list. The same
  code runs for rmdir and for a rename over the file.

How to see it (sim backend, `Apply.MaxFrames` 131072, 1 MiB segments,
`localPolicy`): create a file, then 4100 times Lookup and Forget, then Unlink.

```text
base:  unlink 1: IO; lookup afterwards: NOT_FOUND
2c5:   unlink 1: IO; lookup afterwards: OK
       unlink 2: IO; lookup afterwards: OK
```

4096 pin and release pairs are 8192 receipts, which fits below the growing
tier of the default 16384. Suggested: when the reclaim cannot be encoded, do
not refuse the unlink (nothing will be reclaimed, so nothing is owed), and add
this test. That the reclaim itself fails is older than this task.

## NON-BLOCKING

To follow.

Verdict so far: BLOCKED
