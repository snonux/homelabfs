# Review round 2 for ab5

> **What:** independent durability and security review of the rework
> `d20e1b2e` (`ab5-rework`, base `919e4d88`). **When:** before merging ab5.
> **Sections:** Result; Checks run; Blocking; Non-blocking; Answers; Trial
> merges; Probes; Verdict. Drop this file and the two probe files at merge.

No product code was changed and no lab host was contacted.

## Result

B1 and B2 are fixed. I found no way to undo a reported release, no second
record for one place, and no single fault that closes the service for good.
The one state that blocks a pair for good needs two authorities with the same
epoch (N1). That rule and its effect are already on `main` with bb5.

## Checks run

| Check | Result |
|---|---|
| Round 1's B1 probe on the rework | pass: both requests answer `release-pending`, the next pair completes the release, and the same request returns it |
| Round 1's B2 probe on the rework | pass: after the uncertain write the next install serves, and so do pairs {0,1}, {1,2}, {2,0} |
| The author's B1 and B2 daemon tests on the old code `99a34cc0`, only signatures adapted | **both fail there, for the right reason.** B1: the second request is reported as done before B holds the record. B2: `replay: second kind 26 of one mode for a set`, and no service opens |
| My random model with REPLACE, DISCARD and RETIRE | 3,000 seeds, no failure: 1,378 REPLACE, 2,857 DISCARD, 920 RETIRE reported |
| `TestSnapshot*` of `daemoncli` without the new epoch per pair | one test fails, `TestSnapshotReleaseSurvivesLostAnswers`, see N1 |
| `go vet ./...`, also for freebsd/amd64 | clean |
| `golangci-lint` on the changes in `snapshot`, `admin`, `journal`, `normalnode`, `daemoncli` | 0 issues |
| `-race`: `snapshot/...`, `journal/...`, `admin`, `normalnode` | pass |
| `-race`: `daemoncli`, `replication/simtest` | RACE_PENDING |
| Doc size, README size, links, index, doc tool tests | OK |

**Not run:** `crap-check.sh` (not installed here), a real disk error under a
daemon, anything on the lab.

## BLOCKING

none

## NON-BLOCKING

- **N1. A reused epoch blocks a pair for good, and no operator page says so.**
  The new fixture gives every restarted pair a new epoch. Without that, two
  pairs can decide different payloads in epoch 1. The pair that later holds
  both decisions never opens: `another decision for set … in epoch 1`. In my
  probe it stayed closed in a new epoch too, even though one of its nodes held
  the release record by then. It fails closed and nothing false is reported.
  - The rule is right, and `book.go:241` on `main` has it for the end of a set.
    ab5 widens it to releases.
  - Today an operator writes the authority file by hand.
    `docs/spec/Configuration.md`, `authority-install`, should say that every
    new pair needs a higher epoch.
  - Better still: skip the comparison for a place whose record is known, as the
    spec says that such a decision is over.
- **N2. `TestSnapshotCommands` fails on a slow machine.**
  `internal/daemoncli/snapshotcmd_test.go:101` takes the documented answer
  `step-running … retry` for a failure. I saw it once under load on the trial
  merge; alone it passed 15 of 15 times, and the whole package then passed.
  Repeat the abort in the test.
- **N3. The author's random runs only discard.** `ends_test.go` has no REPLACE,
  no RETIRE, and no REPLACE against a DISCARD. My model covers these at the
  book level (probe file). Take it over, or extend yours.
- **N4. Two REPLACEd sets stop all further barriers.** `barrier/steps.go:124`
  counts `BACKUP` pins too, and today's daemon refuses every RETIRE. So after
  two REPLACEs no new barrier starts until a survey exists. The spec has the
  limit of 2 and the refusal, but not this consequence. Say it where an operator
  reads about REPLACE.
- **N5. A late DISCARD takes no survey.** If only an absent B knows the
  decision, it takes effect when that B returns, even if somebody began to use
  the set meanwhile. A RETIRE is surveyed again, a DISCARD is not. The spec
  tells of the delay, not of this risk. It matters once restores run in the
  daemon.
- **N6. Nothing retries an open release by itself.** It waits for the same
  request or the next install. That is documented. A field in the status would
  help: a set with a known open decision only shows as pinned.
- **N7. The preview table ages with fb5.** Its row "Survey (task fb5): not on
  the main branch" needs new words when `fb5-slice4` merges. See answer 6.

## Answers

1. **Every step, with each fault.** From the code, the author's tests and my
   model:

   | Fault | RELEASE (REPLACE), DISCARD | RETIRE |
   |---|---|---|
   | Before B decides | no effect | no effect |
   | B decided, A does not hear it | `release-pending`, pins stay. A pair with that B completes it; one without it may decide otherwise in a higher epoch, which then counts | the same, but surveyed again before it completes |
   | A and B decided, no record | every later pair knows the decision and completes it | the same; stays open while the set is in use |
   | The write of the record fails | the next install looks the frame up: found, or written once | the same |
   | Record written, B does not hold it | not reported; the next pair writes the same payload or finds the record | the same |
   | Takeover | the old A gets no yes from B, so it reports nothing | the same |
   | B returns late with an old decision | the higher epoch or the record counts | the same |

2. **Released although a restore needs it?** Not through RETIRE: without a
   survey it is refused, and it is asked again at completion. A restore also
   accepts only sets that ended `RELEASED`. DISCARD relies on the approver, and
   can come late (N5).
3. **A pin for ever?** Not after a single fault: every healed pair completes
   what it knows. Pins do stay without limit for REPLACEd sets until RETIRE has
   a survey (N4), and for a pair blocked by a reused epoch (N1).
4. **Two decisions of one epoch.** B refuses the second one. If two nodes hold
   different ones, the service does not open. That is safe, but lasting (N1).
5. **The changed fixture and admin test.** The fixture hides N1 and nothing
   else: without it only that one test fails. The new behaviour matches the
   spec, which wants a new epoch per pair. The admin test hides nothing:
   `rollback-preview` now has a test of its own, and without the snapshot hook
   it is still denied and audited.
6. **`preview-unavailable` is true.** No code gives the daemon an evidence
   report (`loss.Command.Report` is never set), the restore validator runs in
   tests only, and there is no survey for a rollback. That stays true with
   `fb5-slice4`: its survey serves retention, not the preview.
7. **The 8 MiB frame.** Only a peer that may release backups gets that limit;
   all others keep the server's own. A larger frame that is not a
   `backup-release` is refused. The connection slots bound how many run at once,
   and both reading and work have a deadline. A too large frame from another
   peer is refused without an audit event, as for every malformed frame.

## Trial merges

| With | Conflicts | Notes |
|---|---|---|
| `2c5-merge` | none | no shared logic |
| `fb5-slice4` | none | its survey reads `snapshotServe.Pins`, which still holds the pins while a release is pending |
| `gb5-retention-wiring` | 6 files: `Configuration.md`, `Replication-protocol-W1-config.md`, `config.go`, `w1keys.go`, `nfskeys_test.go`, `w1keys_test.go` | each side adds a key at the same place; keep both |

With all three together, one more conflict appears, between fb5 and gb5, in
`Checkpoints-W3-daemon-retention.md`. I kept both sides in the code files and
left the docs unresolved. Vet is clean, and the tests of `snapshot/...`,
`admin`, `normalnode`, `daemoncli`, `fsservice`, `journal/...`, `retention` and
`replication/...` pass, except for one run of N2.

gb5's trims and the B2 lookup fit together. gb5 keeps every frame from the first
snapshot record on, and the lookup treats a missing file as "unknown", not as
"not written". `docs/Index.md` is at its limit of 200 lines, also after the
merge with gb5, so the next new document needs room there.

## Probes

- `REVIEW-ab5-2-probe-daemoncli.go.txt`: B1, B2 and the reused epoch. Copy it to
  `internal/daemoncli/ab5probe_test.go` and run
  `go test -run TestProbe -v ./internal/daemoncli`. `TestProbeB1SameEpoch` fails;
  that is N1.
- `REVIEW-ab5-2-probe-book.go.txt`: the random model. Copy it to
  `internal/snapshot/book/ab5probe_test.go` and run
  `go test -run TestProbeModes -v ./internal/snapshot/book` (3 minutes). It
  drives the book's decide, append and settle steps itself, not
  `Machine.BackupRelease`, so it does not test seals or approvals.

## Verdict

PASS
