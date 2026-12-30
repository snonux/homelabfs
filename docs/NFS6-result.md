# NFS6 result: the Linux mount profile (task 955)

> **What:** the mount options chosen for a Linux guest, what they do and do
> not guarantee, and the script that measures them. **When:** before mounting
> HomelabFS from a guest, before NFS8's gate, or before relying on what a
> second guest reads. **Sections:** 1 Status; 2 Chosen profile; 3 Guaranteed
> and not guaranteed; 4 Results; 5 How to run it; 6 Findings; 7 Limits.
> This summary is not normative; the text below decides.

[NFS guest path](NFS-guest-path.md) · [NFS3 result](NFS3-result.md) ·
[NFS5 result](NFS5-result.md) · [NFS7 window plan, W8](lab/NFS7-window-plan.md)
· code: `tools/lab/nfs6-profile.sh`, `tools/lab/nfs6-client.py`

## 1. Status

**Measured** (2026-12-22) on the workstation, one run: every step passed for
all three profiles. By the rule in section 2 the choice is **P2**. The mounts
were soft and on one host (section 7); Hard mounts from
Rocky's kernel confirm P2 ([NFS7 r8](lab/results/20261223-nfs7-r8/README.md)). Two mounts at
two nodes of one shared volume [keep its bounds too](design/Lab-mount.md#with-an-attribute-cache), in VMs, and
[two guests](design/Lab-mount.md#two-guests) read there what the other saved.

## 2. Chosen profile

P2, for a guest:

```
vers=3,proto=tcp,port=PORT,mountport=PORT,mountproto=tcp,nolock,hard,timeo=600,retrans=2,actimeo=1,lookupcache=positive
```

| Option | Why |
|---|---|
| `vers=3,proto=tcp` | The front end speaks only NFSv3 over TCP |
| `port`, `mountport`, `mountproto=tcp` | One fixed port for both; no rpcbind |
| `nolock` | There is no lock server; locks stay inside one mount |
| `hard,timeo=600,retrans=2` | An outage makes I/O wait instead of failing it |
| `actimeo=1` | Attributes are trusted for 1 s, not for up to 60 s |
| `lookupcache=positive` | "No such file" is never answered from the cache |

Never add `noresvport` (the daemon refuses unreserved ports), `nosharecache`
(only for the test's second client) or, in a guest, `soft`.

The candidates are those of the NFS7 window's W8, and a test keeps them equal:

| Profile | Added options | Longest attribute cache time | Expected cost |
|---|---|---|---|
| P1 | none (kernel defaults) | 60 s | lowest |
| P2 | `actimeo=1,lookupcache=positive` | 1 s | more GETATTR and LOOKUP calls |
| P3 | `noac` | 0 | every write synchronous, every look a call |

**Decision rule, fixed before measuring.** Keep P2 if every step passes with it
and its median `fsync` and SQLite times are at most 1.25 times P1's. Otherwise
take P1 and state its 60 s. P3 is not a candidate for guests; it is measured
as the lower limit of staleness.

**Outcome.** Every P2 step passed. Median `fsync` 1.8 ms against P1's 1.7 ms,
median SQLite transaction 7.9 ms against 8.2 ms: both within 1.25 times. P2 is
kept.

## 3. Guaranteed and not guaranteed

"Basis" says why we expect it. "Checked by step" says what the run in section 4
tested; it agrees, within the limits of section 7. The rest of a row rests on its
basis alone.

| Statement, for P2 | Basis | Checked by step |
|---|---|---|
| Data for which `fsync`, `O_SYNC` or `msync(MS_SYNC)` returned survives a daemon crash | WRITE is answered after the commit ([NFS3](NFS3-result.md), Go crash tests) | `fsync` (`kill -9`) for `fsync` only. `mmap` read `msync`ed pages back from the running daemon; no step used `O_SYNC` |
| A file opened after another client's `fsync` and `close` shows the new data | Linux close-to-open rule: `open` asks the server | `views`, reopen |
| flock and POSIX locks exclude processes in **one mount** | `nolock` keeps them in the guest kernel | `locks` |
| SQLite in WAL mode works for processes of **one guest** | locks and shared memory are local | `sqlite` |
| A rename is atomic on the server; another client may resolve the old name for a time | one journal commit | `rename`: only when the other client sees the new name, not atomicity |
| `stat`, a read through a file already open, a directory listing and a removed name are old for about 1 s at most (measured: 1.04 s) | `actimeo=1` | `views` |

**Not guaranteed, with any profile:**

- **Locks between guests.** Both can hold the same exclusive lock.
- **One file written from two guests**, databases included. A guest's unflushed
  old page is an ordinary new WRITE when it arrives, and can replace newer
  data (step `late-dirty`;
  [Cache domain rule](NFS-guest-path.md#cache-domain-rule)). One writing guest
  at a time; the old one is unmounted or fenced before the next one writes.
- **A mapped page that is only read.** Reading memory calls nothing, so no
  option bounds its age. Reopen or `stat` the file to notice a change.
- **Data that was written but not synced**, after a guest crash.
- **An error during an outage.** With `hard`, I/O waits as long as the outage
  lasts, or until the volume answers a final error.

## 4. Results

Workstation, Linux 7.3.4-300.fc45.x86_64, nfs-utils 2.9.2, script and daemon
from `b364d34f`, one run of about 5 minutes on 2026-12-22, `RESULT ALL STEPS
PASS`:

| Measurement (median / max) | P1 | P2 | P3 |
|---|---|---|---|
| fsync of 4 KiB, ms | 1.7 / 2.2 | 1.8 / 2.4 | 0.0 / 0.0 |
| fsynced data after kill -9 | intact | intact | intact |
| msync of 4 MiB, ms | 175.9 / 181.1 | 174.4 / 180.6 | 174.7 / 178.3 |
| locks conflict in one mount | {"fcntl": true, "flock": true} | {"fcntl": true, "flock": true} | {"fcntl": true, "flock": true} |
| locks conflict between clients | {"fcntl": false, "flock": false} | {"fcntl": false, "flock": false} | {"fcntl": false, "flock": false} |
| SQLite transaction, ms | 8.2 / 12.8 | 7.9 / 12.4 | 9.8 / 21.4 |
| SQLite after restart | ok, 500 rows | ok, 500 rows | ok, 500 rows |
| rename seen by the other, max s | 30.00 | 1.00 | 0.00 |
| stale: reopen, max s | 0.00 | 0.00 | 0.00 |
| stale: stat, max s | 58.00 | 1.04 | 0.00 |
| stale: held, max s | 57.99 | 1.04 | 0.00 |
| stale: negative, max s | 55.02 | 0.00 | 0.00 |
| stale: unlink, max s | 55.01 | 1.02 | 0.00 |
| stale: readdir, max s | 0.00 | 0.00 | 0.00 |
| stale: mmap, max s | not seen | not seen | not seen |
| late dirty page replaced newer data | True | True | False |

How to read it:

- P3's `fsync` of 0.0 ms is not a gain: with `noac` the write itself is
  synchronous and has already paid. The script does not time that write.
- "late dirty page: True" is the danger named in section 3: with P1 and P2 the
  old client's page did replace the newer data. P3's "False" is one attempt
  in one order, not a guarantee.
- After the `kill -9` both mounts unmounted at the first try, in all profiles
  (the run's `umount.err` is empty; it collects the error text of failed
  attempts, so one ended by the script's 20 s `timeout` could leave no trace).

"held" is a read through a file opened before the change, "negative" a name
that did not exist, "unlink" a name that was removed. "not seen" means still
old when the step's limit (attribute cache time plus 5 s) ended.

## 5. How to run it

On a Linux machine with `mount.nfs` (nfs-utils), iproute2, util-linux, python3
and Go, from the repository root, as a normal user with passwordless sudo or
as root. Not on a lab host.

```sh
go build -o /var/tmp/homelabfs-955 ./cmd/homelabfs
HFS_NFS6_BIN=/var/tmp/homelabfs-955 tools/lab/nfs6-profile.sh
```

It ends with `RESULT ALL STEPS PASS` and exit 0, or `RESULT FAIL` and exit 1,
and prints the run directory with `evidence/`. `--dry-run` shows the options
only. Safety is that of [Local NFS runs](Test-automation.md#local-nfs-runs-task-665):
private mount namespace, `/var/tmp` or `/run` only, soft mounts, the
no-progress watchdog (180 s), and an overall deadline
(`HFS_NFS6_DEADLINE`, 1800 s) that stops the daemon.

How staleness is measured: P1's kernel stretches its attribute timeout from
3 s (30 s for a directory) to 60 s while nothing changes. Its first round
therefore keeps everything unchanged for 95 s and then changes it just after a
refresh, which is close to the worst case. The later round shows the short
timeout. Each kind of look has its own file or directory.

## 6. Findings

- **NFS6-F1: after `kill -9` the daemon does not start again by itself.**
  `nfs-serve` exits with "existing admin socket path preserved" until
  `<control_dir>/admin-<volume_id>.sock` is removed. Reproduced here with the
  real daemon and no NFS client (`KillAndRestart` in `test_nfs6_client.py`).
  It is the documented rule
  ([Administration](spec/Administration.md#socket-and-authentication)): a
  person confirms that no daemon owns the socket, then removes it. For the
  guest it means that a `hard` mount waits until someone does. NFS8's steps
  with a killed daemon (G3, G8, G9) need that removal too. The script does it
  only for its own reaped daemon on its own volume. Not changed here; since
  `ta5` the [CSI supervisor](spec/CSI-supervisor.md#the-stale-admin-socket) does it,
  and since `ad5` [the daemon itself](spec/Administration.md#socket-and-authentication).
- **NFS6-F2: the window's `mmap` mutation count is too low.** `nfs-serve`
  uses 64 KiB I/O (`internal/nfsbudget`), while `nfs7-client.py mmap` assumes
  1 MiB by default. One round is then about 64 WRITE calls, not 4, so W8-b
  makes about 580 mutations instead of the 105 it counts, above its limit of
  400. That limit is only a margin since `m55` fixed NFS11-F1. Read from the
  code; `a55` decides whether to correct the count.

## 7. Limits

- **Soft, not hard.** Workstation runs never mount `hard`. The option changes
  what an outage does, not the caching. `hard` itself is proven by W6-W8 of
  the NFS7 window, not here.
- **Two caches, one host.** The daemon admits one client address, so the
  second client is a second mount with `nosharecache`. The script checks that
  the two have different device numbers. Network delay between real guests is
  not included.
- **Not Rocky.** The kernel is the workstation's. NFS8 repeats the gate on
  Rocky's stock kernel.
- The timings hold for the disk and machine they are measured on.
