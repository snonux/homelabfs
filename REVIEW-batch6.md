# Batch review 6: 1c5, 4b5, 5c5, 6c5, j65, 3c5, 4c5, 8c5

Reviewed tree: origin/main at `07d4c393`. Report only; nothing else changed.
The reviewer wrote none of the reviewed work.

Result: **0 BLOCKING, 9 NON-BLOCKING** (N1 to N9). No product code on main
was found wrong because of these eight tasks. I count wrong document lines
and test gaps as NON-BLOCKING, also where they are on main now.

| Task | Does what it says | Held by a test | Findings |
|---|---|---|---|
| 1c5 | yes | yes | none |
| 4b5 | yes, but it changes nothing in W9 | yes | N4, N5, N6 |
| 5c5 | yes | yes | N7 (older than the task) |
| 6c5 | yes | yes | N2 (document lines wrong since a later merge) |
| j65 | yes, one gap | partly | N1 |
| 3c5 | yes | yes | N8 |
| 4c5 | yes | yes | none |
| 8c5 | yes | yes | none |
| merges | one part lost | - | N3 |
| suite | - | - | N9 |

"Tried" below means run as a test. "By reading" means not run.

## Findings

### N1 (j65): the Reuse progress cases pass when the reuse is refused

- Where: `internal/storage/storagecrash/reuse_test.go:206-242`
  (`reopenReuseWith`), used by the four cases of `files_test.go:48-50`.
- Fault: a refused reuse makes the start rebuild in a new workspace. The
  leftover then still lies in the kept root, so `checkPlanted` is content, and
  the rebuild serves the model. Nothing asks whether the store was reused.
- Tried: `internal/apply/recover.go` was replaced at build time (`-overlay`) by
  a mutant that refuses every reuse whose progress root is not empty. Each
  reopen logged `reused=false ... fallbacks=1`, and all four
  `apply.after_apply#3/live/progress-*/reuse` cases still **passed**.
  `TestProgressPlantReachesReuse` passed too; it expects a refusal.
- Effect: a real fault where a killed publication's leftover costs every later
  start its reuse (a full replay each time) would not be seen. No data is at
  risk.
- Fix: in `reopenReuseWith`, for the four crash leftovers (not for
  `applied-garbage`), fail unless `n.service.Reuse().Reused`. By reading, the
  other Reuse file cases without a planned refusal have the same gap.

### N2 (6c5): two document lines are wrong on main

- Where: `docs/Code-tour.md:61-62` ("no command links `csidriver` or
  `nodemount` yet") and `docs/Canary-volumes.md:22` ("The CSI driver is a
  library that no command starts").
- Evidence: `go list -deps ./cmd/homelabfs-csi` lists `internal/csidriver`,
  `internal/nodemount` and `internal/csicommand`. `docs/spec/CSI-driver.md:9-10`
  says the command links them. The lines were right when 6c5 wrote them; sb5
  merged later and did not change them.
- Fix: name `homelabfs-csi` in both.
- Also stale: `docs/Architecture.md:75` ("tested off the lab only"; the front
  end passed its first lab window, as `docs/Canary-volumes.md:21` says) and
  `docs/Progress-report.md:57` ("not yet run on the lab over NFS"; that file
  belongs to the observer session).

### N3 (merge a5abe2f, j65 with vb5): vb5's correction was lost

- Where: `docs/design/Storage-crash-harness.md:479`: "g65: the reservation
  file's cases are f65's (in-process, see F3)".
- Evidence: vb5 had changed this to "A **torn** reservation file's cases are
  f65's", because its own `storage.reservation-*` kill cases are in this
  harness. The same document lists them at lines 166 and 375-377. The merge
  kept the older sentence.
- Fix: restore vb5's wording.

### N4 (4b5): the title promises a W9 change that is not there

- Evidence: `ef95f206` and its merge `9c81b8d` change only W7 in
  `tools/lab/nfs7-window.sh`. No commit on main names W9 keeping its stop on a
  dead driver. W9 still sends one `stop` per volume (`unwind_mounts`, line
  1697, `|| true`).
- The commit message itself claims no W9 change, so the commit is not wrong;
  the task's title and its result differ. It also points to `REPORT-4b5.md`,
  which is not on main.
- Fix: say on the task whether W9 was dropped or is still open.

### N5 (4b5): LOCK_S is shorter than the longest legal action (by reading)

- Where: `tools/lab/nfs7-serve.sh:93`: `LOCK_S` is 45 s (2 x 10 + 15 + 10).
- `stop --restart` whose new lifetime fails can hold the lock for about 50 s:
  the exit (15, line 425), the exit status (5, line 428), the failed launch
  (15) and the refuse-all launch (15, line 459).
- Effect: a waiting action then fails, and the dead-man writes "lock held over
  45 s ... inspect it" although nothing is stuck. Both fail closed.
- Fix: derive `LOCK_S` from `STOP_S + 5 + 2 * READY_S` plus a margin.
- Smaller: the dead-man's line (325) does not name `$VOL/lock.break` when that
  is what blocks; the action's message (309) does.

### N6 (4b5): one lock test failed once, cause unknown

- Where: `tools/lab/test_nfs7_tools.py`,
  `test_two_contenders_on_one_stale_lock_never_both_hold_it`.
- Evidence: failed once ("stop did not remove the stale lock", 20 s wait) while
  Go builds and tests ran beside it. It then passed alone, 25 of 25 times with
  12 busy processes on 4 CPUs, and in a last run of all 35 Serve tests. I did
  not reproduce or explain it. It is a timeout before the check, not two
  holders of the lock.
- Fix: print `stop.out` and the lock's PID when this wait ends, so that the next
  failure explains itself.

### N7 (5c5, older than the task): a failed record write reports the wrong wait

- Where: `internal/nodemount/unmount.go:211` and `224-231`.
- Fault: `superseded` is set inside the update. If the record write then
  fails, `r` is the old record and `len(r.Waits)-2` names an earlier wait.
- Tried: waits inc2 (superseded) and inc3 (pending), then an injected write
  error at the attempt for inc4. The observer got `inc2/1 superseded` a second
  time; the record kept inc3 pending. The previous code had the same fault.
- Effect: one duplicate log line or metric; the record on disk stays right.
- Fix: report only if `start` wrote the record, or remember the wait that was
  closed and report that one.

### N8 (3c5): a slow small catalog hides growth, and can fail the new test

- Where: `internal/storage/apply_local_test.go:723` and `:925`;
  `internal/storage/apply_time_test.go:44`.
- Fault: the bound is 8 x the small time + 100 us, and the loop stops at the
  first round within it. If all 15 small samples of round 1 are slow, growth
  is accepted at once. Slow large samples get up to 10 rounds; slow small ones
  get none.
- Tried: 3c5's own mutant plus a 0.2 ms sleep in the small catalog's first
  round: accepted after 1 round in 3 of 3 runs (for example 362 us -> 875 us).
- Effect: the product test had this hole before 3c5, and the strict counts
  (bytes, index reads) do not have it. New is that
  `TestApplyWorkTimeFailsForGrowth` can fail on a loaded host, because it
  wants all 10 rounds. It did not in 6 runs beside 12 busy processes.
- Fix: measure the small catalog in at least two or three rounds before a pass
  counts.

### N9: the storagecrash package is close to Go's default timeout

- Evidence: 557 s of 600 s here on a loaded 4-CPU machine, with the default
  temporary directory. The harness document already says to use
  `-timeout 60m`; a plain `go test ./...` on a slower machine would fail.
- Fix: none needed if every script passes the timeout; otherwise shorten it.

## Checked and right

- **1c5.** RFC 1813 has PERM (1) for "not the owner" and ACCES (13) for a
  refused permission. `applySetattr` (`internal/nfsfront/setattr.go:104-107`)
  is the only place that answers SETATTR. The other `fsapi.Setattr` call in the
  front end (`durability.go:88`, exclusive CREATE) runs as the owner. The mark is
  set only by the owner rule (`permissions.go:248,253,258`, `service.go:343`);
  size changes and "set to server time" keep ACCES. The FUSE side is unchanged.
  The row in `docs/NFS-guest-path.md:44` agrees.
- **4b5.** One remover at a time through `lock.break`, with the PID read again
  inside it. Cleanup waits for the dead-man, then locks. W7 reads with
  `--direct` and needs the mount's READ count to rise. Not run on FreeBSD or
  the lab, as the commit says.
- **5c5.** The last-worked state is kept and cleared where the message says.
- **6c5.** The manifest test pins the host paths, users, SELinux options and
  update strategy.
- **3c5, was it weakened?** The counts did not change: first round only, same
  medians, same bounds. Only the time may be measured again, with the same
  factor and slack. Growth in every sample still fails after 10 rounds (tried,
  6 runs). Growth that fades after the first Applies and shows in no count is
  no longer seen (by reading; minor).
- **4c5, can it hide a hang?** No. The watchdog only turns a silent child into
  a named failure, and it fires before Go's own timeout. `failpoint.Enable`
  swaps under the lock, so the re-armed hard-limit case misses no hit.
  `TestHungChildIsNamed` and the hard-limit tests pass.
- **8c5, can it hide a double bind?** No. The guard is a UDP socket, so it does
  not hold the TCP port, and nothing retries: a product that binds twice still
  fails. I looked at the tests' remaining `:0` listeners; none closes the port
  and uses it again.
- **Merges.** `internal/admin/server.go` has both p15's metrics and q15's
  placement. `docs/spec/Durability/03-reuse-trim-performance.md` has both
  0c5's and q65's text and summary. `Storage-crash-harness.md` lost only N3.

## Runs

All on Linux, 4 CPUs, no lab host.

| Run | Result |
|---|---|
| `go test` fsapi, fsservice, nfsfront, nodemount, deploy/csi, testport | ok |
| `go test` storagecrash (557 s), daemoncli, nfsfront, fsservice | ok |
| `go test -run TestApply ./internal/storage` | ok |
| `test_nfs7_window.py` | 65 tests, ok |
| `test_nfs7_tools.py`, Serve and Static | 38 tests, 1 failed once (N6) |
| `test_nfs7_tools.py`, Serve, repeated at the end | 35 tests, ok |

Not run: the rest of `internal/storage`, `-race`, FreeBSD. The probes were
temporary and are not in this branch.

FINDINGS
