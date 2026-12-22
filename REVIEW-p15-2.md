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
| `go test -race` fsservice | first run hit Go's default 10 min limit on this loaded 4-CPU host while tests were still progressing; repeated in three parts with a longer limit: **RUNNING** |
| `golangci-lint --tests=false` on the five changed packages | 3 `unused` reports in files this fix does not touch; test files not linted |
| `check_doc_size.py`, `check_links.py --live`, `doc_index.py check` | pass |
| promtool, `crap-check.sh` | **not run**: not on this host. The changed rule was read only; the author reports a promtool run. |
| `go test ./...` for all other packages | **not run** by me |

## BLOCKING

none so far; the fsservice result is outstanding.

## Verdict: pending
