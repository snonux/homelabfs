# Same-mount guest advisory lock probe

[`guest-lock-probe.py`](../../tools/lab/guest-lock-probe.py) implements the bounded
component for task `4z3`. It tests cooperating processes in one guest using one
retained 9p mount and the same kernel inode domain, as accepted in
[Platform interfaces](../Platform-interfaces.md#accepted-9p-lock-scope-2026-10-30).
It does not test independent mounts, other guests, direct host access, native
FUSE locks, or distributed filesystem locks. It imports no PoC or Stage 2 runner.

A passing result establishes advisory lock behavior only. Exact 9p mount/source
observation cannot identify the daemon, volume, generation, session, or exclusive
publication. `publication_identity_verified` and `security_admission_verified`
remain false, and `parent_guard_oracle_required` remains true, on success too.
The future `zq3` parent driver must provide an independent live-publication guard
and oracle, identity/security admission, old-consumer fencing, metadata and sync
gates. The [retained authorization](Retained-9p-authorization.md) decision (`3z3`)
remains pending; this fixture changes no guest trust policy or export permission.
See also [preparation](Real-daemon-9p-preparation.md),
[sync boundaries](Retained-9p-sync.md), [deployment tests](../Deployment-tests.md)
and [adapter lifetimes](../spec/FUSE-adapter.md).

## Entry and evidence

The production CLI accepts no options, including no local-filesystem override.
It reads one UTF-8 JSON object on standard input, limited to 8192 bytes:

```json
{
  "protocol": "hfs-guest-lock-v1",
  "run_id": "APPROVED_UNIQUE_RUN_ID",
  "mountpoint": "/mnt/EXACT_EXISTING_9P_MOUNT",
  "tag": "EXACT_EXISTING_9P_SOURCE_TAG",
  "mount_id": 123,
  "budgets": {"overall_seconds": 30, "case_seconds": 3}
}
```

This is a schema example, not an executable plan or approval. A future parent
must obtain fresh approval under [test automation](../Test-automation.md) and
[lab operations](../Lab-operations.md) before invoking it inside Rocky. The probe
does not mount, unmount, SSH, install packages, manage VMs, or select targets.
No live 9p or HomelabFS pass is established by implementing this component.

Initial support is Linux x86_64 (the Rocky profile). Native `struct flock` size
and offsets are checked explicitly before F_GETLK. Other ABIs fail closed.
Entry requires a canonical absolute path with no symlink, an exact `/proc/self/mountinfo`
9p mountpoint/source/mount ID match, matching retained-root-fd `mnt_id`, a repeated
mountinfo check, and matching retained/path inode identity before creating data.
No parent directory is created. A fresh `hfs-lock-RUN_ID` leaf is created exclusively
using that directory descriptor; all data opens are relative and reject symlinks.
Existing leaves or files are never adopted, deleted, or truncated. Both success
and failure preserve the small run leaf for inspection and later approved cleanup.

The single stdout JSON report (at most 64 KiB) and exit status are terminal evidence:
zero requires every case and clean child reaping. A failed/incomplete protocol,
unexpected errno, unsupported kernel observation, nonzero child status, deadline,
or cleanup uncertainty can never pass; [the next section](#report-and-exit-status-9r4)
says which exit status each gets. Events include child PID, independently
opened device/inode identity, GETLK type/range/PID, errno, kernel wait evidence,
acquisition after release, and per-child cleanup status. `scope` distinguishes
`same-guest-same-9p-mount` from imported `local-selftest`; the latter never claims
9p transport observation.

## Report and exit status (9r4)

In zq3-r28 (R28-2), closing the root failed with `EACCES` before the report was
printed. The probe crashed and every lock result was lost. Now each failed
close is recorded, and the report is written after the last close.

| Exit | `outcome` | Meaning |
|---|---|---|
| 0 | `passed` | every check passed, every close worked and every worker exited cleanly |
| 10 | `failed` | unchanged: a check, the setup or the cleanup failed in an expected way (a refusal, an `OSError` such as `EINTR`, a deadline, or a signal the probe handles) |
| 20 | `uncertain` | a probe or worker crash, a failed close, or a report that had to be cut down |
| 21 | - | the report could not be written; there is one short line on stderr if that can be written |

Before 9r4, an unexpected exception, a failed leaf-directory, lock-file or
worker close, and a report over 64 KiB could also exit 10. They now exit 20,
so "an exit 10 does not block T7" cannot apply to them. A failed close of an
inherited descriptor in a worker was ignored and could even pass. 20 and 21
cannot be mistaken for a pass, for exit 10 or for Python's 1, 2 and 120. They
also differ from the workers' 11 and 12, from 124 and up (`timeout`, shell)
and from ssh's 255.

Every full report has the same fields, even when setup fails:

- `exit_code` is the status the probe is about to return.
- `error` is the original failure. `errors` has them all, oldest first.
  `crashes` is empty unless the probe or a worker crashed.
- `close_errors` lists each failed close (descriptor, errno and text). Each
  close is tried once: Linux frees the number even when `close()` fails.
- `checks` passed, `check_unfinished` (or null) started but did not pass, and
  `checks_not_run` never started. Each check is in exactly one of the three.
- `transport_observed` is null if admission did not finish.

A report over the bound, or one that cannot be built, is replaced by a smaller
one with a `report_problem`. It keeps the checks and the first errors, and
exits 20. The report has no final newline: its last byte is the closing brace,
so a report cut off anywhere is not valid JSON. The write is limited to 10 s;
after that the probe exits 21.

The first SIGALRM, SIGTERM or SIGINT ends the run. Later ones cannot interrupt
recording it, because that would lose the report. From cleanup on, TERM and
INT are ignored. An ignored SIGINT stays ignored. Other signals keep their
defaults and can end the probe without a report.

**Not guaranteed:**

- There is no report after SIGKILL or another fatal signal, or if Python cannot
  start or runs out of memory.
- There is none while a system call, including a close, is stuck in the kernel.
  The report has to wait for the last close so that it can include its error.
- The probe cannot see closes the kernel makes when a process exits, or errors
  after a successful write (ssh, `tee`, or the disk behind them).
- A worker's message is lost if the worker is killed, or if the parent has
  already closed its socket. A worker that crashed still shows in its exit
  status, but one that was still running when the cleanup ended is only listed
  in `uncertain_children`.

## Run-sheet lines (9r4)

The next run sheet must use these lines. Fill in `RUN_ID`; `session.sh` sets
`E` (evidence), `S` (tools snapshot) and `rocky`. Each line runs in its own
bash shell, so they pass results only through files. The probe line needs a
tool timeout of at least 300 s.

```bash
# ==== BEGIN T6 lock probe (run each line on its own) ====
(set -C; if : > "$E/t6-lock.status" && : > "$E/t6-lock.json"; then rocky '/usr/bin/python3.9 -I -B /root/hfs-zq3-RUN_ID-tools/guest-lock-probe.py' < "$E/lock-m0.json" | tee "$E/t6-lock.json"; echo "${PIPESTATUS[0]}" >| "$E/t6-lock.status"; else echo 'T6 not started: its files exist; never run it again'; fi)
python3 -I -B "$S/tools/lab/check-lock-report.py" "$E/t6-lock.json" "$E/t6-lock.status" | tee "$E/t6-lock.verdict"; echo "rc=${PIPESTATUS[0]}" | tee "$E/t6-lock.check"
# ==== END T6 lock probe ====
```

- **The first line saves the probe's status, not `tee`'s.** `rocky` is ssh,
  which returns the probe's status, or 255 if ssh itself fails or a signal
  kills the probe. The line claims both files before it starts the probe. A
  second run starts nothing and changes neither file, so a later exit 10 (the
  leaf already exists) cannot replace an uncertain result. A line that was
  killed leaves an empty status, which is invalid.
- **The second line checks them** with
  [`check-lock-report.py`](../../tools/lab/check-lock-report.py), which is
  read-only. It wants the whole status, one complete JSON object with exactly
  the expected fields, the same status in both files, and checks that add up.

Read the **second** line's `rc`. The first line's own status means nothing.

| `rc` | T6 | Next |
|---|---|---|
| 0 | pass | T7 |
| 10 | fail: an exact, valid exit-10 report; record its `error` | the existing rule: it does not block T7 |
| 20 | **uncertain:** a probe crash, a close error, a cut-down report, or an exit 10 with a worker not reaped | stop, see below |
| 21 | **uncertain:** the report or status is missing, empty, cut off or invalid, or they disagree | stop, see below |
| anything else, or none | **uncertain:** the check itself did not finish | stop, see below |

**Uncertain is not a failed result.** Do not run T6 again, and do not start
T7, T9, T10, T11 or T8: record them as unrun. Use the sheet's existing
generic failure rule (collect evidence, force nothing), then its existing
Phase 11 cleanup, on the branch that matches the runtime's state. There is no
extra recovery step.

**These are checks for the operator. They do not stop a later command from
being run.** Task lq4 covers enforcing that.

T8 uses the same probe to prove a refusal, so save and check it the same way:

```bash
# ==== BEGIN T8 lock refusal (run each line on its own) ====
(set -C; if : > "$E/t8-lock-refusal.status" && : > "$E/t8-lock-refusal.json"; then rocky '/usr/bin/python3.9 -I -B /root/hfs-zq3-RUN_ID-tools/guest-lock-probe.py' < "$E/lock-m1-t8.json" | tee "$E/t8-lock-refusal.json"; echo "${PIPESTATUS[0]}" >| "$E/t8-lock-refusal.status"; else echo 'T8 probe not started: its files exist; never run it again'; fi)
python3 -I -B "$S/tools/lab/check-lock-report.py" "$E/t8-lock-refusal.json" "$E/t8-lock-refusal.status" | tee "$E/t8-lock-refusal.verdict"; echo "rc=${PIPESTATUS[0]}" | tee "$E/t8-lock-refusal.check"
# ==== END T8 lock refusal ====
```

Run the first line only if T8's unmount printed `rc=0`, as before. For this
part of T8, `rc=10` is needed, plus the exact `error` `Refused: exact
mountpoint, 9p source and mount ID required` and all ten checks in
`checks_not_run`. An `rc` of 20, 21, anything else or none makes T8
uncertain, with the same stop rule. T8's other conditions do not change.

## Cases and bounds

The fixture uses two empty files (zero logical payload), four total forked children,
at most two concurrent children and at most twelve owned descriptors (including
transient socket pairs and duplicate descriptors). Each child closes inherited data descriptors
before independently opening its case file. Child commands and replies have fixed
small bounds; the report and `/proc/locks` reads are bounded. The standalone
entry reserves two seconds from its 240-second ceiling for cleanup (a 238 s
entry timer); the requested overall budget is 5–240 seconds including stdin,
admission and cleanup. A budget-aware work alarm leaves that reservation before
bounded cleanup starts. Each case/handshake deadline is 1–150 seconds (be4: on
an hfs mount one syscall can wait about 90-120 s, so the alarms only catch
hangs; the ceilings were 60 and 5 s before zq3-r14); cleanup shares at most 1.5 seconds for normal TERM and nonblocking reaping.
SIGALRM, SIGTERM and SIGINT are masked only across fork/PID registration,
waitpid/reap bookkeeping and the parent's root, leaf and lock-file opens with
the store of each new descriptor (y84: an hfs open waits uninterruptibly, so an
alarm raised as it returned used to leak the fd until exit, zq3-r10 R10-1);
child handlers are reset and the prior mask restored
before work, with SIGTERM unblocked for supervised cleanup. There is no SIGKILL, forced
unmount, or VM lifecycle action. Kernel operations stuck
in uninterruptible I/O cannot be guaranteed to terminate by a userspace deadline;
a parent must retain uncertainty and resources if its own external deadline fires.

The POSIX cases prove overlapping nonblocking conflict, disjoint-range success,
GETLK conflicting write type/byte range/holder PID, blocking wait and wakeup,
close-any-fd process-lock release, and holder process-exit cleanup. The flock cases
prove shared/shared success and exclusive conflict, nonblocking conflict, blocking
wait and wakeup, duplicate-description retention across the original descriptor
close, retention across an unrelated open/close, final-description-close release,
and a separately reacquired lock's process-exit cleanup.

Blocking checks first receive a child intent handshake, then require a matching
owned PID/device/inode/write range waiter in `/proc/locks` before releasing the
holder. An intent event or elapsed delay alone cannot pass. The observed lock
representation is recorded: flock may appear as FLOCK locally or POSIX in Linux's
9p dotl conversion; either must match the whole-file range. POSIX requires its
exact eight-byte range. Missing or inaccessible kernel wait evidence fails closed.
Only acquisition following the release completes the blocking check.

## Local verification

[`test_guest_lock_probe.py`](../../tools/lab/test_guest_lock_probe.py) imports the
core against temporary local directories without a CLI bypass. With separately
authorized local verification, the focused command from the repository root is:

```sh
timeout 45s python3 -B -m unittest discover -s tools/lab -p test_guest_lock_probe.py -v
```

[`test_guest_lock_probe_report.py`](../../tools/lab/test_guest_lock_probe_report.py)
runs the real script in subprocesses, with faults injected by the test-only
`testdata/lock_probe_faults.py`. It also runs the run-sheet lines above exactly
as written, except that `rocky` is a local stub. Run both files with
`-p 'test_guest_lock_probe*.py'` and a limit of 300 s.

The first file's tests use actual OS locks and processes, plus negative controls for no-op
locking, falsely unlocked GETLK, malformed/incomplete child protocol, nonzero exit,
timeout, missing kernel wait evidence, cleanup failure, actual deferred signals
after fork and successful waitpid, exact mount/source/ID
mismatch, invalid or missing paths, symlinks and preexisting run leaves. Negative
controls must fail while reaping their children and preserving run resources.
The suite runs sequentially, uses temporary directories, and does no remote I/O.
It first selects a temporary filesystem where a real held lock appears in
`/proc/locks` with exactly the device and inode `fstat` reports (`$TMPDIR`,
then `/dev/shm`, then `/tmp`); btrfs reports a per-subvolume device in `fstat`
and fails this check, so tmpfs is used there. If no candidate qualifies, every
test errors instead of skipping.
Its results verify the local fixture and failure detection, not live 9p behavior,
publication, security, sync, replication, or production admission.
