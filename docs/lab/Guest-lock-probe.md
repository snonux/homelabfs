# Same-mount guest advisory lock probe

> **History since 2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md).
> 9p, the custom kernel and zq3 are frozen. Start no new work from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.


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
| 0 | `passed` | every check passed, every close worked, every worker exited cleanly and no handled signal came before cleanup |
| 10 | `failed` | unchanged: a check, the setup or the cleanup failed in an expected way (a refusal, an `OSError` such as `EINTR`, a deadline, or a signal the probe handles) |
| 20 | `uncertain` | a probe or worker crash, a failed close, or a report that had to be cut down |
| 21 | - | the report could not be written; there is one short line on stderr if that can be written |

Before 9r4, an unexpected exception, a failed leaf-directory, lock-file or
worker close, and a report over 64 KiB could also exit 10. They now exit 20,
so "an exit 10 does not block T7" cannot apply to them. A failed close of an
inherited descriptor in a worker was ignored and could even pass. 20 and 21
cannot be mistaken for a pass, for exit 10 or for Python's 1, 2 and 120. They
also differ from the workers' 11 to 13, from 124 and up (`timeout`, shell)
and from ssh's 255.

Every full report has the same fields, even when setup fails:

- `exit_code` is the status the probe is about to return.
- `error` is the original failure. `errors` has them all, oldest first.
  `crashes` is empty unless the probe or a worker crashed.
- `close_errors` lists each failed close (descriptor, errno and text). Each
  close is tried once: Linux frees the number even when `close()` fails.
- `checks` passed, `check_unfinished` (or null) started but did not pass, and
  `checks_not_run` never started. Each check is in exactly one of the three,
  wherever a signal arrives.
- `uncertain_children` lists workers that were not reaped. One may still be
  using the mount.
- `unanswered_workers` lists reaped workers that cleanup's TERM ended before
  they were ready, or while a command had no reply. `entering-wait` is a reply.
- `transport_observed` is null if admission did not finish.

**Workers.** A worker sends each failed close to the parent. If it then fails
as expected, it also exits 13, so the failure still counts if the message is
lost. An expected failure alone exits 11, and a crash exits 12. Any other end
is a crash, except 0 and cleanup's own TERM. A message that is malformed or
cut off is a crash too. The parent reads a reaped worker's messages to the end.
If a worker cannot be constructed, the parent sends it EOF, but keeps its
messages until the worker is reaped. A worker always ends in `os._exit`, so it
can never write a second report. The parent registers each worker before the
fork, so a failure just after it cannot lose the PID.

**A worker ended by cleanup's TERM** may have hidden a close error or a crash.
Its messages and the parent's own record decide:

- It was ready and had answered every command: nothing is outstanding. Its
  closes after ready happen only inside commands, so none is unknown. It can
  be part of an ordinary exit 10.
- It was waiting for its lock: its last reply is `entering-wait`. Since review
  round 2 this counts as answered (Paul's decision): a blocked lock makes no
  close. So a signal, a deadline or missing kernel wait evidence during the
  blocking check is an ordinary exit 10, as before 9r4.
- It was not ready, or a command had no reply: its result is lost. The probe
  still exits 10, but the PID is in `unanswered_workers` and the checker
  returns 20. This includes a worker that hangs in any other command until a
  deadline.

A report over the bound, or one that cannot be built, is replaced by a smaller
one with a `report_problem`. It keeps the checks and the first errors, and
exits 20. The report has no final newline: its last byte is the closing brace,
so a report cut off anywhere is not valid JSON. The write is limited to 10 s;
after that the probe exits 21. The limit also works if the caller blocked
SIGALRM: only for this write, the probe discards any old alarm and unblocks it.

**Signals.** SIGALRM, SIGTERM and SIGINT end the run. The first one is
remembered, so the run cannot pass even if library code swallows its
exception. After that, a later signal raises again only if the first
exception is no longer being handled. So it cannot disturb how the first is
recorded, and the overall alarm still works after a swallowed signal. Signals
are deferred over the request's validation, because `os.path.realpath` ignores
`OSError`. From cleanup on, all three are ignored. An ignored SIGINT stays
ignored. Other signals keep their defaults and can end the probe without a
report.

**The checker's event rules (review round 2).** For exit 0 and 10, the
events must follow the probe's own order, written out as `STREAM` in
[`check-lock-report.py`](../../tools/lab/check-lock-report.py) from the code of
`Fixture`, `Child` and `wait_then_release`. Workers are named by their role
(contender and holder of each family), not by PID. A pass is the whole order:
every reply with the right worker, the conflict errno 11 or 13, the exact
GETLK result (a write lock on bytes 0-7 held by a PID that is no worker), one
inode per family, two different families, and each family's `/proc/locks`
waiter line for its contender and inode. An exit-10 report is a cut of that
order, plus at most one final reply that does not fit: a wrong reply or a
wrong value from the worker the probe was reading. Its first error must be
one the probe's code at the cut can raise, or a signal, and the passed checks
and the unfinished check must be those of the cut. A waiting worker that does
not fit, for example one with a later reply, no `entering-wait` or a crash
status, is rejected. So is a worker that the failed step was about to hear
from (a protocol error at a reply) but that cleanup's TERM stopped, or that
ended cleanly, without being in `unanswered_workers`, and a failed exit whose
worker shows no failure. Every worker that no exit reaped must show
cleanup's TERM. **The limit:** these rules catch a buggy, stale or damaged
report, not a deliberate forgery. A forger can always write a signal as the
first error, because a real signal can arrive before any send, and nothing
in the report can tell the two apart. Keep the evidence private and the
probe pinned. The checker reads only regular files, so a FIFO or a
device cannot block or flood it.

**Not guaranteed:**

- There is no report after SIGKILL or another fatal signal, or if Python cannot
  start or runs out of memory.
- A signal before its handler is installed keeps its default action, so there
  is usually no report. An exception in the probe's own startup, error
  recording or report code can also leave none, as can SIGALRM from outside
  while the report is written (a second one can give exit 1 instead of 21).
  All of these are uncertain.
- There is none while a system call, including a close, is stuck in the kernel.
  The report has to wait for the last close so that it can include its error.
- The probe cannot see closes the kernel makes when a process exits, or errors
  after a successful write (ssh or the disk behind it).
- If cleanup's TERM ends a worker after its last final reply, a crash in the few
  steps before its next wait is lost. Those steps make no close, and nothing
  else shows them, so this run can be an ordinary exit 10. It cannot pass.
  The same holds if something else sends that worker TERM just before cleanup
  does: the wait status cannot tell the two signals apart.
- A worker that is not reaped may still do anything. It also keeps the probe's
  stdout open, so `ssh` can stay open after the probe has exited, until that
  worker ends.

## Run-sheet lines (9r4)

The next run sheet must use these lines, one for T6 and one for T8. Fill in
`RUN_ID`; `session.sh` sets `E` (evidence), `S` (tools snapshot) and `rocky`.
Give the T6 line a tool timeout of exactly 460 s, never more (045: the
probe's 400 s maximum plus 60 s, equal to the guard's T6/T6late charge,
so a hung T6 line cannot take T9's GO); the T8 line, whose request keeps
the 240 s budget, at least 300 s. The sheet's wrapper puts the
line inside `bash -c '...'`, so it must not contain a single quote.

```bash
# ==== BEGIN T6 lock probe (run the line on its own) ====
if n="$E/t6-lock" && mkdir "$n.claim" && (set -C; for x in json status verdict check; do if [ -e "$n.$x" ] || ! : > "$n.$x"; then exit 1; fi; done); then st=0; rocky "/usr/bin/python3.9 -I -B /root/hfs-zq3-RUN_ID-tools/guest-lock-probe.py" < "$E/lock-m0.json" >| "$n.json" || st=$?; if echo "$st" >| "$n.status" && { rc=0; python3 -I -B "$S/tools/lab/check-lock-report.py" "$n.json" "$n.status" >| "$n.verdict" || rc=$?; echo "rc=$rc" >| "$n.check"; } && [ -f "$n.verdict" ] && [ ! -L "$n.verdict" ] && v=$(head -c 16384 "$n.verdict") && case $rc in 0) [[ $v == "{"*"\"verdict\": \"pass\"}" ]];; 10) [[ $v == "{"*"\"verdict\": \"fail\"}" ]];; *) true;; esac; then printf "%s\nrc=%s\n" "$v" "$rc"; else echo "T6 UNCERTAIN: its results were not saved or do not agree; never run it again"; fi; else echo "T6 NOT STARTED, no verdict: could not claim its files; never run it again"; fi
# ==== END T6 lock probe ====
```

Each line claims its files, runs the probe, saves the probe's status and
report, and runs
[`check-lock-report.py`](../../tools/lab/check-lock-report.py), which is
read-only. **Only the line that ran the probe can run the checker**, and only
on the files that same line created.

- **Claim:** `mkdir` of the `.claim` directory is the single, atomic step that
  lets a line start. The four output files (`.json`, `.status`, `.verdict` and
  `.check`) must not exist, even as links, and are then created without
  overwriting anything. If any of this fails, nothing runs. A refused start
  can leave its own new, empty files and claim, and these refuse later starts
  too.
- **Results:** `rocky` is ssh, which returns the probe's status, or 255 if ssh
  fails or a signal kills the probe. No `tee` is involved, so no other status
  can replace it. The report must be exactly the probe's output: the checker
  rejects any extra byte, and ssh and the redirection add none.
- **Display:** the line prints at most 16 KiB of the saved verdict, and only
  from a regular file that is not a link. It prints `rc=0` or `rc=10` only
  with the checker's own complete verdict line that says `pass` or `fail`.
  An empty, cut-off or disagreeing verdict prints `UNCERTAIN` instead.
- **Private evidence:** keep the evidence directory private. If someone
  replaces `.verdict` with a FIFO after the claim, the checker's write to it
  waits until the tool timeout. The line then prints nothing, so the step
  stays uncertain, but it costs that time.
- **Interrupted:** the line's own shell runs every step. If that shell dies,
  the status, verdict and check files stay empty, even if ssh lives on and
  finishes the report. If only a shell outside it dies, it can still finish
  and save a verdict. That verdict does not count, because nobody saw the line
  print it. The claim stays in both cases, so no rerun can overlap it.

Put everything the line prints in the run log. **T6's verdict is the `rc=` that
the first run printed, and `t6-lock.check` must hold exactly that line.** If
the run log has none, or they differ, T6 is uncertain.

| Printed | T6 | Next |
|---|---|---|
| `rc=0` | pass | T7 |
| `rc=10` | fail: an exact, valid exit-10 report; record its `error` | the existing rule: it does not block T7 |
| `rc=20` | **uncertain:** a probe crash, a close error, a cut-down report, or an exit 10 with a worker that was not reaped or did not answer a command | stop, see below |
| `rc=21` | **uncertain:** the report or status is missing, empty, cut off, invalid or contradictory, or its events are not a run the probe can make | stop, see below |
| another `rc` | **uncertain:** the checker itself failed | stop, see below |
| `T6 UNCERTAIN` | **uncertain:** the probe may have run, but its results were not saved, or the saved verdict does not agree with `rc` | stop, see below |
| `T6 NOT STARTED` | **not a verdict.** The first run's valid verdict, if there is one, still counts. Otherwise T6 is uncertain | if uncertain, stop, see below |
| nothing, or the line was interrupted | **uncertain** | stop, see below |

`rc=10` covers deadlines and handled signals only if the report is exact and
valid, every worker that started was reaped, there was no crash or close
error, and no result was lost. A worker that cleanup's TERM ended while it
waited for its lock has answered (Paul's decision in review round 2), so a run
that ends that way, after a deadline, a handled signal or missing kernel wait
evidence, is an ordinary `rc=10`, and T7 can run, as before 9r4.

Files from an earlier or interrupted run are never a result. **Never run T6
again, for any of these results**, and never delete or rename its files to get
a new start. Do not run the checker by hand to get a verdict.

**Uncertain is not a failed result.** Do not start T7, T9, T10, T11 or T8:
record them as unrun. Use the sheet's existing generic failure rule (collect
evidence, force nothing), then its existing Phase 11 cleanup, on the branch
that matches the runtime's state. There is no extra recovery step.

**These are checks for the operator. They do not stop a later command from
being run.** Task lq4 covers enforcing that.

T8 uses the same probe to prove a refusal, with the same rules and its own
files:

```bash
# ==== BEGIN T8 lock refusal (run the line on its own) ====
if n="$E/t8-lock-refusal" && mkdir "$n.claim" && (set -C; for x in json status verdict check; do if [ -e "$n.$x" ] || ! : > "$n.$x"; then exit 1; fi; done); then st=0; rocky "/usr/bin/python3.9 -I -B /root/hfs-zq3-RUN_ID-tools/guest-lock-probe.py" < "$E/lock-m1-t8.json" >| "$n.json" || st=$?; if echo "$st" >| "$n.status" && { rc=0; python3 -I -B "$S/tools/lab/check-lock-report.py" "$n.json" "$n.status" >| "$n.verdict" || rc=$?; echo "rc=$rc" >| "$n.check"; } && [ -f "$n.verdict" ] && [ ! -L "$n.verdict" ] && v=$(head -c 16384 "$n.verdict") && case $rc in 0) [[ $v == "{"*"\"verdict\": \"pass\"}" ]];; 10) [[ $v == "{"*"\"verdict\": \"fail\"}" ]];; *) true;; esac; then printf "%s\nrc=%s\n" "$v" "$rc"; else echo "T8 probe UNCERTAIN: its results were not saved or do not agree; never run it again"; fi; else echo "T8 probe NOT STARTED, no verdict: could not claim its files; never run it again"; fi
# ==== END T8 lock refusal ====
```

Run it only if T8's unmount printed `rc=0`, as before. For this part of T8,
the first run must print `rc=10`, and the saved verdict must have the exact
`error` `Refused: exact mountpoint, 9p source and mount ID required` and all
ten checks in `checks_not_run`. `t8-lock-refusal.check` must hold that `rc=10`.
Any other result makes T8 uncertain, with the same stop and no-rerun rules, and
a refused start keeps the first run's verdict in the same way. T8's other
conditions do not change: m1 was mounted before, the unmount succeeded, and the
directory is empty.

## Cases and bounds

The fixture uses two empty files (zero logical payload), four total forked children,
at most two concurrent children and at most twelve owned descriptors (including
transient socket pairs and duplicate descriptors). Each child closes inherited data descriptors
before independently opening its case file. Child commands and replies have fixed
small bounds; the report and `/proc/locks` reads are bounded. The standalone
entry reserves two seconds from its 400-second ceiling for cleanup (a 398 s
entry timer; 045 raised both from 240/238 s, at least 2x zq3-r36's 188 s T6
line); the requested overall budget is 5–400 seconds including stdin,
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
and [`test_guest_lock_probe_faults.py`](../../tools/lab/test_guest_lock_probe_faults.py)
run the real script in subprocesses, with faults injected by two test-only
wrappers in `testdata/`.
[`test_check_lock_report.py`](../../tools/lab/test_check_lock_report.py) checks
the checker against real reports and changed copies of them.
[`test_guest_lock_probe_sheet.py`](../../tools/lab/test_guest_lock_probe_sheet.py)
runs the run-sheet lines above exactly as written, inside the zq3-r28 wrapper;
only the paths change, and `rocky` is a local stub. Run
`-p 'test_guest_lock_probe*.py'` and `-p test_check_lock_report.py`, each with
a limit of 300 s.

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
