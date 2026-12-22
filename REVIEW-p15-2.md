# Review p15, round 2 (independent; drop at merge)

Reviewed: `c35cbd6` against round 1 (`REVIEW-p15.md` on `p15-review-1`). No code
was changed. The round 1 probes were run again, with new ones added, all as
uncommitted Go tests.

Review round 2 for p15

## Checks run

| Check | Result |
| --- | --- |
| `go vet ./...`, `GOOS=freebsd go build ./...` | pass |
| `go test -race` admin, metrics, normalnode, nfsfront, daemoncli | pass |
| `go test -race` fsservice | pass, in three parts (`Test[A-F]`, `Test[G-P]`, the rest). A first run of the whole package hit Go's default 10 min limit on this loaded 4-CPU host; the test it stopped on had run for 11 s, so that was no hang. |
| `golangci-lint --tests=false` on the five changed packages | 3 `unused` reports in files this fix does not touch; test files not linted |
| `check_doc_size.py`, `check_links.py --live`, `doc_index.py check` | pass |
| promtool, `crap-check.sh` | **not run**: not on this host. The changed rule was read only; the author reports a promtool run. |
| `go test ./...` for all other packages | **not run** by me |

## Round 1 findings

- **B1, hung worker: fixed.** Same probe as round 1 (worker blocked at
  `before-sync` for 17 s): `ready:false`, "worker in one operation for 17 s",
  while live stays true and the snapshot age is 0.002 s. The author's
  `TestMetricsHungWorker` does the same with the real service and also checks
  that ready returns.
  - Idle worker: ready at all six checks over 18 s, operation age 0.
  - Busy worker: 33 slow operations over 18 s with a standing queue, always
    ready. The age restarts with each operation. (I sampled just after
    completions, so the ages I saw were near 0; they do not show the peak.)
  - Paging, by reading: the rule needs an age above 60 s at every evaluation for
    5 minutes. An idle or normally busy worker cannot do that.
  - The three wrong texts are corrected.
- **B2, textfile: fixed.** The mode is set on the open file. With the swap
  running, the outside file kept 0600 through 31499 writes (round 1: changed on
  the first). Through the CLI, 0775 and sticky 0777 directories and directories
  owned by another user were refused with nothing written; root-owned 0755 was
  accepted. Checks and writes use the same opened directory.
- **N1: fixed.** After SIGUSR2: `ready:false`, "NFS front end not serving". The
  listener state is covered too. It is sampled, so up to 5 s late, as documented.
- **N2: fixed.** `ready` now needs `Replication.Ready()`. My probe with a closed
  replication reads not ready; `TestMetricsNotAdmitted` covers no session to A.
- **N3: fixed.** The status is taken under the installed authority's hash, with
  both read under one hold of the replication lock.
- **N4: documented.** The stop still waits without a bound for a stuck sample.
- **N6: done** in the commit message.

## The progress evidence

| Question | Answer |
| --- | --- |
| Cost per operation | About 24 ns (72 ns for the plain queue loop, 96 ns with the mark), no allocation. This runs with the `metrics` key absent too; the commit message says so. |
| Locks and waits | None: one clock read and two atomic stores by the worker, one atomic load by the reader. No new wait in the data path. |
| Clock step | No effect, by reading: start and age both come from Go's monotonic clock. Four readers racing 2 million operations saw no negative or large age. |
| Missing evidence | Without an age the single-node daemon is not ready. NaN is refused. |
| Lock order | Replication lock, then the gate's, the order Replication already uses. The NFS authority's mutex is never held while waiting. |

## BLOCKING

none

## NON-BLOCKING

- **N7. What `ready` still cannot see.** The age covers only the worker's present
  operation. A hang before the queue, for example inside the NFS front end, leaves
  the worker idle and `ready` true. Operations that each take just under 15 s also
  stay ready, however long the queue is. Neither was probed. The wiring document
  names background checks and the mount; add these two.
- **N8.** The wiring document does not say that the worker's mark is kept with the
  key absent. One sentence next to "Without the key there is no sampler" is enough.
- **N9.** Operations of 15 to 60 s in a row make the volume not ready but page
  nobody. This is a threshold choice for the later calibration.

## Verdict: PASS
