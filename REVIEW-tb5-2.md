# Review of task tb5, round 2: NFS guest gate

> **What:** second independent review of `origin/b55-gate-prep`, at `7b95c658`
> plus `41de9fee` (one wider time bound in a test). Round 1 is `REVIEW-tb5.md` on
> `tb5-review-1`. **When to read:** before b55 or a fix round of tb5.
> **Sections:** result, round 1 again, BLOCKING, the extra question,
> NON-BLOCKING, checks run, not checked, verdict.

Review round 2 for tb5

## Result

BLOCKED, 3 findings. B1 to B8 of round 1 are fixed: I repeated the steps of each
and none came back. New: one more way to a wrong PASS (C1), and two places where
a dry run, an empty cleanup or a skipped case ends in a line that says PASS with
exit code 0 (C2, C3). All three are small changes.

"Reproduced" means seen in a probe off the lab. No lab host was used and no
reviewed file was changed.

## Round 1 again

| | Step repeated | Now |
|---|---|---|
| B1 | `check` and `prepare --apply` with f3's command lines in a real tcsh | both exit 0, no csh error |
| B2 | pin by a umount that fails, then `cleanup --apply` with and without the mount | exit 3 while mounted; exit 0 once it is gone, marker or not |
| B3 | real `nodemount` manager: clean stages 1 to 20, then killed stage 1 at its own target | the stage works |
| B4 | one failed stage call in G8 `killed` | INCONCLUSIVE, the repeat passes, no marker, exit 0 |
| B5 | real ausearch 3.1.2, stdin a pipe, one denial in the log | `count=1 control=2`; without a denial `count=0 control=2`; without our records `control=0`, which is INCONCLUSIVE |
| B6 | G8 `open` with a status call that hangs until the writer has ended | INCONCLUSIVE, "20 acknowledged operations before the planned action, 0 after" |
| B7 | failed `mount-03` dropped; dropped and repeated | INCONCLUSIVE both times, with the difference to the journal |
| B8 | real `nfs7-serve.sh` `stop` of a removed volume | exit 0, "nothing to stop" |

## BLOCKING

**C1. tb5, `tools/lab/guestgate_eval.py:661` against `docs/lab/Guest-gate.md:62`:
a daemon that ends badly at the clean stop does not fail G8, and the gate can
PASS.** The rule for G8 `open` is FAIL if "the daemon does not stop cleanly". The
evaluator only counts it as something missing: `a.need(... '^exit status 0$')`.
*Reproduced* with saved evidence: `open-01` and `open-02` have `exit status 2` in
`restart.txt` (and `refused`, driver status 1, as the driver records it),
`open-03` to `open-05` are good, `clean` and `killed` are good. Result: `G8 PASS`,
exit 0, "3 of 3 passed, 0 failed, 2 inconclusive". So a daemon that crashes at
SIGTERM in two of five attempts passes the gate. G8 `clean` (up to 4 times), G4's
restart, G9 `between` and `during`, and the last stop of every attempt
(`guestgate.sh:473`) go the same way. I missed this in round 1.
Fix: a line `exit status N` with N a number other than 0 is a violation; only a
missing line or `unknown` is a gap. The driver's last stop should leave the same
evidence, judged by the same rule.

**C2. tb5, `tools/lab/guestgate.sh:366` and `:387`: a dry run, and a cleanup that
did nothing, end with `RESULT PASS` and exit 0.** *Reproduced*:

| Command | Last line | Exit | True state |
|---|---|---|---|
| `prepare` without `--apply` | `RESULT PASS prepare` | 0 | nothing was prepared |
| `cleanup` without `--apply`, after a real `prepare` | `RESULT PASS cleanup: Rocky runs, no jail, no connection; ...` | 0 | jail and connection are there |
| `cleanup --apply` with an evidence directory without the journal (another clone or workstation) | the same line | 0 | no rollback was sent |
| `run --gate G1` or `all` without `--apply` | no RESULT line | 0, "done or PASS" | nothing was tested |

The run sheet has the dry run directly before each real step (`Guest-gate-run.md:76`
and `:80`), so the log holds the same PASS line for both. After the second or third
row a person leaves f3 and Rocky with the jail, the connection and the holder.
`test_a_dry_run_changes_nothing` checks only that nothing changed and the exit code.
Fix: without `--apply` the last line of `prepare`, `run` and `cleanup` is
`RESULT DRY RUN: nothing was changed or tested`, never with the word PASS, and with
its own exit code or a documented 0. `cleanup --apply` says PASS only if it saw that
jail and connection are gone, or says that this journal has nothing to undo.

**C3. tb5, `tools/lab/guestgate-rehearse.sh:236-245` with `nfs7-rehearse.sh:708`:
the rehearsal says `RESULT ALL STEPS PASS`, exit 0, although cases were skipped.**
*Reproduced* with its own step list and its own end: `SKIP G8-clean`,
`SKIP G8-killed`, `SKIP audit-control`, then `RESULT ALL STEPS PASS`. A SKIP is not
written to `steps.tsv`, so `summary.json` has `"result": "PASS"` and no trace of the
three. `G7-pods` also gets a plain PASS, without podman and SELinux. "The rehearsal
passed for this commit" is a precondition of the run (`Guest-gate-run.md:35`), and G8
`clean` and `killed` are the two cases that only the real run will show. Fix: record
each SKIP in `steps.tsv` and `summary.json`, and end with
`RESULT PASS WITH n SKIPPED: names`, with an exit code that is not that of a full pass.

## The extra question: what reads as PASS

| Case | Ends with | Reads as PASS |
|---|---|---|
| Dry run of `prepare`, `cleanup` | `RESULT PASS ...`, 0 | **yes** (C2) |
| Dry run of `run` | no result line, 0 | **by its exit code** (C2) |
| Cleanup that found no journal | `RESULT PASS cleanup`, 0 | **yes** (C2) |
| Skipped cases of the rehearsal | `RESULT ALL STEPS PASS`, 0 | **yes** (C3) |
| Dry run of the rehearsal | `RESULT DRY-RUN (nothing started, nothing mounted)`, 0 | no by its line; the exit code is 0 |
| `stop`, or TERM to the driver | `RESULT STOPPED`, 4 | no |
| Killed driver | no result line; the view ends with the driver's status, not 0; the attempt has no end and stays INCONCLUSIVE | no |
| Closed view (Ctrl-C, HUP) | "only this view ended", 130 | no |
| Gate refused because G1 has not passed | `REFUSED`, 2; with `all` the status of G1 | no |
| Gate not finished, or repeats used up | `RESULT Gn INCONCLUSIVE`, 4 | no |
| Evaluator without attempts | INCONCLUSIVE, 3 | no |
| `status` | the evaluator's verdicts, always 0 | not by its lines; do not use its exit code |

The killed driver, the closed view and the refusal are by reading and by the
author's tests.

## NON-BLOCKING

- **Stop for memory during a check.** `Guest-gate.md:174` says that the errors it causes
  are INCONCLUSIVE. For G4's `remove_ok` they are a final FAIL (`guestgate_eval.py:559`;
  *reproduced*: `check=phase-c`, `remove_ok` false, verdict FAIL). By reading the same
  holds for an I/O error that G9's `sqlite-check` returns as its integrity text
  (`:681`). It errs towards FAIL, never towards PASS, so it does not block, but it can
  end a gate for the wrong reason. Use `a.ran` there.
- **Memory stops and `RESULT Gn PASS`.** A daemon above 512 MiB in two attempts still
  passes after good repeats. That is documented and the evaluator lists it, but the
  driver's last line does not. Print the number of inconclusive attempts in it.
- **G4 `objects`** still cannot tell which limit was met; the document now says so and
  names task 2c5.
- **`plan.sha256`** is now checked against `plan.json`, but both are in the same
  directory. The report of b55 should quote the hash that the review saw.

## The other changes

- **G2** expects the creator's uid and always the parent's gid; that agrees with
  `docs/spec/Filesystem-service.md:183` and `:251`.
- **G4 journal** on 16 MiB: the range of 48 to 56 MiB, the bytes sent and the number of
  changing calls together exclude the other limits as far as I can see by reading. I did
  not measure the 52 MiB or the memory use.
- **Binary**: both binaries must carry the reviewed commit, and G1 runs first. By
  reading and by the author's tests.
- **Unmount by hand**: the sheet now has exact commands for all four mount points, and
  the known-hosts file that they name exists. Not run.

## Checks run

| Check | Result |
|---|---|
| Tests of evaluator, client and rehearsal | 120 tests OK |
| `test_guestgate_runner.py` | 56 tests OK, 1,227 s, with tcsh and Go here, so nothing was skipped |
| `go test -count=1 ./internal/nodemount ./tools/lab/guestgate-mount` | pass |
| `go vet` of the same packages; `bash -n` of `guestgate.sh`; `doc_index.py check` | clean |
| My probes: `tools/lab/zz_tb5_probe2.py`, `internal/nodemount/zz_tb5_probe2_test.go` (on this review branch only, do not merge) | results above |

## Not checked

- Nothing ran on f3 or Rocky. FreeBSD, podman, SELinux, a real `auditctl -m` and
  auditd are not tested; the audit records of B5 were written by hand.
- The rehearsal was not run; C3 uses its step list and its end with the steps replaced.
- shellcheck is not installed here.

Verdict: BLOCKED
