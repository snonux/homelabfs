# Batch review 8: tb5, pc5, yc5, kc5, xa5, oc5, 0d5 and the direct commits

Reviewed tree: main at `5eb6cfba`. Report only; no code was changed. `tools/lab` is the
same there as in `772ac14a`.

> **Summary.** For somebody who starts the lab window or picks up the findings.
> Sections: the lab run, verdicts, blocking (B1), non-blocking (N1 to N13), what was asked
> and is right, mutants, runs. "Tried" means run here; "by reading" means not run.

## The lab run from 772ac14a

**No defect found in the frozen tools speaks against the run.** Nothing found makes them
do harm. **One precondition is open on main**, if the window is the guest gate:

- `docs/lab/Guest-gate-run.md:243` asks for a new rehearsal after any change of the daemon
  or of these tools since `4ae17540`. The sheet's last recorded rehearsal is of `4ae17540`.
- Since then `nfs7-window.sh` has one other line, `internal/nodemount` (in
  `guestgate-mount`) unmounts with `-i`, and about 60 files of `internal` changed.
- So do not start the gate before a rehearsal and `TestRealNFSMount` passed on `772ac14a`.
  If they did, record it: main does not show it. I cannot run them (no NFS client here).

During the run, two verdicts of the evaluator need a look by hand:

- **G9 INCONCLUSIVE with "gave no result (rc 135)"** is an error of the server (B1). Do not
  let a repeat cover it.
- **G7 FAIL with "nothing from b after 60 s"** may be podman's error (N1). **Any FAIL with
  EIO**: first look for "dead-man" in the volume's watchdog log on the server host (N2).

## Verdicts

| Task | Verdict | Findings |
|---|---|---|
| tb5 (`105f79c7..df95ef70`) | **1 BLOCKING** for its claim "in every workload"; else right | B1, N1 to N4 |
| pc5 (`8a53896d..6feae6a5`) | PASS. It adds no way to miss a mount in a readable table; an older one stays | N5, N6 |
| yc5 (`e95c5a1`, merge `634cebe5`) | PASS | N7, N8 |
| kc5 (`da1fb8bb`) | PASS | N9 |
| xa5 (script and `internal/csiintegration`) | PASS; no case could be run here | N10, N11 |
| oc5 (two tests) | PASS | N12 |
| 0d5 (`67d6d3db`) | PASS | none |
| `1e83284e` | PASS, tried with bash 5.3 | N13 |
| `772ac14a` | PASS | none |
| Merges `39f7ef46`, `03c2f262`, `634cebe5`, `4fa91c29` | PASS: `--remerge-diff` is empty for all four | none |

## Blocking

### B1 (tb5): SIGBUS in G9 is INCONCLUSIVE, so a server's error can be repeated away

- Where: `tools/lab/guestgate_eval.py:737` (`g9`). Only `g5` (`:624`) knows status 135.
- Why it can happen: G9's database is in WAL mode, so SQLite maps `wal.db-shm` from the
  mount. A page that the server does not give is a SIGBUS there, as in G5.
- Tried, the workload: a WAL database, its `-shm` cut to 0 in place of the server's error,
  one INSERT. The process dies of SIGBUS without a Python exception, so without a RESULT;
  through a pipe with `pipefail` the status is 135.
- Tried, the evaluator, with the suite's fixtures: `sqlite.out`, `check.out` or `fresh.out`
  without its RESULT, `rc` 1, `why` "sqlite gave no result (rc 135)", `acted` none.

| Evidence | Verdict |
|---|---|
| G5, `mmap`, rc 135 | FAIL |
| G9 `between`, `during`, `killed`, each of `sqlite`, `check`, `fresh`, rc 135 | **INCONCLUSIVE, 9 of 9** |

- Effect: the attempt is repeated, and with good repeats the gate can PASS.
- Fix: the rule of `g5` for the three workloads of `g9`, with `ran`, so that a stop for
  memory stays excused.
- It blocks tb5's claim, not the run, if the rule above is followed.

## Non-blocking

### N1 (tb5, older): an error of podman is blamed on the server

- Where: `guestgate-rocky.sh:93` and `guestgate_eval.py:652`. If the container of pod b does
  not start, pod a waits 60 s and prints `POD a FAIL round 1: nothing from b after 60 s`.
- Tried: `pods.out` with a runtime error for b and that line: **FAIL**, no gap. One FAIL is
  final for a gate.
- Fix: "nothing from PEER" is a gap unless the peer has a line of its own.

### N2 (tb5, by reading): the dead-man's EIO is blamed on the server

- If the driver cannot reach the server host for 120 s but still reaches the guest, the
  dead-man there ends the volume (`nfs7-serve.sh:524-530`). The workload gets EIO, `acted`
  stays `none`, and the verdict is FAIL. tb5 makes this new for G4's `fill`; other gates had
  it before.
- The cause is only in the watchdog log on the server host, which no attempt saves.
- It errs to the safe side. Fix: save that log with the attempt; a dead-man line excuses.

### N3 (tb5, older): the guest's own full disk is blamed on the server

- Where: `guestgate-client.py:437-438`. `sqlite-check` copies the database to the guest's
  `/var/tmp`. ENOSPC there reads like one of the server.
- Tried: `error: ENOSPC`, and "database or disk is full" for the copy: both **FAIL**.

### N4 (tb5): errors of the server that stay INCONCLUSIVE, and rules without a test

- By reading: a mount that is refused, a first start that fails, G7's mount with a context,
  a stage of nodemount that fails, a writer in G10 that ends with ESTALE. The first two are
  named in the commit, the last in the code. A repeat can cover each.
- No test notices: `gone_ok` judged by "full" in place of `remove_ok` (`:616`); G5's SIGBUS
  counted also after a stop for memory (`:624`); G10's first error compared with the end of
  the action in place of its begin (`:767`); EACCES accepted as a refusal (`:764`).

### N5 (pc5, older than the task): a mount held by one thread of a live process is missed

- Where: `nfs7-rocky.sh:177` (`pin_one`). Threads are read only if the main thread ended.
- Tried on a real `/proc`, tmpfs in place of NFS as in the suite: a live process whose second
  thread called `unshare(CLONE_NEWNS)` and mounted the export. The thread's `mountinfo` has
  the mount; `pin-check` says **RESULT NOT PINNED, exit 0**.
- The gate's own tools make no such thread. A program that changes namespaces on a locked
  thread, as container runtimes do, can. Fix: read `task/*/mountinfo` of every process.
- By reading, also in no table: a namespace kept only by a bind mount or an open file, a
  lazily detached mount with open files, a process that starts after the list was made.

### N6 (pc5): two guards of the pin-check have no test

- `:195`: a zombie main thread whose `task` cannot be read must be UNREADABLE. Removed: no
  test fails, and the tool would answer "not pinned".
- State D counted as ended: no test fails. D is the state of a process that hangs on this
  mount, so a test should hold it.

### N7 (yc5): a real outage can be silent for up to an hour after a few short ones

- After four logged failures in an hour, a fifth that lasts gets no line, also with a new
  cause, and no end line, until the hour is over. The commit names this. An operator who
  looks at the log then reads `fault ended` as the last word.
- Fix, if wanted: the fourth line says that further ones are only counted.

### N8 (yc5): two lines without a test

- `faultlog.go:95`: a success counts as a report, so its memory is not dropped as silent.
- `nfscsi.go`, `<-reported`: the success is logged before the failure of the same run.

### N9 (kc5): the older text and a stale comment

- `child.go`: "is busy" also stands for "device is busy" of a child from before `-i`. No test
  has that text any more: with only "target is busy" all tests pass.
- `internal/nodemount/doc.go:10` still says that only "umount TARGET" is run.

### N10 (xa5, by reading): some cases do not themselves show that something was mounted

- Where: `kubelet_test.go:123-141`. `generations` collects the mounts, `wantSame` compares
  two such lists, and nobody asks that a list is not empty. Two empty lists are the same.
- `TestK01DriverRestart`, `TestK01DaemonPlannedRestart`, `TestK01BothKilled` and
  `TestK05OneHostAPIPerDriver` have no other look at the mounts. Without a mount their files
  go to the local directory below. "No write failed over the restart" would then hold for
  the local disk.
- It needs a driver that reports success without a mount, and other cases would fail then:
  `TestK01DaemonKilled` wants EIO, K02, K03 and `TestK04DaemonStopped` count the mounts.
- `mountsAt` does not look at the type. Fix: `generations` fails unless both the stage and
  each pod have one `nfs` mount.

### N11 (xa5): what the abort test does not hold

- The final SIGKILL to the cases' group (`csi-nfs.sh`, `stop`) can be removed: no test fails.
- Tried: SIGKILL to the script leaves the cases running, as its head says. By reading they
  end by themselves, or after 10 minutes by the test's own limit.

### N12 (oc5): the pinned path calls are only Open and Stat

- The comment `open_walk_measure_test.go:165` says that a path call added to a small write
  fails there. Tried: one more Stat fails; one more `SyncDir` per write **passes**.
- Fix: count Rename, Unlink, Mkdir and SyncDir too, or narrow the comment.

### N13 (`1e83284e`): both facts depend on where the tests run

- Without `tee -i` the suite passes on bash 5.2 and fails on 5.3. So only a run with 5.3
  holds this line.
- `TestDriverFreesNoRestoredClaim`, a test that no claim is freed wrongly, is now a SKIP for
  a normal user. A run without root says `ok` for the package. Tried: PASS as root, SKIP as
  another user. Name it among the tests that a merge must run as root.

## What was asked and is right

- **tb5, driver or ssh:** a lost answer to the planned action (`lost`) and a stop for memory
  stay excused in each rule that I undid. A log that ssh cut has no RESULT and is a gap.
  Status 135 reaches the evaluator only if the watchdog did nothing.
- **pc5:** with gawk 5.1.0, the guest's awk by version, a zombie's table gives exit 2, so
  "unreadable" is seen; the 18 tests that this touches pass with it. A thread that lives
  under an ended main thread is found.
- **kc5:** the real `umount -i` says "target is busy" for a used mount and leaves it; a free
  one goes. No `-f` or `-l` is possible without a failing test.
- **xa5, as root on a workstation:** mounts, links, filter rules and etcd are in namespaces
  of the case. `/run/mount` of the machine is not written. It deletes only `logs` and
  `result.txt` that it made. What can stay: kernel modules that the mount loaded (by
  reading), and after a failure or an abort `/var/tmp/hfs-csi-*` with that run's keys.
- **xa5, abort:** tried with the cases' own `unshare` command, a mount and a process in
  another session inside. SIGTERM, SIGHUP to the script and SIGINT to the group: no process
  and no mount left after 2 s, exit 143, 129, 130, no `result.txt`.
- **oc5:** the 110 opens are right (27 + 34 + 27 + 9 + 0 + 13).
- **0d5:** with 500 ms between the send and the note the old test failed 5 of 5, the new one
  0 of 5. The exchange takes both orders, so nothing is hidden.
- **`1e83284e`:** in a process substitution bash 5.3 keeps HUP and TERM ignored and gives
  only INT its default back. There is no other process substitution in `tools/lab/*.sh`.
- **`772ac14a`:** in `Pacific/Auckland` the old line fails and the new one passes.

## Mutants

One at a time in a separate worktree; every control passed.

| Undone | Noticed |
|---|---|
| tb5: other error in `fill`; remove before the restart; size from `server.txt`; G5's 135; G6 excused; G7 pod b; G8 root-id (all, or clean only); G10 `at` 0, early error, probe error; G9 one part each; `lost` excused | yes, 13 of 13 |
| tb5: G6, the error of the fork | yes, by `test_guestgate_client.py`; not by the evaluator's own tests |
| tb5: the four of N4 | **no** |
| pc5: threads of a zombie; zombie rule (both, or the first); unreadable process; unreadable thread; nfs4 | yes, 6 of 6 |
| pc5: `task` unreadable; state D | **no** (N6) |
| `1e83284e`: without `-i` / without `trap` | only on bash 5.3 / yes |
| yc5: limit in time; limit over a success; open count; end line; memory deleted; silent peers dropped, live ones kept; texts cleared | yes, 8 of 8 |
| yc5: success as a report; `<-reported` | **no** (N8) |
| kc5: without `-i`; with `-l` / the older busy text | yes / **no** (N9) |
| xa5: skip as a pass; exit status; missing verdict; foreign logs; network; mount table | yes, 6 of 6 |
| xa5: the last SIGKILL | **no** (N11) |
| oc5: one more Stat / one more SyncDir | yes / **no** (N12) |

## Runs

Linux, root, 4 CPUs, bash 5.2.21, no lab host.

| Run | Result |
|---|---|
| `test_guestgate_eval.py`, `test_guestgate_client.py` | 104 and 27 tests, ok |
| `test_guestgate_runner.py` | 62 tests, ok, 1 skipped (no tcsh: the server host's login shell), 836 s |
| `test_nfs7_tools.py`, `test_nfs7_chain.py`, `test_nfs7_stepdry.py` | 104, 12 and 16 tests, ok |
| `test_nfs7_window.py` | 76 tests, ok; its class `Interrupted` also with bash 5.3 |
| `test_csi_nfs.py` | 9 tests, ok |
| `go vet` of `internal`, `cmd`, `tools` | ok |
| `go test` nodemount, csiintegration, vfs, fsservice, daemoncli, csicommand, csidriver, csihost, csirecord, csihostapi, normalnode, snapshot/..., logicalview, journal/segment, replication/... | ok |
| `go test -race`, fault-log tests of daemoncli | ok |

Not run: the cases K01 to K05, `TestRealNFSMount` and the rehearsal (this machine has no NFS
client), the other packages and lab suites, a full `-race`, FreeBSD, podman, SELinux. The
probes and mutants are not in this branch.
