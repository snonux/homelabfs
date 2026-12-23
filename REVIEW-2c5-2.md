# Review of the 2c5 merge (round 3): origin/2c5-merge at ac731bbe

IN PROGRESS, no verdict yet. Report only. Suites, mutants and longer model
runs still go on.

So far, on `ac731bbe`:

- The seven clashes are resolved as the merge message says; no fault found by
  reading.
- Random model with IDs of refused commands handed out again, failing unlinks
  and directory syncs of reservation files, cuts in the journal and inside
  `reserve`: no refused start, no lost name, no ID given back too early, with
  Trim off (short run) and with Trim on (36 runs).
- Live counters (catalog totals, journal frames, ID set) equal a recount.
- The 5,777 against 2,813 files: the store also commits a layer that is 60 s
  old (`internal/storage/committer.go:36,48,53`), so the number depends on the
  speed of the run. A probe of this runs.
