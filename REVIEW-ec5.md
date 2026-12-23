# Review of ec5: how full a volume's history is

> **What:** independent review, round 1, of `origin/ec5-journal-use` at
> `bdde8747` against `origin/main` at `a845ec0c`. Report only, no code changed.
> **When:** before ec5 is merged. **Sections:** Verdict; Blocking;
> Non-blocking; The questions; Checks run; Not checked; Round 2.
> **Round 2, at the end, is the current verdict: PASS.** The rest is round 1.

## Verdict

**BLOCKED**, for the alerts and the operator's paragraph. The code is sound:
the reported use is the number admission counts, and the write path is
unchanged.

`gc5` is on main and not on the branch, so I tested the merge of both. It has
two text conflicts (`homelabfs.rules.yml`, `rules_test.go`); I kept both sides.

## Blocking

### B1: the paragraph's advice at the page leaves files that nobody can read

`docs/spec/Observability-daemon-wiring.md`, "When a volume fills its history":
"at the page, stop it, copy what is still needed to a new volume while reads
work". Reading uses the same history: the first read of each file journals a
pin and a release, 2 operations. The paragraph does not say so, and at 95 %
too little is left for a volume of small files.

Steps, with the daemon's own limits (64 MiB budget, 16,384 operations): over
NFS, create files of 8 bytes, stop at the given use, then read every file once.

| Use when the writer stops | Files | First copy reads | With one restart before the copy |
|---|---|---|---|
| 80 % (warning) | 1,912 | all | all |
| 95 % (page) | 2,270 | 2,150; 120 get `NO_SPACE` | 1,126; 1,144 get `NO_SPACE` |

After the copy at 95 % and one more restart, **0** of the 2,270 files can be
read, and it stays so. A repeated copy, a `grep` or a backup before the copy
costs the same. At one eighth of the size, a volume at 100 % lets 222 of 299
files be read, or 95 after a restart.

What the text needs: copy at the warning, not at the page; every first read
uses history; do not restart and do not read anything twice before the copy.
The page text in the rule file ("removes still work") should say it too.

### B2: "the only way out is a new volume" is not true for bytes and segments

The paragraph says that for `operations`, `frames`, `bytes` and `segments` the
use only grows, and that the volume must be retired. But the `bytes` and
`segments` limits come from `nfs_logical_bytes` at every start
(`internal/nfsbudget/budget.go`, `Apply`), and nothing on the volume fixes them.

Steps: fill a volume at 4 MiB with 64 KiB overwrites until `NO_SPACE` (first
limit `segments`, 13 of 13). A restart with the same key still refuses. A
restart with 8 MiB takes 225 more writes. Through the daemon's own
configuration, the growth limit of `bytes` goes from 14.7 MB at 4 MiB to 235 MB
at 64 MiB and 470 MB at 128 MiB (the maximum).

So below 128 MiB the first step for these two is to raise the key and restart.
For `operations` and `frames` the paragraph is right: they are the same for
every budget and no key changes them. No daemon key turns Trim on either
(checked). The 16,384 is a constant in the binary, not on disk: with twice as
many, all 358 files of a volume could be read where none could any more.
That is a rescue worth one sentence, not a normal way out.

### B3: at ordinary speed both alerts fire after writes have stopped

`docs/ops/alerts/homelabfs.rules.yml`: `for: 10m` above 80 %, `for: 5m` above
95 %. Between 80 % and full lie 2,868 operations, about 480 small files; between
95 % and full about 120. So the warning comes in time only below about 0.8
files a second, the page only below about 0.4 (in bytes: 76 and 38 KiB/s).

Steps (promtool, default limits): one small file a second from 50 %.

| Minute | State |
|---|---|
| 12 | 80 % |
| 18 | 95 % |
| 20 | full, writes refused; no alert so far |
| 22 | warning |
| 23 | page: "is **about to** refuse writes" |

At 1 MiB/s from 50 % the volume is full before minute 2, and there is no alert
at minute 6. My test filled a new volume to 95 % in under 80 s.

Without Trim the use only grows, apart from what is owed, so `for` filters
almost nothing and only costs time. With `for: 0m` the same fill warns by
minute 13 and pages by minute 19 (promtool). A fast fill still wins against any
scrape, so the text should say that, and the page should also be right when the
volume is already full. The rule test uses only fixed values over time, never a
filling volume.

With B1 this matters more: an operator who acts on the first alert may by then
be past the point where everything can still be copied.

## Non-blocking

- **N1.** On a **blocked** volume the report can be up to one segment and two
  frames low: a failed first append may already have rotated, and the mark does
  not change. 13 of 345 blocked cases in the random model; also after gc5's undo
  of a MUTATION or an OPEN. No harm: nothing is admitted any more,
  `HomelabFSVolumeBlocked` pages, and the next start is exact.
- **N2.** `NO_SPACE` has other causes that no number here shows: logical bytes,
  4,096 objects, names, pins, lookups. An operator with `NO_SPACE` and 40 %
  history use finds nothing. One sentence in the paragraph would do.
- **N3.** With 13 growing segments (4 MiB budget) `segments` goes from 92 % to
  100 % in one step, so the page comes with the last segment only.
- **N4.** Mutants that survive ec5's tests: an orphan that is reclaimed later is
  still counted (then `HomelabFSOrphansUnreclaimable` never ends); no
  publication after a controlled command; the mark without the reservations or
  the unreclaimable orphans. The first deserves a test (Trim on). My reading
  finds no such fault in the code.
- **N5.** `TestRuleFilePromtool` is skipped without promtool, so the rules'
  behaviour is tested nowhere by default. No `Red first:` note; it is a new
  feature, and one commit says which test was too weak at first.

## The questions

1. **Does the use equal what admission counts?** Yes while the volume serves.
   I turned the report on in main's random model of small volumes (Trim off and
   on, crashes inside commits, refused unlinks, full volumes) and compared it
   after every command and start with the numbers `admitJournal` adds up:
   63,545 comparisons on 36 volumes and 620 starts, no difference. With gc5's
   undo in each frame kind and mode the next start is exact. Blocked: N1. The
   growth limits come from the same functions as the refusals.
2. **Can it calm wrongly?** The numbers no; the alerts yes (B3), the text yes
   (B1), other limits N2.
3. **Is the write path unchanged?** Yes. With the key the worker makes one more
   copy under two locks that admission takes anyway, with no I/O. A reader of
   the status waits for neither the copy nor the store, and holds the worker
   only while it copies a struct. 8 readers in a loop, with and without Trim,
   under `-race`: no race and no stall.
4. **Default without the key.** Identical: no report, the same status fields,
   the same work and the same journal bytes; a mutant that is always on fails.
5. **Labels.** Bounded: five fixed names, unknown ones dropped, own volume only.
6. **Alerts and paragraph.** The syntax and ec5's own unit tests pass under real
   promtool, also after the merge. The timing and the text do not hold: B1 to B3.
   True in the paragraph: a restart gives nothing back, deleting uses up more,
   no key trims, `reservations` is cured by a restart.

## Checks run

On the merged tree unless noted:

- `internal/fsservice` (246 s), `daemoncli`, `admin`, `metrics`, `nfsbudget`: ok.
- `-race` in `fsservice`: ec5's tests, the random model with the recount (12
  volumes, 193 starts), the undo and the readers: ok.
- promtool 0.317.0: `check rules` ok (37 rules), ec5's tests ok, my fill as in B3.
- Copy-out over NFS at the daemon's sizes, larger budget, more operations: B1, B2.
- 25 mutants on the branch: 18 killed, 6 survive (N4; two of them look
  equivalent), 1 did not build.
- `go vet` ok, for FreeBSD on the branch too. `golangci-lint` on the branch: one
  finding in `reopen_budget_test.go`, `gofmt`: one file in `csidriver`; ec5
  touches neither.
- Doc links, sizes and README ok; the index check fails only for this report.

## Not checked

FreeBSD and ZFS runs, a real Prometheus with the bridge, a real Linux NFS
client (it caches reads, which may save some pins), `-race` for `metrics` and
`daemoncli`, `crap-check.sh` (not available here).

## Round 2

`git diff ae80b8f5 738cd48d`, tested on the head `404f5f32`. **PASS**: B1, B2 and
B3 are closed, N1 to N5 answered.

| Finding | State | How checked |
|---|---|---|
| B1 copy too late | closed | The paragraph and both alert texts say: copy at 80 %, no restart, nothing twice. Its numbers are those of round 1 |
| B2 way out | closed | `bytes` and `segments`: raise `nfs_logical_bytes` and restart, and keep it. `operations` and `frames`: a new volume |
| B3 alerts too late | closed | `for: 0m` in both; the page text also fits a full volume. The filling volume of round 1 is now a promtool test: warning at minute 12, page at 18, full at 20 |
| N1 blocked volume | answered | Described in `Observability.md` |
| N2, N3 | answered | Both are in the paragraph |
| N4 mutants | answered | 4 of the 6 survivors are killed now. `owe-no-diff` and `published-start` still survive and look equivalent |
| N5 timing without promtool | answered | `TestHistoryAlertsFireInTime` checks threshold plus wait in every run |

Checks: `metrics` with promtool 0.317.0, `admin`, and the history tests of
`fsservice` and `daemoncli`: ok. Apart from a comment, no product code changed
since round 1, so I did not repeat its long runs.

Non-blocking:

- **R2-1.** `xc5` makes part of this text untrue: with it a full volume can be
  copied at any time, also after restarts. Whichever of the two is merged second
  must change the `operations` item of the paragraph and both alert texts.
  The two branches merge without a text conflict, so nothing will point it out.
- **R2-2.** For `bytes` and `segments` at 128 MiB already, the text names no way
  out. It is the same as for `operations`: a new volume.
