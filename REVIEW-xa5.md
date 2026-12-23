# Review of xa5: driver, host API and daemon over a Linux NFS mount

What it is: independent review, report only, of `origin/xa5-csi-integration` at
`149dcf24` against `origin/main` (`919e4d8`). Read it before the script is run with
sudo on a machine that is used for other things.
Sections: [verdict](#verdict), [how it was tested](#how-it-was-tested),
[BLOCKING](#blocking), [NON-BLOCKING](#non-blocking), [answers](#answers),
[what held](#what-held), [not checked](#not-checked), and [round 2](#round-2) at
`8285f990`, which decides: **PASS**. All before it is round 1.

## Verdict

Two small faults in the test tool block it. `umount` runs in the machine's own network
namespace, and a case that **failed** can vanish from the result, with exit status 0.
Each has a fix of one or two lines. The hook in `internal/nodemount` is sound, and K02 is
really asserted.

## How it was tested

The review machine has root and namespaces, but **no NFS client in its kernel** and no
`mount.nfs` or `ip`. So the cases did not run over NFS here. Instead they ran over a
stand-in, in probe worktrees that are not pushed:

- Real: `homelabfs` under `nfs-supervise`, the host API, etcd, `homelabfs-csi`'s node
  service, the namespaces, veth links, the nft rules, `csi-nfs.sh`.
- Replaced: `mount.nfs` by a tmpfs with the export's source, mounted once the export's
  port answers from a reserved port; `ip` by a small rtnetlink program; the inode number
  in the identity check.

Over the stand-in 11 cases pass, `TestK01GuestReboot` is skipped, and three fail where a
tmpfs cannot act as NFS: `TestK01DaemonKilled` (no I/O error), `TestK04MissingMount` (the
data is gone after a new stage; its refusals passed) and `TestK04DaemonStopped` (a write
does not wait). "Tried" below means this set-up. "Read" means that it was not run.

## BLOCKING

### B1. `umount` runs in the machine's own network namespace

`internal/csiintegration/main_test.go:94` (`isolate`) makes a mount and a PID namespace,
but no network namespace. The guests' and hosts' namespaces are made later, one thread at
a time, so the test process itself stays in the machine's network. Tried:

    outside:              net:[4026531833]
    the case's process:   net:[4026531833]   (mount and PID namespaces differ)
    a child of umount():  net:[4026531833]

Two places start `umount` from that process and not through `netns.run`:

- `k04_test.go:18`, for the NFS mount at `k04_test.go:34` in every run of
  `TestK04MissingMount`;
- `lab_test.go:174` (`unmountLeft`), after every failed case that left a mount.

For an NFSv3 mount `umount` calls `umount.nfs`, which first talks to the server; CSI.md
says so itself ("first asks the server's portmapper"). Here that is `10.77.N.1`, asked
from the real network: over the default route, a VPN, or to a real machine with that
address. It gets a portmapper query and, if it answers, an UMNT for `/`. (Read: there is
no `umount.nfs` here to watch.) No mount of the machine is touched, but the promise that
everything stays inside is not true, and without an answer the umount is slow.

**Fix:** add `"--net"` to the `unshare` arguments. Tried: every case ends as before, and
the child of `umount()` is then in a private namespace. A forgotten `netns.run` then
reaches nothing. The header of `csi-nfs.sh` can then also name the network namespace.

### B2. A failed case can vanish, and the script says success

`tools/integration/csi-nfs.sh:44` writes the verdict with `tee`, whose failure nobody
looks at. Line 62 writes "no verdict" only if the file cannot be read; an **empty** one
gives no line at all. Tried with a DIR that was full for a second while a case failed:

    exit status 0
    PASS TestFill
    total: 1 passed, 0 failed, 0 skipped

`TestVictim` had failed. It is neither in `result.txt` nor in the total. DIR and
`/var/tmp` are often on one disk, one case takes more than 120 MB there, and cases that
end give it back, so a disk that is full for a moment is realistic. The header promises
"a case that ended in any other way is a FAIL", and the comment at line 57 "the count
below finds it". There is no such count.

**Fix:** take a verdict only if it has the case's line, for example
`grep -E "^(PASS|FAIL|SKIP) $c(:|$)" FILE || echo "FAIL $c: no verdict"`, and fail if
passed + failed + skipped is not the number of cases. Add an empty verdict file to
`test_csi_nfs.py`. If the disk is still full when `result.txt` is written, `set -e` ends
the script with an error (read).

## NON-BLOCKING

**N1. `TestK01DaemonKilled` cannot tell the supervisor's answer from silence** (read).
`k01_test.go:150` wants `EIO`. On a soft mount the kernel gives the same `EIO` when
nobody answers and the retries run out. So if the supervisor did not answer at all, this
line would pass, while a pod on the real hard mount would hang without end. That is the
very thing the supervisor is for. Bound the time: `NFS3ERR_IO` comes at once, the soft
end not before the first 3 s (`timeo=30`). Or ask the export directly for the status 5.

**N2. The SIGTERM step of `TestK04DaemonStopped` shows nothing.** `k04_test.go:98` waits
for the last state to be `serving`, which it already was. Tried with `mayStop` taken out,
so that the supervisor accepts the stop: the step still says "the supervisor goes on and
the export serves". A later step would probably notice. Wait for the line "stop refused"
in the supervisor's log, or show that the same daemon still serves after some seconds.

**N3. `TestK03RepeatedCalls` misses the driver's own guard.** With the
`live-publications` check in `nodemount/unmount.go:59` taken out, the driver unmounts the
staging path under two running pods, and the case passes: it only wants *an* error and
the pods' mounts (`k03_test.go:55-61`). One line, `a.wantSame(two)` after the refusal,
catches it. Tried: it fails with the fault and passes without. Unit tests have the check.

**N4. A case holds the machine's other mounts.** `--propagation private` copies every
mount into the case. Tried: a file system that is unmounted outside meanwhile stays
mounted in the case. For a USB disk that means: `umount` succeeds, but it is still in use
and perhaps not written until the case ends. With `--propagation slave` it goes at once
(tried), and mounts of the case still do not get out. Until then: unmount no disk during
a run.

**N5. With another NFSv3 mount on the machine the cases fail.** `nfsMounts`
(`kubelet_test.go:163`) counts every mount of type `nfs`, also those copied from the
machine. Tried with a stand-in for one: "left behind: … fileserver:/" and "2 NFS mounts",
both FAIL. The foreign mount is not touched. NFSv4 has type `nfs4` and does not count.
Look only below the run directory.

**N6. `HFS_CSI_INSIDE=1` switches the namespaces off.** `newLab` believes the variable
(`lab_test.go:51`). Tried: the daemons and the driver then start in the machine's own
mount and PID namespaces. `sudo` normally drops the variable, `sudo -E` and a root shell
do not. Compare `/proc/self/ns/mnt` and `pid` with what the outer process hands over.

**N7. What an interrupted run leaves is not written down.** See
[the table](#what-is-left). `/var/tmp/hfs-csi-*` stays, about 123 MB for each case, owned
by root, with the run's own short-lived keys. Nothing names or removes it later. And
SIGTERM to the script alone does not stop `xargs`, which goes on with the remaining cases.
Say both in the header; a trap that ends the process group would solve the second.

**N8. `run` deletes `DIR/logs` whatever is in it** (`csi-nfs.sh:53`). It needs
`homelabfs` and `cases.test` in DIR first, so a mistyped directory is refused. But after
`build` into a directory in use, such as a project's root, `run` deletes that directory's
own `logs` and `result.txt` as root. Use a name of its own (`csi-nfs-logs`), or refuse a
`logs` without a marker file.

**N9. CSI.md, K01 daemon crash: "If the volume cannot serve again, pods stay in
`Terminating`"** is too wide. It holds while no daemon runs, as the linked open point
says. A daemon that is back but may not serve (its claim is lost or unclear after an IO)
does have a host API: `Status` says `refusing` (`csihost/backend.go:330`), the driver may
unmount then (`nodemount/unmount.go:185`, rule 2), and the host takes the unstage
(`TestUnstageAfterIO`). Read, not run end to end. Better: "If the daemon cannot come back, …; one that is back but
refuses lets pods end by a normal unmount."

**N10. CSI.md, rule 3 and "A slow umount": "a retry window holds two attempts"** is true
only for their start. The second starts at about 11.5 s and ends at about 22 s, after
the 15 s. `umountEnded` (`unmount.go:310`) then records an overrun although it worked. So
behind the filter rules every `EBUSY` after a restart ends as an overrun, also a harmless
one. Say so there, because G8 is judged by it. The text also gives the 10.5 s only for a
staged mount; the time for a pod's bind mount is missing.

**N11. "Runs all but the guest's reboot" (CSI.md, below the table)** promises a little
much. Not shown by any case: a cut link between worker and host (K02 kills the processes
instead), a retry window that a driver restart does not renew, and a wait on a *hard*
mount, unless `HFS_CSI_HARD=1` is used in a VM.

**N12.** `sudo` normally drops `HFS_CSI_CASES`, `HFS_CSI_JOBS` and `HFS_CSI_HARD` when
they stand before it. The header should show `sudo HFS_CSI_CASES=… csi-nfs.sh run DIR`.

## Answers

### Can the hook be reached or change anything in `homelabfs-csi`?

No.

- Its only callers are tests and `testdata/hook`. In the built command the linker has
  removed the function and `softOptions`: neither the symbols nor the texts `timeo=30`,
  `HFS_CSI_` or the panic's message are in the binary. What is left is `testOptions`,
  which is nil and has no writer.
- Environment and flags: nothing reads any for it.
- Build tags: `hook.go` has only `linux`. A build with
  `-ldflags "-X testing.testBinary=1"` makes `testing.Testing()` true, but there is still
  no caller; that binary does not have the function either.
- `testing` is not new in the command: `csihostapi/config.go` already links it.
- The test binary itself is a driver without the placement check
  (`HFS_CSI_ROLE=driver cases.test node …`). It is no product; do not install it.

**Defaults:** `mount.go` and `system.go` are the same as on main, so `fixedOptions` and
`checkPlacement` are unchanged. `Open` with a nil `testOptions` calls what it called
before. `TestPrivateNamespaceForTest` and the panic test pass.

### What stays inside, and can it touch something else?

| | Result |
|---|---|
| Mounts | Inside. None was seen outside in any run, also not after a kill |
| Processes | Inside. The PID namespace ends them all |
| Network | **Not `umount`** (B1). Links, addresses, servers and driver are inside |
| nft rules | Each `nft` call goes through a namespace; if entering it fails, nothing runs (read). After all runs the review machine still had no rule |
| `/home`, other files | The namespace does not hide them, and all runs as root. Everything written is below `/var/tmp/hfs-csi-*` and DIR; no other path was found in the test, supervisor or driver |
| Another NFS mount | Not touched, but the cases fail (N5), and it is held (N4) |
| Deleting | `RemoveAll` only on its own new directory, and not with a mount below it. The script only deletes `DIR/logs` and `DIR/result.txt` (N8) |

A wrong call (no DIR, a missing one, an unknown action, no binaries) ends with status 2
before anything is deleted (tried).

### What is left

Tried with K02 and a K05 case at once, 3 s after the start:

| Event | Processes | Mounts outside | Left |
|---|---|---|---|
| Ctrl-C | none after 1 s | none | 2 run directories, no `result.txt` |
| Terminal closed (SIGHUP) | none after 1 s | none | the same |
| SIGTERM to the script alone | go on to their end (N7) | none | nothing at the end, no `result.txt` |
| SIGKILL to the outer test process | the case goes on to its end | none | nothing; the script says FAIL |
| A case fails | none | none | its run directory, on purpose |
| Hung case | the watchdog stops the servers after 60 s (tried) and ends the run after 120 s more (read) | none | its run directory |
| Full disk | – | – | **B2** |

A hung *soft* mount ends with its servers. A hard one could keep a namespace alive; the
check for a VM comes before the first mount (read). Loaded kernel modules (NFS client,
veth, nf_tables) stay loaded until a reboot.

### Can each case fail?

One check of the product undone at a time, then the case run:

| Case | Undone | Result |
|---|---|---|
| K01 driver restart, both killed | the driver forgets its records | FAIL, by the watchdog |
| K01 planned restart | the supervisor takes it for a crash | FAIL, by the watchdog |
| K01 daemon killed | a mount that takes writes without a daemon | FAIL; but see N1 |
| K02 | the claim may be taken from another worker | FAIL: `got <nil>, want … claim-held` |
| K02 | `RequestExclusion` is accepted | FAIL |
| K03 repeated | the driver unmounts under pods | **PASS** (N3) |
| K03 interrupted | two calls at once on a volume | FAIL |
| K03 stale | an old authority is accepted | FAIL |
| K03 stale | an old generation ends the current stage | FAIL |
| K04 missing mount | a missing mount is not noticed | FAIL |
| K04 foreign mount | stacked mounts are not noticed | FAIL: the foreign mount was gone |
| K04 daemon stopped | the supervisor accepts the stop | the step **passes** (N2) |
| K05 one host API | the API answers for any volume | FAIL |
| K05 claims | the claim may be taken from another worker | FAIL |
| K05 uneven readiness | nothing undone | passes over the stand-in |

### Is K02 really asserted?

Yes. Three times (r0 alive; its driver and daemon killed; its supervisor killed too) the
case wants `UNAVAILABLE` with `claim-held` at r1, r0 with the same stage in the claim, and
no mount at r1. It also checks that r0's pod still has its mount, so that it shows
something, that exclusion is refused, and that r1 gets the volume after r0's normal
unstage. Both faults above are caught. Limits: r1 is asked for a few seconds only, so a
claim that ran out after a minute would not be seen (none has a time limit today), and see
N11 for the link.

### The corrected sentences in CSI.md

Right, against code and runs: the repeated stage or publish that ends the old generation
first; `UNAVAILABLE` for stage and publish while no host API answers; `mount-gone` and
`stacked-mounts`; "No pod can have two volumes yet" with `NOT_FOUND`
(`view-not-allowed`); the two causes that block P2; paused daemon against ended daemon;
one volume per worker in CSI-deployment.md. To correct: N9, N10, N11.

## What held

- Trial merge with main (`919e4d8`): no conflict. `go vet` for Linux and FreeBSD, the tests
  of `nodemount`, `csiintegration` (skipped without its variable), `csidriver`,
  `csicommand`, `csihost`, `csihostapi`, `csirecord` and `cmd`, and the 4 tests of the
  script pass there.
- The checks for document size, links and index pass on the merge.
- Each case has namespaces, a network and a run directory of its own; two at once do not
  meet.

## Not checked

- Any case over a real NFS mount: the kernel here has no client. So the 10.5 s and 0.14 s,
  the I/O error, the data after a restart and the waiting write are the author's results.
- What `umount.nfs` sends in B1, and whether `mount.nfs` writes to the machine's
  `/run/mount/utab`. `/run` is shared with the case, so look there for `hfs-csi` after an
  interrupted run.
- `HFS_CSI_HARD=1`, and a mount that really hangs in the kernel.
- The full `go test ./...` on the merge; only the packages above.
- The lab. No lab host was used, and no reviewed file was changed.

Round 1: BLOCKED

## Round 2

Head `8285f990`, only xa5's own changes since `149dcf24` (`3b02263` to `8285f99`, without
the merge of main). Same machine and stand-in as in round 1, so still no real NFS mount.

**B1 and B2 are fixed.** One thing still leaves the namespaces: a line in the machine's
`/run/mount/utab` (R1). It is harmless, so it does not block. No blocking finding is left.

### My two cases again

**B1, tried.** A wrapper logged the network namespace of each `umount` that the cases
start themselves. All 12 calls, of `umount()` and of `unmountLeft`, ran in a private one;
the machine's, `net:[4026531833]`, does not occur. With `--net` taken out again:

- `TestNamespacesAreTheCasesOwn` fails: "a case is in net:[4026531833], the machine in
  net:[4026531833]";
- `TestK03RepeatedCalls`, as an example of a case, refuses to start: "not in namespaces of
  its own".

**B2, tried.** The disk full for 1.5 s while a case fails, which was exit status 0:

    exit status 1
    PASS TestFill
    FAIL TestVictim: no verdict
    total: 1 passed, 1 failed, 0 skipped

With the disk full to the end, `result.txt` stays empty and the exit status is 1. The 8
tests of the script pass, also those with an empty and a cut-off verdict.

### Is anything left that leaves the namespaces?

I went through every command, file and socket that the script, the cases, the driver and
the supervisor use as root.

| | |
|---|---|
| **`/run/mount/utab`** | **Leaves** (R1) |
| `/var/tmp/hfs-csi-*`, DIR | On the machine on purpose. A failed or interrupted case leaves its directory |
| Kernel modules | Stay loaded until a reboot |
| Network, nft, `ip`, `umount` | Inside, now also when a call forgets `netns.run` |
| Mounts, processes | Inside |
| The machine's system bus (`/run/dbus`) | A network namespace would not stop a Unix socket, but only the launcher uses it (`csicommand/run.go:76`), and the cases start only `node` (read) |
| Host mounts copied into a case | Still held until the case ends (N4). Unmount no disk during a run |

**R1. `mount` and `umount` write to the machine's `/run/mount/utab`** (non-blocking). A
private mount namespace still shares the *file system* `/run`. Tried with the `unshare`
arguments of `isolated` and a mount that has user-space options, seen from outside:

    while mounted:         SRC=10.77.1.1:/ TARGET=… ROOT=/ OPTS=…
    after umount -i:       (empty)
    namespace ended only:  the line stays
    case killed:           the line stays

That `mount.nfs` writes such a line is kc5's measurement, not mine. The line names a
mount that the machine does not have. The tools use this file only to add options to real
mounts, and it is gone after a reboot (read). After an interrupted run, look there for `hfs-csi`.
**Fix:** in the shell of `isolated` (`main_test.go`), before the case:
`mkdir -p /run/mount && mount -t tmpfs none /run/mount`. Tried in the same namespaces, with
a kill: nothing was written outside.

### The smaller points

| | State | |
|---|---|---|
| N1 | Fixed | An I/O error must come before 3 s. Read; a tmpfs gives no I/O error |
| N2 | Fixed | Tried with `mayStop` always true: the case now fails |
| N3 | Fixed | Tried with the `live-publications` check out: fails at `k03_test.go:58` |
| N4 | Open | Still `private`; `slave` would release the machine's disks |
| N5 | Documented | A warning before every run and in the header. The cases still fail then |
| N6 | Better | `=1` is refused now. Only a made-up `net:[…]` gets through, which takes intent |
| N7 | Open | The header does not name `/var/tmp/hfs-csi-*` (about 123 MB for each case), nor that SIGTERM to the script alone leaves `xargs` running |
| N8 | Fixed | A `logs` or `result.txt` of somebody else is refused with status 2, nothing deleted (its test passes). If `logs` is a link, only the link goes (read) |
| N9–N11 | Fixed | The sentences are right |
| N12 | Fixed | The header shows the variables after `sudo` |

**R2.** If the disk is full just when the marker file is made, the next run refuses its own
`logs`. That is safe; delete `DIR/logs` by hand then (read).

### Result of the cases

As in round 1: 11 pass, `TestK01GuestReboot` is skipped, and the same three fail because a
tmpfs is no NFS. Not checked: the same things as in round 1, above all a real NFS mount.

PASS
