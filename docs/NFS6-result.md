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

**Not measured** (2026-12-22). The cloud container's kernel has no NFS client,
so this document has no measured value. The script is complete and
tested offline; section 5 has the command for a real Linux machine. Until it
has run, the profile below is a provisional choice, and `955` stays open.

**Trial of the script, not a result.** To find faults in the script, it was
run once per profile in a software-emulated QEMU VM (no KVM) with Ubuntu's
stock 6.8.0-163 kernel and the real daemon. All 21 steps passed, with
`HFS_NFS6_TIMEO=600`: at the default soft timeout of 3 s the emulated machine
was too slow and the 4 MiB `fsync` ended in `EIO`. Its values are not used
here, because emulation distorts times and the task asks for a real machine.

## 2. Chosen profile

Provisional, P2, for a guest:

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
and its median `write` + `fsync` and SQLite times are at most 1.25 times P1's. Otherwise
take P1 and state its 60 s. P3 is not a candidate for guests; it is measured
as the lower limit of staleness.

## 3. Guaranteed and not guaranteed

"Basis" says why we expect it. Nothing here is confirmed by an NFS6 run yet.

| Statement, for P2 | Basis | Checked by step |
|---|---|---|
| Data for which `fsync`, `O_SYNC` or `msync(MS_SYNC)` returned survives a daemon crash | WRITE is answered after the commit ([NFS3](NFS3-result.md), Go crash tests) | `fsync` (`kill -9`), `mmap` |
| A file opened after another client's `fsync` and `close` shows the new data | Linux close-to-open rule: `open` asks the server | `views`, reopen |
| flock and POSIX locks exclude processes in **one mount** | `nolock` keeps them in the guest kernel | `locks` |
| SQLite in WAL mode works for processes of **one guest** | locks and shared memory are local | `sqlite` |
| A rename is atomic on the server; another client may resolve the old name for a time | one journal commit | `rename` |
| `stat`, a read through a file already open, a directory listing and a removed name are old for about 1 s at most | `actimeo=1` | `views` |

**Not guaranteed, with any profile:**

- **Locks between guests.** Both can hold the same exclusive lock.
- **One file written from two guests**, databases included. A guest's unflushed
  old page is an ordinary new WRITE when it arrives, and can replace newer
  data (step `late-dirty`;
  [Cache domain rule](NFS-guest-path.md#cache-domain-rule)). One writing guest
  at a time; the old one is unmounted or fenced before the next one writes.
- **A mapped page that is only read.** Reading memory calls nothing, so no
  option bounds its age. Reopen and read the file to get the new data.
- **Data that was written but not synced**, after a guest crash.
- **An error during an outage.** With `hard`, I/O waits as long as the outage
  lasts, or until the volume answers a final error.

## 4. Results

**Not measured.** The script prints this table filled in (`evidence/table.md`);
replace it here together with the kernel, the commit and `uname -n`.

| Measurement (median / max) | P1 | P2 | P3 |
|---|---|---|---|
| write + fsync of 4 KiB, ms | not measured | not measured | not measured |
| fsynced data after kill -9 | not measured | not measured | not measured |
| msync of 4 MiB, ms | not measured | not measured | not measured |
| locks conflict in one mount | not measured | not measured | not measured |
| locks conflict between clients | not measured | not measured | not measured |
| SQLite transaction, ms | not measured | not measured | not measured |
| SQLite after restart | not measured | not measured | not measured |
| rename seen by the other, max s | not measured | not measured | not measured |
| stale: reopen, max s | not measured | not measured | not measured |
| stale: stat, max s | not measured | not measured | not measured |
| stale: held, max s | not measured | not measured | not measured |
| stale: negative, max s | not measured | not measured | not measured |
| stale: unlink, max s | not measured | not measured | not measured |
| stale: readdir, max s | not measured | not measured | not measured |
| stale: mmap, max s | not measured | not measured | not measured |
| late dirty page replaced newer data | not measured | not measured | not measured |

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
  only for its own reaped daemon on its own volume. Not changed here.
- **NFS6-F2: the window's `mmap` mutation count is too low.** `nfs-serve`
  uses 64 KiB I/O (`internal/nfsbudget`), while `nfs7-client.py mmap` assumes
  1 MiB by default. One round is then about 64 WRITE calls, not 4, so W8-b
  makes about 580 mutations instead of the 105 it counts, above its limit of
  400. That limit is only a margin since `m55` fixed NFS11-F1. Read from the
  code; the trial's mounts also showed `wsize=65536`. `a55` decides whether
  to correct the count.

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
