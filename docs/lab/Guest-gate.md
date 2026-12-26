# NFS guest gate G1-G10: rules, limits and evidence

> **What:** the exact pass, fail and inconclusive rules of the guest gate
> (task b55, prepared by tb5), the workload, count and limits of each gate and
> the evidence file that proves it. [Run r9](results/20261223-guest-gate-r9/README.md) passed. **When:** before reviewing,
> running or judging a gate run; how to run it is in the run sheet.
> **Sections:** verdicts, attempts and repeats, rules per gate, evidence of
> every attempt, limits, placeholders, decisions, not covered.

The gates are defined in [NFS guest path](../NFS-guest-path.md#guest-gate-replaces-zq3).
`tools/lab/guestgate_eval.py` applies the rules below to saved evidence. It is
separate from the runner, reads only the evidence directory and can be run
again at any time:

    python3 tools/lab/guestgate_eval.py evaluate EVIDENCE [--gate G8] [--json]

## Verdicts

| Verdict | Meaning |
|---|---|
| FAIL | The evidence shows that a rule was broken. One failed attempt fails the gate. A later pass does not change it. |
| INCONCLUSIVE | Nothing was shown to be broken, but a value needed for a pass is missing, unread, damaged, impossible, or was not measured. |
| PASS | Every needed value was read, is possible, and is good. |

- Damage never hides a violation: an attempt that shows both is a FAIL.
- An error that the server gave a workload is a FAIL, also if the attempt then ended before
  its checks. The expected ones are ENOSPC at the end of `fill`, and EIO or ESTALE in G10
  after the authority was ended. Errors after a stop for memory or a lost answer to the
  planned action are no finding.
- The same holds for an error that no workload could report: a `FAIL` line of the tools in
  `server.txt` or `mount.txt` (the daemon does not start, the server refuses a mount), a
  mount that nodemount could not make (`nm.txt`), podman's I/O error for the volume
  (`pods.out`), and SIGBUS. No answer is a gap: the driver then writes `NO ANSWER rc=N` into
  the file (124 and 137 are the time limit, 255 is ssh).
- SIGBUS (exit status 135) is how a mapped file gets the server's error. Two kinds of workload
  map a file of the mount: `mmap` (G5), and SQLite, whose WAL index `wal.db-shm` is mapped
  (all three workloads of G9). The others only use a private buffer for O_DIRECT.
- An error of the guest itself is a gap, not the server's: podman did not start a pod
  ("nothing from b", and b has no line of its own), or the guest's `/var/tmp` is full
  (`local` in the result of `sqlite-check`, nodemount's records).
- If the driver does not reach f3 for 120 s, f3's dead-man ends the volume and the workload
  gets EIO. That stays a FAIL, and its text names the dead-man and the time.
- Impossible values (negative, not a number, a wrong type, two values for one key,
  counts that contradict each other) are treated as unread.
- An inconclusive attempt stays in the evidence, is listed in the report, and is
  repeated at most the stated number of times for its case. When these repeats
  are used up the gate is INCONCLUSIVE, also if later attempts pass.
- Attempts are numbered from 01 without a hole. A missing number is
  INCONCLUSIVE: nobody can drop an attempt quietly.
- The driver writes "intent attempt" into `journal` before it makes the directory,
  and "result attempt" at its end. Journal and directories must match one to one and
  in order, and an attempt that passed must have ended once with status 0. If
  not, the case is INCONCLUSIVE; a FAIL stays a FAIL.
- A clean stop is judged wherever one is made: `restart.txt` (G4, G8 open and clean, G9
  between and during), `dead.txt` (G10, the daemon whose authority had ended) and
  `stop.txt`, the driver's last stop of every attempt. `exit status N` with N other than 0,
  or a daemon that does not end within 15 s of SIGTERM, is a FAIL. No such line, or
  `exit status unknown`, is INCONCLUSIVE; so is a slow end after a stop for memory.
- A daemon that ended by itself, at any time and with any status (0 and an unknown one
  too), is a FAIL. Every stop looks for it first and prints `ENDED BY ITSELF life=N status=S
  ready=yes|no`, S from its `server.exit`. INCONCLUSIVE only if that lifetime was never ready,
  if a start or the planned action got no answer, or after a stop for memory.
- `plan.json` must have the hash in `plan.sha256`, which the review looked at.
  If not, nothing is judged.
- A gate passes when every one of its cases passes. G1 to G10 are recorded
  separately. After a FAIL the gate is not repeated in the same run; a fix or a
  new look needs a new run name.

## Attempts, repeats and rules per gate

"Runs" is the number of passing attempts that a case needs, "Rep." the number of
inconclusive attempts that may be repeated. `W` is an existing workload of
`nfs7-client.py`, `N` a new one of `guestgate-client.py`. Every attempt has its own
new volume; `clean` and `killed` of G8 keep one volume for all their attempts.

| Case | Runs | Rep. | What is done | FAIL if | Evidence |
|---|---|---|---|---|---|
| G1 mount | 3 | 2 | mount, `W basic` (256 KiB, fsync, O_DIRECT read, statfs), umount | data differs, statfs is not 64 MiB, a umount fails, the kernel package is not Rocky's, a loaded module is not from it, or kernel taint shows a forced, foreign or unsigned module | `basic.out`, `facts-after.json`, `umount.txt` |
| G2 ids | 2 | 2 | `N ids`: 12 permission answers for two users with supplementary groups, and uid, gid and mode of 5 objects: one changed by chown, four new ones | an answer is wrong, or a new object has not its creator's uid and its parent's gid, with or without setgid there ([Filesystem-service](../spec/Filesystem-service.md)); a new directory in a setgid one must have setgid | `ids.out` |
| G3 kill | 5 | 2 | `N acks`: 150 records of 4 KiB, in turn O_SYNC and write plus fsync; `kill -9` of the daemon while it writes; restart; `N acks-check` with O_DIRECT from a new mount | an acknowledged record is lost or changed, or the open files do not go on | `acks.out`, `kill.txt`, `check.out` |
| G4 names | 2 | 2 | `N names`: 1,500 files, rename 750, link 100, unlink 300; the listing is compared after each step, and from a new mount | a name is missing (a short listing is a failure, not a retry), too many or twice; a link or a renamed file has other content | `names.out`, `fresh.out` |
| G4 objects | 1 | 2 | `N fill`: empty files until ENOSPC, one remove in the full volume, clean restart with the same settings, `N fill-check` with one more remove | `fill` ends with another error than ENOSPC, the volume stops outside its window (below), refuses a remove before or after the restart, or does not open again within 100 s; an acknowledged file is missing, or the removed one is back | `server.txt`, `fill.out`, `fill.mountstats`, `restart.txt`, `check.out` |
| G4 payload | 1 | 2 | the same with 1 MiB files, each fsynced | the same, or data differs | the same |
| G4 journal | 1 | 2 | the same, 1 MiB overwritten up to 80 times on a volume of 16 MiB, which has a journal of 64 MiB (below) | the same | the same |
| G5 mmap | 3 | 2 | `W mmap`: 4 MiB, one byte per page, `msync(MS_SYNC)`, 8 rounds, read back through a second mount | a round is longer than `MSYNC_LIMIT_MS`, data differs, the workload dies of SIGBUS (exit status 135: a page was not read or written), or the guest logs "server not responding" | `mmap.out`, `kernel.log` |
| G6 locks | 3 | 2 | `W locks`: flock and fcntl between two processes | the second process gets a held lock | `locks.out` |
| G7 pods | 2 | 2 | two podman pods, one container each, on one mount: 20 rounds, each writes its file and waits for the other's | a round fails, podman gets an I/O error from the mount, or the audit log has an SELinux denial | `pods.out`, `pods.mountstats`, `avc.txt` |
| G8 open | 3 | 2 | `N acks` with open files over a clean restart | a write fails, the daemon does not stop cleanly, or acknowledged data is lost | `acks.out`, `restart.txt`, `check.out` |
| G8 clean | 20 | 4 | write, clean restart, umount by `internal/nodemount` | the first umount does not work, the root's inode cannot be read, or data is lost | `root-id.out`, `record.json`, `restart.txt`, `check.out` |
| G8 killed | 20 | 4 | write, `kill -9`, restart, umount by `internal/nodemount` | the umount ends after more than 15 s or gives up, the root's inode cannot be read, or data is lost | `root-id.out`, `record.json`, `kill.txt`, `check.out` |
| G9 between | 2 | 2 | `W sqlite`, paced by `N` (WAL, FULL, 50 transactions, 500 rows), clean restart, `N sqlite-check` on the old and on a new mount: integrity of the server's bytes (O_DIRECT) and in place | integrity is not `ok`, not 500 rows, a workload dies of SIGBUS, or "server not responding" | `sqlite.out`, `check.out`, `fresh.out`, `kernel.log` |
| G9 during | 2 | 2 | the same, the restart comes after 15 operations | the same, or a transaction fails | the same |
| G9 killed | 2 | 2 | the same with `kill -9` after 15 operations | the same | the same, `kill.txt` |
| G10 revoked | 2 | 2 | `N acks` until its error; authority ended with SIGUSR1; five probes of the dead mount, three times each | a probe works, a probe's file is in the volume, a write that began after the authority was gone was acknowledged, the writer's first error came before that, the writer or a probe ended with another error than EIO or ESTALE, or the directory below the mount point changed | `acks.out`, `below.txt`, `check.out` |
| G10 stopped | 2 | 2 | the same, the daemon is stopped and nothing answers until refuse-all takes the port | the same | the same |

What is INCONCLUSIVE in each gate, besides the general rule:

- G1: the package owner, the taint or the module list was not read.
- G3, G8 killed, G9 killed: `kill.txt` does not show exactly one daemon of this
  run that ended by SIGKILL (status 137), or not one complete ready line after it.
- G3, G8 open, G9 during and killed: the planned action did not have acknowledged
  operations on both sides, see "The planned action".
- Any planned action whose answer was lost (`acted: lost`, a time limit or ssh): nobody
  knows whether the new lifetime was started. What the watchdog did after that, and the
  errors of that workload, are no finding, nor is a daemon that ended by itself. A start that
  the tool itself reports as failed is one: FAIL.
- Every gate: `server.txt` has not one ready lifetime (G10: two), or `mount.txt` no finished mount.
- G4 windows: the client's calls (`fill.mountstats`) or the volume's size (the first ready
  line, in `server.txt`) are not those that the window is computed from: not one CREATE and
  one SETATTR for each empty file, writes smaller than 64 KiB, fewer bytes sent than
  acknowledged. Then ENOSPC too early, too late or never shows nothing.
- G7: a pod was not started, or not confined as `container_t` with its own categories; no
  WRITE reached the server (both pods share one client cache); the audit log was not read, or
  its positive control is missing (below).
- G8 umounts, see the next section.
- G10: the writer ended with ESTALE or without an error (ESTALE is allowed for a probe),
  the directory below was not read twice, or no write was acknowledged before the
  authority was ended.

### The planned action

A kill or restart shows something only if it hits a running workload. The driver
reads Rocky's clock directly before and after the action (`planned.from` and `to` in
`attempt.json`). The workload prints, by the same clock, `AT I BEGIN END` for every
acknowledged record or transaction. At least one must have ended at or before `from`, and
at least one must have begun at or after `to`. One that waits over the action counts for
neither. An unread clock, a missing time or one that goes backwards is INCONCLUSIVE.

For G10 the report has the time of the last acknowledged write and of the first
error (`error_at`) beside the two times of the action, so the time between the loss of
authority and the first EIO can be read.

### G7: the positive control

"No denial" counts only if the same search can find something. The driver has
`auditctl -m` write one record with a name of this attempt before the pods and one after
them. `ausearch --input-logs`, with nothing on stdin, must find both
(`AVC count=0 rc=0 control=2` in `avc.txt`). Nothing writes to the log file itself.

### G4 journal: a smaller journal

The daemon keeps every journal frame in memory, because nothing trims the journal
yet. The rehearsal measured about 4.4 bytes of RSS for each journal byte: 130 MiB
took 579 MiB, above the limit of 512 MiB, which stays. The journal is always four
times `nfs_logical_bytes`, so this one case gets a volume of 16 MiB (`init-small`
in `guestgate-f3.sh`; `nfs7-serve.sh`'s own `volume-init` with another `LOGICAL`).
Its 64 MiB of journal were full after 52 MiB off the lab, with 246 MiB of RSS.

It does not show that the 256 MiB journal of the 64 MiB volume can be filled, or
that such a volume opens again. With today's daemon it cannot be filled within the
memory limit.

### G4: where a full volume stops

ENOSPC does not say which limit was met. So the evaluator computes from the volume's limits
(`internal/nfsbudget`; what grows a volume may use 7/8 of each) and from the calls of the
workload where it must come. Earlier or later is a FAIL: the volume lost room, or took more
than it can hold. A volume that never refuses is too late.

| Case | Limit that ends it | Computed | Window |
|---|---|---|---|
| objects | 16,384 operations, of which 14,336; Trim is off, so none comes back | an empty file made with `O_EXCL` takes 4: the create, which brings the verifier of the exclusive CREATE, the client's SETATTR, the pin of its handle and the release of that pin. 14,336 / 4 = 3,584 | 3,549 to 3,619 (1 % for operations that are not a file's) |
| payload | 64 MiB of logical bytes | 64 files of 1 MiB. They use about 1,300 operations and 64 of 256 MiB of journal | 63 or 64 |
| journal | 64 segments of 1 MiB, of which 56 | 15 writes of 64 KiB fit in a segment beside its own frames: 56 x 15 / 16 = 52 rounds of 1 MiB | 51 to 53 |

Measured off the lab with 2c5's daemon and a real client (Linux 7.3), in the orchestrator's
rehearsal: 2,867 files, 64 files and 52 rounds. That is not Rocky's 5.14. Its create still took 5
operations, with a setattr for the verifier; since task 8m5 it takes 4, and `TestRemoveOnVolumeFullOfEmptyFiles`
at the daemon's own sizes made 3,584. The judge selects one window before comparing the count.
The reviewed commit and binary SHA-256 in [r9's plan](results/20261223-guest-gate-r9/plan.json)
identify the five-operation build, which must fit 2,839 to 2,895. Other builds must meet the
four-operation window. The sealed plan must name the build and its `homelabfs` artifact must
match the reviewed digest. Missing or conflicting identities give INCONCLUSIVE. A change of
these limits, of the operations of a create, or Trim on moves the window: change the
constants in `guestgate_eval.py` with it. The limit of 4,096 objects is not reached.

With 2c5 a full volume can be emptied. So `fill` removes one file while the volume is
full, before the restart (`journal`: an empty file made for that), and `fill-check` wants it
gone and removes another. Each refusal is a FAIL.

### Read-back after a restart

In W7 of window r8 the read after the restart came from Rocky's page cache:
`mountstats` had READ 0. That shows a reconnect and stable handles, not data. So
in G3, G4, G8, G9 and G10 every read-back uses O_DIRECT (a listing: a new mount),
and `NAME.mountstats`, saved right after it, must show that the kernel asked the
server: READ above 0 and at least the checked bytes, for a listing READDIR or
READDIRPLUS above 0. G9's check on the old mount counts only what was read after
`sqlite.mountstats`. Otherwise the attempt is INCONCLUSIVE. Data that is lost or
changed stays a FAIL.

### G8: the umount wait

Only nodemount's durable record counts (`record.json`, format 1), not its log.
It must be the record of this attempt: volume `g8-CASE`, the stage with the attempt's
number, and the target `nm/g8-CASE/mnt` of this run. Each of the two volumes has its own
target, because nodemount refuses a stage that is not newer than the last one there.
It must hold exactly one wait, after the stop that the case is about, with a
changed authority (`window: true`).

- `clean`: more than one attempt, a give-up or the defect
  `umount-retry-after-clean-stop` is a FAIL.
- `killed`: `done_ns` of more than 15 s, a proven `overrun`, or an outcome `busy`,
  `blocked` or `failed` is a FAIL. Retries inside 15 s pass.
- `overrun_unproven: true` or `unconfirmed_attempts` above 0: INCONCLUSIVE, and the
  attempt is repeated.
- `gone_ns` (the superblock) is recorded and never counts for the 15 s. A late page
  took 28.8 s on 7.3.4. Without it the attempt is INCONCLUSIVE, because the server
  may be stopped only after `/proc/fs/nfsfs/volumes` no longer lists the export.

The report gives attempts, `done` and `gone` of every wait, so that the same
behaviour on 5.14 with a hard mount can be compared with
[NFS3 result 4.4](../NFS3-result.md#44-gate-g8-rule-observer-decisions-2026-12-17).

## Evidence of every attempt

An attempt is `EVIDENCE/Gn/CASE-NN/`. Besides the files above:

| File | Needed for a pass |
|---|---|
| `attempt.json` | this run, gate and attempt; it ended with driver status 0; the planned action (and no other) was done; the watchdog did not act. A watchdog that had to act is a FAIL. A stop for memory (limit broken or unread) is INCONCLUSIVE, with the errors that it causes in that workload (also the remove of `fill-check` and an I/O error as the answer of `integrity_check`), also if the daemon hangs after it. Lost or changed data stays a FAIL |
| `facts-before.json`, `facts-after.json` | the same boot of Rocky, kernel `KERNEL`, SELinux enforcing |
| `server.txt`, `mount.txt` | every start and every mount worked (above) |
| `kernel.log` | read to its end; "not responding" lines are counted for every gate and fail G5 and G9. "fileid changed" for the server and "readdir loop" are its errors: a FAIL in every gate |
| `umount.txt` | every normal umount worked at the first try |
| `check.mountstats`, `fresh.mountstats` | the read-back after a restart came from the server (above) |
| `stop.txt` | the last daemon of the attempt ended with status 0, and none ended by itself |
| `nm.txt` (G8 clean, killed) | nodemount's mount and its umount worked |
| `daemon.log` | not needed: the daemon's `server.err`, `server.exit` and output, and the volume's lines of `serve.journal` and of the dead-man's log. A volume is removed only once they are here |
| `nfsfs.txt` | the kernel dropped the export before the server was stopped |
| `SHA256SUMS` | written last; every file is listed and unchanged |

A workload log must have PROGRESS lines numbered 1 to n and one RESULT line with
the same n at its end. A cut or mixed log is damage.

## Limits

| What | Limit | Then |
|---|---|---|
| No completed operation and no answer other than JUKEBOX | 120 s; G9 300 s | the window's watchdog ends the volume (SIGUSR1); FAIL |
| One workload | G1, G2, G6 and checks 120 s; G3, G7, G8, G10 300 s; G5 600 s; G9 900 s; G4 60 s + 2 x its operations x `OP_SLOWEST_MS`, at most 3,600 s | the same |
| Daemon memory, swap of f3 | 512 MiB, 0 | the same, INCONCLUSIVE. The gate can still pass with repeats: the report and the RESULT line name each such attempt ("stopped for memory") |
| Free space in f3's `/var/tmp` | 8 GiB, read before every attempt | no attempt starts |
| Files in one directory | 1,500 in `names`; about 2,870 in `objects`. Both are well below 16,384 READDIR cookies, and nothing else lists the volume at that time | - |
| `msync` of 4 MiB | `MSYNC_LIMIT_MS`, never above 60 s | FAIL |
| umount after a kill | 15 s | FAIL |

## Placeholders

Values that only the r8 window, a look at Rocky after it, or the review of the build can give. They are in
one list, [guest-gate-placeholders.json](guest-gate-placeholders.json), with the
source of each. The runner refuses to plan and to run while one is `null`, missing
or outside its rule, and the plan keeps a copy, so that old evidence is always
judged with the values of its own run.

`R8_RUN`, `R8_W9`, `KERNEL`, `PROFILE`, `HOMELABFS_COMMIT`, `HOMELABFS_SHA256`,
`MSYNC_LIMIT_MS`, `OP_SLOWEST_MS`, `G7_IMAGE`.

## Decisions

Taken as the safest default under the standing approval; the review may change them.

1. G7 uses podman. K3s is not active on Rocky (W0 of r8), and a k3s pod would
   need the CSI driver, which is not deployed. Two pods, one container each.
2. G7 mounts with `context=system_u:object_r:container_file_t:s0`. This changes only
   the run's own mount. The boolean `virt_use_nfs` would change all of Rocky and is
   not touched. It is also what `seLinuxMount` of the CSI driver would do.
3. G8 `clean` and `killed` mount in Rocky's root mount namespace, because
   `internal/nodemount` refuses every other place and its records are the
   evidence. Watchdog, pin check (it reads every namespace) and the shutdown
   inhibitor apply as for the other mounts.
4. G5's stated time is three times what the window measured, at most the window's
   own 60 s.
5. The gate judges a build of the reviewed commit, not the window's binary; why that is
   enough is in the [run sheet](Guest-gate-run.md#which-binary).
6. An error that a killed or stopped daemon causes is not repeated by the client:
   G3 and G8 need the open files to go on.

## Not covered

- The index budget has no limit that a client can reach before the objects or the
  journal. It is covered off the lab by the storage tests only.
- "Authority lost" is SIGUSR1 of the single daemon. A takeover by another host
  needs the distributed core.
- G8's comparison with kernel 7.3.4 stays a reading of two reports.
- NFSv4, several clients and a guest crash are not part of the gate.
