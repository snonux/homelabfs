# Review of cw3-a5: L10 after a failed run, `94b88822`

> **What:** independent review of slice A5 of the smoke adapter (off unless the plan sets
> `live.failed_run`). **When to read:** before a plan for a real host sets that key, and before the
> next change of `preserve.go` or `views.go`. **Sections:** verdict, findings, attacks, tests, not checked.

Tests: branch `cw3-review-a5-tests`, on top of `94b88822`. "Tried" is on Linux, with the fake
machines of the package; "read" is from the code only.

## Verdict: PASS with conditions

| Condition | Due |
|---|---|
| S1: a used device number is no view of the export | before a plan for a real host sets `failed_run` |

I found no way to a mount, process or name of somebody else, none to a deleted byte, and none
to a volume that is called kept and is not. The merge can go ahead.

## Findings

**S1. After the unmount, any new mount in the guest can stop L10 for good (medium, condition; red
test).** `readViews` takes each mount with the recorded device for a view, of whatever type. But the
kernel gives the lowest free number: I unmounted a tmpfs and mounted another, and it had
the same number at once. On a guest with pods the next overlay or tmpfs gets it. Then `views-after`
says "the guest still has views", the daemon is not stopped, and so does each later L10
while that pod lives. It only fails closed, but the way that a real run takes is the likely one: the clean L10
unmounts and fails, and the preserving one looks minutes later. The clean L10 (A3) has the same flaw.
Cure: count a mount by its device only if its type begins with `nfs`. An NFS mount
from another server with the number may go on being refused.

**S2. A stop that takes longer than 15 s can never be looked at (low; red test).** The daemon got its SIGTERM,
the script ends with "no end after 15 s", status 10. The daemon ends a little later. Each later L10 then
asks it for its connections, gets no answer and stops there; `kept` is never sent, and the end on
record cannot be changed. The table "After a kill" has "`stop`, end recorded: no daemon", which is not so here.
The same happens if a person records a stop that worked as failed or not sent. Nothing is harmed.
Cure: if a stop was sent and the daemon does not answer, go to `kept`, which proves by itself that no daemon is there.

**S3. "clients-stopped" is claimed beside a daemon that serves a client (low; red test).** If a person records
a stop that never ran as done, the connections are not asked for, `clients_stopped` is true and
the check is listed as proven, though the daemon has a connection open. `kept` then finds the daemon, so L10 fails and
says so. Cure: claim it only after `kept`, if the connections were not asked for in this L10.

**S4. An end on record may lack its members (note).** `{}` counts as "not sent", and
`{"sent": true}` as "did its work". Tried for unmount and stop: the looks afterwards catch both. Still, a file that a
person writes by hand should have to name `sent` and `exit`.

## The attacks asked for

- **An end that is recorded wrongly.** Tried for `unmount` and `stop`, each as done, failed, not sent, with half a
  record and with an unknown member. No case did anything more, and none was called kept. What was
  not done but recorded as done is found by the look that follows; what was done but recorded as not
  done is found by the mount table or the daemon's silence. Both end in a refusal that only a person
  can solve. A cut removal recorded as not sent: refused, as its first change is the name of the mark. A probe recorded as
  ended that still runs has its directory open in the mount, so the unmount is "busy" (read).
- **Between the last look at the views and the unmount.** Tried: a bind of a subdirectory comes in between, or
  after the unmount: the superblock stays, and the daemon is not stopped. The place is
  mounted anew, or a second mount lies on it: the script looks at ID, device, root and source itself, and refuses. Between
  its look and `umount` is a gap of one process start; what could come there must lie at the run's own path.
- **Between "0 connections" and SIGTERM.** A client can still come (read). It has no view in this guest, as that was
  looked at, and the daemon takes only the one client address. It loses its server, but no data
  that the daemon has confirmed. This is no worse than an ordinary stop.
- **A PID that is used again.** Tried with another process under the recorded PID and in the PID file: no signal, as the
  whole command line must be the daemon's with this configuration. Tried with another PID in the file: refused.
  Between `ps` and `kill` is again one process start. While `daemon(8)` has not yet fetched its child's end, the PID is not free.
- **"kept" beside a daemon that is still closing.** By reading it holds: PID file, process table and lock must all three
  say that it ended, in this order, and a daemon keeps its place in the table until its last write is done. A
  daemon started in between has the lock. `find | wc` hides an error of `find`, but `du` after it does not.
- **A wrong mount option.** Tried with `soft` for `hard`: the mount goes, and the receipt shows
  the wrong option. An option cannot turn the unmount to something else, as it goes by ID, device, root, source and place.
  With another type than `nfs` it refuses.

## Can it touch what is not this run's?

Not that I found. In the guest the only effect is `umount -i` of one path below `/mnt/hfs-smoke`, which must be
mounted once, with the ID, device and source that `create` recorded. I ran it with other mounts in the table: another
server's NFS export, the same server on another port at a longer name, and a pod's. All stayed, in the
races too. On the host the only effect is one SIGTERM, see above. There is no command that removes, renames or writes a file. The list
of names stays on the mounted device and only reads.

A volume that `create` never sent anything for: paths, mounts and superblocks are looked at, and one of them there is refused (read).

## Tests

- `preserve_attack_test.go`: green.
- `preserve_red_test.go`, a file of its own, **red on purpose**: `TestDeviceOfTheGoneMountIsUsedAgain` (S1),
  `TestSlowStopCanBeLookedAt` (S2), `TestServingDaemonIsNotWithoutClients` (S3).
- `python3 tools/quickset.py` with lint passed on this branch without the red file: 357 s in all, so over the
  5 minutes of the rule, and 212 s of 280 s for this package.

## Not checked

- FreeBSD: `kept`, `stop` and `lockf` there. A real NFS mount, a real guest, a real daemon's closing time.
- The cures of S2 and S3: I did not write them. The one of S1, tried in a copy, turns its test green.
- The merge with `main`, the full suite, the race detector, the lab.

Host: `vm`.
