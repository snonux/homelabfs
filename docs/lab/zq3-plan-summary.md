# zq3 run plan in plain language

> **2026-12-17:** 9p, the custom kernel and zq3 are frozen. The guest path is now
> [local NFS](../NFS-guest-path.md). Text about 9p below is history until task
> `c55` has aligned it. Open no zq3 window from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.

This is the short version of the [full zq3 run plan](zq3-run-plan.md). It is a
proposal. Nothing has been done on f3 or Rocky yet, and nothing will be until
you say yes to a filled-in version of it.

## What the test is for

Until now, the Rocky test VM reached files on f3 through a throwaway test
program. This run replaces that program with the real HomelabFS daemon, still
on one machine and only with throwaway test data. We want to know whether
normal Linux file behaviour works through that path: file owners and groups,
"save to disk" (sync), memory-mapped files, file locks, what happens when the
daemon restarts, and whether a program can accidentally write into an empty
folder when the real mount is gone (the K04 check).

## What happens to f3

- New test files are copied into a private folder under `/var/tmp`. Nothing
  in the normal system is replaced, including the normal `bhyve` program.
- Two FreeBSD kernel modules are loaded: `fdescfs` (needed so the daemon can
  start helper programs safely) and `fusefs` (the filesystem plumbing).
  **They stay loaded afterwards** until f3's next reboot. They are not unloaded,
  because unloading is riskier than leaving them.
- A special folder, `/dev/fd`, gets a temporary mount for the duration of the
  test, and is put back exactly as it was at the end.
- One temporary network port (`tap`) is added to f3's VM network for the test
  copy of Rocky, then removed.
- A throwaway SSH key is created on f3 just for this run and deleted afterwards.

## What happens to Rocky

1. **While Rocky is still running normally**, a test Linux kernel is copied
   onto its disk. It is not selected yet; Rocky's normal kernel stays the
   default.
2. The throwaway SSH key from f3 is allowed into Rocky's root account with
   tight restrictions (it can only run one read-only check). Your own keys are
   not touched and are never copied anywhere.
3. Right before the shutdown, the test kernel is marked "use once on the next
   boot only", and Rocky is shut down cleanly (no forced power-off).
4. The HomelabFS daemon on f3 starts Rocky itself, with 6 GiB of memory instead
   of the usual 12 GiB, booting the test kernel once.
5. The tests run inside Rocky, only in new test folders.
6. Rocky is shut down cleanly again, the extra SSH key line is removed, and
   Rocky is started the normal way (12 GiB, normal kernel).
7. The test kernel is removed again (unless you want to keep it for reruns).

## How long Rocky is down

Normally **about 45 to 60 minutes**, counted from the shutdown; our planning
estimate allows up to 75 minutes. These are estimates, not a timer that
enforces them. If the test stops early (after the shutdown but before the test
copy boots), add about 10 minutes for one extra boot (see below). If something
goes wrong in an unclear way, Rocky stays off until someone has made sure the
test copy is really gone, because starting the normal Rocky while the test copy
might still run could damage its disk. That has no fixed time limit.

## What could go wrong

- **Memory is tight.** The test needs about 15 of f3's 15.7 GiB. The plan
  measures free memory after Rocky stops and refuses to start if it does not fit.
- **The "use once" mark is used up by the first boot, whichever that is.** If
  the test stops after Rocky was shut down but before the test copy booted, the
  mark is still there, and Rocky's next normal start would boot the test
  kernel. We would then let it boot the test kernel once, check that the mark
  is gone, and reboot it cleanly into the normal kernel (about 10 extra
  minutes). Alternatively someone picks the normal kernel by hand in Rocky's
  boot menu on the VNC console. If the test stops before Rocky is shut down,
  the mark is simply removed again.
- **The test kernel might not boot or might hang.** A hung Rocky cannot shut
  itself down cleanly, and the only way out is a forced power-off. We would
  never do that on our own; we would stop and ask you first.
- **Rocky's disk is shared** between the normal setup and the test copy. Nobody
  may start the normal Rocky while the test runs.
- **The daemon restart test may end the run.** If the restart is refused, the
  daemon stops on purpose (you accepted this behaviour). The test copy of Rocky
  is then shut down from inside.
- **An old setting** in Rocky's normal configuration still points to a folder
  from the earlier test (`/var/tmp/homelabfs-9p-poc/share` on f3). It was
  checked on 2026-11-08 and exists, so the normal Rocky start works; the plan
  re-checks it before stopping Rocky.

Nothing is force-killed without asking you, nothing is force-unmounted, and
failed test leftovers are kept for inspection instead of being deleted.

## How it is undone

Clean shutdown of the test copy, removal of the temporary network port and
`/dev/fd` mount, removal of the SSH key line, a check that the "use once" mark
is used up, normal start of Rocky with its normal kernel, then removal of the
test kernel and test files. (After an early stop, the extra test-kernel boot
and clean reboot described above come first.) Only the two loaded modules on
f3 remain until f3 reboots.

## What is ready now (2026-11-08)

All the helper scripts the plan needs now exist, each reviewed and tested on
the workstation only: starting Rocky under the daemon (startup orchestrator),
the configuration generator, the volume setup helper, the test-copy launch and
cleanup script, the kernel install/removal script with its installed-kernel
record, the SSH key script, the tool that checks the daemon's records against
what Rocky did, the pod test, the lost-reply and restart steps, the host-side
"empty folder" check, the `/dev/fd` plan with rebuilt test programs, and a
memory/time watchdog for the daemon. The test bundle was rebuilt so it contains
all of this, and its daemon passed a read-only self-check on f3. On 2026-11-09
its guest kernel was rebuilt once more (`5eb42c50…`) to fix the mount error
that stopped the second attempt (zq3-r2), and then again (`89c928d5…`) so a
failed mount no longer crashes the guest kernel, as it did in the third
attempt (zq3-r3). Then the daemon was rebuilt (`2e0412a6…`, daemon
`39c92d01…`) so it answers every guest view poll, including one that arrives
before the daemon has taken the domain, which hung the fourth attempt
(zq3-r4); the guest kernel is unchanged. These daemon bytes passed the f3
self-check in the fifth attempt (zq3-r5). On 2026-11-10 the guest kernel was
rebuilt once more (`e01fab21…`) so two guest requests that share one fixed
message slot no longer collide and stop the mount, as they did in the fifth
attempt (zq3-r5); the daemon is unchanged. Later that day both were rebuilt
together (`66b5bb2b…`): the guest kernel now really starts SELinux (earlier
test kernels had it built in but never switched on), and the daemon (`9b7eed8d…`)
keeps a separate view counter per domain and accepts a guest message that
arrives slightly out of order, the two faults of the sixth attempt (zq3-r6).
After the seventh attempt (zq3-r7) all three parts were rebuilt
(`867ede36…`): the guest kernel reports its mount options, keeps the
`cache=mmap` setting exactly and logs every blocked request; the daemon
(`34fb05b2…`) sizes and recycles its bookkeeping and cleans up refused
requests; and the patched bhyve (`ef8f17de…`, built on f3 itself, twice, with
identical results) forwards guest messages in order and hands permanently
refused ones back to the guest. The eighth attempt (zq3-r8) got both mounts
up with the right options, but the daemon held the first file checks too
long behind its own housekeeping, so the guest gave up on them. After it only
the daemon was rebuilt (`e585206a…`, daemon `868dc045…`): that housekeeping
now touches only the domain concerned, runs on its own lane and reuses the
latest guest observation, and the daemon reports open requests so the
"usable" check can wait for them to finish. The ninth attempt (zq3-r9) passed
the first "usable" check, but the last one hung: under memory pressure the
guest dropped the permission of a file check that was still waiting, and the
daemon then refused every retry of that check. After it the guest kernel and
the daemon were rebuilt (`4712e479…`, daemon `34a5360b…`): the guest keeps
the permission of a check that is still in flight, and the daemon lets the
guest retry any check that never started. The tenth attempt (zq3-r10)
passed the "usable" check and the post-mount checks for the first time, but
the first test case hung: a file closed while its process was exiting was
refused inside the guest because another request was still being set up, and
the guest then blocked the mount. After it the guest kernel and the daemon
were rebuilt again (`3b128cc6…`, daemon `bf86d805…`): the guest now waits its
turn instead of refusing, a clean unmount no longer reports a false error,
and the daemon accepts the closing of a file whose process has already
exited. The eleventh attempt (zq3-r11) passed the setup and the "usable"
check again, but the first test case hung once more: the guest reported
that it had finished its part of a housekeeping round a little early, the
daemon rejected that report as out of date, and the guest gave up on the
mount. A later unmount then waited forever. After it the guest kernel and
the daemon were rebuilt again (`150deb29…`, daemon `e0981a0a…`): the daemon
now tells the guest to wait instead of rejecting the early report, and the
guest never waits more than 30 seconds for a housekeeping round. The
twelfth attempt (zq3-r12) passed the setup again, but the second mount
failed: the daemon's link to the guest shut itself down while that mount
was still starting, so both mounts lost their connection, and the daemon
never logged why. After it only the daemon was rebuilt (`e9c77e5b…`, daemon
`c959b708…`): when it repeats a step it has already recorded, it reuses
the recorded starting point instead of shutting the link down, and every
shutdown now records its reason. The guest kernel and the patched bhyve
are the same bytes as before. The thirteenth attempt (zq3-r13) passed the
f3 self-check with the new daemon and brought both mounts up and usable,
so that fix works. The test cases still did not run: the session running
the attempt paused for about an hour after the mounts were ready, which
used up the time limit. While cleaning up, unmounting one mount hung
most likely because the daemon had already stopped and the guest never got an answer (medium-high confidence).
After it the guest kernel and the patched bhyve were rebuilt (`3a7131dd…`;
bhyve `2fd7e32f…`): bhyve now always answers the guest, saying "host
unavailable" when the daemon is gone, the guest kernel stops retrying once
a mount's link has failed and never waits more than 30 seconds for an
answer, and the logs say which error the host reported. The daemon is the
same bytes as in the thirteenth attempt. The fourteenth attempt (zq3-r14)
passed the setup again, and this time the tests started. The first test
failed: opening the mount's top folder took about 14 seconds, because the
daemon paused the mounts three times (m1 twice) to bring their caches up to date,
and the test's own 10-second safety timer gave up first. Nothing was left
stuck. The new bhyve and guest kernel worked as intended: when the daemon
stopped, both mounts reported "host unavailable" and unmounted in a second,
so the hang from the thirteenth attempt is fixed. Before the next attempt
(zq3-r15), a plain read-only open should no longer pause every mount (task
z94), and the test's timer should allow for the documented worst case.
z94 is merged, and only the daemon was rebuilt for it (`ac8020aa…`, daemon
`8668e5f0…`): opening a mount's top folder read-only no longer pauses the
other mounts. The guest kernel and the patched bhyve are the same bytes as
in the fourteenth attempt. The fifteenth attempt (zq3-r15) passed the
setup and the f3 self-check with the new daemon, and the top-folder open
now worked (in about 7 seconds instead of 14). The first test still
failed at its next step: asking for the open folder's details returned
"stale file handle". The daemon never saw that request. The guest kernel
refused it itself, most likely because the daemon had briefly paused the mount to
bring its cache up to date (a routine step after each short operation)
while the request was getting ready, and the kernel treats that as an
error instead of simply trying again. The fix is in the guest kernel: try
again after such a pause (a kernel rebuild before zq3-r16). Nothing was
left stuck, both mounts unmounted in a second, and Rocky was down about
four minutes ([record](results/20261119-zq3-r15/README.md)).
ie4 is merged, and only the guest kernel was rebuilt for it (`a1af0bd7…`,
kernel build ID `7a5bb8dc…`): after such a pause the kernel now asks again
instead of reporting "stale file handle". The daemon, the patched bhyve and
the window test files are the same bytes as in the fifteenth attempt.
The sixteenth attempt (zq3-r16) passed the setup and the f3 self-check
again, and the kernel fix worked: m0's top folder opened and its details
came back. The first test then failed on the second mount (m1). Its
open also hit a routine pause, so the kernel asked again as designed, but
the daemon refused that request: its budget of 8 "release" slots, shared
by both mounts, was full. Finished releases keep their slot until they
are tidied up, and that tidying is put off while any pause or lease is
still active, so slots ran out within a few operations. The kernel's
re-ask was not the cause: it needed one slot, the same as releasing
first would have. The fix is for the guest kernel to wait and retry when
the daemon says "full", tidying up its finished releases as it goes, and
to raise the slot budget. Letting the daemon tidy up sooner is a separate
proposal that needs more testing first.
Nothing was left stuck, both mounts unmounted at once, and Rocky was down
about four minutes ([record](results/20261120-zq3-r16/README.md)).
Both fixes are merged (re4 for the guest kernel, qe4 for the slot budget,
now 24), and the whole package was rebuilt for zq3-r17 (`f614d52a…`,
kernel build ID `360fbc6d…`, daemon `85900893…`): when the daemon says
"full", the kernel now lets go of its lease and asks again only after
releases have been tidied up. The daemon was also rebuilt with a faster
journal check (te4), so its bytes are new and must pass the f3 self-check
again. The patched bhyve was rebuilt on f3 under the updated build guard
and came out byte-identical; the window test files were rebuilt with the
daemon.
The seventeenth attempt (zq3-r17) passed the setup, and the new daemon
passed the f3 self-check. The slot shortage was gone: m0 was admitted,
and m1's top folder opened too. Asking for m1's folder details then
failed. Each open waits out a routine pause on both mounts, which made
every open take 10 to 12 seconds. When m1's request was finally granted at
the end of such a pause, the answer arrived while m1's kernel was still
finishing that same pause. The kernel checked the (correct) answer
against its not-yet-updated state, treated it as untrustworthy and shut
the mount down ("key rejected"). It is a timing race in older code, not
caused by the new retry fix, which never had to run. The fix is for the
kernel to wait until it has caught up and ask again, instead of giving up.
Nothing was left stuck, both mounts unmounted, and Rocky was down about
four minutes ([record](results/20261120-zq3-r17/README.md)).
That fix is merged (2f4), and the package was rebuilt for zq3-r18
(`b2a4f69e…`, kernel build ID `020acb2e…`, daemon `086d7cde…`): the
kernel now waits until it has caught up and asks again. The daemon was
rebuilt too: a clean read-only lease is now released without a pause
(je4), the daemon reports its recent pauses (ce4), and a mismatch that
only concerns one mount's pin pauses only that mount (e84). Its bytes are
new, so they must pass the f3 self-check again. The patched bhyve is
reused unchanged; the window test files were rebuilt with the daemon.

In zq3-r18 that fix worked: T1 got past admission for the first time, in
7 s. It then failed on its first directory, because the guest kernel
refused to change a file's owner (fchown answered "operation not
supported"): every ownership change also asks to clear the set-user-ID
bits, and the kernel rejected that part instead of handling it (R18-1,
[record](results/20261121-zq3-r18/README.md)). That fix is merged (vf4),
and the package was rebuilt for zq3-r19 (`09acd09d…`, kernel build ID
`e3d474df…`, daemon `bb4ad73c…`). The daemon was rebuilt too: a pause for
a mismatched view now covers only the asking mount when no other mount
holds or is opening a view (wf4). Its bytes are new, so they must pass the
f3 self-check again. The patched bhyve is again reused unchanged; the
window test files were rebuilt with the daemon.

In zq3-r19 those fixes worked: T1 got further than in any earlier run. It
then failed its first access check, because the guest kernel gave up too
early: while the guest itself was busy cleaning up old views, it counted
that as the host saying "not now", and after a few such counts it answered
"try again" (EAGAIN) (R19-1, [record](results/20261121-zq3-r19/README.md)).
That fix is merged (1h4): the guest now waits for its own cleanup instead
of counting it. T1 also needs the guest to keep looking at files after its
own changes without a full pause of both mounts (xf4): the host can now
hand a mount with no cached data the newest view directly (3h4), and the
guest asks for that and takes it (4h4). The package was rebuilt for zq3-r20
(`b37bcb06…`, kernel build ID `b4d6cd69…`, daemon `c04c519f…`). The
daemon's bytes are new, so they must pass the f3 self-check again. The
patched bhyve is again reused unchanged; the window test files were rebuilt
with the daemon.

In zq3-r20 1h4 worked: the guest waited for its own cleanup and never gave
up with "try again". T1 then failed its first access check for a new
reason: a second user may look inside a folder below the private test root,
but the host also demanded permission to search every folder above it, so it
answered "permission denied" (EACCES) (R20-1,
[record](results/20261122-zq3-r20/README.md)). The guest also never asked
for xf4's shortcut, because it treated every file it had looked at as cached
data, not only files mapped into memory. Both are fixed: the host now checks
only that the folders above are still the same ones (sj4), and the guest
counts only mapped files (tj4). The patched bhyve was rebuilt as well: when
its backend is briefly busy at startup it now waits instead of shutting
itself down (9h4). The package was rebuilt for zq3-r21 (`1428d4db…`, kernel build
ID `f9518177…`, daemon `013515a8…`, bhyve `368a021d…`). The daemon's bytes are new, so they must
pass the f3 self-check again; the window test files were rebuilt with the
daemon.

That package never ran. Before zq3-r21, several more fixes landed on main:
the guest can now ask for a file's details through an open file even after
the file was renamed or deleted (s64, the `hfs_fdattr` mount option, needed
in the guest, the patched bhyve and the host), a blocked session hands back
its unused reservations (hh4), and a few smaller guest and host fixes (dh4,
vj4, 5f4, wj4). So the package was rebuilt again on 2026-11-24 for the run
planned on 2026-11-25 (`f21450ec…`, kernel build ID `bd4fa753…`, daemon
`c7b89648…`, bhyve `8cadae40…`). It is the first package allowed to mount
with `hfs_fdattr`. The laptop had moved to Fedora 45 that day, so it is also
the first package built with the newer compilers (Go 1.27.4 instead of
1.26.10); the daemon must again pass the f3 self-check.

zq3-r21 ran that package on 2026-11-26. The daemon passed the f3
self-check, and both mounts came up with `hfs_fdattr`. The first test, T1,
then failed: the guest ran out of its shared byte budget (ENOSPC). One
mount still held finished requests that could have been handed back, but
the guest only ever cleaned up the session that was asking, and it charged
the bigger reply buffers without cleaning up first. 6m4 fixed this in the
guest kernel: it now cleans up across all mounts before it gives up, then
retries once. Only the kernel changed, so on 2026-11-26 the package was
rebuilt for zq3-r22 with just a new kernel (`2c85b230…`, kernel build ID
`c34dc6fb…`). The daemon (`c7b89648…`, which already passed the self-check)
and bhyve (`8cadae40…`) are the same files as before.

zq3-r22 ran that package on 2026-11-26. T1 failed again with ENOSPC, but
for a different reason. One mount asked the daemon to hand back a finished
view while another program still watched the same files. The daemon said
"not now" in a way nobody ever answered, so the mount waited 30 s while it
held its cleanup lock, and the file create behind it ran out of space. km4
fixed this in the daemon, which now answers "blocked, try later" at once.
It also added a log line to the guest kernel each time the kernel cleans up
and retries. Both parts changed, so on 2026-11-26 the package was rebuilt
for zq3-r23 with a new kernel and a new daemon (`21c49a55…`, kernel build ID
`2435216f…`, daemon `43238fe9…`). bhyve (`8cadae40…`) is the same file as
before. The new daemon must pass the f3 self-check again.

zq3-r23 ran that package on 2026-11-27. The daemon passed its self-check
and the create that failed in r22 now worked, but T1 still failed with
ENOSPC, one step later: a child process with 1024 groups could not open a
file. Two clean-up rounds ran on the same mount at almost the same moment.
The second one waited for the first, which handed back the space, and then
found nothing left to hand back itself, so it gave up although the space
was free again. 9n4 fixed this in the guest kernel: a round that waited
for another round that freed space now retries once too. The log line also
says which budget (ordinary or control) ran short and how full it was.
Only the kernel changed, so on 2026-11-27 the package was rebuilt for
zq3-r24 with just a new kernel (`c9500232…`, kernel build ID `8ce8bd6e…`). The
daemon (`43238fe9…`, which passed the self-check in r23) and bhyve
(`8cadae40…`) are the same files as before.

zq3-r24 ran that package on 2026-11-27, and T1 failed the same way again.
This time the retry ran but could not help: the mount's control budget was
98% full. It was held by "release tickets", one per lease the processes had
already given back, each about 25 MiB, which the kernel never offered for
clean-up. The ticket that failed belonged to a lease the host had already
granted, so the host kept that lease forever, and because one lease of the
mount was still active, the daemon then refused every clean-up of the
mount. gn4 fixed both sides. The guest kernel now reserves a lease's
release ticket before it asks for the lease, so a full budget refuses the
request cleanly, and a clean-up round now also hands back released view
tickets. The daemon now refuses a clean-up only when the active lease
belongs to the same set of credentials. Both parts changed, so on
2026-11-27 the package was rebuilt for zq3-r25 with a new kernel and a new
daemon (`a3eac923…`, kernel build ID `8c70915f…`, daemon `43414d7f…`).
bhyve (`8cadae40…`) is the same file as before.

zq3-r25 ran that package on 2026-11-27. The new daemon passed the f3
self-check, and T1 got further than ever: every file operation of the test
worked, the 1024-group child included. Then the probe's final listing of
what it had created failed with ENOSPC, again on a full control budget.
This time the budget was held by 13 release tickets of leases the test had
already given back. The daemon refused to clean them up because the same
process always still held one other lease (the guest gives a lease back a
moment later, in the background). hp4 changed the daemon to look at each
ticket instead: it now refuses a clean-up only for a ticket whose lease is
still active. The guest patches changed only in their comments. So on
2026-11-27 the package was rebuilt for zq3-r26 with a new daemon
(`80cd01bb…`, daemon `024528a4…`) and a kernel rebuilt from the updated
patches (kernel build ID `899cc101…`: only one stored line number differs
from the r25 kernel, so its hashes changed too). bhyve (`8cadae40…`) is
the same file as before.

zq3-r26 ran that package on 2026-11-28. The new daemon passed the f3
self-check, and the R25-1 problem was gone: every probe step and every
check of the created files passed. Then the probe's final listing of a
directory failed with "permission denied". It was the first time any run
listed a directory through the new filesystem. The host had sent the
listing without the directory's own attributes, which the guest needs and
checks first, so the guest rejected the reply as malformed and stopped
using that mount. zp4 changed the host to always send them, and to refuse
to send a listing without them. The guest did not change. So on
2026-11-28 the package was rebuilt for zq3-r27 with a new daemon
(`63b9060b…`, daemon `3e7dc2a2…`). The kernel was rebuilt too, only because
the build recipe changed (yp4: a timed-out build step now cleans up all its
helper processes); it came out byte for byte the same as before (kernel
build ID `899cc101…`). bhyve (`8cadae40…`) is the same file as before.

zq3-r27 ran that package on 2026-11-28. The new daemon passed the f3
self-check, and for the first time the whole guest probe of the first test
passed, the directory listing included. Then the tool that compares the
host's state before and after the test refused: it expected a counter
(the domain fence) to stay the same, but recalls inside the test raise it
by design. 2q4 changed that tool (`correlate.py`, not part of the
package) to accept a rise that the completed recalls explain exactly. The
run also showed one avoidable recall: the guest asked the host to move its
view forward, the answer arrived after the view had been reinstalled, and
the guest then stopped asking for that move. 3q4 and 5q4 changed the
guest to ask again when the view moved (or left its live state) since it
looked. Separately, 1q4 and 7q4 changed the host so that a directory
listing it cannot send ends at once with an I/O error, instead of leaving
the guest waiting 30 seconds. So on 2026-11-28 the package was rebuilt for
zq3-r28 with a new kernel and a new daemon (`86bc0cb7…`, kernel build
ID `1817bbb3…`, daemon `6d8719af…`). bhyve (`8cadae40…`) is the same
file as before. That daemon passed the f3 self-check in zq3-r28.

zq3-r28 (2026-11-30) got T1 to T4 through for the first time. Then, in
T6, a reservation on one mount's ordinary lane failed with 501 of 512
slots in use and the mount blocked (R28-1); after the guard stopped the
run, the exporter answered with the wrong error (R28-5). 8r4, kt4/et4 and
at4 changed the guest so that finished packages give their slots back and
every grant pays for its own cleanup in advance; jt4 lets the host reuse
a finished process's lock state; br4 makes the exporter answer
"unavailable". So on 2026-12-05 all three parts were rebuilt for zq3-r29
(`f4669d5f…`, kernel build ID `162a8334…`, daemon `1ff46ea3…`, bhyve
`4be8a0b9…`, built on f3). That daemon and bhyve passed the f3
self-check in zq3-r29.

zq3-r29 (2026-12-06) passed T1 and released it, the first case ever
released. Then T2's `msync` timed out: the host had left a write of the
recall's drain phase parked for good, so the recall never finished
(R29-4). ou4 fixed that in the daemon. Other fixes since then let the
host reuse the credential rows of finished processes (rt4), keep room
in the volume's byte budget for releases (mv4, sv4) and bound a
session's view families (uv4); in the guest, cached names no longer
hold slots (bt4), finished processes' records are released (ct4) and a
refused wait is retried (bu4). So on 2026-12-11 the kernel and the
daemon were rebuilt for zq3-r30 (`3b349df5…`, kernel build ID
`d121fed2…`, daemon `26d1f3a7…`); bhyve (`4be8a0b9…`) is the same file as
before. That daemon passed the f3 self-check in zq3-r30.

zq3-r30 (2026-12-11) passed T1 to T4 and released them, T2 among them.
A mistake in the run's prepared files then left three later tests
without their request files, so T6 to T11 did not run. The run also
measured the test kernel's timer ticks: they came at only 68 to 95
percent of the expected rate, so every guest timeout lasted longer than
written (R30-3). 1y4 changed the kernel's configuration so that it
computes its time from the clock instead of counting ticks. So on
2026-12-11 the kernel was rebuilt for zq3-r31 (`b30c2d27…`, kernel build
ID `feefd6ba…`). The daemon was rebuilt too and came out as the same
file as before (`26d1f3a7…`); bhyve (`4be8a0b9…`) is also the same file.
zq3-r31 (2026-12-12) passed T1; T2 failed because one failed check
of the test machine's state (a guest phase probe) shut the test machine
out for the rest of the run, and nothing recorded why the check failed
(R31-1). by4 records why such a check fails and cy4 retries a check that
did not run once, within the time left. So on 2026-12-12 only the
daemon was rebuilt for zq3-r32 (`349e7ec8…`, daemon `b7b884b6…`); the
kernel (`feefd6ba…`) and bhyve (`4be8a0b9…`) are the same files as in
zq3-r31. The zq3 settings on `main` now also turn on the live
view-family bound (92), so zq3-r32 is the first run in that mode.
zq3-r34 (2026-12-14) passed T1; T2's test itself passed, but the
clean-up of its files failed with "try again" (`EAGAIN`) on a file
status call, and nothing on the host side recorded why (R34-1, cause
unproven). 225 makes the daemon record when it holds a call back behind
another of the same session, so a repeat can be attributed, and 825
lets the daemon's check of the test machine's state ride out a short
pause. So on 2026-12-14 only the daemon was rebuilt for zq3-r35
(`9d4d5af8…`, daemon `dd18f811…`); the kernel and bhyve were again the
same files. zq3-r35 to zq3-r37 ran it. On 2026-12-15 the test kernel was
rebuilt for the next run (`8a8770b9…`, task 735): it now has the kernel
features T7's container needs (a25) and prints a line for every silent
"try again" exit (z25), and the daemon was rebuilt with it (`8c936d1e…`).
bhyve is again the same file. zq3-r38 ran it (2026-12-16): T1-T4 and
T8 passed, but a recall stayed open because the blocked m0 could not
answer it, so T9 and T10 could not finish (R38-3). On 2026-12-16 only the
daemon was rebuilt for the next run (`9cd7f951…`, daemon `597d6ad7…`,
task y35): it now fences a silent session out of a recall after 60 s
instead of waiting for it forever (w35), and shows a short summary of
each lease in its evidence (x35). The kernel and bhyve are the r38 files
again. zq3-r39 and zq3-r40 ran it. On 2026-12-17 all three parts were
rebuilt for the d45 recall timing diagnostic (`88f79061…`, task j45): the
guest kernel and bhyve now keep timing records of each recall phase (f45),
and the daemon reports recall timings in OBSERVE (c45) and hashes less per
operation (g45). It is the package now allowed to mount with `hfs_fdattr`;
nothing of it has booted yet.

Still true: nothing has been tested on the real f3 or Rocky; the page-table
pinning checks cannot run at all yet; and the run is driven step by step with a
written record of every step, not by a fully automatic runner. Right before the
run, fresh read-only facts are collected and the exact file hashes are filled
into the plan; you then get the final plan to approve.

## The decisions you need to make

Please answer each with yes or no:

1. **Rocky downtime:** may Rocky be stopped for about an hour (estimated up to
   75 minutes from the shutdown, not a hard limit; longer if something needs
   inspecting)?
2. **Test files on f3:** may the test programs be copied into a private
   `/var/tmp` folder on f3?
3. **Test kernel on Rocky:** may a test kernel be installed on Rocky's disk and
   selected for a one-time boot right before the shutdown, with the normal
   kernel kept as the default? This includes the recovery after an early stop:
   one boot of the test kernel under Rocky's normal settings, then a clean
   reboot into the normal kernel. (Or would you rather pick the normal kernel
   by hand on the VNC console in that case?)
4. **Remove afterwards:** should the test kernel be removed after the run (yes)
   or kept for future reruns (no)?
5. **Rocky under the daemon:** may the daemon start Rocky itself once, with
   6 GiB and a temporary network port, instead of the usual way?
6. **f3 kernel modules:** may `fdescfs` and `fusefs` be loaded on f3 and stay
   loaded until f3's next reboot, with a temporary `/dev/fd` mount during the run?
7. **Throwaway SSH key:** may a run-only key be created on f3 and allowed into
   Rocky's root account (restricted, removed afterwards)?
8. **Signing key:** the daemon needs signatures from the operator key
   (`2f6d909c…`). Do you want to run the signing step yourself, or allow the
   agent to use that key file during the run (tell us where it is)?
9. **Signing twice within two minutes:** during startup the daemon waits at
   most 120 seconds, and the operator key has to sign twice in that time (the
   commands are printed and can be prepared in advance). Is that workable for
   you, or should the agent sign with the key file you point it to (question 8)?
10. **Root helper on f3:** the startup script runs its f3 steps through a
    `doas` rule for `python3.12 -I -B -c`, which in practice means unrestricted
    root for your user on f3 during the run. May that rule be added for the run
    (and removed afterwards)?

Already settled by your earlier "defaults are fine": the pod test uses the
installed `podman`/`crun` with a container built only from Rocky's own files
(no downloads), and the w24 guest test counts as a normal lab action.
