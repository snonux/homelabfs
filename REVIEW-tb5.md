# Review of task tb5: NFS guest gate, rules, evaluator, runner, run sheet

> **What:** independent review of `origin/b55-gate-prep` (`f04a7e04`, `73dd88ee`,
> `095e4d70`; `2f001871` read as claims only). **When to read:** before b55 or a
> fix round of tb5. **Sections:** result, checks run, BLOCKING, NON-BLOCKING,
> the four questions, not checked, verdict.

Review round 1 for tb5

## Result

BLOCKED, 8 findings. As it is, the gate cannot start on f3 (B1). With that
fixed, G8 `killed` cannot start and ends the run PINNED although nothing is
mounted (B3, B4), and nothing leaves PINNED (B2). The evaluator or its evidence
gives a false PASS in three ways (B5, B6, B7).

The author's 132 tests pass with all eight present. For B1 to B4 the fake `ssh`
answers in place of the part that is wrong. The off-lab rehearsal cannot show
B1 to B5 either: it replaces `pin_state`, `admit` and `serve pin`, skips G8
`clean` and `killed`, and does not read the audit log
(`guestgate-rehearse.sh:16-20,31,81,122,177`).

"Reproduced" means that I saw it in a probe off the lab. No lab host was used
and no reviewed file was changed.

## Checks run

| Check | Result |
|---|---|
| `python3 -B -m unittest discover -s tools/lab -p "test_guestgate_*.py"` | 132 tests OK, 558 s |
| `go test -count=1 ./internal/nodemount ./tools/lab/guestgate-mount` | ok |
| `go vet` of the same two packages | clean |
| `bash -n` of `guestgate.sh`, `guestgate-rocky.sh`; `sh -n` of `guestgate-f3.sh` | clean |
| `python3 -B tools/docs/doc_index.py check` | FAIL: `REPORT-tb5.md` is not in the index; do not merge the report files, or list them |
| `git merge-tree` of the branch with `origin/main` | conflicts in `docs/Index.md` and `tools/docs/doc_index.py` only |
| 2 Go and 8 Python probes of mine: `internal/nodemount/zz_tb5_probe_test.go`, `tools/lab/zz_tb5_probe.py` (on this review branch only, do not merge) | results below |

## BLOCKING

**B1. tb5, `tools/lab/guestgate.sh:146` and `:273`: the commands for f3 are
Bourne shell, but f3's login shell is tcsh.** `if test -e ...; then ... fi` and
`2>&1` are sent as the ssh command line. `docs/lab/Run-sheet-passes.md:617`
records the shell. *Reproduced* with a real `tcsh -f -c` behind the test's fake
ssh: `if: Expression Syntax. then: Command not found.` and `Ambiguous output
redirect.`; `prepare --apply` ends with "a mount from the server is left, or
could not be ruled out" and exit 1. The marker is then unread for ever, so
`check`, `prepare`, `run` and `cleanup` all refuse. It fails closed, but nothing
can start. `f3-csh-lint.py` prints nothing for this file, so it is no guard here.
Fix: send the text to `/bin/sh -s` on stdin, and let the tests run these strings
in a real tcsh.

**B2. tb5, `guestgate.sh:330` against `:331`: after PINNED, `cleanup` and `run`
are refused for ever.** `mark_pinned` sets the marker on f3. `cleanup` first
demands `pin_state` = clear, which needs the marker gone, and clears the marker
only on the next line. *Reproduced* by letting the fake obey `pin --set` and
`pin --clear`: with no mount left, `cleanup --apply` gives exit 3 twice and
`run` gives exit 4. `Guest-gate-run.md:89` ("find the process that holds the
mount; then `cleanup`") is therefore false. The existing pin test passes only
because the fake ignores `pin --set`. Fix: `cleanup` decides on the mounts that
Rocky reports, clears the marker when there are none, then reads the state again.

**B3. tb5, `guestgate.sh:465-489`: G8 `killed` can never start after G8
`clean`.** Both cases use one target (`RUNDIR/nm/mnt`), and the stage number is
the attempt number. After clean 1 to 20, killed 1 is older than the recorded
stage 20 (`internal/nodemount/mount.go:151`). *Reproduced* with the real
`nodemount` manager and its test rig: `stale-generation: {g8-killed ... Stage:1}
is retired or older than {... Stage:20}`. The gate's central case cannot be
measured. The fake `nm` hides it. Fix: one target per case, or stage numbers
that only grow over the run.

**B4. tb5, `guestgate.sh:408,481`: a stage that never mounted ends the run
PINNED.** `NM_STAGED=1` is set before the call. If the stage fails, `settle`
unmounts a stage that does not exist, and `nodemount` answers with an error
(*reproduced*: `no-record`, and `target-conflict` in the case of B3), which
`settle` turns into 3. *Reproduced* in the driver: one failed stage call, no
mount on Rocky, `RESULT PINNED`, exit 3. `Guest-gate-run.md:94` promises
INCONCLUSIVE and "goes on". With B2 there is no way out, and with B3 it happens
in every full run. Fix: after a failed unmount, read Rocky's mount table; only a
mount that is there, or a table that cannot be read, may pin.

**B5. tb5, `tools/lab/guestgate-rocky.sh:209`: G7 reports 0 SELinux denials
without reading the audit log.** The script runs as `bash -s` over ssh, so stdin
is a pipe, and `ausearch` then reads events from stdin instead of the log.
*Reproduced* with ausearch 3.1.2 and one AVC of a `container_t` process in
`/var/log/audit/audit.log`: the script prints `AVC count=0 rc=0`; with
`--input-logs` it prints the denial and `count=1`. A real sshd does give such a
command a pipe on stdin (also checked). G7 can PASS with denials. Fix:
`ausearch --input-logs ... </dev/null`, and a positive control, for example an
audit record that must be found, without which G7 is INCONCLUSIVE.

**B6. tb5, `guestgate_eval.py:547` (G8 `open`), `:566` (G9 `during` and
`killed`), `:406` (G3): PASS although the restart came after the workload had
ended.** The evaluator never compares the time of the planned action with the
workload's operations, and `watch()` sends the action without checking that the
workload still runs. *Reproduced* for G8 `open` with the fake hosts and one
status call that hangs: the writer had ended 5.9 s before the restart was done,
and the verdict was PASS. No file was open and no write was in flight, which is
what these cases are for. G3 and G9 are by reading. Fix: record the number of
acknowledged operations (or the time on Rocky's clock) before and after the
action, and require operations on both sides; otherwise INCONCLUSIVE.

**B7. tb5, `guestgate_eval.py:624` (`attempts_of`): a failed last attempt can be
dropped and repeated.** Only gaps in 1..n are seen. *Reproduced*: G1 with a
failed `mount-03` is FAIL; with that directory moved away and a new `mount-03`,
the result is `mount PASS: 3 of 3 passed, 0 failed, 0 inconclusive`, exit 0,
while the run's `journal` lists `intent attempt G1/mount-03` twice. That is a
repeat chosen after the fact, and `Guest-gate.md:32` ("nobody can drop an
attempt quietly") is false. Fix: the evaluator reads the journal; each attempt
directory needs exactly one intent and each intent its directory, else not PASS.

**B8. tb5, `guestgate.sh:332` with `nfs7-serve.sh:428`: `cleanup` reports a
failure after a successful run.** It calls `serve stop` for every volume in the
journal, also for those that passed and were removed. *Reproduced* with the real
`nfs7-serve.sh`: `cannot create .../w6/deadman.stop: Directory nonexistent`,
exit 2, which makes `cleanup` set `rc=1`. The driver's resulting "something is
left" line is by reading. An operator who sees that after every good run will
not notice the real one. Fix: skip a volume whose directory is gone, or have
`stop` answer "no such volume" with 0.

## NON-BLOCKING

- **Killed driver.** `Guest-gate-run.md:98` says "unmount normally in the
  namespace, then `run` or `cleanup`". It gives no command. A mount of
  `nodemount` is in Rocky's root namespace, not in the holder's, and
  `nfs7-client.sh umount` knows only mounts a and b. That mount is hard and would
  block a shutdown of Rocky, so the sheet needs the exact command.
- **G7 leftovers.** After an interrupted attempt the pods `hfs-gate-a` and
  `hfs-gate-b` stay (`guestgate-rocky.sh:96-104`), every later attempt refuses,
  and `cleanup` neither removes nor names them. `podman pod create` without
  `--infra=false` may also leave a pause image or infra containers (podman was
  not run here).
- **One lost `start` after `kill -9`** makes the watchdog act, which is a final
  FAIL. The sheet promises INCONCLUSIVE for one failed call. By reading.
- **Which binary.** The placeholders pin the r8 window's binary, which is older
  than the fix of vb5. b55 depends on vb5, so state which binary the gate judges.
- **G4.** `objects` cannot tell the object limit from the limit of creates per
  volume life. The rules expect ENOSPC and a working REMOVE on a full volume; I
  found that shown only for the logical budget (`TestExhaustedVolumeReopens`).
  The rehearsal should show `objects` and `journal`.
- **G10** has no time stamps that show whether a write was acknowledged between
  the loss of authority and the first EIO.
- `plan.sha256` is written, but the evaluator does not check it.
- `internal/nodemount` changed on main after this branch. Rebuild and retest
  `guestgate-mount` after the merge.

## The four questions

1. **Evaluator.** Missing, damaged, foreign and impossible values lead to
   INCONCLUSIVE in the paths I read, and server reads come from mountstats, so a
   cached read does not count. The exceptions are B5, B6 and B7. The two limits
   I traced come from r8 measurements: G5's is 3 x 274 ms (profile P2), and
   `OP_SLOWEST_MS`, which sets G4's time caps, was at most about 17 ms in
   `rename.out`; the 500 ms in the evaluator is only the highest value accepted.
2. **Runner.** By reading: every call to f3 and Rocky has a timeout; one lock
   covers every changing action; the driver's own session makes INT, QUIT, TSTP,
   HUP and PIPE harmless and TERM stops after the attempt; Rocky is never
   stopped; I found no path to a production PV, consumer, NFS, pf or another VM.
   Pin, watchdog and rollback are called for every hard mount, but the pin
   cannot be released (B2) and is set without a mount (B4).
3. **Hosts.** `kill -9`: status 137 through `wait`, the zombie check and the
   admin socket path agree with the daemon's code; not run on FreeBSD. Rocky:
   the SELinux evidence is wrong (B5); podman is by reading only.
4. **Known limits.** The planned writes and creates stay below about 14,334
   one-byte writes per server lifetime and about 4,095 creates per volume life.

## Not checked

- Nothing ran on f3 or Rocky, and there was no FreeBSD, SELinux or real podman.
- The rehearsal was read, not run; the orchestrator runs it.
- `test_guestgate_eval.py`, `test_guestgate_client.py` and
  `test_guestgate_rehearse.py` were run but not read line by line.
- shellcheck was not run (not installed here). Of the documentation checks only
  `doc_index.py check` was run.

Verdict: BLOCKED
