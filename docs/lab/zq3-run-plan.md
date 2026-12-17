# zq3 proposed run plan: one disposable real-daemon retained-9p run

[Plain-language summary](zq3-plan-summary.md) ·
[Base gate assessment](Real-daemon-9p-base-gate.md) ·
[Descriptor window](Descriptor-execution-window.md) ·
[Deployment gates](../Deployment-tests.md) ·
[Probe tools](../../tools/lab/retained9p/README.md)

**Status: proposal only, not executable yet.** This document gives the exact
shape of one disposable run of the real single-node HomelabFS daemon behind
`Rocky -> virtio-9p -> f3 host FUSE`. It grants no authority. Paul's explicit
approval of a *filled* version of this plan (exact hashes, run ID and fresh
facts) is needed before anything in section (A) happens. Several scripts that
the phases name do not exist yet; they are listed in
[Implementation gaps](#implementation-gaps) and marked **GAP** inline. No phase
may run with a gap substituted by improvised commands.

Prepared 2026-11-08 from `main` `8d2269f` (task zq3). Nothing in this
preparation used SSH, the lab, a VM, a mount or a private key.

**View-family live mode (task tx4, vv4 S6, 2026-12-11).** The zq3 spec on
`main` (`internal/runtimeprep/testdata/zq3-spec.json`) now signs
`Views.LiveFamilies` 92. The NEXT candidate built from `main` after this
change runs live mode and needs a rebuilt guest kernel and host (daemon
with vv4 S2/S3 and the N3 fix, guest with S4); what its run must observe is
in [internal/runtimeprep/README.md](../../internal/runtimeprep/README.md#live-mode-in-the-lab-what-the-first-run-must-observe-vv4-s6).
The r31 candidate and its filled plan, built from the older `main`
`bf7cfd2`, stay legacy mode and are unaffected.

## Pinned inputs

| Input | Value |
|---|---|
| Run ID | `zq3-r1` (guest/controller regex `[a-z0-9][a-z0-9-]{0,23}`); a retry gets a new ID |
| Candidate | `/home/paul/tmp/claude/hfs-xz3-20261217-d45/package` (d45 rebuild for the d45 recall timing diagnostic, task j45, built 2026-12-17, [evidence](../../tools/integration/artifacts/evidence/xz3-20261217-d45/README.md)), manifest SHA256 `88f79061489ab26150d1bc2c96dbd6457d11b974a66407046a49884efa900a0d`, source checkout and repository baseline `80288f3739257c6f82ab72f7f080e63971a4a3d9` (no `inputs/repository-changes.patch`, no unmerged branch). All three parts are new: the guest kernel (`eb36cc33…`, f45 patches 0004 and 0005: recall timing records and `/sys/kernel/homelabfs/recall_timing_v1`), the exporter (`05d73364…`, f45 `forwarder/timing`) and the daemon (`6a367461…`, c45, g45 and 6z4's off-by-default R20 wiring). Nothing is booted: the guest file is first read in the d45 window's Phase 9 and the daemon still needs the f3 observer check. The previous r39 rebuild `9cd7f951…` is superseded. Its row as it stood: `/home/paul/tmp/claude/hfs-xz3-20261216-r39/package` (r39 rebuild, run in zq3-r39, task y35, built 2026-12-16, [evidence](../../tools/integration/artifacts/evidence/xz3-20261216-r39/README.md)), manifest SHA256 `9cd7f9511f3c48b450f07751624fc377ffbff3ccb6c2334b3471a9ed4f55b716`, source checkout and repository baseline `1a9c605ba14f573ecbd6ab8abc2366f0feee49fd` (no `inputs/repository-changes.patch`, no unmerged branch). Only the CGO daemon has new bytes (row below: `597d6ad7…` adds w35's recall fence of a silent observer for R38-3, x35's lease summary in OBSERVE and 435's off-by-default R11 serve path). The guest kernel (`04b09fb2…`, booted in zq3-r38) and the exporter are reused byte for byte from the r38 rebuild. zq3-r39 (2026-12-16) qualified and ran its daemon ([record](results/20261216-zq3-r39/README.md)): T1-T4, T8, T9, T10 and T11 (weaker) as expected, T7 failed on R39-1 (harness), T6 unrun. The previous r38 rebuild `8a8770b9…` (source `43fbbcf5`, [evidence](../../tools/integration/artifacts/evidence/xz3-20261215-r38/README.md), now superseded): zq3-r38 ran it ([record](results/20261216-zq3-r38/README.md)); T1-T4 and T8 passed, T7 failed on its pod harness (R38-1) and T9 came out `inconsistent` behind an open ALL-scope recall that the blocked m0 could not ACK (R38-3). Before that run, its kernel and daemon were new: the kernel added a25's config (`BPF_SYSCALL`, `CGROUP_BPF`, `CGROUP_DEVICE` for T7's pod; `POD_REQUIRED`) and z25's eagain-exit kernel line (patches 0003 and 0004); the daemon `8c936d1e…` added e25 and linked the off-by-default R10/R11 wiring. Its `controlled_received --scenario both` run failed once, in scenario `et4`, on z25's `et4_test.inc:685` assertion The cause was the assertion's 1000 ms bound, which also timed the real host LOOKUP (about 400 ms unloaded, 1.8 s on a busy host); task c35 split it into three named asserts with a 10 s bound (a third of the recall wait), and the clean rerun of `--scenario both` passed on 2026-12-16 (33 of 33, rc 0). The test file is not in the package, so the candidate stays the same. Its `object-check` suite also failed once, on a harness race in `linux9p/build.py`'s `tree_bytes()` (fixed by task d35), and passed on retry. The previous r35 rebuild `9d4d5af8…` (source `5ecabfd8`, [evidence](../../tools/integration/artifacts/evidence/xz3-20261214-r35/README.md), now superseded): zq3-r35 to zq3-r37 ran it; zq3-r36 set the high-water mark (T1-T4, T6, T8-T10) and zq3-r37 stopped at T1 on a guest `EAGAIN` (R37-1, [record](results/20261215-zq3-r37/README.md)). In it only the CGO daemon had new bytes (`dd18f811…`, row below: 225's Reserve hold evidence and 825's probe keepalive); the guest kernel and the exporter are the r31 rebuild's, reused byte for byte for the second time, because nothing they are built from changed since `bf7cfd2`. The zq3 spec signs `LiveFamilies` 92 (tx4), as since zq3-r32. The previous r32 rebuild `349e7ec8…` (source `e3440e6`, [evidence](../../tools/integration/artifacts/evidence/xz3-20261212-r32/README.md), now superseded): zq3-r33 and zq3-r34 ran it on 2026-12-13 and 2026-12-14 ([r34 record](results/20261214-zq3-r34/README.md)): its daemon `b7b884b6…` was qualified in both runs, T1 passed, was correlated and released in both, zq3-r33's T2 lost its guest SSH session (R33-1, y15), and zq3-r34's T2 case passed and was correlated but its release failed `EAGAIN` at the payload `stat` (R34-1, cause unproven, [note](R34-1-release-eagain.md)). The previous r31 rebuild `b30c2d27…` (source `bf7cfd2`, [evidence](../../tools/integration/artifacts/evidence/xz3-20261211-r31/README.md), now superseded): zq3-r31 ran it on 2026-12-12 ([record](results/20261212-zq3-r31/README.md)): its daemon was qualified again, T1 passed, was correlated and released, T2 `sync` failed when the host refused both DRAINED VIEW_ACKs of an ALL-scope recall (R31-1), so T3 to T11 did not run, and the guest's ticks measured 1.0000 of HZ. zq3-r30 ran the r30 rebuild `3b349df5…` (`31e7803`, [record](results/20261211-zq3-r30/README.md)): its daemon was qualified, T1 to T4 passed, were correlated and released (T2 `sync` among them: R29-4 is fixed), a fill defect left T6 to T11 unrun (R30-1), and the guest's ticks measured slow, 0.68 to 0.95 of HZ (R30-3). Only the guest kernel has new bytes. It is built from 1y4's `kernel.config` (`CONFIG_NO_HZ_IDLE=y` and `CONFIG_HIGH_RES_TIMERS=y`: a one-shot tick, so jiffies are computed from the clocksource; zq3-r30 R30-3), rx4 (the guest parses an optional `LiveFamilies` bound and counts live families; the zq3 spec at `bf7cfd2` sets none, so its enrollments stay legacy and byte-identical) and zx4 (`hfs_artifact_mount` split, no behaviour change), with rx4 and zx4 in patches 0003, 0004 and 0005 (GNU build ID `feefd6ba…`, `bzImage` `c95c5de8…`, `vmlinux` `5d5eca9c…`, `System.map` `0a848d37…`, `Module.symvers` `32929a84…`, `config` `1a4d2db1…`; two builds at the same O path were identical; the five modules have new bytes, and `modules.order` and `modules.builtin*` are byte-identical to `3b349df5…`). The CGO daemon was rebuilt from `bf7cfd2` and came out byte-identical to `3b349df5…`'s (`26d1f3a7…`: between the two commits only Go tests and docs changed in what it links); the window artifacts were rebuilt with it. The br4 exporter `4be8a0b9…` is reused byte for byte. `3b349df5…` is now superseded. The new candidate is the `controller.FD_ATTR` candidate (s64 in kernel, exporter and daemon). History of the r30 rebuild `3b349df5…` ([evidence](../../tools/integration/artifacts/evidence/xz3-20261211-r30/README.md), baseline `31e7803`, built 2026-12-11 at `/home/paul/tmp/claude/hfs-xz3-20261211-r30/package`): zq3-r29 ran the r29 rebuild `f4669d5f…` (`3564a52`, [record](results/20261206-zq3-r29/README.md)): its daemon and exporter were qualified, T1 passed, was correlated and released, then T2's `msync(MS_SYNC)` ended ETIMEDOUT behind an ALL-scope recall that stayed in DRAIN (R29-4), which stopped the matrix. The guest kernel and the daemon were rebuilt. The kernel carries dt4 (the charge-pressure lines show Received credits), bu4 (the poll worker retries a VIEW_WAIT refused before it was sent), bt4 (an unused dentry is dropped, so it holds no PATH token), ct4 (idle view families and exited process records are released at each retirement round) and sv4 (a FORGET refused `NoSpace` does not block the mount) in patches 0003, 0004 and 0005 (GNU build ID `d121fed2…`, `bzImage` `92901308…`, `vmlinux` `e7cb95ed…`, `System.map` `c7b3ce62…`, `Module.symvers` `0d3da615…`; two builds at the same O path were identical; `config` and the five modules are byte-identical to `f4669d5f…`). The CGO daemon was rebuilt as `26d1f3a7…` for ou4 (a bound DRAIN_WRITE parked on would-block resumes under QUERY; zq3-r29 R29-4), rt4/8u4/tv4 (an exited process's credential rows recycle), mv4/sv4 (`SourceBytes` keeps a reserve for pin releases), uv4 (the host bounds a session's view families) and px4's optional `LiveFamilies` bound (no zq3 spec of that candidate sets it), with the window artifacts. The br4 exporter `4be8a0b9…` is reused byte for byte from `f4669d5f…`. `f4669d5f…` is now superseded. The new candidate is the `controller.FD_ATTR` candidate (s64 in kernel, exporter and daemon). History of the r29 rebuild `f4669d5f…` ([evidence](../../tools/integration/artifacts/evidence/xz3-20261205-r29/README.md), baseline `3564a52`, built 2026-12-05 at `/home/paul/tmp/claude/hfs-xz3-20261205-r29/package`): zq3-r28 ran the r28 rebuild `86bc0cb7…` (`64a9e58`): T1 to T4 passed, were correlated and released, then during T6 a charge on m0's guest ordinary lane failed at 501 of 512 slots and m0 blocked (R28-1), the lock probe lost its report (R28-2, a tooling fix: 9r4), m1 blocked with exporter ERROR 2 after the guard's stop (R28-5) and the main evidence archive was cut short (R28-6, a tooling fix: br4's `evtar`/`evcheck`/`evretry`). All three parts were rebuilt. The guest kernel carries 8r4 (a closed completion package returns its unused slots), kt4/et4 (every grant prepays its cleanup units, a per-mount overflow pool, a 48-claim guest window) and at4 (a walk dentry's PATH token is forgotten when the dentry dies) in patches 0002, 0003 and 0005 (GNU build ID `162a8334…`, `bzImage` `c3148d83…`, `vmlinux` `4ffe2453…`, `System.map` `4a12b997…`, `Module.symvers` `3e0cd91f…`; two builds at the same O path were identical; `config` and the five modules are byte-identical to `86bc0cb7…`). The CGO daemon was rebuilt as `1ff46ea3…` (jt4 recycles a process's lock owner and close sequences at an OK `PROCESS_EXIT`, kt4's host claim-window checks, and the Go module path moved to `git.buetow.org/homelabfs`) with the window artifacts. The exporter was rebuilt on f3 as `4be8a0b9…` for br4 (an inner endpoint refusal is answered `UNAVAILABLE`) under 4u4's guard. `86bc0cb7…` is now refused as superseded. The new candidate is the `controller.FD_ATTR` candidate (s64 in kernel, exporter and daemon). History of the r28 rebuild `86bc0cb7…` ([evidence](../../tools/integration/artifacts/evidence/xz3-20261128-r28/README.md), baseline `64a9e58`): zq3-r27 ran the r27 rebuild `63b9060b…` (`0795549`): T1's whole guest probe passed, including the inventory `listdir` (zp4 worked), then `correlate.py` refused the case because in-case recalls had raised m0's domain fence (R27-1, a tooling fix: 2q4 changed `tools/lab/retained9p/correlate.py`, which is not package content), and T1 paid one `EXPECTED_TARGET` recall after an advance refused across a reinstall (R27-2). 3q4 and 5q4 (R27-2) changed guest patch 0004 (`hfs_mmap.c`: an advance refused after a reinstall since the capture, or while the view left LIVE, is requested again; only a refusal on a LIVE, unmoved view sets `no_advance`), so the guest kernel was rebuilt (GNU build ID `1817bbb3…`, `bzImage` `cc8ad991…`, `vmlinux` `ef427aba…`, `System.map` `dd24f024…`; two builds at the same O path were identical; `config`, `Module.symvers` and the five modules are byte-identical to `63b9060b…`). 1q4 and 7q4 changed the CGO daemon, rebuilt as `6d8719af…` (every READDIR page refusal in `guestbridge.result` is a definite `ResultRefusal` with code IO, checked on the whole page before any grant is issued, and `controlledvalidation` ends the claim TERMINAL with code IO instead of leaving it RESERVED at stage PREPARING) with the window artifacts. The exporter `8cadae40…` is reused byte for byte from `63b9060b…`, which is now refused as superseded. It is the `controller.FD_ATTR` candidate (s64 in kernel, exporter and daemon), so a plan may ask for `hfs_fdattr` mounts. In `63b9060b…` zp4 (zq3-r26 R26-1: every T1 probe step and every retention `lstat` passed, but the inventory's `listdir` of the leaf failed EACCES because the host's READDIR page carried `"attributes": null`, so the guest refused it as a malformed READDIR page (-71) and blocked m0) changed the CGO daemon, rebuilt as `3e7dc2a2…` (`observeView` sets the listed directory's attributes from the same cut; `guestbridge.result` refuses a READDIR outcome without them; passed the f3 observer check in zq3-r27, pid 38073) with the window artifacts. The guest patches did not change, but yp4 changed `tools/integration/artifacts/kernel.py` (a timed-out stage's whole `make` process group is killed and reaped), whose digest the kernel package records and `assemble.py` checks, so the guest kernel was rebuilt with it: two builds at the same O path reproduced the r26 image byte for byte (GNU build ID `899cc101…`; `vmlinux`, `bzImage`, `System.map`, `config`, `Module.symvers` and the five modules equal `80cd01bb…`'s). Its exporter was reused byte for byte from the r26 rebuild `80cd01bb…` (`9994339`, run in zq3-r26), also superseded. In `80cd01bb…` hp4 (zq3-r25 R25-1: every T1 probe syscall passed, but the retention inventory's `lstat` failed ENOSPC with m0's control lane 98% full of 13 answered VIEW_RELEASE tickets of the T1 process, whose VIEW_RETIRE the gn4 daemon answered BLOCKED because the process always held another observation lease) changed the CGO daemon, rebuilt as `024528a4…` (`retirementBlocked` and `checkRetire` refuse only a range holding the GRANTED acquisition of a still active lease; passed the f3 observer check in zq3-r26) with the window artifacts, and only comments in the guest patches 0003/0004, so the guest kernel was rebuilt for the new source pin (GNU build ID `899cc101…`; it differs from the r25 build `8c70915f…` only in one `__bug_table` line number and the build ID note; `System.map`, `config`, `Module.symvers` and the five modules are byte-identical to `a3eac923…`); the exporter was reused byte for byte from the r25 rebuild `a3eac923…` (`e9ae706`, run in zq3-r25), also superseded. In `a3eac923…` gn4 (zq3-r24 R24-1: T1's 1024-group access child's open failed ENOSPC again with m0's control lane 98% full of released but unretired VIEW_RELEASE tickets; the failing charge was a release ticket charged after its VIEW_ACQUIRE was granted, which stranded a host lease, and the km4 daemon's domain-wide `checkRetire` then answered every later VIEW_RETIRE of m0 BLOCKED) changed two parts, both rebuilt: the guest kernel (GNU build ID `8c70915f…`; patches 0003/0004: `hfs_lease_acquire_ex` charges the lease's control release ticket before the VIEW_ACQUIRE is sent, `hfs_retire_shared` also runs `hfs_view_retire` on the caller's session, and a retry that fails again is logged) and the CGO daemon `43414d7f…` (`checkRetire` refuses for an active lease only when it carries the retiring family's credentials; passed the f3 observer check in zq3-r25) with the window artifacts; the exporter was reused byte for byte from the r24 rebuild `c9500232…` (`f6119d5`, baseline `21d8478`, run in zq3-r24), also superseded. In `c9500232…` only the guest kernel was rebuilt (GNU build ID `8ce8bd6e…`), for 9n4 (zq3-r23 R23-1: T1's 1024-group access child's open failed ENOSPC after its km4 retire round waited out a concurrent round on the same session that freed the requests, then found nothing left to retire, -11): `hfs_retire` advances a retirement generation, a charge whose own round freed nothing but saw the generation move earns the one retry, and the retire line names the lane and its usage. The CGO daemon `43238fe9…` (passed the f3 observer check in zq3-r23 and zq3-r24), the window artifacts and the exporter `8cadae40…` were reused byte for byte from the r23 rebuild `21c49a55…` (`21d8478`, run in zq3-r23), also superseded. In `21c49a55…` km4 (zq3-r22 R22-1: T1's create failed ENOSPC after m0 blocked on an unanswered VIEW_RETIRE, -110) changed two parts, both rebuilt: the CGO daemon `43238fe9…` (a domain-wide VIEW_RETIRE refusal beside another process's observation lease is `viewcontrol.ErrRetirementHeld`, answered BLOCKED instead of never) with the window artifacts, and the guest kernel (GNU build ID `2435216f…`; patch 0003: `hfs_retire_shared` logs each 6m4 retire-and-retry round, rate-limited); the exporter was reused byte for byte from the r22 rebuild `2c85b230…` (`de9df35`, baseline `3081d31`, run in zq3-r22), also superseded. In `2c85b230…` only the guest kernel was rebuilt (GNU build ID `c34dc6fb…`), for 6m4: a call's transport reservation and completion package, and a view ticket's reservation, family credit and view package, are charged as one attempt, and on ENOSPC/EAGAIN the guest retires every session of the provider and retries once (zq3-r21 R21-1: T1's fchmod failed ENOSPC and both sessions blocked); the CGO daemon `c7b89648…`, the window artifacts and the exporter were reused byte for byte from the second r21 rebuild `f21450ec…` (`3081d31`, run in zq3-r21), also superseded. In `f21450ec…` the guest kernel, the daemon and the exporter were rebuilt, on the Fedora 45 toolchain (go1.27.4, binutils 2.47, clang 23) unlike every earlier candidate, and the first r21 rebuild `1428d4db…` (`91b9ee1`, never run) was refused as superseded. The guest kernel was rebuilt for the guest merges since 91b9ee1 (patches 0002-0005): s64 (GETATTR/SETATTR through the open file description behind the `hfs_fdattr` mount option), hh4 (a blocked session ABANDONs its stranded never-prepared claims), dh4 (a blocked session's DRAIN_WRITE and GAP_RESOLVE are exempt from the poll halt), 5f4 (a stop wakes the view waits), kn1 (tg4 ATTR_TOUCH, ch4 advance error mapping, wj4 items 2-4) and wj4 item 1 (the mmapped mark ends with the last VMA and an empty page cache, so a view becomes cacheless again and the xf4 advance can fire), built with the Fedora 45 binutils 2.47 on top of tj4 (the cacheless test counts only mmapped inodes, so a mount with registered roots can send the xf4 advance; in zq3-r20 it was never sent) on top of 1h4 (a BLOCKED for the expected target is re-checked after a reinstall, and a busy local retirement round is waited for instead of being counted against the re4 retry cap; zq3-r19 R19-1) and 4h4 (xf4 step B: a cacheless observation asks for an advance and adopts the host's current target under a bounded re-check, else releases the grant unadopted, `-EXDEV`), vf4 (`hfs_setattr` accepts the `ATTR_KILL_*` bits every chown/fchown of a regular file carries, so fchown no longer fails `EOPNOTSUPP`; dentry ops are set once; link and the create EEXIST path `d_drop` before the re-lookup; zq3-r18 R18-1), 2f4 (a verified GRANTED VIEW_QUERY reply that is not yet current waits for the REOPENED ACK's fence raise and is queried again instead of blocking the session; passed grants are decoded unadopted and only released; zq3-r17 R17-1), re4 (a host BLOCKED observation VIEW_ACQUIRE releases the held lease and retries only after retirement progress, at most 3 retries and 4 tickets per syscall; refused retirements are re-sent; zq3-r16 R16-1) and ie4 (an observation whose view a recall moved during VIEW_ACQUIRE acquires again instead of failing `-ESTALE`; GETATTR and LOOKUP re-issue on a moved target; zq3-r15 R15-1). The daemon was rebuilt for vj4 (a mutating CALL no longer recalls the requester's own observation leases), dh4 (blocked-session DRAIN_WRITE/GAP_RESOLVE exempt from the poll halt), s64 host (GETATTR/SETATTR may carry the open DESCRIPTION) and hh4 host (session-bound ABANDON returns never-prepared claims' credit as gaps), built with go1.27.4 (Fedora 45) on top of sj4 (revalidatePath keeps the ancestor identity re-walk but drops the per-ancestor search check, so a non-owner can walk below the 0700 root; zq3-r20 R20-1), 2h4 (per-ticket BLOCKED reasons in OBSERVE), 0a4 (a recall participant silent for 60 s after STOPPED is fenced so the others REOPEN), fh4 (operator-signed retirement of a fenced session releases its shared charges), a84 (refusal traces), l64 (claim age) and nj4 (the pinned exporter copy is written under `syscall.ForkLock`) on top of 3h4 (xf4 step A: a `VIEW_ACQUIRE` with `advance: true` gets a targeted DOMAIN READ lease on the current cut instead of a recall when wf4 would scope the recall to the requester, capacity fits and the requester is clean), wf4 (an expected-target recall is scoped to the requesting domain when no peer holds a lease or an open reservation), je4 (the last holder's release of a clean targeted DOMAIN READ observation lease answers RELEASED without a recall), ce4 (bounded recall history in OBSERVE) and e84 (a pin-only target mismatch recalls only the requesting domain); it builds on te4 (incremental journal verification and indexed pending claims) with qe4's control-ticket accounting and on z94 (a read-only OPEN conflicts like a read, and the volume root's lifetime journals no pins, so a guest root OPEN starts no recall; zq3-r14 R14-1, zq3-r11 R11-1). The window artifacts were rebuilt with it. The exporter was rebuilt on f3 for s64 (`_args` routes the described GETATTR/SETATTR shapes) and the hh4 ABANDON forwarder on top of 9h4 (the controlled C bootstrap waits out backend-mutex contention, `EAGAIN`, up to 10 s per call, instead of fencing itself under CPU load) under the 7e4 guard recipe; before it, r18 to r20 reused the pc4 exporter with the records of its r17 native f3 rebuild, which reproduced the xd4 bytes; in xd4 (`3a7131dd…`, source `942614a`) the guest kernel was also rebuilt for oc4 (the guest maps the exporter's ERROR reason to an errno, RETIRED_CELL `-ESTALE` and the new UNAVAILABLE `-EHOSTDOWN`, and logs it; retries and polls stop once the session is blocked or its transport failed, with an explicit teardown exemption; the 9p reply wait is bounded to 30 s, so an unmount after the host is gone waits at most one deadline; zq3-r13 R13-1, zq3-r12 R12-1 guest side) and the native bhyve exporter on f3 for pc4 (a failed result read answers ERROR UNAVAILABLE (5) for EHOSTDOWN, and a well-formed exchange whose endpoint check fails gets ERROR UNAVAILABLE instead of no reply). The daemon builds on the xc4 daemon (nc4: a retried mapped cell reuses the base recorded for it instead of fencing the guest transport; every transport fence records its reason; zq3-r12 R12-1). The kernel keeps 1a4 (`hfs_view_enter` waits at most 30 s, then `-ETIMEDOUT`; final mmap faults get SIGBUS; the view-worker stop log names session, phase and status; zq3-r11 R11-2), x84 (a request refused only by a pending allocation waits, FIFO and bounded, for the fence to clear; zq3-r10 R10-1), z84 (the unmount stop check runs after teardown and a bounded settle; R10-2), p84 (pressure never releases an in-flight observation's lease; the background pass holds, bounded to 5 s), g64 (`show_options`, exact `cache=mmap`, once-per-session block log) and m64 (Sources floor, every fault block logged, clean unmount silent) on the c64 recipe. The daemon builds on y94 (an early DRAINED during INSTALL_DRAIN is answered BLOCKED, not STALE; R11-1/R11-2 host side), b94 (194: ALLOCATE accepts an exited issuer's exact original cleanup), r84 (o84 QUERY resume of never-prepared claims, q84 shared DOMAIN lease holders) and l84 (784, 884, d84, g84, h84, b84, q64/f84). The five modules are byte-identical to the y64 build. The xd4 (`3a7131dd…`, `942614a`), xc4 (`e9c77e5b…`, `b7d107b`), 5a4 (`150deb29…`, `1b0a306`), b94 (`3b128cc6…`, `dfdcdd9`), r84 (`4712e479…`, `cc6beed`), l84 (`e585206a…`, `e92eaa1`) and y64 (`867ede36…`, `b869710`) candidates, the r15 (`ac8020aa…`, `2f34b60`), the r16 (`a1af0bd7…`, `707f3d1`), the r17 (`f614d52a…`, `3430758`), the r18 (`b2a4f69e…`, `633509e`), the r19 (`09acd09d…`, `e160370`), the r20 (`b37bcb06…`, `d71ae02`) and the first r21 rebuild (`1428d4db…`, `91b9ee1`) are now refused as superseded together with c64+d64 (`66b5bb2b…`), 964 (`e01fab21…`), z54 (`2e0412a6…`), w54 (`89c928d5…`), r54 (`5eb42c50…`), f44 (`b203799e…`) and `3f770a88…`. The kernel keeps the c64 SELinux LSM, the 964 fixed-tag release wait (zq3-r5 R5-1), the w54 failed-bind kill_sb fence (zq3-r3 R3-1) and the r54 mount HELLO fix (zq3-r2 R2-4) |
| Quarantined, never installed | `7e962627b1ec9aed913a28ee652bd9ed2f110f3369232c684994c709be2dce5b` (CGO-disabled daemon); the probe controller refuses it |
| Daemon | `freebsd/hfs-controlled-runtime` `6a367461147c79ac832e5bf5f5ab76c651605329ed63b824117998aaa5421e8c` (d45 rebuild from `80288f37`, go1.27.4, GNU build ID `0a56dc67…`, 12,385,824 bytes; two forced builds and the window build gave the same bytes). It adds c45 (retained source cuts, LedgerSchema 4, OBSERVE `recall_timings`), g45 (per-op State hashing cut) and links 6z4's off-by-default normalnode R20 wiring, accepted deliberately (default path unchanged; its default-path tests passed on `80288f37`). Never run on f3: the fill's f3 observer check qualifies it. Before d45: `freebsd/hfs-controlled-runtime` `597d6ad7161cbbf820f43504c7fe846c614eb1f00b0db58bee6ee24eca835fcd` (r39 rebuild from `1a9c605b`, go1.27.4, GNU build ID `e0cee6d5…`, 12,304,048 bytes; two forced builds and the window build gave the same bytes). It adds w35 (R38-3: a recall no longer waits forever on a session that holds only observation leases and stays silent; after 60 s it is fenced), x35 (a token-free per-lease summary in OBSERVE's ledger evidence: session, kind, mode, targeted, active, at most 8 rows with counts by kind) and 435's R11 serve path (`internal/daemoncli`, `internal/normalnode`), off by default. These bytes have not been checked on f3 yet: Phase 4 step 1a qualifies them. The r38 daemon `8c936d1e549489dfeac92572daf7117625b101b7630386d80a969bab1a4f5be2` (r38 rebuild from `43fbbcf5`, go1.27.4, GNU build ID `47da2993…`, 12,256,872 bytes; two forced builds and the window build gave the same bytes). It adds e25 (225 follow-ups: one `payload_index` order, `pendingHolder` stops at the first holder, `HSt` dropped) and links the R10/R11 wiring of wy4, f25, i25, xy4, v25, x25, y25, 135 and d25 (`internal/normalnode`, `internal/replication`, `internal/transport`), all off by default. It passed the f3 observer check in zq3-r38. The r35 daemon `dd18f811d7bf1ab280588a4ec6497788e7e18ff0772f7d26a8eb0bea83770517` (r35 rebuild from `5ecabfd8`, go1.27.4, GNU build ID `3393c906…`, 12,207,552 bytes; two forced builds and the window build gave the same bytes). It adds 225 (a `Reserve` refused `WouldBlock` behind a PENDING operation of the same guest session is counted and the latest refusal is carried in OBSERVE `ClaimEvidence.Holds`: `Count`, `Op`/`No`, `HNo`/`HOp`/`HSt`, `LastMs`, `HeldMs`; the answer is unchanged) and 825 (the guest phase probe's SSH keepalive is 5 s × 2 inside its 10 s bound, PM-8). These bytes have not been checked on f3 yet: Phase 4 step 1a qualifies them. The r32 daemon `b7b884b6aec0cfcc6b4a28b7c257b439f5187258205bc5ba1a45ddaf1fdcfda7` (r32 rebuild from `e3440e6`, go1.27.4, GNU build ID `a2b563b3…`, 12,061,656 bytes; two forced builds and the window build gave the same bytes; passed the f3 observer check in zq3-r33 and zq3-r34) added qx4 (vv4 S3 on the host with N3's `mergeExited`), by4 (a failed guest phase probe records its exit status, stderr and a `GUEST_PROBE:<reason>` class; `probe/installed.py` retries within its bound, pin `a9854c20…`), cy4 (a probe that did not complete an observation is retried once inside the caller's remaining deadline; a recovered retry is recorded as `probe_retries` and `last_probe_retry` in the lifecycle OBSERVE admission evidence) and tx4/1x4 (live family retirement under the signed `LiveFamilies` bound). The r31 and r30 daemon `26d1f3a7b1fd1206611b0eb96b17f4d45470e0652ede07db67a886c63a19c5f5` (r30 rebuild from `31e7803`; the r31 rebuild from `bf7cfd2` gave the same bytes; go1.27.4, GNU build ID `98d5e1ed…`; ou4, rt4/8u4, mv4, sv4, uv4, tv4 and px4 S2 on top of `1ff46ea3…`: a bound DRAIN_WRITE parked on would-block resumes under QUERY, exited processes' credential rows recycle, `SourceBytes` keeps a reserve for pin releases and the host bounds a session's view families; two forced builds and the window build gave the same bytes, in the r30 and in the r31 rebuild). These bytes passed the f3 native observer check in zq3-r30, Phase 4 step 1a, [record](results/20261211-zq3-r30/README.md); every run repeats it. The r29 rebuild's `1ff46ea3…` (`3564a52`) passed the f3 native observer check in zq3-r29, Phase 4 step 1a (attempt 4), [record](results/20261206-zq3-r29/README.md); it was `1ff46ea34772b8c683f3e74ef966a63c7fcf365cc44a2ee15eef675e77c7a47b` (GNU build ID `e405e1aa…`; jt4 and kt4 on top of `6d8719af…`: a process's lock owner and close sequences are recycled at an OK `PROCESS_EXIT`, `hfs-runtime-prep` checks the host claim window, and the module path is `git.buetow.org/homelabfs`; two forced builds and the window build gave the same bytes). The r28 rebuild's `6d8719af…` (`64a9e58`, 1q4/7q4: every READDIR page refusal is a definite IO refusal that ends the claim TERMINAL/IO) passed the f3 native observer check in zq3-r28, Phase 4 step 1a, pid 42362, [record](results/20261130-zq3-r28/README.md). The r27 rebuild's `3e7dc2a2…` (`0795549`, zp4) passed the f3 native observer check in zq3-r27, Phase 4 step 1a, pid 38073, [record](results/20261128-zq3-r27/README.md). The r26 rebuild's `024528a4…` (`9994339`, hp4) passed the f3 native observer check in zq3-r26, Phase 4 step 1a, pid 92299, [record](results/20261128-zq3-r26/README.md). The r25 rebuild's `43414d7f…` (`e9ae706`, gn4) passed the f3 native observer check in zq3-r25, Phase 4 step 1a, pid 91766, [record](results/20261127-zq3-r25/README.md). The r23 rebuild's `43238fe9…` (`21d8478`, reused by the r24 rebuild) passed the f3 native observer check in zq3-r23, Phase 4 step 1a, pid 5973, [record](results/20261127-zq3-r23/README.md), and again in zq3-r24, pid 42987, [record](results/20261127-zq3-r24/README.md). The second r21 rebuild's `c7b89648…` (`3081d31`, reused by the r22 rebuild) passed the f3 native observer check in zq3-r21, Phase 4 step 1a, pid 89245, [record](results/20261126-zq3-r21/README.md), and ran again in zq3-r22 (the first r21 rebuild's `013515a8…` never ran; the r20 `c04c519f…` passed it in zq3-r20, Phase 4 step 1a, pid 35139, [record](results/20261122-zq3-r20/README.md); the r19 `bb4ad73c…` passed it in zq3-r19, Phase 4 step 1a, pid 88454, [record](results/20261121-zq3-r19/README.md); the r18 `086d7cde…` passed it in zq3-r18, Phase 4 step 1a, pid 54156, [record](results/20261121-zq3-r18/README.md); the r17 `85900893…` passed it in zq3-r17, Phase 4 step 1a, pid 42431, [record](results/20261120-zq3-r17/README.md); the r15 `8668e5f0…`, reused by r16, passed it in zq3-r15, pid 7065, [record](results/20261119-zq3-r15/README.md), and again in zq3-r16, pid 74605, [record](results/20261120-zq3-r16/README.md); the xc4 `c959b708…` passed it in zq3-r13, [record](results/20261119-zq3-r13/README.md), and zq3-r14; the 5a4 `e0981a0a…` passed it in zq3-r12, the b94 `bf86d805…` in zq3-r11, the r84 `34a5360b…` in zq3-r10, the l84 `868dc045…` in zq3-r9, the y64 `34fb05b2…` in zq3-r8 and the z54 `39c92d01…` in zq3-r5; the d64 `9b7eed8d…` was never checked); the filled run sheet's Phase 4 step 1a (`--check-process-observer` under the bounded host guard) still runs in every run. Its OBSERVE reports evidence `/2` with a provider claim summary (b84), which the `usable` gate requires |
| Patched bhyve (exporter) | `freebsd/bhyve` `05d7336440de3c6d7141c7f325243127d03ffdeccc32b61c7a975bd877c0255e` (GNU build ID `886a8d0a…`; native f3 build of the f45 lib9p sources (`hfs9p.c`/`hfs9p.h`, `hfs9p_ledger.c`/`.h`, `hfs9p_supervisor.c`: the `forwarder/timing` file, no behaviour change) on 2026-12-17 in root `/var/tmp/hfs-xz3-20261217-d45-r1` under `native_guard.py` `e8d1b04e…`; two clean builds equal in all 83 files, lib9p `native-verify.sh` rc 0 in 19 s; `argv.py` pins it). Never launched. Before d45: `freebsd/bhyve` `4be8a0b9f4c61ed204f8ed7b306f5d6196ec19e4e3e6b2ecff5d3c9a5d51448e` (GNU build ID `ca95cf8e…`; native f3 build of the br4 lib9p sources (`hfs9p.c`/`hfs9p.h`: an inner endpoint refusal is answered `UNAVAILABLE`, so a refused check after the guard stops shows as exporter ERROR 5, not 2; zq3-r28 R28-5) on 2026-12-05 in root `/var/tmp/hfs-xz3-20261205-r29-r3` under 4u4's guard (`native_guard.py` `e8d1b04e…` counts free pages plus reclaimable ZFS ARC against the same 3.5 GiB floor; the two earlier attempts under `34ddf37c…` were refused for free pages), two clean builds equal in all 83 files; reused byte for byte by the r30 rebuild with that build's records; it first ran in zq3-r29, [record](results/20261206-zq3-r29/README.md), READY 34 s after the launch. Before it, `8cadae403dc3f0c7add38f16ec8fae1d00b17c1802f00411896e96fa083aa4d4` (GNU build ID `03b06c86…`; native f3 build of the s64 and hh4 lib9p sources on 2026-11-24 under the 7e4 guard recipe `34ddf37c…`, two clean builds equal in all 83 files; reused byte for byte by the r22, r23, r24, r25, r26, r27 and r28 rebuilds with that build's records; it first ran in zq3-r21 with `hfs_fdattr` mounts, [record](results/20261126-zq3-r21/README.md). The first r21 build `368a021d…` (9h4) never ran and lacks s64 and hh4. Before it, `2fd7e32f…` (GNU build ID `43f2ae41…`; xd4 native f3 build of the pc4 lib9p sources on top of 564/e64/p64/w64, two clean builds equal in all 83 files, reproduced byte for byte by the r17 native f3 rebuild under the 7e4 guard recipe `34ddf37c…` (reused by r18, r19 and r20 with that build's records), which ran in zq3-r17 ([record](results/20261120-zq3-r17/README.md)); it first ran in zq3-r14 ([record](results/20261119-zq3-r14/README.md)), where its host-unavailable ERROR 5 reached both guest sessions once the runtime had stopped and both unmounts finished in 1 s. The y64 build `ef8f17de…`, which every candidate from y64 through xc4 carried, lacks pc4; `36423b6d…` came before it; `2fd7e32f…` lacks 9h4); the system `/usr/sbin/bhyve` (`c54a6361…`) is never replaced |
| Guest kernel | `6.1.190-hfs-xz3` (d45 rebuild: f45's recall timing records in patch 0004 and the `recall_timing_v1` kernfs file in patch 0005, on the r38 config `799539e5…`): `linux/bzImage` `cccb06d5…`, `linux/vmlinux` `db4bf45f…` (GNU build ID `eb36cc33…`; two builds at the same O path byte-identical); the five modules are byte-identical to r38's. Never booted. Before d45: `6.1.190-hfs-xz3` (r38 rebuild, reused byte for byte by the r39 rebuild: a25 config with `BPF_SYSCALL`, `CGROUP_BPF` and `CGROUP_DEVICE`, z25 eagain-exit line in patches 0003 and 0004): `linux/bzImage` `067fae10…`, `linux/vmlinux` `8508207c…` (GNU build ID `04b09fb2…`; two builds at the same O path byte-identical; booted in zq3-r38 on 2026-12-16, [record](results/20261216-zq3-r38/README.md), with no eagain-exit line in its dmesg; `CONFIG_SWAP` still unset, `CONFIG_KPROBES` unset). The r31 kernel before it (c64 recipe, g64+m64+p84+x84+z84+1a4+oc4+ie4+re4+2f4+vf4+1h4+4h4+tj4+dh4+kn1+5f4+s64+hh4+wj4+6m4+km4+9n4+gn4+hp4+3q4+5q4+8r4+kt4+at4+dt4+bu4+bt4+ct4+sv4+rx4+zx4 series, 1y4 config with `NO_HZ_IDLE` and `HIGH_RES_TIMERS`, r31 rebuild, reused byte for byte by the r32 and r35 rebuilds): `linux/bzImage` `c95c5de8…`, `linux/vmlinux` `5d5eca9c…` (GNU build ID `feefd6ba…`; booted in zq3-r31 on 2026-12-12, [record](results/20261212-zq3-r31/README.md), where its ticks measured 1.0000 of HZ with `mode=1` `hrtimer_interrupt` tick devices, T1 passed and T2 failed on a refused VIEW_ACK (R31-1); the r30 build `d121fed2…` (`92901308…`/`e7cb95ed…`) has the periodic tick and lacks rx4 and zx4; it booted in zq3-r30 on 2026-12-11, [record](results/20261211-zq3-r30/README.md), where T1 to T4 passed and its ticks measured slow (R30-3); the r29 build `162a8334…` (`c3148d83…`/`4ffe2453…`) lacks dt4, bu4, bt4, ct4 and sv4 and ran in zq3-r29, [record](results/20261206-zq3-r29/README.md), where T1 passed and was released and T2 failed behind the daemon's stuck recall (R29-4); the r28 build `1817bbb3…` (`cc8ad991…`/`ef427aba…`) lacks 8r4, kt4/et4 and at4 and ran in zq3-r28, [record](results/20261130-zq3-r28/README.md), where T1 to T4 passed and a T6 ordinary-lane charge failed at 501 of 512 slots and blocked m0 (R28-1); the r27 build `899cc101…` (`8515701f…`/`cefad6e3…`) lacks 3q4/5q4 and ran in zq3-r27, [record](results/20261128-zq3-r27/README.md), where T1's whole guest probe passed (the correlator then refused the case, R27-1, a tooling fix), but one advance refused across a reinstall was not requested again, so T1 paid an `EXPECTED_TARGET` recall (R27-2); it is byte-identical to the r26 build, which ran in zq3-r26, [record](results/20261128-zq3-r26/README.md), where every T1 probe step and retention `lstat` passed and the inventory `listdir` failed EACCES on a host READDIR page without directory attributes (R26-1, a daemon fix); the r26 build differs from the r25 build only in one `__bug_table` line number and the build ID note; the r25 build `8c70915f…` (`ee650e63…`/`c416af7e…`) ran in zq3-r25, [record](results/20261127-zq3-r25/README.md), where every T1 probe syscall passed but the retention inventory's `lstat` failed ENOSPC: m0's control lane was full of answered VIEW_RELEASE tickets whose VIEW_RETIRE the gn4 daemon refused (R25-1, a daemon fix); the r24 build `8ce8bd6e…` (`0a384db7…`/`595941c6…`) lacks gn4 and ran in zq3-r24, [record](results/20261127-zq3-r24/README.md), where 9n4's retry ran but T1's 1024-group access child's open failed ENOSPC again: m0's control lane was 98% full of released but unretired VIEW_RELEASE tickets, which no retire round offered, and the failing release ticket, charged after the grant, stranded a host lease (R24-1); the r23 build `2435216f…` (`049b1367…`/`1aa83d82…`) lacks 9n4 and ran in zq3-r23, [record](results/20261127-zq3-r23/README.md), where the create of R22-1 succeeded but T1's 1024-group access child's open failed ENOSPC because a km4 retire round that had waited out a concurrent round freeing the requests found nothing left to retire and failed the charge (R23-1); the r22 build `c34dc6fb…` (`f51aff35…`/`95a7e7fe…`) lacks only km4's retire-and-retry log line and ran in zq3-r22, [record](results/20261126-zq3-r22/README.md), where T1's create failed ENOSPC after m0's VIEW_RETIRE went unanswered by the daemon (R22-1); the second r21 build `bd4fa753…` (`74728cac…`/`5cb3ef3a…`) lacks 6m4 and first ran in zq3-r21, [record](results/20261126-zq3-r21/README.md), where both mounts came up with `hfs_fdattr` and T1's fchmod failed ENOSPC because a call's completion package and a view ticket's package were charged without retirement, and retirement covered only the caller's session (R21-1); the first r21 build `f9518177…` (tj4) never ran; the r20 build `b4d6cd69…` lacks tj4 and first ran in zq3-r20, [record](results/20261122-zq3-r20/README.md), where 1h4 worked but the guest never sent the xf4 advance and T1 failed its first access check with `EACCES` because the host required search permission on every ancestor (R20-1, a daemon fix); the r19 build `e3d474df…` lacks 1h4 and xf4 and first ran in zq3-r19, [record](results/20261121-zq3-r19/README.md), where T1 got further than in any earlier run and then failed its first access check with `EAGAIN` because re4 counted a busy local retirement round against its BLOCKED retry cap (R19-1); the r18 build `020acb2e…` lacks vf4 and first ran in zq3-r18, [record](results/20261121-zq3-r18/README.md), where T1 admitted both mounts in 7 s and then fchown of a regular file failed `EOPNOTSUPP` because `hfs_setattr` refused the `ATTR_KILL_*` bits (R18-1); the r17 build `360fbc6d…` lacks 2f4 and first ran in zq3-r17, [record](results/20261120-zq3-r17/README.md), where m0 was admitted and m1's root OPEN succeeded, but m1's root fstat blocked its session with `EKEYREJECTED` when a recall-delayed VIEW_QUERY grant arrived before the guest's view had settled (R17-1); the r16 build `7a5bb8dc…` lacks re4, and in zq3-r16 its m0 root fstat succeeded but m1's re-acquire was refused, [record](results/20261120-zq3-r16/README.md); the xd4 build `9b167690…`, reused by r15, lacks ie4), `linux/config` `692ed3fa…` (the c64 config with only `CONFIG_AS_VERSION`/`CONFIG_LD_VERSION` changed by the Fedora 45 binutils; `28fe4a8e…` before; still `CONFIG_LSM="lockdown,yama,integrity,selinux,bpf,landlock"`), `System.map` `dd24f024…` (`d1ec01e8…` in 63b9060b, 80cd01bb and a3eac923), `Module.symvers` `b68cf94a…` (unchanged from 63b9060b, 80cd01bb, a3eac923, c9500232, 21c49a55 and 2c85b230; in 2c85b230 only the nine hfs export CRCs changed against f21450ec), five modules (unchanged since w54) (`virtio_net`, `net_failover`, `failover`, `efivarfs`, `x86_pkg_temp_thermal`) with hashes in the package's `installation-proposal.json` |
| Operator public key | `2f6d909c8bfa020c43dd460dcc03fd9d1fd78e03cdb61f51aa693f77de89a635` (built into the guest kernel config) |
| Guest SELinux | The test kernel must boot with SELinux as an active LSM and Rocky's policy enforcing, as the stock kernel does (`guest.py` and `pod_fixture.py` refuse T1-T5, T7 and T9-T11 otherwise). The pre-c64 kernels (through `e01fab21`) had `CONFIG_SECURITY_SELINUX=y` but `CONFIG_LSM="landlock,lockdown,yama,loadpin,safesetid,integrity,bpf"`, and the copied Rocky command line has no `lsm=`/`security=`, so SELinux never initialised (zq3-r5 guest dmesg has no `SELinux:  Initializing`). The pinned `3b349df5` kernel (the r30 build, GNU build ID `d121fed2…`) is built from the c64 recipe (`CONFIG_LSM` above, RHEL 9 order) and `kernel.py`/`admit.py` refuse a config without `selinux` in `CONFIG_LSM`. The boot itself is still unverified: Phase 9's `getenforce` = `Enforcing` and a dmesg `SELinux:  Initializing` line are real checks again |
| Probe tools | `tools/lab/retained9p/{controller,guest,observer}.py` at the commit that adds this plan; the controller pins only the candidate above |
| Staging prefix (f3) | `/var/tmp/hfs-validation-xz3/zq3-r1` (from the installation proposal) |
| Guest run directory | `/var/tmp/hfs-zq3-zq3-r1` with mount points `m0`, `m1` |
| fdescfs window directory | `/var/tmp/hfs-fdescfs-windows/zq3-r1` |

## Current facts baseline (must be re-collected)

Collected read-only by the orchestrator on **2026-11-08 18:10 UTC**
(`/home/paul/tmp/claude/hfs-xz3-20261108/zq3-facts/{f3.txt,rocky.txt}`).
They are a baseline for review only. Phase 1 re-collects all of them, plus the
missing items marked *new*, immediately before the run; any difference stops
the run and needs a revised plan.

| Target | Fact on 2026-11-08 18:10 UTC |
|---|---|
| f3 kernel | FreeBSD 15.1-RELEASE-p2 `releng/15.1-n283596-aadd58dddcbc` GENERIC |
| f3 VMs | `rocky` Running PID 80203 (uefi, 4 CPU, 12G, AUTO yes); `freebsd`, `hfs-test0..2` Stopped |
| f3 memory | physmem 16,879,837,184 bytes; swap 2 GiB, unused |
| f3 modules | loaded: `vmm`, `nmdm`, `if_bridge`; **not** loaded: `fusefs`, `fdescfs`; no fuse/fdescfs mounts |
| f3 storage | `zroot` 338G available (`zroot/bhyve` 109G used, `zroot/var/tmp` 3.57G) |
| f3 route to Rocky | `route -n get 10.20.0.123`: destination `10.20.0.0` on `re0`, directly connected, no gateway; `re0` carries `10.20.0.133/24` (also `192.168.1.133/24`, `10.98.0.133/24` on other subnets), so f3's source toward Rocky is `10.20.0.133`, matching the observer key's `from=` (`f3-route-to-rocky.txt`) |
| f3 stock modules/binaries | `fdescfs.ko` `847cd1f2…`, `fusefs.ko` `b207adf6…`, `/usr/sbin/bhyve` `c54a6361…` |
| Rocky vm-bhyve config | unchanged; still contains the old PoC line `bhyve_options="-s 0:7:0,virtio-9p,homelabfs_poc=/var/tmp/homelabfs-9p-poc/share"` |
| Rocky OS/kernel | Rocky Linux 9.8; running and grubby default `5.14.0-687.66.1.el9_8.x86_64`; other entries ELRepo 7.0.3, ELRepo 6.1.190, 5.14.0-687.65.1/.64.1, rescue. **The custom `6.1.190-hfs-xz3` is not installed.** |
| Rocky security | SELinux Enforcing; root `authorized_keys` has 1 line |
| Rocky OCI | `podman` 5.8.2 and `crun` 1.27 installed; `runc`, `buildah`, `skopeo` not installed; no image pinned |
| Rocky resources | 11.7 GiB RAM visible, 7 GiB swap unused, 36G free on `/` |

*New facts Phase 1 must add* (not in the baseline): f3 `kern.boottime`
and Rocky's bhyve PID with `TZ=UTC ps -o lstart=` (Phase 5 compares both,
zq3-r1 R5); f3 ARC size/limits and
wired/free/inactive pages; whether the host path of the old PoC line,
`/var/tmp/homelabfs-9p-poc/share` on **f3**, still exists (vm-bhyve's normal
Rocky start in Phase 12 depends on it, see Risk R6); `/usr/local/bin/python3.12`
hash on f3 (the fdescfs controller's pinned interpreter) plus the other host
hashes, `ldd` closure and interpreter ownership listed under
[Filled f3 plan](Descriptor-execution-window.md#filled-f3-plan-for-zq3-r1-2026-11-08); `vm-public` bridge
members and free tap names; current zrepl snapshot name/GUID of
`zroot/bhyve/rocky`; Rocky `/boot` and EFI free bytes, `grub2-editenv list`
(`saved_entry`, `next_entry`), `/etc/kernel/cmdline` or default BLS options,
dracut/depmod/grubby versions and the root-owned tool paths `rocky_kernel.py`
pins (`/usr/sbin/grubby`, `/usr/bin/grub2-editenv`, `/usr/sbin/grub2-reboot`,
`/usr/sbin/depmod`, `/usr/bin/dracut`, `/usr/bin/systemctl`,
`/usr/bin/udevadm`); Rocky kdump state (orchestrator read on 2026-11-08,
`zq3-facts/rocky-kdump.txt`: kdump enabled and active, `crashkernel=1G-2G:192M,2G-64G:256M,64G-:512M`,
one `/boot/initramfs-<release>kdump.img` per installed kernel, so a
test-kernel boot may create `initramfs-6.1.190-hfs-xz3kdump.img`); root
`authorized_keys` SHA256, the real file behind `/usr/bin/python3` (expected
`/usr/bin/python3.9`; the observer pins and opens it with `O_NOFOLLOW`, so a
symlink refuses) and its hash; current authoritative addresses from IQ (f3
`10.20.0.133` and Rocky `10.20.0.123`, now pinned in `controller.py`) and a
check that both hosts still present the keys in
[`f3-host-known_hosts`](f3-host-known_hosts) and
[`rocky-known_hosts`](rocky-known_hosts) (strict checking, never accept-new).

## Approval classes

**(A) Critical: each needs Paul's explicit yes for this filled plan.**

- A1 Stop Rocky for the run window (Phases 5-12); see [downtime](#rocky-downtime).
- A2 Stage the candidate bytes on f3 under the private staging prefix (Phase 2).
- A3 Install the custom guest kernel on Rocky's disk (Phase 3), select it as a
  **one-shot** boot immediately before the stop (Phase 5), stock default kept,
  and remove it afterwards (Phase 12). Includes writing
  `/etc/homelabfs/installed-admission-v1.json` on Rocky's disk in the
  controlled boot (Phase 8 step 0) and the U3 recovery boot: after an
  abort between the stop and the controlled boot, Rocky boots the test kernel
  once under its normal config and is then cleanly rebooted to stock.
- A4 Run Rocky once under the candidate's own bhyve, launched by the runtime,
  with 6 GiB, a transient tap on `vm-public` and its own console (Phases 7-8).
- A5 f3 host SYSTEM changes: `kldload fdescfs` and `kldload fusefs` if absent,
  **both modules stay loaded afterwards** (no unload), and the `fdescfs -o nodup`
  mount on `/dev/fd` for the run, normally unmounted at the end (Phases 4, 11).
- A6 Run-only observer SSH key: generate on f3, enrol one restricted line in
  Rocky root's `authorized_keys`, remove it and destroy the key (Phases 4, 11).
- A7 Use of the operator signing key `2f6d909c…` for the enrollment and bind
  signatures during bootstrap (Phase 8): who holds and runs it.
- A8 Pod fixture inside Rocky (Phase 10, T7), or skip. Runtime/rootfs chosen by
  agent judgement (w34): the podman and crun installed on Rocky at fill time
  (pinned by NEVRA and SHA256 in the pod request from that run's Rocky facts,
  e94; the 2026-11-08 baseline was podman `5.8.2-8.el9_8` and crun
  `1.27-1.el9_7`, zq3-r11 had `5.8.5-3.el9_9` and `1.29.1-1.el9`), rootful in `init_user_ns`, VFS storage in run-owned roots, and a
  `--rootfs` tree built on Rocky from its own RPM-attested files. No image pull,
  install or registry. The yes covers building `RUN/pod/rootfs` and running two
  disposable containers that bind-share `m0`
  ([details](../../tools/lab/retained9p/README.md#ordinary-pod-namespace-fixture-zq3-g9-t7-decision-a8)).

**(B) Routine bounded verification** (standing approval of 2026-11-02, but only
inside an approved (A) window): read-only facts, local builds/tests, read-only
host test binaries under the bounded guard, lifecycle OBSERVE, guest probes in
the run-owned directories, the lock probe, evidence collection, and normal
unmounts of run-owned mounts.

## Fill review: full or delta (task 125)

Every fill is reviewed before a run, and a run uses only a fill whose
review passed (GO-READY). That does not change. What changes
([Direction](../Direction.md) item 2): when a new fill only re-pins the
last reviewed fill, the review may read the difference from that fill
instead of the whole fill. A delta review reads less. It checks no less:
every per-test check, every stop condition and every `AGENTS.md` hard rule
stay as they are.

**The tool.** [`tools/lab/fill-delta.py`](../../tools/lab/fill-delta.py)
`BASE NEW` takes two committed fill directories under `docs/lab/results/`.
BASE is the last fill whose review passed. The tool only reads files and
runs `git` locally. It prints:
- the verdict and every reason for a full review;
- every changed, added and removed `pins.json` leaf. Run-ID spellings
  (`zq3-rNN`, `zq3rNN`, the fill directory, the private fill root) are
  renamed first, so a pure rename is not listed;
- the names of the facts files of both fills (not their content);
- `git diff --stat` of `tools/` and `docs/lab/` between the two pin
  commits (results excluded);
- for each plan doc, the procedure diff, then the full diff of its status
  blocks;
- the unified `run-sheet.md` diff after the rename.

It exits 0 when a delta review may do, 1 when a full review is required,
and 2 on unreadable input (no verdict). Its tests are
[`test_fill_delta.py`](../../tools/lab/test_fill_delta.py).

**A full review is still required** (exit 1) when:
- BASE has no review file, or its last verdict is not GO-READY. A delta is
  always against a fill that passed review, never against a draft;
- **new candidate**: any `candidate.*` pin, `candidate_source_commit` or
  `controller_batch.candidate_manifest_sha256` moved;
- **new kernel**: the custom guest kernel (`rocky_kernel_plan`
  `kernel_build_id`, `release`, `manifest_sha256`, or
  `candidate.kernel_build_id`) or Rocky's stock default kernel
  (`rocky_kernel_plan.stock_default_kernel`, a dnf kernel split) moved;
- **new run scope**: the cases, the deferred cases, the sheet order or the
  family mode moved (`run_scope.controller_cases`, `.deferred`,
  `.family_mode`, `.sheet_order`, `controller_batch.cases_planned` and
  `.deferred`, the `LiveFamilies` views and `stop_rather_than_legacy` in
  `live_families_tx4`);
- **plan change**: this plan or [run-sheet passes](Run-sheet-passes.md)
  differ between the two pin commits outside their status blocks. A
  status block is a paragraph starting `**State after zq3-rNN**` or
  `**zq3-rNN fill**`, together with the bullet list right after it. This
  section is left out too: it governs reviews, not what a run does. Any
  other changed line counts;
- **new obligations**: a status block's bullets changed. They are not
  records. Each "The fill after zq3-rNN must also:" list binds the next
  fill, so an added, removed or edited bullet forces a full review. Only a
  status block's lead paragraph, the run record itself, may change in a
  delta review. The tool still prints the full status-block diff, and the
  reviewer reads it (checklist item 2);
- the tool cannot decide: no `run_id` or `repo_commit`, a `pins.json`
  `version` change, a pin commit `git` does not have, or BASE equal to NEW.

The fill author or the reviewer may still choose a full review on any
fill. Under this rule the zq3-r34 fill would still have needed one: y15
added a sentence to Phase 11 step 1 (`transport.json`). No candidate,
kernel or scope pin moved, though, so only that sentence forced it. A fill
on the same pin commit as zq3-r34 that only re-pins facts would qualify for
a delta review.

**Delta review checklist.** The reviewer writes `REVIEW-<run>-fill.md` as
usual and records in it the `fill-delta.py` command, its exit code and the
BASE fill. Then:
1. Read every line `fill-delta.py` prints. Each moved pin, each added or
   removed pin and each sheet hunk must be explained by the fill README's
   "What changed" table, by the new facts or by the tools diff. If one is
   not, the delta review stops: either the fill is fixed, or the review
   becomes a full one.
2. Read the printed status-block diff in full. Every "must also" item of
   the plan, old or new, must be carried out by the new fill or explicitly
   answered in its README (a changed bullet already forced a full review).
3. Tools: read the full `git diff` (not only the stat) of every file the
   fill stages, pins, or runs from the sheet, between the two pin
   commits.
4. Private helpers: the tool sees only committed files. Diff the private
   tree's `session.sh`, `sh/*` and `bin/*` against BASE's private tree
   after the same run-ID rename, and read every changed line.
5. Facts are always new. Check every facts file in full against
   `pins.json`, `session.sh`, the helpers and the sheet, as for a full
   review. In particular, the tool's kernel check reads only the
   `stock_default_kernel` pin: if the facts show a different running or
   default kernel (`rocky-grub-*`, `rocky-phase1`) than that pin, the pin
   is stale and the review is a full one.
6. Rerun the fill's scripted checks, which take minutes:
   - hash every file-backed pin in `pins.json`;
   - `fill-helper-pins.py check` and `requests`;
   - Phase 0 block 1 from the committed sheet (`argv.py verify`,
     `check-argv`);
   - the stage tarballs' second build;
   - the run-day comparison script's trial, if the fill has one;
   - confirm that the committed fill equals the private tree;
   - `gitleaks`.
7. Anything carried over unchanged from BASE needs no second reading
   only because `fill-delta.py` shows it unchanged. If the tool's output
   is unclear, do a full review.

The verdict lines are the same as for a full review (`round N: GO-READY`
or `BLOCKED`). A later round of the same review may stay a delta review.

## Limits

| Limit | Value | Source |
|---|---|---|
| Total critical window | 60 minutes from runtime start to runtime exit; the probe controller refuses commands 3600 s after its run started, and the outer runtime guard sends the runtime one SIGTERM (its retained stop, bhyve untouched) at 3600 s | proposal `seconds: 3600`; controller `RUN_WINDOW`; `runtime-guard.py` |
| Restoration budget | 15 minutes after runtime exit (estimate, not enforced) | this plan |
| Host runtime envelope | 6 GiB (signed); admission counts the enforced guard ceilings instead (runtime 4.25 GiB + bhyve 6.5 GiB + 3 GiB host reserve = 13.75 GiB, measured against the reclaimable memory in Phase 6: 14.9 GiB on a fresh f3 boot) | installation proposal, `runtime-guard.py` |
| Runtime admission accounting | `Budget.HostBytes` at most 4 GiB (the admission package's aggregate pool ceiling), inside the 6 GiB physical envelope; the example spec uses 4 GiB with a 192 MiB service share (accounting only, unmeasured; how to revisit it: `internal/runtimeprep/README.md`), so that `Views.Sources` 10 (floor `2*domains + 4` = 8, task i64; zq3-r7's 2 refused every non-read op) and the o64 provider window budgets fit, 38.8 MiB spare. Provider credits recycle at retirement and released grants are pruned (o64); `TestZQ3RunWorkloadFitsLifetimeBounds` holds every provider, bridge and view bound at 2x one run's modeled need, so the spec covers r8 through bootstrap, k64, Phase 9, T1-T4 and T6-T11. T5's mapped dirtying was not covered because `Views.Identities` 64 counted every view ticket ever admitted, and its 1024 dirty pages need about 2050. Since q64/f84, VIEW_RETIRE recycles retired view tickets and the ACK archive and recall UUIDs are pruned (`viewcontrol/recycling.go`, `TestZQ3LeaseCyclesRecycleViewIdentities`). That lifetime wall is gone, but T5 stays deferred until it is re-planned and run. | `admission/budget.go`, `runtimeprep`, `viewcontrol/source_floor.go`, `runtimeprep/README.md` capacity notes |
| Guest workload ceiling | 2 GiB signed provider/workload ceiling; logical canary 4 MiB | proposal |
| Guest kdump reservation | the copied default arguments carry `crashkernel=…,2G-64G:256M,…`, i.e. 256 MiB of the 6 GiB VM under a kernel that honours it. The test kernel's config has `CONFIG_KEXEC`, `CONFIG_KEXEC_FILE` and `CONFIG_CRASH_DUMP` unset, so it should reserve nothing and `kdump.service` should fail in that boot (an expected failed unit); budget the 256 MiB anyway until Phase 8 confirms it | Phase 1 kdump fact, package `linux/config` |
| Disk | host run 4 GiB, guest run 2 GiB; keep 8 GiB unreserved host and 2 GiB guest free | proposal |
| Bootstrap | 120 s from launch to READY | base gate |
| Guest probe request | whole deadline 180-240 s from guest.py's start (request `seconds`), of which admission at most 150 s; only the T5 `mapped-pressure` case request may carry up to 2400 s (s45; its release keeps 240 s); lifecycle steps 180 s; 256 operations, 12 MiB issued writes, 128 fds (be4, s45, below) | `guest.py` |
| Controller dispatch | each SSH dispatch bounded by `min(request seconds + 15, plan seconds)`, at most 255 s (T5 case: at most 2415 s); plan seconds 255-600, above 600 only up to a planned T5 deadline + 15 (at most 2415), and never below any planned request's seconds + 15 (enforced) | `controller.py` |
| fdescfs commands | 10 s each, 256 KiB output; Go test 5 s; native RSS 512 MiB, one CPU (`qualify` under `native-test-guard.py` host profile) | fdescfs window doc |
| Runtime guard | runtime + non-bhyve descendants 4 GiB + 256 MiB RSS (the 4 GiB `Budget.HostBytes` cap plus observer/Go overhead); bhyve 6 GiB + 512 MiB; run disk 4 GiB (mounts below it never touched); 8 GiB free; no swap; 512 MiB available memory; 3600 s | `runtime-guard.py` |
| Lifecycle endpoint | OBSERVE/ARM 30 s, RESTART 90 s, replies 128 KiB | `lifecycle.md` |

### Guest deadlines and the guard budget (be4)

zq3-r14 (R14-1) failed T1 because guest.py's 10 s admission alarm fired
while the host was still, correctly, completing the m0 root OPEN behind three
recalls (about 14 s). One hfs syscall can take about 90-120 s
([Test-automation](../Test-automation.md)), so the alarms only catch hangs and
now hold this order, each with margin:

| Bound | Before | Now | Where |
|---|---|---|---|
| Admission alarm (stdin read + admission, from guest start) | 10 s | 150 s (one worst-case syscall + 30 s) | `guest.py` `ADMISSION_SECONDS` |
| Request deadline (whole request, from guest start; was a fresh case alarm after admission) | 1-60 s | 180-240 s (admission alarm + at least 30 s) | `guest.py`/`controller.py` `REQUEST_SECONDS_MIN/MAX` |
| Lifecycle step deadline | 30 s | 180 s | `controller.py` `STEP_SECONDS` |
| Credential/namespace child alarm (parent waits + 1 s) | 8 s | 150 s, capped by the request's time left minus 5 s | `guest.py` `CHILD_SECONDS` |
| SSH dispatch bound | request + 15 = 75 s (steps 45 s) | request + 15 = 195-255 s (steps 195 s) | `controller.py` `dispatch_seconds` |
| Plan `seconds` (dispatch cap) | 60-600 | 255-600, so it never cuts below a guest deadline | `controller.py` `PLAN_SECONDS_MIN` |
| T6 lock probe budgets (`overall_seconds` / `case_seconds`; entry timer) | 5-60 / 1-5 (58 s) | 5-240 / 1-150 (238 s); 045: superseded: 5-400 / 1-150 (398 s) | `guest-lock-probe.py` |
| T7 workload / its matrix children / `pod_fixture.py` run | 45 s / 8 s / 120 s | 240 s / 150 s capped by the workload's time left minus 5 s / 315 s; 045: superseded: 390 s / 150 s / 465 s | `pod_workload.py`, `pod_fixture.py` |

**The order is about when an alarm fires, not when the guest finishes.** hfs
syscalls wait uninterruptibly, so a syscall blocked past the guest's alarm
returns, and lets the Deadline end the request, only when it returns: up to
about 120 s later. Such a guest can outlive the controller's dispatch bound
(request + 15 s); the controller then records the dispatch as
error/uncertain. That is safe (the payload and evidence are preserved, the
request is never replayed) and is accepted; the margin is not widened to
cover it.

T6 and T7 also do hfs I/O on m0, so their bounds follow the same rule. T6's
lock probe accepts a case budget up to 150 s and a whole run up to 240 s
(the next fill should use those values); its entry timer before the request
is read is 238 s. T7's workloads get 240 s (`WORKLOAD_SECONDS`), each matrix
child 150 s capped by the workload's time left minus 5 s (parent waits 1 s
longer), and `pod_fixture.py`'s `RUN_SECONDS` keeps its old 75 s on top
(315 s; 045 later raised them to 390 s and 465 s), so child alarm < parent wait < workload deadline < run bound. The
`pod_workload.py` pin (`WORKLOAD_SHA256`) changed with it, so the next fill
rebuilds the T7 rootfs manifest. Unchanged on purpose: `rockyt`'s 270 s
already covers one worst-case getattr plus the unmount's 30 s view wait.
The credential/namespace child in `guest.py` runs hfs syscalls (access,
create, unlink) as another UID, six times in T1, so its alarm moved from 8 s
(parent wait 9 s) to `CHILD_SECONDS` 150 s, capped by what is left of the
request deadline minus a 5 s reserve; the parent waits one second past the
child's alarm. Order: child alarm < parent wait < request deadline <
dispatch. The six children share the request's 240 s, so several slow ones end
the case at its deadline, as any slow case syscall does.

**What the next fill must do.** `guest.py` and `controller.py` changed, so
the fill re-pins both (`probe_sha256`, helper pins), and likewise
`guest-lock-probe.py` and the T7 pod tools; no committed test pins the hashes
of `guest.py`, `controller.py` or the lock probe. The request templates must carry `seconds` 180-240
(recommended 240) and the plan `seconds` 255-600 (recommended 255): zq3-r14's
60 and 120 are now refused. The fill must also **recompute every per-step
guard budget** (its `sh/guard-budget.py` and the Phase 10 budget table) from
these bounds instead of reusing zq3-r14's 300 s per case, and raise the run
sheet's **tool-timeout rule**: T7's `pod_fixture.py run` line needs a tool
timeout of at least 420 s (045 superseded: 570-750 s; `RUN_SECONDS` 315 plus setup and teardown; the old
300 s would kill the ssh mid-run and leave containers and an uncertain T7),
and the T6 lock-probe lines and every `$CTL` line (up to 255 s per dispatch)
at least 300 s, with the rule stated in the sheet. Worst cases with
the recommended values (the old operator slack kept):

| Step | Old budget | Worst case now | Latest start (launch +), 300 s reserve |
|---|---|---|---|
| Phase 9 | 180 | 180 (no guest.py dispatch) | 3120 s (52:00) |
| T1-T4 (each: probe 255 + release 255 + two OBSERVEs 60 + slack 90) | 300 | 660 | 2640 s (44:00) |
| T6 (lock probe run 240 + SSH and operator 60) | 180 | 300 | 3000 s (50:00) |
| T7 (old 420 with `RUN_SECONDS` 120 -> 315; 045 superseded: 765, latest start 2535 s, T6 460 / 2840 s) | 420 | 615 | 2685 s (44:45) |
| T9 with T10 (three steps of 195 + ARM, OBSERVEs, RESTART, slack 405) | 540 | 990 | 2310 s (38:30) |
| T10 (one step 195 + OBSERVE, RESTART, slack 195) | 240 | 390 | 2910 s (48:30) |
| T8 while the runtime serves (`rockyt` 270 + one dispatch 255 + 15) | 360 | 540 | 2760 s (46:00) |

**Does T1-T4 + T6-T11 + the Phase 11 reserve still fit 3600 s?** At the
budgets above (045 superseded T6's and T7's: see [045](#t6-and-t7-time-limits-raised-to-2x-045)) it does not: Phase 9 180 + T1-T4 2640 + T6 300 + T7 615 + T9
with T10 990 + reserve 300 = 5025 s, plus the launch-to-Phase 9 time
(zq3-r14: T1 started at launch + 114 s; the plan allows up to about 520 s),
against 3600 s (the old budgets summed to 2820 s and fitted). With request
seconds 180 it is still 4545 s. A healthy matrix fits easily: zq3-r14's
admission took about 17 s, each case is expected well under a minute of
guest time, so a healthy run should still end its live steps about 35
minutes after launch with about 1000 s to spare, enough for roughly four
dispatches that run to their full bound. The GO/STOP gate stays safe because
each step's budget is its worst case: a run with more slow steps than that
STOPs early and records the rest as unrun (guard budget), never overruns the
reserve. **Decided (be4 review):** keep the 3600 s guard and the GO/STOP
gate with the recomputed budgets above, and accept early stops on slow runs.
A window large enough for every worst case (about 5400 s) was considered and
not taken: it would change the proposal's `seconds`, `controller.py`
`RUN_WINDOW`, `runtime-guard.py` and the Rocky downtime estimate.

### T5-only deadline and the T5 stop rules (s45)

T5 `mapped-pressure` never fit 240 s. Task s45 (2026-12-17; observer
decisions under Paul's standing rule) gave the T5 **case** request alone a
deadline of up to **2400 s** in `guest.py` and `controller.py` (dispatch bound
2415 s). Every other request keeps the be4 bounds above, including T5's
release, which the controller sends with at most 240 s. The budget, its
assumptions and its uncertainty are in [T5-deadline.md](T5-deadline.md).
Recomputed need with the probe fix (r45), central: about 2,000 s (margin
1.20x). Without r45 it is about 2,680 s, which does not fit.

**Run order.** r45, q45 and s45 merged, then one candidate. Then the
**companion run**: T1-T4 and T6-T11, with T5 `deferred` as in r40. Then the
**T5 run** on the same candidate: T1-T4 credited through `resumed`, T5 the
only request (first writer on a fresh volume, D45-1), T6-T11 not in its plan.
`guest.py` is the pinned probe: `probe_sha256` must be identical in both runs,
or the `resumed` credit is void. s45 is the last guest.py change before the
companion run, and nothing below needs another.

**T5 gate (fill work).** Charge 2415 + 255 + 60 + 90 = 2,820 s, so the
latest T5 start is launch + 480 s (measured slowest first-case start 207 s).
`guard-budget.py` has no T5 step yet. The T5 fill adds it, or states that
T5 is judged by hand against this charge.

**Stop rule (a), primary: the companion run's recalls.** After the companion
run, read its recall timings offline (c45 `controller.recall_timings`, q45
donor-send times, f45 guest copies). **No T5 window is opened unless all three
hold:**

1. At least 15 COMPLETED recalls with complete timing rows (about 20
   expected). Fewer: STOP, insufficient data.
2. Recall median at most **3.58 s** and p90 at most **4.47 s**. The deadline
   leaves 4.47 s per recall at zero margin after the dirty path's central
   4.32 s per round; the median gets a 1.25 margin.
3. Single-writer ACK transport (round trip minus probe; bootstrap ACKs plus
   DOMAIN-recall ACKs in T4, T6 and T7; at least 10) has a median of at most
   **0.33 s** (the dirty path's 0.26 s x 1.25).

**Stop rule (b), second: the T5 run's bootstrap recalls.** After Phase 9's
OBSERVE and before `probe` dispatches T5 (r40 had two bootstrap recalls,
3.5 s and 6.0 s). **T5 is dispatched only if:**

1. At least 2 bootstrap recalls COMPLETED with timing rows (else STOP).
2. The median per-ACK probe over their ACKs (about 10) is at most **0.5 s**,
   the r45 assumption's high end (today 0.66-0.93 s).
3. The slower bootstrap recall is at most **4.47 s**, the zero-margin
   per-recall budget.

Two samples with r40's 1.7x pair spread cannot test the fit. (b) only
catches a regression since the companion run. Its threshold is about 1.6x
the expected idle recall (2.75 s), so normal spread passes. A fallback to the
per-probe SSH session is caught by item 2, which has 10 samples. On a (b)
STOP the run goes to Phase 11 with T5 not dispatched ("T5 not run: stop rule
(b)").

A STOP under either rule is a recorded finding. It never leads to a retry or
a different deadline in the same candidate's runs.

### Guard budget for a full matrix (725, r35 pre-mortem PM-4)

The [r35 pre-mortem](r35-premortem.md#pm-4-the-guard-budget-can-stop-t9-on-an-ordinary-run)
found that the 3600 s guard can stop T9 on an ordinary run: T9 must start
by launch + 2310 s, and a run that is slow but within every measured time
reaches T9 later than that if T7 runs first. This section rebuilds the
budget from the measured times and changes the order rule for T7 only.
**The per-step worst cases above, the 300 s reserve, the 3600 s guard and
every GO/STOP gate stay as they are.**

**Measured timeline (zq3-r28 to zq3-r34, launch-relative, from the run
records' timelines).** r32 has a fill only. r30's case times are at
minute granularity (about ±30 s).

| Item | r28 | r29 (att. 4) | r30 | r31 | r33 | r34 | Max |
|---|---|---|---|---|---|---|---|
| Launch to Phase 9 start | 108 | 99 | 143 | 103 | 89 | about 108 | 143 |
| Launch to T1 start | 148 | 133 | about 194 | 182 | 207 | 195 | **207** |
| T1 wall (baseline OBSERVE to release end) | - | 339 | about 333 | 404 | 375 | 369 | 404 |
| T1 probe / release | 171.7 / 116.9 | 185.7 / 115.8 | 191.9 / 121.5 | 193.5 / 176.4 | 198.5 / 123 | 200.8 / 124.8 | 200.8 / 176.4 |
| Gap T1 end to T2 start | - | 10 | under 30 | 0 | 16 | 71 | **71** |
| T2 probe / release | 109.3 / 84.6 | fail | 115.3 / 85.1 | fail | fail | 124.1 / fail | 124.1 / 85.1 |
| T3 probe / release | 144.5 / 93.8 | - | 136.6 / 83.1 | - | - | - | 144.5 / 93.8 |
| T4 probe / release | 46.6 / 59.4 | - | 48.0 / 61.0 | - | - | - | 48.0 / 61.0 |
| T4's tick-rate line (fv4) | - | - | 54 | - | - | - | 54 |
| T1 start to T4 end | 923 | - | about 916 | - | - | - | 923 |
| T4 end to T6 start | 19 | - | - | - | - | - | 19 |
| T6 line / with evidence | 101 / 169 | - | - | - | - | - | 169 |
| T7, T9, T10, T11, T8 | never run | | | | | | be4 worst case |

A case's wall time minus its probe and release (OBSERVEs, waits,
correlation) was 34 to 54 s (r29, r31, r33, r34 T1).

**Two predicted runs.** Each case is charged its maximum probe plus its
maximum release plus 54 s plus the 71 s gap; T6 its 169 s plus 71 s.

| Run | T6 start | T7 gate | T7 then T9 (be4 order) |
|---|---|---|---|
| Typical (r28 as measured) | + 1090 | + 1259 | T9 gate by + 1945 if T7 takes its full 615 s: GO (≤ 2310) |
| Every measured maximum | + 1694 | + 1934 | T7 GO (≤ 2685), T9 gate at + 2620 or later: **STOP**, T9, T10, T11 unrun |

T1 to T4 at every maximum: 502 + 334 + 363 + 288 (with the tick-rate line)
= 1487 s from + 207. The pre-mortem's estimate (T9 between about + 2100 and
+ 2365 s) lies between the two rows.

**Decision (725): T7 yields to T9 when both cannot fit; the guard stays
3600 s.** T7 needs m0 bound and T9 blocks m0 on purpose, so T7 can never
run after T9; "T9 to T11 before T7" therefore means "T7 unrun in that run".
`gbudget T7` now charges T7 **and** T9 (T9 includes T10), with the
largest measured gap between two steps (71 s, r34) between them: 615 + 71
+ 990 + 300 reserve, so T7 starts only up to launch + **1624 s** (27:04),
the latest moment at which a worst-case T7 followed by a 71 s gap still
leaves T9 its own GO (review round 1: without the gap, a T7 started in
(+ 1624, + 1695] could still cost T9 its slot). When
`gbudget T7` prints STOP its new field `then` names what follows:

- `"then": "T9"` (T9's own gate is GO at that moment): record T7
  **unrun (guard budget, yielded to T9)** and go straight to the T9 block,
  whose `gbudget T9` line runs as written;
- `"then": "phase11"`: T7 and the rest unrun, Phase 11 through the
  guard-SIGTERM branch, as before.

Why T9 over T7: the T9 slot opens T9, T10, T11 and (after a FENCED T10)
T8, four rows, against T7's one; and T7 has two open pre-window findings
(PM-2 kernel swap file, PM-3 SELinux label) that may fail it whatever the
budget. In the typical row nothing changes: T7 runs first and T9 keeps its
GO. A STOP of T7 cannot hide a defect, because T7 never starts. The rule
weakens no stop condition: every step still starts only when its own
worst case plus the reserve fits, and the gate for T7 is stricter than
before, never looser.

`T7run` charges T7 alone (615 s, latest start 2685 s). If a fill keeps a
`budgetok` on a later line of a started T7 (the r34 sheet had one on the
`pod_fixture.py run` line, although the [sheet pass](Run-sheet-passes.md)
prefixes only the request upload), that line uses `budgetok T7run`, so the
joint charge never cuts a T7 that its first line admitted. With
`PM=skip` T7 is skipped as before and the matrix goes to T9.

**The helper is now committed:** `tools/lab/guard-budget.py`, tested by
`tools/lab/test_guard_budget.py` on synthetic `/3` journals with the
measured times above. Until zq3-r34 each fill wrote its own private
`sh/guard-budget.py`. Its interface stays: `gbudget` (remaining seconds,
exit 0), `gbudget STEP` (one JSON line, exit 0 GO, 1 STOP), exit 2 with
`REFUSED` on stderr for an unreadable, torn, malformed or non-`/3` journal,
for anything but exactly one `launch` intent, or for an unknown step. The
JSON adds `charged`, `then` and `latest_start_offset_s`, and lists every
step's `latest_start_utc` (T7 at + 1624 s).

**Pins that move in the next fill:**

- `sh/guard-budget.py`: a byte copy of `tools/lab/guard-budget.py` at the
  fill commit (`cmp` it in the fill checks); its new SHA256 goes into
  `session.sh`'s `hpin` list and `pins.json`, so `session.sh`'s own hash
  moves too (the sheet's Phase 0 line and `pins.json`). The number of
  `sh/*` helpers does not change.
- Run sheet Phase 10: the order line gains "T7 only while `gbudget T7`
  says GO; on STOP with `then` T9, T7 is unrun and T9 follows"; the budget
  table's T7 row reads 1676 (T7 615 + gap 71 + T9 with T10 990), latest
  start 1624 s (27:04), with a `T7run` row at 615 / 2685 s; block 8's `gbudget
  T7` comment names both STOP paths above; any `budgetok T7` after the
  request upload becomes `budgetok T7run`; the "no measured timeline past
  T4" paragraph points here instead.
- Run log template: the guard-budget line records T7 as GO, STOP→T9
  (yielded) or STOP→Phase 11.
- No [sheet pass](Run-sheet-passes.md) changes: `budgetok T7` on the
  request upload stays, and `budgetok` only reads the exit code.

**Facts only a lab host can confirm.** The gate assumes the guard really
stops at 3600 s after its start: `runtime-guard.py` caps `max_seconds` at
3600 (tighten-only), and the fills pass no `--max-seconds`. The run's own
record confirms it read-only after Phase 8. `intent.json` is written by
the guard running as root (mode 0600), so the read goes through `doas`, as
every other read of `$R/guard/*` in the sheet does:
`f3 "doas -n grep -o '\"max_seconds\": [0-9]*' $R/guard/intent.json"`
must print exactly `"max_seconds": 3600`. An error (`doas` refused, file
missing, permission denied) or no output is handled like a `gbudget`
refusal: record it and judge each step by hand from the journal's launch
line. A smaller value makes every `gbudget` too optimistic: handle it the
same way, judging each step against that value. T7,
T9, T10 and T8 times can only be measured by a run; their gates use the
be4 worst cases, so the rule is safe whatever they turn out to be.

**Not decided here (Paul's call, be4).** A longer guard, about 5400 s,
would fit every worst case, so T7 would not need to yield. It changes the
signed proposal `seconds`, `controller.py` `RUN_WINDOW`,
`runtime-guard.py`'s `max_seconds` ceiling, `guard-budget.py`'s
`GUARD_SECONDS`, the in-run cutoff arithmetic and the Rocky downtime
estimate, and it needs a new candidate. If resume (z15) applies to a later
run, a T7 that yielded can run in that run instead.

#### R36-1 (t25): the charges checked against zq3-r36, and the T7-early order

zq3-r36 ([record](results/20261215-zq3-r36/README.md#r36-1-t7-still-never-ran-the-guard-budget-cut-it-by-35-s))
was the first run past T6. Its real times, launch-relative (launch intent
08:35:40.29Z; from the `*-budget.json` lines and the run log):

| Item | r36 | Charged |
|---|---|---|
| Phase 9 gate | + 105 | - |
| T1-T4 (T1 gate to the end of T4's block) | + 184 to + 1447 (1,263 s) | 4 × 1066-1101 |
| Gaps between steps | 5 to 15 s | 71 (r34's maximum) |
| T6 (gate to end; the record's 188 s counts from the T6 line at 09:00:06) | + 1461 to + 1654 (192 s) | 300 |
| `gbudget T7` | + 1659: **STOP**, 35 s past + 1624; then T9 | 615 + 71 + 990 |
| T9 and T10 (T9 gate to RESTART → FENCED) | + 1667 to + 1759 (92 s) | 990 |
| T11 and T8 (no live runtime after FENCED) | + 1763 to + 1805 | none |
| Guard left at the end of T8 | about 1,795 s | - |

**Are the charges too conservative?** As predictions, yes (T9 with T10 used
92 s of 990). As worst cases, no, and the gate's guarantee rests on worst
cases, so **no number changes** (default under Paul's standing rule,
2026-12-15):

- T9 with T10 runs three lifecycle steps (CALL, reread, quiesce) at their
  195 s dispatch bound (585 s) and three OBSERVEs at 55 s (165 s): 750 s
  are enforced bounds before ARM, RESTART, the local correlator lines and
  any slack (240 s). r36's 92 s is one healthy run; a T9 that hits its
  bounds would run into the reserve if the charge were cut to fit r36.
- T7's 615 s: `RUN_SECONDS` 315 bounds only `pod_fixture.py`'s container
  wait; its runtime check, audit mark, preflight and teardown lie outside
  it, and no committed bound covers the whole `run` (the sheet's 420 s
  tool timeout ends the ssh, not the remote run). Cutting it needs a new
  enforced whole-run bound first.
- The 71 s gap is the largest measured gap (r36's were 5-15 s) and the
  300 s reserve is the case-failure capture and Phase 11's SIGTERM; both
  stay.

**The T7-early order (option, the fill picks it).** T7's latest start
(+ 1624 s) falls inside the time T1-T4 and T6 take: r36 reached it 35 s
late after a 192 s T6. Running T7 right after T4, before T6, gains T6's
time plus a gap. Run order: **T1-T4, T7, T6, T9, T10, T11, T8.**
`guard-budget.py` has two steps for it, with the same worst cases:

- `gbudget T7early`: charges T7 + 71 + T9 (latest start + 1624 s, as
  `T7`). On STOP, `then` names `T6late` if its gate is GO, else `T9` if
  its gate is GO, else `phase11`.
- `gbudget T6late`: charges T6 + 71 + T9 (latest start + **1939 s**,
  32:19), so a T6 moved behind T7 yields to T9 exactly as T7 does under
  725. On STOP, `then` is `T9` or `phase11`.
- `T7run` is unchanged and still gates the started T7's run line.

With r36's times, `gbudget T7early` runs at + 1461 s: **GO**, 163 s before
its latest start. A worst-case T7 (615 s) then brings `gbudget T6late` to
about + 2091 s: STOP, then T9, which starts at about + 2098 s, GO; its
worst case ends by + 3088 s, inside the + 3300 s the reserve leaves, and
T10's and (unfenced) T8's own gates stay GO. A T7 that takes 315 s (a
scenario, not a bound: `RUN_SECONDS` covers only the container wait)
leaves T6late GO at about + 1791 s and T9 GO at about + 1991 s. T11 has
no gate: after a FENCED T10 it needs no live runtime, as T8 then does not.
`tools/lab/test_guard_budget.py` (`R36Timings`, `T7EarlyStops`) checks
these with r36's real times.

**Order decision (default under Paul's standing rule, 2026-12-15).** The
next fill (zq3-r37) uses the T7-early order. Why: T6 passed in r36 and T7
has never run, so for one run T7 gets the earlier slot and T6, like T7
under 725, yields to T9 when both cannot fit. Case semantics do not
change: T7 and T6 each use their own run-owned paths on m0, both run with
m0 bound and the runtime serving, and neither depends on the other's
result; T9 still follows both, because it blocks m0. One rule is new and
fails closed (review round 1): **T6 runs only after `t7_pass: true`**
(`pod_fixture.py` then removed both containers and the pod payload) **or
after a T7 that never started** (`gbudget T7early` STOP, or no T7 line
ran). After any other T7 outcome T6 is unrun, because a preserved
container may still hold m0: `t7_pass: false` (including
`pod_fixture.py`'s own wait timeout, "uncertain: timed out waiting for
both workloads to exit; resources preserved", which still writes a
complete `t7-pod.json`), an `uncertain` result, a missing or incomplete
`t7-pod.json`, or a tool timeout. The matrix then goes on with T9 as the
sheet says for that T7 outcome. Only when T6 may run does the
`gbudget T6late` line decide. No helper encodes this rule; it is a sheet
line the operator reads (`jf $E/t7-pod.json t7_pass` must print exactly
`True`, Python's form of the JSON `true`).
Fills after r37 return to the table order (`T7`, `T6`) unless a later
decision keeps the T7-early order. Not taken: z15's resume after r36's
released T1-T4. It has not run in a real run yet and needs an unchanged
candidate; it remains open for a later run.

**Next fill must (t25):**

- Copy `tools/lab/guard-budget.py` byte for byte to `sh/guard-budget.py`
  (`cmp` in the fill checks). Its SHA256 moves from `5585c268…` to
  `9c53b72d0f52e38d6ac5123ed101267981ed48db4b3fb0666a18e249882eb2f5`, so
  `session.sh`'s `hpin` list, `pins.json` and `session.sh`'s own hash
  (the sheet's Phase 0 line and `pins.json`) move too.
- `tools/lab/p10-dryrun.py` moved (t25 round 2, committed): it starts at
  the first post-T4 gate of `T6`, `T6late` or `T7early`, accepts `T7early`
  and `T6late` for its required T7 and T6 gates, STOP-probes every
  post-T4 `gbudget` step the sheet names, and reports a sheet that mixes
  the two orders' gates. Its SHA256 moves from `49b2f902…` to
  `982962b13df67791593985f2e979e9c0b7a146431f1a03ac38d38bf555eb9bd8`
  (t25 round 2; recheck with `sha256sum tools/lab/p10-dryrun.py` at the
  fill commit), so the sheet's snapshot `sha256sum` line, the
  625 Phase 0 line and `pins.json`'s `tool_sha256`, `p10-dryrun.py` and
  `p10_dryrun_sha256` entries move. `test_p10_dryrun.py`'s `T7EarlyOrder`
  dry-runs the r34 sheet reordered this way (40 lines, all groups); the
  table order still runs as before.
- Run sheet Phase 10: move block 8 (T7) before block 7 (T6). Block 8's
  first line becomes `gbudget T7early` (with its `then` paths above) and
  the request upload's `budgetok T7` becomes `budgetok T7early`;
  `budgetok T7run` stays on the run line. Block 7's `gbudget T6` and
  `budgetok T6` become `gbudget T6late` and `budgetok T6late`, preceded by
  the fail-closed T7 rule above: T6 only after `t7_pass: true` or a T7
  that never started; after `t7_pass: false`, an uncertain result, a
  missing `t7-pod.json` or a tool timeout, T6 is unrun and T9 follows. The order line reads "T1-T4, T7, T6, T9, T10,
  T11, T8". The budget table gains rows T7early 1676 / 1624 s (27:04) and
  T6late 1361 / 1939 s (32:19), and its "no measured timeline past T4"
  paragraph points here.
- Run log template: the T7 line records GO, STOP→T6late, STOP→T9 or
  STOP→Phase 11; the T6 line records GO, STOP→T9 or STOP→Phase 11.

## Phases

Every phase writes a durable intent record before a mutating step and a result
after it; an intent without a result is **uncertain** and is never replayed.
Generic failure rule for all phases: stop dependent work, collect evidence,
do not kill or force anything (no `vm poweroff`, no `kill -9` of bhyve, no
forced unmount, no recursive delete through a mount), preserve failed
resources and report. Restart normal Rocky only when no candidate bhyve child
or vmm context could still exist.

Each sheet line runs in its own shell, so a check stops a later line only
through a file that the later line checks itself. The next fill applies the
[run-sheet passes](Run-sheet-passes.md) (lq4) to the zq3-r28 sheet: Phase 5's
drain, `select` and `stop-rocky`, and the host changes of Phases 2-4 and 7-8
and the T1-T10 starts, need passes that this Phase 1 attempt's checks wrote.
Cleanup and restore lines never need one.

### Pre-window dispatch rehearsal (task 025; fills after zq3-r34)

zq3-r31 (R31-1, a guest phase probe that failed) and zq3-r33 (R33-1, a
guest SSH session the controller lost) both stopped at T2 on harness
defects after a full window. y15 changed the controller's keepalive and
added `transport.json`, but only local tests ran it before
[zq3-r34](results/20261214-zq3-r34/README.md), where R33-1 did not recur.
From the first fill
after zq3-r34, every run rehearses the dispatch path against the
**running, stock Rocky** before the window, with
[`tools/lab/retained9p/rehearsal.py`](../../tools/lab/retained9p/rehearsal.py).
The rehearsal stops nothing and changes nothing on f3 or Rocky beyond what
the sheet already does (plus its own scratch: `$G/pod-preflight`, the
preflight request and three `$R/rehearsal-*` paths), needs no change to the reviewed fill's host state,
and never counts as a zq3 test. **Any `fail` blocks the window**: no
`select` and no `stop-rocky` in that attempt. Fix the cause, and if the fix
changes a pinned input, the fill gets a new review.

- **Dispatch leg (end of Phase 1, workstation, read-only).**
  `rehearsal.py dispatch` loads the fill's reviewed controller batch
  template (pinned by SHA256) and sets its Phase 8 placeholders to values
  that no guest can have (all-zero boot ID, provider nonce and manifest
  digest). The plan must pass the controller's own `validate` (candidate,
  f3 and Rocky targets, host-key pin files, the pinned `ssh` and `guest.py`).
  Then, through the controller's own `invocation` argv (guest SSH via the
  f3 jump, the 10 s × 6 keepalive on both) and `bounded_child`, it sends:
  - one `guest.py` case request. The real pinned `guest.py` refuses it at
    its boot check (`guest boot changed`), before it opens, creates or
    changes anything and before any path that could print a release token.
    Pass: exit 1 from `guest.py` (not OpenSSH's 255), exactly that refusal,
    a terminal with `syscall_success` false, and `transport.json` saying
    `exited`;
  - one silent **hold** (default 480 s since 045, was 320 s: longer than a
    T1 probe at about 200 s, a T7 run at 465 s and a T6 probe at 400 s, and
    at least two keepalive loss windows; the dispatch line needs a tool
    timeout of at least 900 s, its worst case being 255 + 480 + 15 = 750 s):
    the same argv runs a small fixed program that waits and then prints one
    terminal line. Pass: the session survives the silence. T2's dispatch in
    zq3-r33 was a 105 s session.
- **Stock-Rocky legs (end of Phase 3, after the pod build; added from the
  [r35 pre-mortem](r35-premortem.md#what-the-pre-window-rehearsal-025-should-exercise)).**
  - **T8-form lock probe.** T8's own 9r4 line, with its own file prefix
    (`rh-t8-lock`) and a request for m1 with the rehearsal mount ID
    (`rehearsal.py lock-request`), so `t6-lock` and `t8-lock-refusal` stay
    unclaimed. With no 9p mount the probe refuses exactly as T8 expects
    (`Refused: exact mountpoint, 9p source and mount ID required`, rc 10,
    ten `checks_not_run`). `rehearsal.py lock-check` checks the claim,
    status, verdict and check files. That runs the claim files, `rocky`,
    python3.9, the staged probe and `check-lock-report.py` end to end.
  - **Pod preflight.** `pod_fixture.py preflight` (opt-in mode; `build`
    and `run` are unchanged) runs `check_runtime` (podman, crun, conmon,
    seccomp hashes and NEVRAs), `check_rootfs` (read-only, on T7's own
    `$G/pod`), then copies the rootfs to its own `$G/pod-preflight` and
    runs **both** of T7's containers as no-ops (v35, R38-1) with T7's
    run-owned storage roots, MCS level and cgroup settings, but without the
    m0 bind: `preflight-w0` prints `hfs-preflight-ok` and waits on stdin
    while `preflight-w1` joins its network, IPC, UTS and PID namespaces,
    prints the marker and exits; then w0 is released. Pass: both exit 0
    with exactly the marker, no new AVC denial, its copy
    unchanged (no changed entry and no extra; `/etc/mtab` is staged, see
    [h25](#t7-podman-run-argv-and-the-staged-etcmtab-h25-r35-1)) and both
    containers removed (see
    [v35](#t7-shareable-ipc-the-two-container-preflight-and-sit0-v35-r38-1-r38-2)). The rootfs path is the argv's first positional,
    right before python. The request comes from the fill's
    pod template, the Phase 3 manifest and the rehearsal m0 ID
    (`rehearsal.py pod-request`); T7's own request is still written at
    Phase 8.
  - **SELinux queries (evidence only).** `pod_fixture.py selinux` reads
    `seinfo --genfscon=9p`, `sesearch -A -s container_t -t <type>` for
    file and dir, and `getsebool virt_use_nfs`. It changes no policy and
    is never a pass; a missing tool is recorded as `unavailable`. Paul
    decides from it (PM-3) whether T7 runs as is, takes a `context=` mount
    option or is recorded unsupported.
  - **Hold through `rocky`.** The same 480 s silence (045, was 320 s),
    through session.sh's `rocky` (ServerAlive 15 s × 8), which T6 and T7
    use: the program arrives on stdin (`python3.9 -I -B - 480`, from
    `rehearsal.py hold-source`) and `rehearsal.py hold-check` checks its
    one terminal line.
  - **f3 host snapshot.** `host_snapshot.py --label rehearsal` against an
    empty, fresh `$R/rehearsal-snapshot`, then `rehearsal.py
    snapshot-check`. That proves f3's python3.12 path and the record shape.
    correlate.py's k04 never accepts a `rehearsal` record.
- **Phase-probe leg (Phase 4, f3 as root, right after the observer enrol
  and before Phase 5).** `rehearsal.py phase-probe` runs the runtime's
  exact phase-probe SSH argv (`execProbe`; a test compares the two, the 2 s
  × 2 keepalive included) with the exact `installed.py` bytes
  (observer_key.py's forced-command pin), five rounds each of the full and
  the `phase` probe, from f3 to Rocky with the run's own enrolled observer
  key, the F1 `ssh` pin and `$R/observer/rocky-known_hosts`. On the stock
  kernel the probe raises inside the guest (no installed admission). That
  is the expected `probe-refused` outcome: SSH, the key's `from=`, the
  forced command and python all ran the exact probe inside its 10 s bound.
  OpenSSH's 255, `observer refused`, a timeout or any other exit fails. On
  a failure the attempt takes the existing Phase 5x abort, which removes the
  observer key on Rocky and f3.
- **What it does not show.** It cannot reproduce a guest pause under the
  test kernel (R33-1's suspected cause, PM-8) or an ALL-scope recall racing
  the probe's two reads (R31-1's leading candidate). Nor can it show PM-1
  (R34-1's `EAGAIN` elsewhere), PM-2 (the stock kernel has swap, so
  `memory.swap.max` exists), PM-6 (a real T6 lock run) or PM-7 (T10/T11).
  Those need the window and the test kernel. The Phase 10 dry run (PM-5)
  belongs to task 625, not to this rehearsal. It does catch, before Rocky
  stops, every defect of the paths themselves: pins, host keys, targets,
  jump, `from=`, the forced command, python, stdin delivery,
  `transport.json`, the lock line's files, the container runtime pins and
  a container start, f3's snapshot path, and anything that ends a quiet
  session.
- **Standalone use.** The dispatch leg can also run any day before a fill
  against the latest reviewed template (it changes nothing). The
  phase-probe leg needs an enrolled observer key, so outside a run it would
  need its own observer_key.py enrol and remove. Do not do that without
  recording it on the task, and check that `restored_pre_run` is true.

The sheet lines and passes are in
[Run-sheet passes](Run-sheet-passes.md#pre-window-dispatch-rehearsal-025).

### Phase 0: local preparation (workstation, B)

- Actions: the FreeBSD CGO `controlledruntime.test` binary (for the host FD
  rerun) and the `fdescfs-namespace` helper are already rebuilt from `5ecabfd8`
  (r35 rebuild, Fedora 45 toolchain) and pinned (`9f9d5160…`, `94546d77…`,
  reproducible; recipe
  `tools/lab/build-fdescfs-window-artifacts.sh`, record
  `docs/lab/zq3-fdescfs-window/build-record.json`); rebuild only to re-verify.
  The fdescfs window pins are reviewed in `docs/lab/zq3-fdescfs-window/pins.json`;
  the exact plan JSON is filled in Phase 4 from fresh facts with
  `tools/lab/fdescfs-window-plan.py`. Write the run config, the G5 kernel plan
  (`rocky_kernel.py plan`), enrollment request *templates* and the controller
  batch plan (`check-retained9p.sh check --plan` gives its hash). While T5
  stays deferred (q64, below), the batch template declares it: a `deferred`
  entry `{"case": "mapped-pressure", "reason": ...}` and only the four other
  requests (z64); `check` must print `cases_planned` without and `deferred`
  with `mapped-pressure`. The
  enrollment requests cannot be complete here: `BootID`, `ProviderNonce` and
  `Observer.ManifestHash` exist only in the controlled boot and are filled in
  Phase 8 step 0.
  Run all local tests (`python3 -B -m unittest` in `tools/lab/retained9p`,
  `tools/lab/test_fdescfs_window.py`, `test_fdescfs_window_plan.py`,
  `test_runtime_guard.py`, artifact tests, `go test` for touched packages,
  shellcheck). Since 0y4 (R30-1) the fill also runs
  `tools/lab/fill-helper-pins.py` (`refresh`, then `check` and `requests`)
  on its own directory, and the sheet's Phase 0 repeats `check` and
  `requests`: a helper whose embedded pins do not match the fill's files
  stops here ([run-sheet passes](Run-sheet-passes.md#helper-pins-before-the-window-0y4-r30-1)).
  Since 625 (r35 pre-mortem PM-5) the fill and the sheet's Phase 0 also run
  `tools/lab/p10-dryrun.py run $D`: every Phase 10 line after T4 (T6 and T8
  lock lines, `gbudget` T6/T7/T9/T10/T8, ARM and RESTART argv, the
  three-argument `obs`, `lost-reply`, `k04`, `host_snapshot.py`) runs on a
  scratch copy of the fill against synthetic state built by the real
  controller and correlator, with ssh replaced by a stand-in, so no
  post-T4 line is first run inside the window. A finding stops before any
  host change ([run-sheet passes](Run-sheet-passes.md#phase-10-dry-run-past-t4-625-r35-pre-mortem-pm-5)).
  It does not replace the host rehearsal (025): f3's python3.12, Rocky's
  podman and SELinux, the real daemon and timing need a host.
- Changes: workstation files only.
- No remaining Phase 0 gaps: the run config/enrollment generator (G2, s34)
  and the window plan filler (G12, v34) are implemented.
  Controller target addresses and host-key pins (G8) are implemented: the
  batch plan's `host`/`guest` entries name the pin files above. G2 is
  implemented (s34, pending review/pinning,
  [runtimeprep](../../internal/runtimeprep/README.md)); the G3 helper is built
  with `tools/lab/build-init-helper.sh`. The G2 sessions must exist before the
  G4 argv record, so the order is, on the workstation after the Phase 1 launch
  facts exist and before Phase 2 staging:
  1. `hfs-runtime-prep generate`: its spec `Exporter.Args` is the G4
     controlled argv (Phase 7) with `{{session:0}}`/`{{session:1}}` as the
     hfs0/hfs1 `hfs-controller` values. It draws the sessions and writes the
     run config, keys, G3 plan and request template.
  2. `tools/lab/directlaunch/argv.py generate --session <hfs0> --session
     <hfs1>` with the two sessions from `generation.json` (G4).
  3. `argv.py verify --runtime-config <bundle>/runtime-config.json` and
     `hfs-runtime-prep check-argv --bundle … --record … --record-sha256 …`
     must both pass: same args element by element and in order, same exporter
     path/digest, same run ID and the same session for each share tag. Any
     difference means regenerating from a corrected spec (new sessions, then a
     new record), never editing the config or the record.
- Evidence: hashes of every staged byte, plan files and their SHA256.
- Failure: fix locally; nothing remote has happened.

### Phase 1: fresh read-only facts (f3 and Rocky, B)

- Actions: one bounded read-only batch per host over pinned SSH, stdout and
  stderr kept separate, no retry: everything in the baseline table plus the
  *new* items above. (The fdescfs controller's own `facts` call needs the
  staged inspector, so it runs at the start of Phase 4.) The f3 batch includes
  the G4 launch facts, `doas -n /usr/local/bin/python3.12 -I -B - facts <
  tools/lab/directlaunch/host.py` (read-only, nothing staged): rocky.conf,
  vm-run, firmware (package symlink text and confined target) and UEFI vars
  hashes, the last vm-bhyve launch block (the
  retained one is from 2026-11-02, PID 6444; Rocky has since restarted as PID
  80203), `vm list`, `/dev/vmm`, interfaces, `vm-public` members, nmdm nodes,
  processes. Choose a free tap unit (`tap100`..`tap999`) from it.
  Unless T7 is skipped (`PM=skip`), the Rocky batch records the pod runtime
  pins in one labelled section:
  `echo '== pod-runtime'; for p in /usr/bin/podman /usr/bin/crun /usr/bin/conmon
  /usr/share/containers/seccomp.json; do sha256sum -- "$p"; printf '%s\t' "$p";
  rpm -qf --qf '%{NEVRA}\n' -- "$p"; done` (each NEVRA line names its path, so
  the fill never relies on line order).
  The Rocky batch also records Rocky's clock and nightly upgrade (N1, the
  Phase 5 nightly gate): `timedatectl` (the `Time zone:` and `System clock
  synchronized:` lines), `systemctl list-timers --all
  unattended-upgrade-rocky.timer`, `systemctl cat
  unattended-upgrade-rocky.timer` and the stamp `cat
  /var/lib/unattended-upgrade/last-daily`. The fill takes the time zone from
  `timedatectl`, never from `date -u` output (which always prints UTC):
  zq3-r12's fill did and wrongly assumed Rocky runs on UTC; Rocky is on
  `Europe/Sofia`, so the 00:55 local upgrade is 22:55 UTC in winter (run-time
  revision R1, [zq3-r12 record](results/20261118-zq3-r12/README.md#run-time-revision-r1)).
  The gate must compute in that zone, and the stamp shows whether today's
  local run already happened.
- Preconditions to continue: Rocky running PID matches, all four FreeBSD VMs
  stopped, swap unused, pool ONLINE with the disk headroom above, `fusefs` and
  `fdescfs` state as recorded, `/dev/fd` is devfs, f3's route to
  `10.20.0.123` still directly connected on the interface carrying
  `10.20.0.133` (else the observer key's `from=` would refuse), PoC share path on f3 present
  (R6), Rocky default kernel/grubenv unchanged, SELinux enforcing, one-line
  `authorized_keys` hash recorded, and `/.autorelabel` absent on Rocky (R7).
- Evidence: `f3-facts.json`, `rocky-facts.json` with timestamps.
- Failure: any mismatch stops; produce a revised plan.

#### Pod request runtime pins (e94)

`pod_fixture.py` hard-codes no package version (Rocky runs `dnf -y upgrade`
nightly at 00:55 Rocky-local, which is `Europe/Sofia`; the NEVRAs once in the script went stale with EL9.9 and
zq3-r11 skipped T7). The fill derives both runtime pin sets of the T7 request
template (`pod/pod-request.TEMPLATE.json`) from the Rocky facts that serve as
the run's baseline, the `== pod-runtime` section above:

```json
{
  "version": "homelabfs-retained9p-pod/2",
  "run_id": "<run ID>",
  "fixture_sha256": "<sha256 of tools/lab/retained9p/pod_fixture.py>",
  "rootfs_manifest_sha256": "PHASE3_POD_MANIFEST_SHA256",
  "runtime_sha256": {"podman": "<sha256sum /usr/bin/podman>", "crun": "<sha256sum /usr/bin/crun>",
                     "conmon": "<sha256sum /usr/bin/conmon>",
                     "seccomp": "<sha256sum /usr/share/containers/seccomp.json>"},
  "runtime_nevra": {"podman": "<rpm -qf /usr/bin/podman, e.g. podman-5.8.5-3.el9_9.x86_64>",
                    "crun": "<rpm -qf /usr/bin/crun, e.g. crun-1.29.1-1.el9.x86_64>"},
  "m0": {"tag": "hfs0", "mount_id": "PHASE8_M0_MOUNT_ID"}
}
```

- `version` is now `homelabfs-retained9p-pod/2`; a `pod/1` template copied
  from zq3-r11 or earlier refuses (`request lacks runtime_nevra`).
- `runtime_nevra` has exactly the keys `podman` and `crun`, each the full
  `rpm -qf --qf '%{NEVRA}\n'` output for that path (one owner, no trailing
  newline). conmon and seccomp stay SHA256-only.
- The fill's template check (in the private fill dir, `derive-templates.py`
  through zq3-r11) must compare `runtime_nevra` with the facts exactly as it
  already compares the four `runtime_sha256` values, and the filled-plan
  README records both. `p10-requests.py` copies the template and only
  replaces the `PHASE3_`/`PHASE8_` placeholders, so it needs no change.
- If Rocky upgrades podman or crun between the fill's facts and T7 (a nightly
  run crossed), T7 refuses at `check_runtime` (SHA256 or `runtime_nevra`
  differs); re-collect the facts and refill instead of editing the request.

#### T7 swap limit on a kernel without swap (425, r35 pre-mortem PM-2)

The test kernel is `allnoconfig` + `kernel.config` + `olddefconfig`, which
leaves `CONFIG_SWAP` off. Linux 6.1 creates `/proc/swaps` and registers the
cgroup v2 `memory.swap.*` files only under `CONFIG_SWAP`, so the guest has no
`memory.swap.max`, and every earlier `pod_fixture.py` (r34's pin
`7c1e545f…` and every pin before it, and main's `3de7d3b1…` after 025's
preflight) died in `observe` with `FileNotFoundError` before any T7 check
ran. 425 resolved the fragment on the pinned v6.1.190 source (`CONFIG_SWAP`,
`CONFIG_BPF_SYSCALL` and therefore `CONFIG_CGROUP_BPF` all unset) and booted that kernel in QEMU: a
child cgroup with `+memory +pids` has no `memory.swap.*` files and
`/proc/swaps` is absent. That build lacked the HomelabFS patches (they touch
no swap or cgroup Kconfig).

`pod_fixture.py` now decides from the guest itself and records it in the
verdict's `baseline.swap`:

- `/proc/swaps` absent (no `CONFIG_SWAP`, the candidate): `podman run` gets no
  `--memory-swap`, and `memory.swap.max` must be **absent** from the
  container's cgroup (`limits.memory.swap.max.value` = `"absent"`). Nothing in
  that guest can swap. A file that is there anyway fails T7.
- `/proc/swaps` present (any kernel with swap, even with no swap device
  active): unchanged, `--memory-swap=268435456`, and `memory.swap.max` must
  read `0`; a missing file still fails T7. This includes a kernel with
  `CONFIG_SWAP` but swap accounting off (`swapaccount=0` or
  `cgroup.memory=noswap`): it has `/proc/swaps` and no `memory.swap.max`, so
  it still fails T7, as before.

The 025 `preflight` mode builds its argv from the same guest fact, so the
pre-window rehearsal runs exactly the flags T7 will use, and records `swap`
in `preflight.json`.

Pins: the next fill moves `pod_fixture.py` from main's `3de7d3b1…` (and any
earlier pin, r34's `7c1e545f…` included) to the 425 digest in that fill's
`pins.json` (`cde57d9b…` at the 425 merge).

`memory.max` and `pids.max` checks are unchanged. Read-only confirmation on a
lab host, not needed for the change to be correct (both branches are tested):
`grep -E '^(# )?CONFIG_(SWAP|BPF_SYSCALL|CGROUP_BPF)[ =]' <candidate package>/linux/config`
on the workstation, or `test -e /proc/swaps` on Rocky booted into the test
kernel. The open point this left, the missing
`CONFIG_BPF_SYSCALL`/`CONFIG_CGROUP_BPF`, is the kernel change a25 made
(next section). `CONFIG_SWAP` stays off after a25: turning it on would move
T7 to the swap branch above, which this kernel has never exercised.

#### T7 cgroup v2 device rules need cgroup BPF (a25, zq3-r37 review D2)

Every candidate up to r37 (`allnoconfig` + `kernel.config` +
`olddefconfig`) has no `CONFIG_BPF_SYSCALL`, no `CONFIG_CGROUP_BPF` and no
`CONFIG_CGROUP_DEVICE`. On cgroup v2 crun applies the container's device
rules by loading a `BPF_PROG_TYPE_CGROUP_DEVICE` program with `bpf()` and
attaching it to the container cgroup, so on those kernels T7 is expected to
fail at w0's start (`t7_pass` false, "w0 exited before ready", crun's error
in `w0.stderr`); the r37 fill review recorded that as D2.

a25 adds `CONFIG_BPF_SYSCALL=y`, `CONFIG_CGROUP_BPF=y` and
`CONFIG_CGROUP_DEVICE=y` (the v1 controller still exists in 6.1; set as in
Rocky's stock kernel) to `kernel.config`, nothing else; the fragment's
SHA-256 moves from `ae1cd44e…` to `b4f3a5a0…`. `kernel.POD_REQUIRED` now
lists `BPF_SYSCALL` and `CGROUP_BPF`, so `abi.py` and `admit.py` refuse the
r35-r37 candidate. What olddefconfig adds is in the
[artifacts README](../../tools/integration/artifacts/README.md): the orchestrator's local `make olddefconfig` on the pinned 6.1.190 tree (tarball sha256 `4f3c00db…`) gave exactly these nine options: the three set here plus `BPF_EVENTS`, `BPF_UNPRIV_DEFAULT_OFF`, `NET_SOCK_MSG`, `PAGE_POOL`, `SOCK_CGROUP_DATA` and `TASKS_TRACE_RCU`; no JIT, no `BPF_LSM`.

**Before the next zq3 run:** a new candidate (a local kernel rebuild, then a
new fill). Task z25 changes the guest patches in parallel; build one
candidate that carries both. Until then, a fill on the old candidate keeps
D2's expectation for T7. Not covered: whether systemd's own device BPF
for the scope and SELinux's `bpf` checks for `container_runtime_t` pass on
the booted kernel; only the run shows that. `kernel.py` changed too, so the package's recorded `recipe_sha256` moves with `config_sha256`.

#### T7 `podman run` argv and the staged `/etc/mtab` (h25, R35-1)

r35's pod preflight exited 127: `run_args()` put `POD/rootfs` right after
`--rootfs`, which is a boolean flag, so podman took the path as the image
and `--read-only` and every later option as the command. Now:

- `--rootfs` stays among the options and `POD/rootfs` is the first
  positional, right before `python3.9`, for T7's `w0` and `w1` and for the
  025 preflight (which derives from `w0`). Tests parse the argv as podman
  does and pin this; r35's order is a negative test.
- `w0` drops `--dns=none`. With the order fixed, podman refuses it with
  `--network=none` (`conflicting options: dns and the network mode: none`,
  rc 125; upstream v5.8.5 `cmd/podman/containers/create.go`, and podman 6.2
  on the workstation). Under `--network=none` podman mounts nothing over
  `/etc/resolv.conf`, so the rootfs's empty file is what the pod sees.
- The rootfs manifest stages `/etc/mtab` -> `/proc/mounts` (`origin:
  fixture`). podman creates that link in the host-side tree on every start
  and leaves an existing name alone. Workstation evidence (rootless podman
  6.2.0, crun 1.31, SELinux disabled, the exact fixed preflight argv with a
  static no-op as the command; every option was accepted, the label level
  had no effect there): without staging, the only extra is the
  `/etc/mtab` link; with staging, zero changes and zero extras. With r35's
  argv the extras were exactly r35's three (`/etc/mtab`, empty
  `/run/.containerenv`, `/run/secrets`) and crun printed r35's error. So
  `/run` stubs only appear when the options are not applied; the preflight
  check stays exact and fails on them.
- `no-op output differs` in r35 followed from the 127: crun never ran
  python, so stdout was empty and not the marker.

What the lab still has to show (Phase 3 preflight): rc 0, the marker, no
AVC, and `after` = no change and no extra under enforcing SELinux with
podman 5.8.5. T7's own check still tolerates empty added files and dirs,
unchanged.

Pins: the next fill moves `pod_fixture.py` from r35's `cde57d9b…` to the h25
digest in its `pins.json`. The rootfs manifest gains one entry, so its
digest changes too: the fill's read-only `pod_fixture.py manifest` digest
and Phase 3's `PHASE3_POD_MANIFEST_SHA256` both come from the new fixture.

#### T7 shareable IPC, the two-container preflight and `sit0` (v35, R38-1, R38-2)

[zq3-r38](results/20261216-zq3-r38/README.md) ran T7 for the first time and
it failed in about 6 s on two harness points. Task v35 changes
`pod_fixture.py` only; `pod_workload.py`, the request shape, the kernel
and the run sheet's lines are unchanged.

- **R38-1, IPC.** `w0` now starts with `--ipc=shareable` instead of
  `--ipc=private`. It still gets an IPC namespace of its own (never the
  guest's), but podman 5.8.5-6 lets `w1`'s `--ipc=container:w0` join only
  a shareable donor ("non-shareable IPC (hint: use IpcMode:shareable for
  the donor container)"). The judged result is the same as before: w0's
  IPC namespace differs from the guest's and w1 shares it.
- **The 025 preflight starts both containers.** One container could not
  catch a donor that w1 may not join. `preflight` now runs T7's own `w0`
  and `w1` argv (names `…-preflight-w0`/`-w1`, no m0 bind): w0 prints the
  marker and waits on stdin, w1 joins its network, IPC, UTS and PID
  namespaces and prints the marker, then w0 is released and both are
  removed (`podman rm --ignore`, w1 first). One 120 s bound covers the
  pair. No container is killed; the w1 `podman run` client process is
  still killed by `Host.run` on a timeout, as in the old single-container
  preflight (v35 review note 6): a w0 that never reports or never exits fails
  the preflight and stays. The sheet's `pgrant` fields are unchanged
  (`preflight_pass`, `t7_pod_touched`, `container_removed`, which now
  means both); `podman` in `preflight.json` is now `{w0, w1}`.
  Podman's R38-1 refusal of w1 is a negative test.
- **R38-2, `sit0`.** Checked against the config inputs in the repository:
  `tools/integration/artifacts/kernel.config` sets `CONFIG_IPV6=y` and
  has no `IPV6_SIT` line, and `kernel.py` resolves the fragment with
  `allnoconfig`, then `olddefconfig`, which gives a newly visible symbol
  its Kconfig default. `IPV6_SIT` is `default y`, so the r38 kernel has
  `CONFIG_IPV6_SIT=y`, and the kernel then creates the fallback device
  `sit0` in every new network namespace. This is now confirmed: the orchestrator read the r38 package's resolved `linux/config` on 2026-12-16, which has `CONFIG_IPV6_SIT=y`, `# CONFIG_IPV6_SIT_6RD is not set` and `CONFIG_IKCONFIG_PROC=y` (the
  resolved `.config` `799539e5…` is in the package, not in the
  repository).
  **Default taken (Paul's "always assume the default"): no kernel
  rebuild; the fixture accepts exactly `lo` plus `sit0`, and only when
  all of these hold:**
  - the booted kernel's own `/proc/config.gz` (the fragment has
    `CONFIG_IKCONFIG_PROC=y`) says `CONFIG_IPV6_SIT=y` or `=m`; the value
    is recorded in the verdict's `baseline.kernel_config`. A missing or
    unparsable file is `unavailable` and refuses;
  - the workload reports `sit0` without `IFF_UP`;
  - the outside view of the container's namespace (`/proc/PID/net/if_inet6`
    and `/proc/PID/net/fib_trie`, recorded as `outside.ROLE.net`) shows no
    IPv6 address on any device but `lo` and no IPv4 `LOCAL` address
    outside `127.0.0.0/8`.
  Each accepted role is recorded in the verdict's `accepted_links`. Any
  other link set, an UP `sit0`, an address, or unobserved addresses is a
  failure as before, and a pod with only `lo` passes as before without
  reading those files' results.
- **Not shown locally (the next run shows it):** that podman 5.8.5-6 on
  Rocky accepts the join with a shareable donor under enforcing SELinux
  (Phase 3 preflight, stock kernel), and that the r38 kernel's
  `/proc/config.gz`, `if_inet6` and `fib_trie` read as the tests assume
  (T7 itself). If one of the three files does not, T7 fails closed on
  `sit0 not accepted: …` with the reason.

Pins: the next fill moves `pod_fixture.py`'s digest in its `pins.json` (and
every `fixture_sha256` in the pod request templates) to the v35 file.
`pod_workload.py` (`c714370f…`) and the rootfs manifest are unchanged. No
test under `tools/lab` pins the fixture's digest; they compute it.

#### T7 audit evidence bound and the bounds survey (z35, R39-1)

[zq3-r39](results/20261216-zq3-r39/README.md#r39-1-t7s-audit-evidence-went-over-the-fixtures-256-kib-bound-because-of-the-runs-own-constant-ssh-logins-harness-defect)
ran T7 to its end. Its only failure was "audit: AVC evidence incomplete
(rotated, unreadable or oversized)": `audit_delta()` refused any delta
over 256 KiB, and the audit log grew 451,878 bytes in T7's 195 s, with
no AVC. The growth was root SSH session records (about 14-15 logins a
minute through the whole hfs boot, probably the run's own f3-side
sessions; that source is inferred, not proven). Task z35 changes
`pod_fixture.py` only; `pod_workload.py`, the request, the kernel and
the sheet's lines are unchanged.

**Default taken (Paul's "always assume the default"): bound the AVC
evidence, not the log's growth.**

- `audit_delta()` reads exactly the bytes from the mark to the size it
  stats at entry, in 256 KiB chunks (`AUDIT_CHUNK`) through a new
  `Host.read_at`, carrying a partial line across chunks. `Host.read` is
  unchanged. It never holds more than one chunk plus one partial line.
- It keeps exactly the lines the old filter kept (`avc:` and `denied`;
  `USER_AVC` denials match it too). `SELINUX_ERR` records stay outside
  the judgement, as before: nothing new passes and nothing new fails.
- It still fails closed (`None`, the same failure text) on an inode
  change before or after the read (rotation), a size below the mark
  (truncation), an unreadable log, a read error or short read mid-way,
  a delta over `AUDIT_CAP` (32 MiB, 74x r39's delta and about 4 h of its
  background), and more than `AUDIT_AVC_LINES` (256) kept lines. New:
  an unreadable log or a read error after the mark now gives a complete
  `t7-pod.json` with `t7_pass` false (exit 1) instead of a refusal
  without a verdict (exit 2). The same holds for Phase 3's `preflight`:
  it now writes `preflight.json` with `preflight_pass` false ("audit log
  rotated or overflowed: AVCs unknown", exit 1) instead of refusing.
  Admission's `audit_mark` is unchanged: no audit log still refuses
  before any write.
- One AVC denial buried in an r39-sized delta (r39's record mix:
  `CRYPTO_KEY_USER`, `USER_START`, `CRED_ACQ`, `USER_END`, `USER_LOGIN`
  and the rest) is found, and T7 fails on it as before.
- Cost: reading and filtering a 32 MiB delta took about 0.1 s on the
  workstation (three runs, 0.099-0.107 s); r39's 452 KB takes about 1 ms.
  Even at 20x slower on Rocky it is far inside the 285 s between
  `RUN_SECONDS` (315 s) and the 600 s sheet timeout (D1). The read runs after
  `run_containers`, so `RUN_SECONDS`, the "never kill a container" rule
  and the preserve-on-failure path are unchanged.

Pins: `pod_fixture.py` moves `c79847c5…` → `c84d7d23…`. The tree's only
copies of the old digest are in the zq3-r39 filled plan's files, which are
history; the next fill re-pins it (its `pins.json` and
every `fixture_sha256` in the pod request templates).

**The bounds survey (orchestrator addition to z35).** Every bound and
timeout of `pod_fixture.py` and of T6's path, against the value a run
recorded (r39 for T7; r36 for T6, which has not run since). "Margin" is
bound / recorded.

| Bound | Value | Recorded | Margin | Status |
|---|---|---|---|---|
| Audit delta (`AUDIT_LIMIT` → `AUDIT_CAP`) | 256 KiB → 32 MiB | r39: 451,878 B in T7 | 0.58x → 74x | **fixed (z35)** |
| Kept AVC lines (`AUDIT_AVC_LINES`) | 256 | r39: 0 | - | new |
| Workload stdout/stderr (`STREAM_LIMIT`) | 256 KiB each | not recorded; the tests' canned w0 is 31,896 B | about 8x (estimate) | open item 3 |
| `Host.run` stdout (`MANIFEST_LIMIT`) | 4 MiB | not recorded; largest is `rpm -q` of the 83-entry closure's packages | likely > 5x | open item 3 |
| `memory.max` (`MEMORY`) | 256 MiB | r39 recorded the limit (268435456), not the peak | unknown | open item 3 |
| `pids.max` (`PIDS`) | 64 | r39 recorded the limit (64), not the peak; one python plus one forked matrix child at a time | > 10x (by design) | ok |
| Workload deadline (`WORKLOAD_SECONDS`) | 240 s | r39: whole T7 line 195 s; containers started at guest 1257.16 s and 1263.67 s (about 14:33:07, 5 s in), so each workload lived at most about 190 s | **≥ 1.26x, actual unknown** | **raised to 390 s (045)** |
| Container wait (`RUN_SECONDS`) | 315 s | r39: at most about 190 s | **≥ 1.66x, actual unknown** | **raised to 465 s (045)** |
| Matrix child (`CHILD_SECONDS`, `pod_workload.py`) | 150 s each | not recorded | unknown | open item 1 |
| Preflight pair (`PREFLIGHT_SECONDS`) | 120 s | r39: "w0 and w1 rc 0", no time; Phase 3 on stock Rocky, no 9p | unknown, likely > 5x | open item 3 |
| `rpm` / `podman inspect` / `podman rm` / closure / SELinux query timeouts | 30-120 s | not recorded; each kills only its client | unknown | open item 3 |
| Request read / `hash_file` / `read_source` | 16 KiB / 256 MiB / 64 MiB | small JSON / podman binary / stdlib files | > 5x | ok |
| T7 sheet tool timeout (D1) | 420-600 s (r39: 600) | r39: 195 s | 3.1x | ok |
| T7 guard charge (`T7`, `T7run`) | 615 s | r39: 195 s | 3.2x | ok |
| T6 probe overall budget (`p10-requests.py`, the probe's maximum `OVERALL_SECONDS_MAX`) | 240 s | r36: the T6 line took 188 s (`rc=0`, ten checks) | **1.28x** | **raised to 400 s (045)** |
| T6 probe case budget (`CASE_SECONDS_MAX`) | 150 s | r36: per case not recorded | unknown | open item 2 |
| T6 probe entry / report timers | 238 s / 10 s | not recorded | - | ok (hang detectors) |
| T6 sheet tool timeout | ≥ 300 s | r36: 188 s | 1.6x | **460 s, never more (045)** |
| T6 guard charge (`T6`, `T6late`) | 300 s | r36: 192 s gate to end | 1.56x | **460 s (045)** |

**T6 path against the current fixture and kernel.** The T6 line and its
request are unchanged since r36: `guest-lock-probe.py` `5c594ab9…` and
`check-lock-report.py` `0631472e…` are byte-equal in the r36 and r39
fills and on main, and the request budgets are 240/150 s. T6 runs only
after `t7_pass: true`, which removes both containers and the pod payload,
and its run-owned paths do not overlap T7's. The kernel did change:
r36 ran `feefd6ba…` (config `1a4d2db1…`); r38 and r39 ran `04b09fb2…`
(config `799539e5…`), which adds a25's BPF/cgroup options, z25's
`eagain-exit` line and z25's recall waits in patches 0003 and 0004. T6's
lock work has never run on that kernel: r38 and r39 ran only T8's refusal
probe (rc 10, no lock work) and Phase 3's rehearsal (rc 10, stock kernel).

**Default taken for the two bounds under 2x: not changed in z35;
recorded as open items.** Why: each one is pinned in more than the
fixture. Raising T6's 240 s needs the probe's own maximum, the
`p10-requests.py` budgets, the sheet's tool timeout and the 300 s guard
charge, which moves `T6late`'s latest start (t25's arithmetic and
`test_guard_budget.py`). Raising `WORKLOAD_SECONDS` needs
`pod_workload.py`'s `WORKLOAD_SECONDS_MAX`, which changes its pin and the
rootfs manifest digest `4591e6a2…`, and `RUN_SECONDS` must stay under the
600 s cap D1 keeps for T9 (045 supersedes this cap: D1 is now 750 s with
T7 charged 765 s; see its section). Neither record gives the number that decides
it. A too-tight bound fails closed (T6 uncertain, T7 `uncertain`, both
preserving everything); it costs a run, not safety.

Open items:

1. **T7 workload time** (done in 045 from r39's container start times: raised to 390 s). Read `monotonic_ns` of the first and last events
   in r39's preserved `w0.stdout` and `w1.stdout`
   (`/var/tmp/hfs-zq3-zq3-r39/pod/evidence/` on Rocky, read only) or
   `t7-pod.json` in the r39 run log. If either workload ran more than
   120 s, raise `WORKLOAD_SECONDS_MAX`/`WORKLOAD_SECONDS` and
   `RUN_SECONDS` together (with the workload re-pin and a new PM digest)
   in its own task, keeping `RUN_SECONDS` plus setup under 600 s (045
   supersedes the 600 s: D1's cap is now 750 s).
2. **T6 time on the r38/r39 kernel** (045 raised the chain to 400 s; per-case times are still unrecorded). r36's 188 s used 78% of the
   probe's 240 s on the older kernel. Either raise the T6 budget chain
   (probe maximum, request, sheet timeout, guard charge, `T6late`) in its
   own task, or record per-case times in the next T6 and decide then.
3. **Unrecorded peaks:** workload output bytes, memory peak, preflight
   duration and each `Host.run` call's time. The verdict already holds
   the workload streams; a later fill can read their sizes from
   `t7-pod.json` and the evidence directory without a code change.

#### T6 and T7 time limits raised to 2x (045)

The z35 survey above left two limits under 2x the recorded value: T6's
probe overall budget (240 s against r36's 188 s T6 line, 1.28x) and T7's
workload deadline (240 s against r39's workloads, which lived up to
about 190 s, ≥ 1.26x). A limit fails closed and preserves everything, so
a too-tight one costs a run, not safety. Task 045 raises both to at least
2x and moves every dependent bound with them. **Defaults taken (Paul's
"always assume the default"):** the smallest raise at or above 2x on a
round value; every other bound keeps its relation to these two; the
gates' structure (725's "T7 yields to T9", t25's "T6late yields to T9")
is unchanged.

| Bound | Before | Now | Margin now | Where (test) |
|---|---|---|---|---|
| T6 probe overall maximum (`OVERALL_SECONDS_MAX`) / entry timer | 240 / 238 s | **400 / 398 s** | 2.13x r36's 188 s | `guest-lock-probe.py` (`test_guest_lock_probe.py`) |
| T6 probe case maximum (`CASE_SECONDS_MAX`) | 150 s | 150 s (unchanged: one worst-case syscall, no per-case record) | - | same |
| T6 request `budgets` (fill's `p10-requests.py`, T6 m0 template) | 240 / 150 | **400 / 150** | - | the next fill |
| T8 request and the Phase 3 lock rehearsal (`rehearsal.py` `LOCK_BUDGETS`) | 240 / 150 | 240 / 150 (unchanged: T8 refuses in about 1 s) | - | `rehearsal.py` |
| T6 sheet tool timeout (the T6 lock-probe line) | ≥ 300 s | **460 s, never more** (probe 400 + 60, equal to the T6late charge: 1779 + 460 + 71 = 2310, T9's latest start) | - | the next fill's sheet, `Guest-lock-probe.md` |
| T6 guard charge (`T6`, `T6late`) | 300 s | **460 s** (probe 400 + SSH and operator 60) | 2.4x r36's 192 s gate to end | `guard-budget.py` (`test_guard_budget.py`) |
| T7 workload deadline (`WORKLOAD_SECONDS_MAX`, `WORKLOAD_SECONDS`) | 240 s | **390 s** | 2.05x r39's about 190 s | `pod_workload.py`, `pod_fixture.py` (`test_pod_fixture.py`) |
| T7 matrix child (`CHILD_SECONDS`) | 150 s | 150 s (unchanged; capped by the workload's time left minus 5 s) | - | `pod_workload.py` |
| T7 container wait (`RUN_SECONDS`) | 315 s | **465 s** (workload + the old 75 s) | 2.4x | `pod_fixture.py` (`test_pod_fixture.py`) |
| T7 sheet tool timeout (D1) | 420-600 s | **570-750 s** (`RUN_SECONDS` + 105 to the charge − 15, the old offsets) | 2.9x r39's 195 s at the floor | the next fill's sheet |
| T7 guard charge (`T7`, `T7run`, `T7early`) | 615 s | **765 s** (`RUN_SECONDS` 465 + 300 setup and teardown, as before) | 3.9x r39's 195 s | `guard-budget.py` (`test_guard_budget.py`) |
| Phase 1 dispatch hold (`rehearsal.py dispatch`'s `HOLD_SECONDS_DEFAULT`) | 320 s | **480 s** (longer than `RUN_SECONDS` 465 and the T6 probe's 400 s; cap 600 unchanged); the dispatch line's tool timeout ≥ 900 s (guest leg 255 + 480 + 15 = 750 s) | - | `rehearsal.py`, `Run-sheet-passes.md` (`test_rehearsal.py`) |
| Phase 3 hold through `rocky` (the literal in the canonical sheet lines: `python3.9 -I -B - N`, `hold-check --seconds N`) | 320 s | **480 s** (same reason; tool timeout ≥ 600 s) | - | `Run-sheet-passes.md`, this plan's Phase 3 text (`test_rehearsal.py` `SheetHoldLineTests`) |

The order child alarm (150) < parent wait (151) < workload deadline (390)
< `RUN_SECONDS` (465) < sheet tool timeout (570-750) < T7 charge (765)
holds, as before. z35's audit read keeps its 285 s between `RUN_SECONDS`
and the sheet's cap (465 to 750).

**D1 at the new numbers (supersedes z35's "under 600 s").** A hung T7
whose line is cut at the sheet's cap, started at `T7early`'s latest start,
still leaves T9 its GO after the 71 s gap: 1474 + 750 + 71 = **2295 ≤
2310**, the same 15 s margin as before (1624 + 600 + 71 = 2295). The T6
line is bound the same way: its tool timeout is **460 s, never more**,
equal to the T6late charge (1779 + 460 + 71 = 2310), so a hung T6 line
(ssh can stay open while a worker is unreaped) cannot take T9's GO.

**Pins that move in the next fill.** `pod_workload.py` moves
`c714370f…` → `9415de7d72bee192462b623f9272496e54f6d4e7994a874bd6787a77a699f69f`
(`WORKLOAD_SHA256` in `pod_fixture.py`, pinned by `test_pod_fixture.py`),
so `pod_fixture.py`'s own digest moves too. The rootfs manifest holds the
workload's digest twice (`workload_sha256` and the `/hfs/pod_workload.py`
entry), so the PM digest `4591e6a2…` is void: Phase 3's `pod_fixture.py
build` computes the new one on Rocky and the fill pins it (in every pod
request template). `guest-lock-probe.py`, `rehearsal.py` and
`guard-budget.py` move as well: the fill re-pins each (`sh/guard-budget.py`
stays a byte copy, so `session.sh`'s `hpin` list, its own hash and
`pins.json` move). The fill's sheet takes the new tool timeouts and the
budget table below; the T6 m0 request template carries `overall_seconds`
400.

**The whole-matrix budget against the guard's 60 minutes** (045). The
order is t25's: **T1-T4, T7, T6, T9, T10, T11, T8.** Durations are r39's
real ones (launch intent 14:12:02.241Z, from its timeline), T6's from
r36, plus w35's 71 s maximum wait before T9's re-read (r39 waited 59 s)
and the T9 precondition's worst-case pods wait (8 × 30 s plus eight checks,
about 285 s; r39's review). Launch-relative seconds:

(The gate column is 045's; [145](#guard-priority-t7-and-t6-before-t9-t11-145)
moves `T7early` to + 2004 and `T6late` to + 2840 and recomputes every spare.)

| Step | Real time (source) | Ends at | Its gate (latest start, new charges) |
|---|---|---|---|
| Phase 9 OBSERVE | + 103 (r39) | - | 3085 |
| T1-T4, released | about + 178 to before + 1260 (r39; T1 330 s, T2 222 s, T3 223 s, T4 114 s of probe and release) | about + 1255 | T1-T3 2234, T4 2199 |
| T7 | 195 s (r39: 14:33:02-14:36:17) | + 1455 | `T7early` **1474** (24:34): r39's line at + 1260 is GO with 214 s to spare |
| T6 | 192 s gate to end (r36; the line 188 s) after 11 s (r39's T7 end to its T6 line) | + 1658 | `T6late` **1779** (29:39): GO at + 1466 with 313 s to spare |
| T9 precondition, worst pods wait | 7 s (r39) + 285 s | + 1950 | `T9` **2310** (38:30): GO with 359 s to spare |
| T9 to T8 (T9 with w35 at 71 s, T10, T11, T8) | 210 s + 12 s (r39: T9 precondition 14:36:35 to T8's end 14:40:05, w35 waited 59 s of its 71 s) | **+ 2172** | T10 2910, T8 2760 |
| Phase 11 reserve | 300 s | the guard's end (+ 3600) | - |

**The matrix fits**: it ends by about + 2172 s (36:12), 1,128 s before
the reserve. This counts both T6 and the worst pods wait, which cannot
happen in one run (T6 runs only after `t7_pass: true`, which removes
both containers; the pods wait runs only after a T7 that left one
running), so it overstates by up to 285 s. `tools/lab/test_guard_budget.py`
(`R39Matrix`) checks these numbers.

What the higher charges cost: `T7early`'s latest start moves from + 1624 to
+ 1474 s, and `T6late`'s from + 1939 to + 1779 s. With r36's slower
T1-T4 (T4 ended at + 1447) `gbudget T7early` would say GO with 12 s to
spare (`R36Timings`); a run 13 s slower than r36 to the end of T4 loses
T7. A T7 that uses its full container wait (465 s) after r36's T1-T4
brings `T6late` past + 1779: T6 yields to T9.

**Priority when it does not fit (default, recorded):** a complete T7 and
T6 come before repeating T9-T11, which r36 and r39 have already reached.
The T7-early order does that while every gate says GO: T7 and T6 run
first. **The guard itself still keeps 725's and t25's opposite rule:**
on a slow run it drops, in this order, **T7** (`gbudget T7early` STOP
after + 1474: then T6late, or T9) and **T6** (`gbudget T6late` STOP after
+ 1779, or after a worst-case T7: then T9), and only drops **T9, T10,
T11** (and T8 while the runtime serves) when T9's own gate STOPs after
+ 2310 (then Phase 11). Making the guard prefer T7 and T6 (for example
`T7early` charging T7 + gap + T6 instead of T9: latest start + 2004 s)
is a gate change, not a limit; it is left open for its own task, and no
gate here weakens a stop condition. (Done in 145, below.)

#### Guard priority: T7 and T6 before T9-T11 (145)

045 recorded the priority (a complete T7 and T6 before repeating T9-T11,
the orchestrator's default of 2026-12-16) but left the guard dropping T7
first, then T6, then T9-T11. Task 145 changes two gates and (review
round 1) adds a third in `guard-budget.py`, so a slow run drops **T9-T11
first, then T6, and T7 last**:

| Gate | 045 charge | 145 charge | Latest start (045 → 145) |
|---|---|---|---|
| `T7early` | T7 765 + gap 71 + T9 990 = 1826 | **T7 765 + gap 71 + T6late 460 = 1296** | + 1474 → **+ 2004** (33:24) |
| `T6late` | T6 460 + gap 71 + T9 990 = 1521 | **T6 460 alone** (as the table order's `T6`) | + 1779 → **+ 2840** (47:20) |
| `T7alone` (new, review round 1) | - | **T7 765 alone** (as `T7run`), offered only by a `T7early` STOP | **+ 2535** (42:15) |
| `T9`, `T10`, `T8`, `T7run`, `T7`, `T6`, T1-T4, `phase9` | unchanged | unchanged | 2310, 2910, 2760, 2535, 1474, 2840, 2234/2199, 3085 |

Every gate still fails closed: a step starts only if its own worst case
plus what must follow it fits before the Phase 11 reserve (+ 3300).
`T7early` reserves a worst-case T6 behind a worst-case T7 (2004 + 765 +
71 + 460 = 3300), so a started T7 never costs T6 its slot; `T6late` has
nothing that must follow it (2840 + 460 = 3300); T9 keeps its own gate
(990 s, + 2310), so T9-T11 run only if they still fit after T7 and T6.
`T7alone` reserves T7 alone (2535 + 765 = 3300): a T7 that no longer fits
with T6 still runs, and T6 then gets its own `T6late` gate.
`ON_STOP` is now `T7early` → **`T7alone`** → `T6late` → `T9` → Phase 11
(review round 1). T9's latest start (+ 2310) lies before `T7alone`'s
(+ 2535) and `T6late`'s (+ 2840), so a STOP of either implies a T9 STOP
and the chain cannot name T9 (it is kept, so the sheet's T9 branch stays
handled): **no path reaches T9 before T7 has had its chance**
(`T7AloneFallback` in `test_guard_budget.py`). No worst case, gap or
reserve changed.

**Why `T7alone` (145 review round 1, BLOCKED; orchestrator default:
the reviewer's fix (a)).** Without it, a `T7early` STOP at + 2005 named
`T6late`; with r36's real T6 (192 s) and 15 s gaps, `gbudget T9` at
+ 2227 said GO, so T9-T11 and T8 ran and T7 did not, although T7 alone
still fitted (+ 2535). The window was 2004 < g ≤ 2310 − gaps − real T6.
The worst-case drop-order test could not see it; the new tests walk the
sheet with real short T6 and T7 times (60, 192, 460 s; 195, 465, 765 s;
gaps 15 and 71 s) for every `T7early` line from + 1900 to + 2900 and
check that T9 never starts without T7 and that T7 starts whenever T7
alone fits.

**D1 and the T6 line cap at 145's gates** (restates 045's "D1 at the
new numbers", whose sums used + 1474 and + 1779). A hung T7 line cut at
the sheet's 750 s cap, started at `T7early`'s latest start, still leaves
`T6late` its GO after the 71 s gap: 2004 + 750 + 71 = **2825 ≤ 2840**,
the same 15 s margin, now against T6 instead of T9. A hung T6 line cut
at its 460 s cap (never more), started at `T6late`'s latest start, ends
at 2840 + 460 = **3300**, the reserve's start; no gate follows T6 there,
so the cap still equals the charge. T9 needs no margin from either line:
its own gate (+ 2310) decides after them. Both caps stay as 045 set them.

**Margin of every gate at 145's values** (045 review round 2). Every
latest start is + 3300 (the reserve's start) minus the gate's whole
charge, so a worst case started at the latest start ends exactly at the
reserve: **0 s charge margin for every gate, by construction**, and one
second later the gate says STOP (`test_every_charge_ends_exactly_at_the_reserve`).
The margins that are not 0 by construction are a line's hard tool
timeout against the next gate, and the real runs' spare:

| Gate | Charge | Latest start | Line cap: margin | Spare at r39's / r36's T1-T4 |
|---|---|---|---|---|
| `phase9` | 215 | 3085 | - | - |
| T1-T3 / T4 | 1066 / 1101 | 2234 / 2199 | - | (T1-T4 ran, released) |
| `T7early` | 765 + 71 + T6late 460 = 1296 | **2004** | T7 line cut at 750 s + 71: + 2825, **15 s** before `T6late` | 744 / 542 s |
| `T7run`, `T7alone` | 765 | 2535 | T7 line cut at 750 s: + 3285, 15 s before the reserve (then `T6late` STOPs; no gate follows) | - |
| `T6late` | 460 | **2840** (pinned: `test_t6late_latest_start_is_pinned`) | T6 line cut at 460 s: + 3300, **0 s** (no gate follows T6late; before 145 the same 0 s fell on T9's + 2310) | 1374 / 1172 s |
| `T9` | 990 | 2310 | - (several dispatch lines, each bounded inside the charge) | 359 / 158 s |
| `T10` | 390 | 2910 | - | ≥ 588 / ≥ 386 s (matrix end) |
| `T8` | 540 | 2760 | - | ≥ 588 / ≥ 386 s (matrix end) |
| `T7`, `T6` (table order, unchanged) | 1826 / 460 | 1474 / 2840 | T7: 1474 + 750 + 71 = 2295, 15 s before T9 | - |

The T6 line's 0 s is accepted (the default, as in 045): the cap equals
the charge and a cut line ends at the reserve, whose 300 s are for the
capture and Phase 11. If the r41 review wants a margin there, `T6late`
can charge the 71 s gap too (latest start + 2769, `T7early` + 1933); see
the r41 notes.

**Drop order with worst cases** (a `T7early` line at + g, then a
worst-case T7 and T6 with the 71 s gap; `Priority145` in
`tools/lab/test_guard_budget.py`): g ≤ 943 keeps T7, T6 and T9; 943 < g
≤ 2004 keeps T7 and T6 and drops **T9-T11**; 2004 < g ≤ 2535 keeps **T7
only** (`T7alone`; T6 and T9-T11 dropped); 2535 < g ≤ 2840 keeps T6 only
(T7 cannot fit at all); later, all go to Phase 11. With real (shorter) T7
and T6 times more may run after T7 (for example T6 after a 195 s T7),
but T9 never starts unless T7 started or could not fit (`T7AloneFallback`).

**The whole matrix at 145's gates.** Same method as 045's table above
(r39's T7 195 s and its 11 s to the T6 line; r36's T6 192 s; r39's 7 s to
the T9 precondition, the worst pods wait 285 s, r39's T9 to T8 210 s plus
w35's remaining 12 s). Launch-relative seconds, spare = latest start −
gate time:

| Step | r39's T1-T4 (T7 line + 1260) | spare | r36's slower T1-T4 (T7 line + 1461) | spare |
|---|---|---|---|---|
| `T7early` (2004) | + 1260 | **744 s** (045: 214) | + 1461 | **542 s** (045: 12) |
| `T6late` (2840) | + 1466 | **1374 s** (045: 313) | + 1667 | **1172 s** (045: 111) |
| `T9` (2310) | + 1950 | **359 s** | + 2152 | **158 s** |
| T10 (2910), T8 (2760) | before the end below | ≥ 588 s | before the end below | ≥ 386 s |
| Matrix end | **+ 2172** (36:12) | 1,128 s before the reserve | **+ 2374** (39:34) | 926 s before the reserve |

As in 045's table, T6 and the worst pods wait cannot both happen in one
run, so both ends overstate by up to 285 s. A run 200 s slower than r36
to the end of T4 keeps T7 (045's gates dropped it) and, if T7 and T6
take their worst cases, drops T9-T11 at T9's own gate (`Priority145`).

**Sheet lines the r40 fill takes** (the T7-early order; table-order
fills are unchanged, their `T7` still charges T9):

- Copy `tools/lab/guard-budget.py` byte for byte to `sh/guard-budget.py`:
  SHA256 `2e2d45d6…` (045) → `88336df7c945a255afcc83e12bfe22111999424140b0bb35de76411b89595bef`
  (review round 1; round 0's `c120e2e4…` is void), so `session.sh`'s
  `hpin` list, its own hash and `pins.json` move. `p10-dryrun.py` moves
  too (finding text only): `45950bd0…` → `3c59df08d2f0a359917a30e81a6da31bf04992b826f3e94bfd36e9da3e2240cb`;
  the sheet's snapshot `sha256sum` line and `pins.json` move with it.
- Budget table rows: `T7early` 1296 / **2004 s (33:24)**, **`T7alone`
  765 / 2535 s (42:15)**, `T6late` 460 / **2840 s (47:20)**; `T9` 990 /
  2310 s (38:30) unchanged. The row text says `T7early` reserves T6 (not
  T9), `T7alone` is T7 alone after a `T7early` STOP, and `T6late` charges
  T6 alone.
- Block 8 (T7): `gbudget T7early` STOP → `then` **`T7alone`**: run
  `gbudget T7alone` and, on GO, block 8 as written with `budgetok T7alone`
  in place of `budgetok T7early` on the request upload (`budgetok T7run`
  stays on the run line); T7 has started, so the T6-after-T7 rule applies
  as after a GO. `then` `T6late` (T7 unrun, the T6-after-T7 check treats
  it as a T7 that never started) or `phase11`; the `T9` branch stays as
  written. Block 7 (T6): the fail-closed
  T6-after-T7 rule is unchanged; `gbudget T6late` STOP → `phase11` (the
  `T9` branch stays). Block 9: `gbudget T9` STOP → Phase 11 now means
  "T9-T11 dropped for T7 and T6 (145)".
- Run log template: the T7 line records GO, STOP→T7alone (then GO),
  STOP→T6late or STOP→Phase 11 (STOP→T9 kept); the T6 line GO or STOP→Phase 11 (STOP→T9 kept); a T9
  STOP after a T7 and T6 records "dropped by priority (145)".

**Notes for r41 (not code here, 145 is the last change before the r40
fill):**

1. **Settled in 145 review round 1** (`T7alone`, above): between + 2004
   and + 2535 the gates now run T7 alone instead of skipping it for T6.
2. The table order's `gbudget T7` still charges T9 (725: T7 yields to
   T9). It applies only to a fill that returns to the table order.
3. `T6late`'s line cap meets the reserve with 0 s (above). Charging the
   71 s gap after T6late too would give 71 s, at 71 s of earlier latest
   starts for `T6late` and `T7early`.
4. **Done in 145 review round 1:** `p10-dryrun.py`'s mixed-order finding
   text no longer says "both yielding to T9". Its order check still does
   not list `T7alone` (a sheet mixing `T7alone` with table-order gates is
   not flagged); wording-level, left for r41.

### Phase 2: stage the candidate on f3 (A2)

- Machine: f3. Actions: create `/var/tmp/hfs-validation-xz3/zq3-r1` root-owned
  `0700`; copy into its `bin/` only `freebsd/hfs-controlled-runtime`, `freebsd/bhyve`,
  `freebsd/bhyve-slirp-helper` (if the argv needs it), the `controlledruntime.test`
  binary, `fdescfs-namespace` helper and the G3 `homelabfs` init helper,
  mode `0500`, plus the controllers `tools/lab/fdescfs-window.py` and
  `tools/lab/runtime-guard.py`, mode `0400`, one hard link each; verify SHA256
  of every staged file against the manifest/Phase 0 pins. Also stage
  (G4) `tools/lab/directlaunch/{host,argv}.py` and the pinned argv record,
  and (G3) `tools/lab/runtime-volume-init.py` with the bundle's
  `volume-init.json`, mode `0400`, with their hashes.
- Changes: new files under the staging prefix only. No system binary,
  library, rc or loader change.
- Evidence: staged-file listing with hashes, owner, mode, link count.
- Failure: hash mismatch stops; staged files are preserved for inspection.
- Rollback: delete the staging directory in Phase 12 (only after evidence copy).

### Phase 3: install the custom kernel on Rocky, not yet selected (A3)

Rocky still runs normally on the stock kernel during this phase. This phase
does **not** set the one-shot `next_entry`: an installed but unselected kernel
cannot be booted by an abort. Selection happens in Phase 5, immediately before
the stop (see [Boot selection and recovery](#boot-selection-and-recovery)).

- Machine: Rocky (root over pinned SSH). G5 implemented (r34):
  [`tools/lab/retained9p/rocky_kernel.py`](../../tools/lab/retained9p/README.md#rocky-test-kernel-zq3-g5).
  Phase 0 runs `rocky_kernel.py plan` on the workstation (package checked
  against the pinned manifest, targets derived, build IDs of `vmlinux` and
  each module recorded); the plan, the script and the package's `linux/`
  files are staged on Rocky, then
  `/usr/bin/python3 -I -B rocky_kernel.py install --plan … --plan-sha256 …
  --state … --stage …` does steps 1-4 with a durable intent/result journal:
  1. Copy `bzImage` to `/boot/vmlinuz-6.1.190-hfs-xz3`, `System.map` and
     `config` beside it; the five modules plus `modules.order`,
     `modules.builtin`, `modules.builtin.modinfo` into
     `/lib/modules/6.1.190-hfs-xz3/`; `depmod 6.1.190-hfs-xz3`.
  2. `dracut --kver 6.1.190-hfs-xz3 /boot/initramfs-6.1.190-hfs-xz3.img`
     (root is LVM `rlm_rocky-root` on NVMe/XFS; NVMe, DM and XFS are built in,
     the initramfs still assembles LVM activation).
  3. `grubby --add-kernel=/boot/vmlinuz-6.1.190-hfs-xz3
     --initrd=/boot/initramfs-6.1.190-hfs-xz3.img --copy-default
     --title='HomelabFS zq3 6.1.190-hfs-xz3'` (never `--make-default`).
  4. Record the new BLS entry ID; verify with `grub2-editenv list` that
     `saved_entry` is unchanged and `next_entry` is still **empty**, and that
     `grubby --default-kernel` is still `5.14.0-687.66.1.el9_8.x86_64` (or the
     fresh Phase 1 value).
  5. *Moved to Phase 8:* `/etc/homelabfs/installed-admission-v1.json` cannot
     be written here. The observer probe requires its module set to **equal**
     `/proc/modules` and compares the running kernel's notes, and which of
     the five modules load is only known in the booted test kernel. So
     `rocky_kernel.py admission` runs as root in the controlled boot as
     Phase 8 step 0, before the enrollment is signed. It writes the closed manifest from the
     installed file hashes and the running build IDs (each checked against
     the plan and the installed `.ko`), and its SHA256 becomes the
     `Observer.ManifestHash` in the enrollment request (G1 orchestrator).
  6. Stage `observer.py` and the run directory `/var/tmp/hfs-zq3-zq3-r1`
     (root, `0700`, with empty `m0`, `m1`) on Rocky's local disk with
     [`observer_key.py`](../../tools/lab/retained9p/observer_key.py) `stage`
     (G6, implemented): copy `observer.py` and
     `internal/controlledruntime/probe/installed.py` (`a9854c20…`, the probe the
     runtime embeds) into a root-private incoming directory over the pinned
     channel, then run the tool from stdin, e.g.
     `/usr/bin/python3.9 -I -B - stage --run-id zq3-r1 --observer IN/observer.py
     --observer-sha256 <sha> --probe IN/installed.py --python /usr/bin/python3.9
     --python-sha256 <Phase 1 hash> < SNAPSHOT/observer_key.py`.
     The filled plan pins the SHA256 of `observer_key.py` at the plan commit;
     the operator copies it once into a private snapshot, checks that hash
     immediately before every stdin invocation (stage, enrol, status,
     remove) and records it with each result, since Rocky cannot check
     bytes it reads from stdin.
     It checks both hashes and the interpreter, creates the run directory if
     absent and writes `observer.py` and `installed-probe.py` root-owned `0400`.
- Changes: new files in `/boot`, `/lib/modules/6.1.190-hfs-xz3`, one
  non-default BLS entry, the run directory and the root-private G5 state
  directory (`pre.json`, `install.json`, `journal.jsonl`). grubenv is
  unchanged. `/etc/homelabfs/` is written only in Phase 8 (step 0, the admission manifest).
- Bounds: `/boot` must keep at least the Phase 1 headroom minus kernel+initramfs
  size (expected < 100 MiB).
- Evidence: file hashes, BLS entry text, `grub2-editenv list` before/after,
  `grubby --info=ALL` before/after.
- Failure: stop before Phase 5 and run U2 while Rocky still runs.
- Rollback: U2 (kernel removal), defined under
  [Boot selection and recovery](#boot-selection-and-recovery).

### Phase 4: f3 host fdescfs window and observer key (A5, A6)

Runs while Rocky still runs normally, to keep downtime short. Uses the reviewed
controller `tools/lab/fdescfs-window.py` with the explicit prefix
`/usr/local/bin/python3.12 -I -B` and the pinned `fdescfs-namespace` helper.

0. `facts --inspector /var/tmp/hfs-validation-xz3/zq3-r1/bin/hfs-controlled-runtime`
   (read-only, B) plus the read-only host hashes listed in the
   [filled f3 plan](Descriptor-execution-window.md#filled-f3-plan-for-zq3-r1-2026-11-08);
   on the workstation `fdescfs-window-plan.py --pins
   docs/lab/zq3-fdescfs-window/pins.json --facts … --host-sha256 … --expires …
   --host-now <f3 date -u +%s> --out …` must accept them (any mismatch with the pins or Phase 1 stops) and
   prints the exact plan SHA256, which is reviewed before step 2.
1. Negative before setup (B): run only `TestDescriptorExecNativeUnsupported`
   from the staged test binary under `native-test-guard.py --profile host`; it
   must refuse before child/pin/observer effects. A skip counts as unrun.
2. `setup --plan … --plan-sha256 … --directory /var/tmp/hfs-fdescfs-windows/zq3-r1`:
   loads the stock `fdescfs.ko` (`847cd1f2…`) only if absent, mounts fdescfs
   `nodup,nosuid` on `/dev/fd` via `nmount` with `MNT_NOCOVER`, writes
   `owned.json`. **Disclosed: the module stays loaded after restoration.**
   FreeBSD's `fdesc_statfs` masks `f_flags` to `MNT_IGNORE`, so the new
   `mount -p` row shows only `rw` although `MNT_NOSUID` is set; setup accepts
   exactly `rw` or `rw,nosuid` there and nosuid rests on the pinned helper
   (p44, after zq3-r1's first setup refused the masked row).
3. `qualify` (B, under `native-test-guard.py --profile host`): rerun
   `TestDescriptorExecNativeQualification` on the **f3 host** with the final
   test bytes from source `e3440e6` (`0d59d871…`), plus
   `hfs-controlled-runtime --check-descriptor-exec` (must now report
   `fdescfs`, supported). This closes the host rerun transferred from w24.
4. `kldload /boot/kernel/fusefs.ko` (`b207adf6…`) only if absent, with
   before/after `kldstat`. **Disclosed: stays loaded afterwards.** This exact
   file is the window plan's declared `window_module` (path and pinned hash,
   from `pins.json`; task j44), so Phase 11's restore accepts it. Loading
   anything else here, or from another path, makes restore refuse.
5. Observer key (A6): on f3, `ssh-keygen -t ed25519 -N '' -C
   hfs-zq3-zq3-r1-observer -f /var/tmp/hfs-validation-xz3/zq3-r1/observer/id_ed25519`
   (root `0600`, never copied off f3, never Paul's key). Copy only
   `id_ed25519.pub` to the Rocky incoming directory, then run
   `observer_key.py enrol --run-id zq3-r1 --public-key IN/id_ed25519.pub
   --observer-sha256 <sha> --python /usr/bin/python3.9 --python-sha256 <hash>
   --expect-sha256 <Phase 1 authorized_keys SHA256>` (G6, implemented; same
   stdin form). It re-verifies the staged files, writes a durable receipt, then
   atomically appends exactly one line to `/root/.ssh/authorized_keys`:
   `restrict,from="10.20.0.133",command="/usr/bin/python3.9 -I /var/tmp/hfs-zq3-zq3-r1/observer.py --probe /var/tmp/hfs-zq3-zq3-r1/installed-probe.py --probe-sha256 a9854c20… --python /usr/bin/python3.9 --python-sha256 …" ssh-ed25519 AAAA… hfs-zq3-zq3-r1-observer`,
   and prints the before/after SHA256 (after = SHA256(before + line)). The
   runtime's `GuestObserver.Host` is `10.20.0.123` and its `KnownHosts` is
   `rocky-known_hosts`.
- The `/dev/fd` mount stays in place through Phase 10: the runtime execs the
  exporter (`/dev/fd/4`) and the SSH observer (`/dev/fd/3`) through it. The
  observer `/dev/fd/3` production path is exercised for real in Phase 8, the
  first time natively.
- Failure: busy/changed FSID or unexpected mount stops; uncertain mount needs
  root inspection and explicit reconciliation before restore. Nothing is unloaded.
  Rocky's boot state is untouched at this point (no `next_entry`); remove the
  unselected kernel with U2 and restore the window (Phase 11 step 5).

### Phase 5: select the one-shot kernel and stop Rocky (A1, A3)

The one-shot selection is the last action before the stop, so the window in
which an abort leaves an unconsumed `next_entry` is as short as possible.

1. Final pre-stop checks (B): Phase 1 facts unchanged; `sysctl -n
   kern.boottime` equal to the Phase 1 value; `ps -p <Rocky bhyve PID> -o
   lstart=` (with `TZ=UTC`) equal to the Phase 1 value; `doas -n
   /usr/local/bin/python3.12 -I -B fdescfs-window.py facts --inspector …`,
   whose parsed `descriptor` must equal the parsed `owned.json` (zq3-r1, R5: an unnoticed external f3 reboot during a pause
   restarted Rocky and dropped the window, and select/stop then ran on the new
   instance). Any difference stops the run before step 2: nothing is selected
   yet, so U1 is not needed; see the failure rule below. Memory pre-estimate (current free +
   inactive + reclaimable ARC + Rocky's resident bhyve memory must cover the
   Phase 6 requirement); latest zrepl snapshot of
   `zroot/bhyve/rocky` recorded (disk-level reference only; no manual snapshot
   and no automatic rollback).
2. Rocky: `grub2-reboot <entry id recorded in Phase 3>`; verify `next_entry`
   names it, `saved_entry` and `grubby --default-kernel` unchanged. Entry
   point: `rocky_kernel.py select` (refuses unless the installed bytes and
   BLS entry still match the install record; any failure runs U1 at once).
3. f3, immediately after step 2: `tools/lab/vms.sh --approved-action stop-rocky`
   (clean ACPI `vm stop`, waits, never forces). Then verify `vm list` shows
   Rocky Stopped, no `bhyve: rocky` process, no `/dev/vmm/rocky`, its tap gone.
- Failure in step 1: step 2 has not run, so `next_entry` is still empty
  (confirm with `grub2-editenv - list` once Rocky answers, and the
  `rocky_kernel.py` state journal shows no select). Two cases:
  - f3 booted since Phase 1 (R5): the window mount and modules are gone.
    Record the retained window directory by hand (`fdescfs-window.py` has no
    action for a vanished mount). Rocky has AUTO yes, so it normally runs
    again: then U2. If it is down, start it normally (`vms.sh --approved-action
    start-rocky`, after the R6 PoC share check), then U2.
  - Otherwise (same boot, Rocky runs, a PID or mount mismatch): inspect and
    stop; U2, then restore the window (Phase 11 step 5) only if `facts` still
    shows the owned FSID.
- Failure in step 2, or if step 3 refuses before stopping anything: Rocky
  still runs, so run **U1** (cancel the one-shot) and verify, then U2.
- Failure in step 3 (timeout or SSH loss is not success): keep waiting within
  the helper's bound, then stop and inspect; never `vm poweroff`. If Rocky still
  answers pinned SSH, run U1. If it is stopped, `next_entry` is still set:
  recovery is **U3**.
- Restoration: Phase 12, or U3 for any abort before the Phase 8 boot.

### Phase 6: post-stop admission (f3, B)

- Actions: re-check memory now that Rocky's 12 GiB are free: free + inactive +
  reclaimable ARC (above `kstat.zfs.misc.arcstats.c_min`, the effective floor
  `runtime-guard.py` also uses) must cover the enforced guard ceilings,
  bhyve 6 GiB + 512 MiB and runtime 4 GiB + 256 MiB, plus a 3 GiB host
  reserve: 13.75 GiB (14,763,950,080 bytes). The earlier 15 GiB bar counted the
  proposal's 6 GiB runtime envelope, which the 4 GiB `Budget.HostBytes` cap and
  the guard never let the runtime use; on a freshly booted f3 it was
  unreachable (zq3-r1, R6: 16,003,514,952 bytes measured against
  16,106,127,360). The guard still stops the runtime if available memory drops
  below 512 MiB. Swap unused; all FreeBSD VMs still stopped; `/dev/fd` still the
  owned fdescfs FSID.
- Failure: restore the fdescfs window (Phase 11 step 5), then **U3**, not a
  plain normal start: `next_entry` is still set, so a plain start would boot
  the test kernel.

### Phase 7: host setup for the controlled launch (f3, A4)

The 12 GiB vm-bhyve config stays unchanged; the candidate bhyve runs directly
as the runtime's own child. G4 is implemented as preparation (not yet run on
f3): [`tools/lab/directlaunch`](../../tools/lab/directlaunch/README.md).

- `argv.py generate` (after Phase 1, before Phase 2 staging) rebuilds the argv from the Phase 1 launch facts
  and pins it in a canonical record; any drift from the reviewed baseline
  (rocky.conf, vm-run, firmware symlink text `../edk2-bhyve/BHYVE_UEFI.fd`
  and target hash, every logged hardware token) refuses. For
  run `zq3-r1` with tap `tap100` the argv is (vm-run order: devices, options,
  console, name):
  `-s 0,hostbridge -s 31,lpc -s 0:4:0,nvme,/zroot/bhyve/rocky/disk0.img
  -s 0:5:0,virtio-net,tap100,mac=58:9c:fc:4c:38:84
  -c 4 -m 6G -AHPw
  -l bootrom,/usr/local/share/uefi-firmware/BHYVE_UEFI.fd,/var/tmp/hfs-validation-xz3/zq3-r1/launch/uefi-vars.fd
  -s 0:7:0,virtio-9p -o pci.0.7.0.sharename=hfs0 -o pci.0.7.0.hfs-controller=<session0-uuid>
  -s 0:8:0,virtio-9p -o pci.0.8.0.sharename=hfs1 -o pci.0.8.0.hfs-controller=<session1-uuid>
  -U e10b6225-44d0-11f1-882a-e8ff1ed7f3d7 -u -l com1,/dev/nmdm-hfs-zq3-r1.1A hfs-zq3-r1`.
  The earlier sketch here would not have worked: bhyve's virtio-9p `-s`
  parser reads `sharename=hfs0` as share `sharename` with path `hfs0` and
  refuses the second `=`, so the controller is set with `-o` after the
  device's `-s`. The sketch also lacked vm-bhyve's `-w` and `-u`. The PoC
  device and the fbuf/VNC device are dropped; NIC slot and MAC are kept, so
  Rocky keeps its interface name and address. A guest reboot ends the child
  (no vm-run restart loop).
- `host.py setup --record … --record-sha256 …` (f3, root): re-collects the
  facts and refuses on drift (including a changed UEFI vars hash), unless all
  vm-bhyve guests are Stopped, `/dev/vmm` is empty, the tap and nmdm names are
  free and the launch directory is new. Then it copies
  `/zroot/bhyve/rocky/uefi-vars.fd` (`e78b9144…` on 2026-11-05; re-pinned
  from fresh facts) into `<staging>/launch/` (original only read) and creates
  the pinned tap: `create`, description `homelabfs-hfs-zq3-r1`, `vm-public
  addm`, `up`, each with an intent record.
- Initialise the disposable volume and node control directory under the
  staging prefix (G3, implemented in s34, pending review/pinning):
  `/usr/local/bin/python3.12 -I -B tools/lab/runtime-volume-init.py --plan
  <volume-init.json> --plan-sha256 … --record …` drives the staged pinned
  `homelabfs` helper (actual `cmd/homelabfs` from `e0cca0c`, reproduced SHA256
  `8c02b98f…`) through node-init, volume-init and inspect, writes the volume
  config and the empty `0700` mountpoint, and never deletes on failure.
- Stage the private `controlled-runtime/1` config (G2) generated and verified
  in Phase 0: `Exporter` = staged bhyve, `Args` equal to the record element
  by element (`argv.py verify` and `hfs-runtime-prep check-argv` passed).
- Changes: one transient tap in `vm-public`, the vars copy, the volume and
  records under the staging prefix; bhyve creates the nmdm pair and the vmm
  context.
- Rollback: Phase 11 step 4 (`host.py cleanup`).
- Failure (no child started): `host.py cleanup --no-child` (destroys the tap),
  restore the window, then **U3**.

### Phase 8: start the runtime and staged bootstrap (f3 + Rocky, A3, A4, A7)

- Driver (G1, implemented in x34, locally tested only): on the workstation,
  `python3 -I -B tools/lab/retained9p/bootstrap.py run --plan <bootstrap
  plan> --plan-sha256 … --output <new dir>`
  ([README](../../tools/lab/retained9p/README.md#phase-8-bootstrap-orchestrator-zq3-g1)).
  It runs every step below in this order, each with a durable intent and
  result in `<new dir>/journal.jsonl`, refuses out-of-order steps, stops at
  the first failed or uncertain step and never replays one (no resume, no
  reused output directory). It first checks on f3 that the guard script,
  runtime and staged runtime config match their pins (the config: the
  bundle's `prep.config_sha256`, root-private, one link; ol4) and that the
  guard run directory, OwnerDirectory
  and EnrollmentFile do not exist yet, while the EnrollmentFile's parent
  directory does (root, `0700`; Phase 7 must create it).
- Action: in the foreground of one f3 SSH session that the driver starts
  detached from its terminal (no tty), the outer resource guard launches the
  runtime. If that SSH connection is lost, sshd sends no SIGHUP: the guard and
  the runtime keep running under the guard's bounds, the driver stops all
  dependent steps and records the transport loss, and the operator reconnects
  to f3 to inspect; the runtime's bootstrap timeout or the guard limits end it.
  The guard command is:
  `doas -n /usr/local/bin/python3.12 -I -B
  /var/tmp/hfs-validation-xz3/zq3-r1/bin/runtime-guard.py --run-dir
  /var/tmp/hfs-validation-xz3/zq3-r1/guard --runtime-sha256 b7b884b6…
  --vm-name hfs-zq3-r1 --disk-root /var/tmp/hfs-validation-xz3/zq3-r1
  --disk-root /var/tmp/hfs-fdescfs-windows/zq3-r1 --skip-path <native
  mountpoint from the run config> --
  /var/tmp/hfs-validation-xz3/zq3-r1/bin/hfs-controlled-runtime --config
  <private config> --disposable-validation` (the runtime refuses to start
  without that flag; q54, zq3-r2 Phase 8). Runtime stdout (READY) and stderr go to `guard/runtime.stdout`
  and `guard/runtime.stderr`. The guard refuses unless no VM context exists
  and every limit already holds. On the first breach (limits table, a foreign
  VM context such as `rocky`, an unobservable sample, or a SIGHUP/SIGINT/SIGTERM
  to the guard) it writes `breach.json` and sends exactly one SIGTERM to the
  runtime, which handles it as its retained stop. It never signals bhyve,
  Rocky or a process group and never sends SIGKILL. The disk walk never
  touches the native FUSE mount (cached `mount -p` table plus `--skip-path`).
  `--on-breach report` would only record, not even stopping on Ctrl-C or the
  time limit, so it is not used here. Exit 3 means the runtime still ran after
  the grace period: inspect, do not escalate.
- The runtime launches the bhyve child; GRUB consumes the one-shot entry and
  boots `6.1.190-hfs-xz3`. Record the consumption evidence: the observed guest
  kernel release and boot ID (the driver's `guest-ready` result), plus the
  console log (collected separately; the driver does not read it). The runtime emits its
  proposal (`AWAITING_OPERATOR_ENROLLMENT`) and waits for the enrollment
  handoff; it observes the guest only after that handoff, with the handoff's
  `Observer` (`admitOperatorEnrollment` in
  `internal/controlledruntime/driver_phases.go`). Within the 120 s bootstrap,
  counted by the driver from the launch, the following must complete in
  order (G1 driver steps in brackets):
  0. (A3) Root over pinned root SSH to the guest, once it answers with the
     test kernel release [`guest-ready`]: `rocky_kernel.py admission` (G5)
     waits for `udevadm settle`, then writes
     `/etc/homelabfs/installed-admission-v1.json` from the live loaded-module
     set (see Phase 3 step 5). Record its SHA256 and the boot ID it reports,
     and read the provider nonce from `/sys/kernel/homelabfs/admission_v1`
     and the `virtioN` name of each share tag (read-only) [`admission`, one
     SSH round trip with the pinned script]. Fill `BootID`, `ProviderNonce`,
     the device names and `Observer.ManifestHash` into the enrollment request
     with `hfs-runtime-prep enroll-request` [`enroll-request`]. This SSH round
     trip counts against the 120 s.
  1. Signer (`hfs-retained9p-operator enroll`, on the workstation, with the
     operator key under A7) emits `provision.json` and `enrollment.json`
     [`signed-enrollment`]. The driver never reads the key: it prints the
     exact command, waits for its fresh output directory and refuses signed
     files that differ from the measured boot ID, provider nonce, manifest
     hash or exact proposal, or that disagree with each other.
  2. Root writes `provision.json` to `/sys/kernel/homelabfs/provision_v1` in
     one write [`provision`], then transfers `enrollment.json` atomically to
     the host `EnrollmentFile` [`enrollment-handoff`].
  3. The runtime reads the handoff and observes the guest through the
     observer key: actual boot ID, provider nonce, complete module inventory,
     `admission_v1`, and the manifest's SHA256 equal to
     `Observer.ManifestHash`.
  4. At `AWAITING_GUEST_BIND` [`awaiting-bind`]: `hfs-runtime-prep
     bind-request` [`bind-request`], then `hfs-retained9p-operator bind`
     emits `bind.json` [`signed-bind`, checked against the runtime's
     controller and provision hash]; one write to
     `/sys/kernel/homelabfs/bind_v1` [`bind`].
  5. Guest mounts both domains [`mount-0`, `mount-1`]:
     `mount -t 9p -o trans=virtio,version=9P2000.L.hfs1.4,cache=mmap,msize=65536
     hfs0 /var/tmp/hfs-zq3-zq3-r1/m0` and the same for `hfs1` on `m1`; both
     HELLOs; runtime prints READY with the control binding [`ready`].
     With an s64 candidate (bl4: `controller.py` `FD_ATTR`, which holds the
     current candidate `88f79061…`; using it is the plan's choice) the
     bootstrap plan names it
     in `fd_attr_candidate_sha256`, with `fd_attr_kernel_plan` pointing at
     the Phase 0 workstation copy of the G5 kernel plan (its bytes pinned by
     `kernel.plan_sha256`, its `manifest_sha256` that same candidate) and
     `fd_attr_candidate_manifest` at the candidate package's `manifest.json`
     (its daemon must be `runtime.sha256`, its `freebsd/bhyve` the runtime
     config's `Exporter.SHA256`); nl4 refuses before launch otherwise. The
     exporter is read from the workstation bundle copy (`prep.config`, under
     `prep.config_sha256`) before any contact; the f3 `runtime.config` the
     runtime launches with is the Phase 7 staged copy of it, and
     `host-preflight` re-hashes that copy on f3 against the same
     `prep.config_sha256` before launch, on every run (ol4). Both
     mounts add `hfs_fdattr`
     (`trans=virtio,version=9P2000.L.hfs1.4,cache=mmap,hfs_fdattr,msize=65536`);
     each mountinfo row must then show `,cache=mmap,hfs_fdattr`, and the batch
     plan and every request carry `"fd_attr": true`; `fill_plan.py batch`
     requires the batch's `candidate_manifest_sha256` to be the bootstrap
     plan's `fd_attr_candidate_sha256`. A plan without these
     fields mounts and checks exactly as before; a pre-s64 candidate refuses.
  6. After READY, under its own bound rather than the 120 s: the usability
     gate (k64) [`usable`]. zq3-r6 and r7 reached READY with every step `ok`,
     but the guest had already blocked both sessions, so every operation
     returned `EACCES`.
     - Root lstats both mount roots in one guest SSH round trip. A root is
       stat'ed only while it is still exactly one `9p` mount of its tag. Each
       lstat runs in a child bounded by 8 s that is never killed.
     - Nothing is written into the mounts, but the gate is **not read-only on
       the host**. Each lstat registers its child as an hfs process and sends
       a GETATTR claim, and the child's exit queues a PROCESS_EXIT claim. The
       two probes add about four durable claims to each provider ledger
       before T1. In an r7-type failure these claims stay unresolved too.
     - The first probe runs right away. The final probe runs once 40 s have
       passed since `mount-1` ended. A host poll in between confirms the
       guard is unbreached and READY is still the last record. The step's
       bound is the settle point plus 30 s.
     - Why 40 s: the guest checks its 30 s QUERY deadline only after each
       QUERY reply, and each QUERY has its own 30 s transport deadline, so
       the block lands at 30 s plus one QUERY round trip. r7's round trips
       took milliseconds, so 10 s of margin is enough. A QUERY stalled
       longer would most likely also stall the probe's GETATTR past 8 s,
       which fails the gate.
     - Both roots must answer every probe. Otherwise `usable` ends `failed`.
       The journal detail names `probe` (`first`, `settle`, `baseline`,
       `final` or `claims`),
       `roots` and `errno` (13 for `EACCES`, null when no lstat reported one).
       The run exits 1 (`stopped_at: usable`), and `fill_plan.py batch`
       refuses it, as it refuses a pre-k64 `/1` or pre-b84 `/2` journal.
     - Nothing is retried, remounted, written or unmounted. Go to Phase 11
       with inspection first.
     - Host-side claim check (b84; zq3-r8 passed m0's lstat while the
       probe child's own PROCESS_EXIT stayed RESERVED and blocked m0 30 s
       later). Root on f3 runs the pinned runtime once per poll in client
       mode (`--operation observe`, the READY socket and runtime UUID,
       sequences 1, 2, …). Before the final probe, neither provider ledger
       may hold an open claim (`baseline`). After it, OBSERVE every 5 s until
       each provider shows a TERMINAL GETATTR and PROCESS_EXIT numbered after
       the baseline (opcode and number range, not process identity; retired
       numbers count as TERMINAL) and nothing open (`claims`), within 30 s
       of the final probe. A failure names each open claim (number, opcode,
       status, stage) and the summary's `usable_note` says a claim failed;
       an OBSERVE that is refused, incomplete or from a pre-b84 runtime fails
       with its own cause and note. Each OBSERVE takes a fresh SSH
       observation of the guest (a failed one fences the Admission) and
       consumes a lifecycle sequence: `summary.json` records
       `observe_sequence_last`, and Phase 9 starts above it. The gate's bound
       grows to about 100 s after `mount-1` (see the
       [README](../../tools/lab/retained9p/README.md#phase-8-bootstrap-orchestrator-zq3-g1)).
- Changes on Rocky's disk (A3): `/etc/homelabfs/installed-admission-v1.json`
  (and `/etc/homelabfs/` if absent), the G5 journal lines; kdump may create
  `/boot/initramfs-6.1.190-hfs-xz3kdump.img`. U2 removes them.
- Evidence: runtime stdout/stderr (bounded drains), READY record,
  `runtime-budget.json`, observer receipts, the signed files, the admission
  command output and manifest SHA256, the `usable` probe results (both
  roots, both probes), the driver's `journal.jsonl`, `calls/`,
  `work/` and `summary.json`, and the guard's `intent.json`,
  `observations.jsonl`, any `breach.json`/`stop-*.json` and `receipt.json`
  (written when the runtime exits).
- Failure: missing/late/changed records refuse and **retain** native and guest
  resources; nothing falls back to stock 9p callbacks. The driver signals,
  kills, unmounts and deletes nothing remote; an `uncertain` step is inspected
  by root, never repeated. Go to Phase 11 with inspection first. If the child exited or failed before GRUB ran (no guest
  kernel observed and no GRUB output on the console), treat `next_entry` as
  unconsumed and restore with **U3** after the child is positively gone.

### Phase 9: READY admission (B)

- `hfs-controlled-runtime --control <owner>/control.sock --operation observe
  --runtime <uuid> --sequence <N>`: every section `complete`, publication null,
  both domains admitted. N is `observe_sequence_last + 1` from the bootstrap's
  `summary.json`: the b84 `usable` gate already consumed sequences 1 to
  `observe_sequence_last`, and the runtime refuses a sequence that is not
  strictly larger (a refusal consumes nothing; retry with the right N).
  Guest: `findmnt` shows exactly the two mounts.
- Every later literal sequence shifts by the same `observe_sequence_last`
  (call it L): the T1 baseline OBSERVE uses L + 2 (it was literal 2), and the
  run sheet's expected-sequence table moves up by L (case baselines/retained
  L+2/L+3 … L+8/L+9, T9 pre-arm L+10, ARM L+11, post-CALL L+12, T10
  post-quiesce L+13, RESTART L+14 with T5 deferred). `correlate.py command`
  already derives its sequence from the latest reply. A number at or below
  the last accepted one is refused without being consumed
  (`lifecycle_control.go` `dispatch`), so a stale literal costs a retry, not
  the sequence.

### Phase 10: gate matrix (B inside the window)

Stop dependent steps on the first failure. Results are pass, fail,
unsupported, unrun or uncertain; a partial result never completes zq3.

Guest charge lines (et4, decision D14): with the et4 guest (prepaid cleanup
units and a 48-claim window per mount), a grant (`open`, `creat`, a path walk,
`mkdir`, `symlink`, a new process's first operation) that cannot charge its
cleanup units fails with ENOSPC and logs `charge still failed after the retry`
or `claim window full: <n> requests + <u> units of 48`. Such a line at a grant
is expected only right after a case that fills the lane or the window on
purpose, and the sheet names that case. Anywhere else either line stays a
finding, and so does any `DESCRIPTION_RELEASE failure`, `FORGET failure` or
`process-exit failure` block line, filled case or not.

| Step | Gate (Deployment-tests) | How |
|---|---|---|
| T1 | UID/GID incl. full 1024-entry groups, setgid/umask create, sticky, special bits, cross-domain metadata | `check-retained9p.sh probe` (case `credentials`), then host correlation (`correlate.py case` from an OBSERVE taken right before the dispatch and one while the payload is retained), then `release`, then `next` |
| T2 | write acknowledgement and sync propagation (O_SYNC/O_DSYNC/fdatasync/fsync, directory fsync, mmap MS_SYNC) | case `sync` + correlation of journal `Through/Applied` via OBSERVE + `release`, `next` |
| T3 | metadata: rename, hardlink, truncate, open-unlinked, cross-domain freshness; with `fd_attr` (bl4, s64) also the peer rename: an fd kept open on m0 while m1 renames its file, then `stat(old name)` through m0 must be ENOENT (never the old file's attributes) and `fstat(fd)` the same file (`peer-renamed` stays as payload) | case `metadata` + correlation + `release`, `next` |
| T4 | foreign user namespace refusal (boundary only) | case `namespace` + correlation + `release`, then `next` only if T5 is planned (with T5 deferred, T4's release completes the batch and `next` refuses: no remaining case) |
| T5 | `cache=mmap`: full 4 MiB mapped canary, cross-domain hash | **deferred (q64)**: the canary's view lifetimes exceed the 4 GiB budget and running it would block both sessions for T6-T11, so the batch plan declares `mapped-pressure` in `deferred` (z64) and runs T1-T4 only; recorded as deferred, never as a pass. Once q64 is fixed: case `mapped-pressure` + correlation + `release`. Re-plan (645, paper): [T5-replan.md](T5-replan.md) keeps T5 deferred in full-matrix runs and recommends a separate T5-scoped run (full 4 MiB case unchanged, T6-T11 not in its plan); a smaller or staged canary would be weaker |
| T6 | locks within one guest mount | `tools/lab/guest-lock-probe.py` on `m0` (POSIX/flock conflicts, blocking waits, GETLK, close/exit cleanup), run and checked with the [9r4 lines](Guest-lock-probe.md#run-sheet-lines-9r4); see "T6 result" below |
| T6b | locks across clients | same probe across `m0`/`m1`: **recorded as unsupported** per the accepted lock scope, never as a pass |
| T7 | ordinary pod namespace profile: separate mount/PID/net/UTS/IPC namespaces in `init_user_ns`, numeric IDs/full groups, SELinux enforcing, two workloads bind-sharing `m0` | under A8, after T6 (or right after T4 in the [T7-early order](#r36-1-t25-the-charges-checked-against-zq3-r36-and-the-t7-early-order), t25): `pod_fixture.py run --request ABS` (rootfs built earlier with `build`, see G9); pass = `t7_pass: true`, which also removes the two exited containers and the pod payload normally; any failure or `uncertain` preserves both. The SELinux access of `container_t` to the 9p label is only known now: a denial is a T7 failure, never relabelled or disabled |
| T9 | v24 lost reply | OBSERVE; `correlate.py command --operation arm-lost-reply` prints the ARM argv (m0's session, current cut/epoch); root runs it; `lifecycle --step lost-reply-call` (one mkdir in m0); OBSERVE; `lifecycle --step lost-reply-reread` (m1 then m0, no second mkdir); `correlate.py lost-reply` records the exposure (UNCERTAIN expected), source effect since arming and a classification decided by the unarmed m1 (expected: `dropped-before-mutation` with m0 blocked; with a d44-rebuilt runtime and `--lost-intent MKDIR`: `dropped-reply-effect-committed-and-visible`, see below). Expected errnos (R36-2, u25): the CALL's mkdir fails `EPROTO` (71); m0's re-read then fails `EACCES` (13) or `EHOSTDOWN` (112), and either sets `armed_domain_blocked`; any other errno is listed in the record's `errno_findings` and is a finding, never a pass |
| T10 | daemon restart via u24 | `lifecycle --step quiesce` (syncfs, guest `drop_caches` 3 twice: view leases released, lookups FORGET; no VIEW_ACQUIRE refresh; on the blocked m0 the open and FORGETs fail), OBSERVE taken after the quiesce result, then `correlate.py command --operation restart` (refuses unless that OBSERVE is later than every bound one and shows view-controller `Leases`/`Reservations` 0, no `Recall`, `Matches`; then recorded as unrun) and root runs the printed `--operation restart`; RESTARTED or FENCED are both recorded (FENCED, fencing then runtime exit, is Paul's accepted behavior and the expected outcome after T9); **last step that needs the live runtime**. A FENCED RESTART is the host loss: m1's always-pending VIEW_WAIT is answered exporter ERROR 5 about 1 s later and m1 blocks (zq3-r36); that refused exchange is what T11's host-exchange basis counts (task 035), so nothing may be run between the RESTART and T11 to "keep m1 alive" |
| T11 | remount / VM restart need, K04 host side | after the runtime exited (FENCED T10), with m1 still mounted: root takes `host_snapshot.py --label before` of the runtime's FUSE mount point on f3, `lifecycle --step after-loss` (lstat, list, exclusive create in **m1**, never retried), `host_snapshot.py --label after`, then the guest block capture (`dmesg \| grep -E "hfs.*blocked\|view control worker stopped\|timed out behind a recall" \|\| echo no-hfs-block` to `$E/t11-guest-blocks.txt`, w25); `correlate.py k04` (with the Phase 7 `baseline` snapshot of the empty mount point, required, and `--guest-blocks` with that capture). **Basis (task 035):** K04 counts as observed (`k04_refusal_observed` true) only on one of two bases, each with every host check (marker absent, raw directory unchanged against the baseline and across the attempt, guest I/O refused): `k04_basis` `host-exchange`, the expected one after a FENCED T10, when the capture has exactly one m1 `blocked by uncertain control result on OP (-112), exporter ERROR 5` line, every m1 line names exporter ERROR 5, and m1 showed no blocked errno in the T9 re-read or T10 quiesce (else `host_exchange.validity` `vacuous`); or `data-probe`, the w25 rule (a capture with no m1 block line). What the host exchange shows, and why it is weaker: every live session always has a VIEW_WAIT outstanding (the view poll worker reposts it), so after the loss m1's first exchange to reach the host is that VIEW_WAIT, not the after-loss syscalls. ERROR 5 is `hfs9p.c`'s `_error_reason(EHOSTDOWN)`, and EHOSTDOWN reaches the reply from three places: the endpoint check at the top of `hfs9p_exchange` (no native byte moved), `_native_begin` inside a later native read or write of the same exchange (possibly after an earlier native write), and the runtime's own Unavailable on a native read (the request bytes may have reached the runtime). All three mean the host runtime's endpoint or guest transport was gone, failed or fenced. So the line shows only that the host side answered an m1 exchange UNAVAILABLE after the loss; it does not show where, or that no byte moved. The guest prints `session->exporter_error`, the session's last recorded ERROR reason, which is normally the reply that caused the block. The no-effect evidence is the snapshots: the raw directory unchanged against the baseline and across the attempt; the exporter never opens a guest path (FUSE descriptors come from supervision). **A T11 counted on this basis is recorded as "K04 (host-exchange, weaker)":** it observes a refused VIEW_WAIT plus an unchanged raw directory, not a refused guest write reaching the host. The after-loss syscalls still run: they show the write attempt was refused and left no marker, but their errnos never decide (a blocked session refuses locally with `EACCES`/`EHOSTDOWN`, w25), and after a FENCED T10 `probe.validity` is expected `vacuous`. **Fail closed:** no capture leaves both bases `unproven`; any other m1 line shape (another reason, errno or exporter ERROR, a worker-stop line alone, more than one block line) is `other` and T11 is recorded not observed, never a pass. **Limitations:** the refused exchange is m1's VIEW_WAIT, not the create (the create never leaves the blocked guest); that a write after the loss would also be answered UNAVAILABLE rests on reading `hfs9p.c` (the endpoint check and EHOSTDOWN paths apply to every exchange past negotiation), not on an observed write; the capture cannot date the line, so the ERROR 5 itself dates it: the exporter answers UNAVAILABLE only for a host outage (the runtime endpoint no longer verifies, or its guest transport failed or was fenced, pc4/br4), and an m1 block before the RESTART would show as a blocked errno in the T9 re-read or T10 quiesce (`vacuous`). Rejected (035): a fresh mount after the RESTART (the signed enrollment carries exactly two providers and a new session needs the live runtime), and probing before the block forms (m1's VIEW_WAIT is already in flight at the loss; a race of about 1 s). m0 cannot be probed (T9 blocked its session). If T10 is RESTARTED, the runtime keeps serving, no supported stop exists here and T11 is unrun. Replacement FUSE/exporter and guest RESUME are blocked by design, so the recorded answer is "VM restart required", with the refusals as evidence |
| T8 | K04 guest side: no writes to an empty fallback | **runs last, after T11** (orchestrator decision: T9 before T8; T11 needs m1 mounted): normal `umount m1`; a probe naming `m1` must refuse at admission ("exact mountpoint not present once") before any open; the empty directory stays empty. Needs no live runtime; if the unmount refuses or hangs after host loss, T8 is unrun and Phase 11 handles the mount |

Execution order: **T1-T7, T9, T10, T11, T8** (table order; T5 is skipped while it is deferred, q64).
T7 runs only while `gbudget T7` (T7 plus T9 with T10) says GO; on a STOP
whose `then` is T9, T7 is unrun (guard budget, yielded to T9) and T9
follows ([725](#guard-budget-for-a-full-matrix-725-r35-pre-mortem-pm-4)).
In the T7-early order (t25, zq3-r37's default) the order is **T1-T4, T7,
T6, T9, T10, T11, T8**, gated by `gbudget T7early` and `gbudget T6late`
([R36-1](#r36-1-t25-the-charges-checked-against-zq3-r36-and-the-t7-early-order));
since 145 `T7early` reserves T6, its STOP offers `T7alone` (T7 alone)
before `T6late`, and `T6late` charges T6 alone, so a slow run drops
T9-T11 first, then T6, and T7 last
([145](#guard-priority-t7-and-t6-before-t9-t11-145)).

**Resuming from the last released test (z15, Direction item 2).** A later
run of the **same candidate** need not repeat the T1-T4 cases that an
earlier run already correlated and released. Its batch template declares
them in an optional `resumed` list, one entry per credited case:
`{"case", "run_id", "plan": {"path", "sha256"}, "state": {"path",
"sha256"}}`, where `run_id` is the run that **released** that case and
`plan`/`state` pin that run's own `plan.json` and final `state.json` from
its archived controller directory. The template then holds only the
remaining requests. If every planned case is resumed it holds no request
and a `session` object instead: the request identity fields without
`version`, `case` and `seconds` (`run_id`, `boot_id`, `provider_nonce`,
`manifest_sha256`, `mounts`, plus `fd_attr` when the plan has it), filled
in Phase 8 by `fill_plan.py batch` like a request. `controller.py check`,
`probe` and every reopen refuse unless:

- the resumed cases are a leading prefix of the planned cases (T1, or T1
  and T2, ...), each once; a deferred case is never planned, so it cannot
  be resumed, and no case in the middle can be skipped;
- the pinned plan is a valid batch plan of the named run, which is an
  earlier run (not this run's ID), and has the same
  `candidate_manifest_sha256`, `installed_manifest_sha256`, `probe_sha256`
  and `fd_attr` as this plan. The installed manifest has no boot ID in it
  (`rocky_kernel.py build_admission`), so the same installed kernel and
  modules give the same digest; if it differs, nothing can be resumed and
  the run starts at T1;
- that plan dispatched the case itself (a case the named run had resumed
  must name the run that released it, so chains of resumed runs stay
  exact), and the pinned state belongs to that plan and shows the case
  `released` with its correlation digest and a successful release
  terminal. A case that failed, stayed `dispatching-uncertain` or
  `release-dispatching-uncertain`, or never ran is not released and
  cannot be credited. The earlier run may have ended in an error after
  the credited case (zq3-r31 and r33 released T1, then T2 failed).

The earlier plan and state are staged into the new run's `inputs/` as
`resumed-CASE-plan.json` and `resumed-CASE-state.json` and checked again
on every reopen. `probe` dispatches the first remaining case, or nothing
when every planned case is resumed (`syscall_batch_success` is then true at
once, so the T9-T11 steps and the T9 ARM may follow). `check`, `status`,
the run state and the `correlate.py` T9/T11 and command outputs repeat
which run released each case (`resumed`); the state adds each credited
case's earlier correlation and release stdout digests.
`zq3_acceptance_complete` stays false as before. A plan without `resumed`
keeps its bytes, digest, state and outputs exactly as before.

What resume does **not** change: a resumed run is a new run with a new run
ID, fresh facts, its own reviewed fill (rule unchanged; Direction item 2's
delta review only shortens it), its own VM window and every AGENTS.md
hard rule. Every case it dispatches gets every
per-case check (retained terminal, host correlation, bound release), and
every stop condition and failure block applies as written. T6, T7, T9-T11
and T8 are not controller cases and are never credited: they run in the
resumed run, in order, after its last planned release. The run record
lists each test with the run that passed and released it, and states the
high-water mark across the chain.

Sheet changes for a resuming fill (the fill's own Phase 0 and Phase 10;
no [sheet pass](Run-sheet-passes.md) changes): copy the earlier runs'
`plan.json` and `state.json` into the fill as reviewed facts and pin their
digests in the template; the T-table starts at the first remaining case
(its `probe` replaces the T1 `probe` line) and the expected-sequence table
loses the OBSERVE pairs of the resumed cases (two per case, so the T9
pre-arm is L+2 plus twice the number of dispatched cases); with every
planned case resumed, `probe` comes right before T6, and T4's "release
completes the batch" applies to the earlier run.

T6 result (9r4, zq3-r28 R28-2): the next sheet copies the lines and the result
table from [Guest-lock-probe](Guest-lock-probe.md#run-sheet-lines-9r4), for T6
and for T8's refusal probe. Each line claims new files, saves the probe's own
status and checks the whole report. Only the run that started the probe can
give a verdict. A refused start is not one, and T6 is never rerun. Only an
exact, valid exit-10 report is a fail that does not block T7. Every worker must
have been reaped and no result lost; a worker that was waiting for its lock
has answered (Paul's decision in review round 2). A crash, a failed close, or a missing,
invalid or contradictory report makes T6 **uncertain**, as does an interrupted
line: T7, T9-T11 and T8 are unrun, and the sheet goes to its existing failure
rule and Phase 11. These checks advise the operator and do not stop a later
command; the T6 line itself runs behind `budgetok T6` (lq4,
[run-sheet passes](Run-sheet-passes.md)). The next fill must also:

- pin the new `tools/lab/fdescfs-window.py` digest (3y4: restore's mount
  pre-check): `fdescfs-window-plan.py` hashes the repository controller, so
  fill from a tree that has 3y4 and stage that exact file; a staged copy
  that differs from the pin is refused by `validate` (`artifact changed`);
- pin and stage the changed `guest-lock-probe.py`, and pin
  `check-lock-report.py`, which runs on the workstation from the tools snapshot;
- in the evidence and Phase 11 lists, keep `t6-lock.json` and
  `t8-lock-refusal.json` and add their `.status`, `.verdict` and `.check` files
  and `.claim` directories. None of these may exist when the run starts;
- keep every sheet line free of single quotes if the wrapper puts it inside
  `bash -c '...'`, and put the T6 and T8 lines' whole output in the run log;
- test its private `sh/p10-admission.py` on new reports: one JSON object with
  no final newline, new fields (an `errno` in each `close_errors` entry), or an
  empty file. It is not in this repository, so 9r4 could not test it;
- add the guest tick-rate measurement (fv4): `guest-tick-rate.sh` once after
  Phase 9 and before T1, once after the last of T1-T5 that runs, and the
  join of both, with the lines, evidence names, budget and decision rule in
  [run-sheet passes](Run-sheet-passes.md#guest-tick-rate-fv4). It decides
  whether the guest's "30 s" windows are 40 s (ev4); no verdict gates a step.
  zq3-r30 ran these lines: ratio 0.68 across the cases (R30-3);
- rebuild the guest kernel from the changed `kernel.config` (1y4:
  `CONFIG_NO_HZ_IDLE=y`, `CONFIG_HIGH_RES_TIMERS=y`, so jiffies follow the
  clocksource). The kernel cannot be reused from the r30 candidate: the
  fragment's SHA-256 changes from `692ed3fa…` (every candidate from r21 to
  r30) to the new file's digest, `kernel.py` changed too (it refuses a
  periodic resolved config), and with them `config_sha256`, `recipe_sha256`,
  `vmlinux`, `bzImage`, the modules and the ABI records. Pin the new digests;
  do not edit the old runs' pins;
- keep the three tick-rate lines unchanged (`-s times`), add a workstation
  `date +%s.%N` to the run log before the first and the second, and write
  the expected result into the sheet: `verdict=ok`, tick devices `mode=1`
  with `handler=hrtimer_interrupt`
  ([run-sheet passes](Run-sheet-passes.md#guest-tick-rate-fv4)). The
  host-side bounds sized against the guest's 30 s (`GUEST_QUERY_SECONDS`,
  the 150 s alarms) stay as they are; they are only widened if that run
  still measures `slow`.

**State after zq3-r30** (2026-12-11,
[record](results/20261211-zq3-r30/README.md)): the run was partial. T1 to
T4 passed, were correlated and released on candidate `3b349df5…`, T2 `sync`
among them (R29-4 did not recur with ou4's fix). T6, T7, T9, T10, T11 and
T8 did not run, because a pinned fill helper refused inside the window
(R30-1). T5 stays deferred. zq3 is not complete. The fill after zq3-r30
must also:

- **run the helper-pin check (R30-1, task 0y4, done in the repo).** The
  private helper `sh/p10-requests.py` embeds the SHA-256 of the three
  request templates (two lock-probe templates and the pod request
  template). The r30 fill copied the helper from zq3-r29 and renamed the
  run ID but left r29's three pins, and no fill-time test ran the helper,
  so the mismatch first showed in Phase 8 with Rocky already stopped.
  [`fill-helper-pins.py`](../../tools/lab/fill-helper-pins.py) now
  prevents that: `refresh` computes such pins from the fill's own files,
  `check` compares every digest in every helper with the fill and with
  `pins.json`, and `requests` runs the helper on the fill's synthetic
  batch plan and requires the three request files. The fill derives its
  templates before it writes the helpers, runs all three, and puts the
  `check` and `requests` lines into the sheet's Phase 0, so a stale pin
  stops before Paul's GO and never inside the window
  ([order and lines](Run-sheet-passes.md#helper-pins-before-the-window-0y4-r30-1));
- **bring back Phase 1a's unload lines.** `fdescfs.ko` (id 25) and
  `fusefs.ko` (id 26) are loaded on f3 since zq3-r30's window and stay
  loaded until f3 reboots. The r30 sheet's Phase 1a unloads nothing and
  treats a loaded module as a stop; the next sheet needs the normal
  `kldunload` lines of zq3-r29 and earlier again, unless f3 has rebooted by
  then (take the fact, do not assume it);
- **take Rocky's facts anew.** Rocky was restarted by the run: bhyve PID
  20270, lstart `Fri Dec 11 13:51:50 2026` UTC, boot `c714e3c6-…`, stock
  kernel `5.14.0-741.33.1.el9_9`. The r30 values (PID 70196, boot
  `bf91e435-…`) in `NG`, `p5-recheck.py` and `p5-estimate.py` are stale;
- **keep the three tick-rate lines** unchanged. zq3-r30 measured ratios
  0.8490, 0.9484 and 0.6776 (R30-3, task 1y4); a run on a kernel with a
  changed tick config must measure again;
- **say what a helper's own refusal means.** The Phase 8 block 4 text
  names a wrong argument (correct and rerun) and a mismatch in the
  evidence (go to Phase 11). A stale pin inside a pinned helper is
  neither; in zq3-r30 the operator ran Phase 9 and T1 to T4 before
  Phase 11 and recorded that as a deviation. The rule the sheet must
  carry is written in
  [run-sheet passes](Run-sheet-passes.md#a-pinned-helper-refuses-inside-the-window):
  never work around the helper; every step that reads what it writes is
  unrun and its lines are never started; steps that need neither the
  helper nor its output may run in order, as written; then Phase 11.
  After a refused `p10-requests.py` that leaves T6, T7 and T8 unrun and
  lets Phase 9, T1 to T4, T9, T10 and T11 run: T9 to T11 read none of
  `lock-m0.json`, `lock-m1-t8.json` and `pod-request.json`, so they could
  have run in zq3-r30;
- **decide GO condition 3 in the sheet.** For zq3-r30 only, a Phase 5
  re-estimate short of the bar after the Phase 0b swap cycle did not stop
  the run (Paul's word; Phase 6 stayed the hard gate and passed). The
  estimate does not count the laundry pages the cycle leaves behind;
- **word Phase 11 step 8 as a required step (R30-2, task 2y4).** The
  leftover native mount after the runtime's exit 0 is intended, not a
  defect: the runtime's SIGTERM stop fences and exits, and no code in it
  unmounts
  ([shutdown path](../../internal/controlledruntime/runtime.md#what-sigterm-leaves-behind-task-2y4-r30-2)).
  zq3-r30's runtime stderr was empty, and the mount was still listed about
  a minute after the exit, so it was neither a failed nor a slow unmount.
  After every run that reached the native mount (Phase 8's
  `AWAITING_OPERATOR_ENROLLMENT` or later), step 8's check will list the
  mount and the unmount line must run. The sheet's comment "only if step
  8's check listed it" stays true but must also say that a listed mount is
  the expected case and the unmount the normal path; `no-native-mount` at
  the first check is expected only when the runtime never mounted (a
  Phase 4 to 7 abort). The `p11-unmounted` pass is the only thing that
  keeps the window restore from being spent with the mount present (see
  Phase 11 step 5 below);
- carry the fill review's notes
  ([details](Run-sheet-passes.md#the-iormesh-check-0y4-fill-review)):
  the iormesh check becomes the snapshot's
  [`rocky-iormesh-check.sh`](../../tools/lab/rocky-iormesh-check.sh),
  which exits 1 on a finding and also looks at each process's `cwd` and
  `exe`, the network namespaces and the eBPF programs that are not
  systemd's (it has run against stand-ins only; its first real run is the
  next Phase 0); the run-log template names a module as loaded only where
  the facts and Phase 1a say so; and the session summary's helper count
  (24 in r30) must equal `hpin`'s list (25), which `fill-helper-pins.py
  check` now compares.

**State after zq3-r31** (2026-12-12,
[record](results/20261212-zq3-r31/README.md)): T1 passed, was correlated
and released on candidate `b30c2d27…`. T2 `sync` failed
(`dispatching-uncertain`): in the run's only ALL-scope recall the host
refused both sessions' DRAINED VIEW_ACKs, both guest sessions blocked with
`-71, exporter ERROR 1`, and `msync` got EPROTO (R31-1; the code points to
a failed guest phase probe, which fences the guest admission for good).
The matrix stopped there: T3, T4, T6, T7, T9, T10, T11 and T8 did not run;
T5 stays deferred. zq3 is not complete. The r30 fill's list above was
carried out by the r31 fill. The lines that ran worked as written (helper
pins, Phase 1a unloads, the tick-rate and clock lines, step 8, the iormesh
check). The helper-refusal rule and GO condition 3 / rule (b) were in the
sheet but were not exercised: no helper refused and both Phase 5
estimates reached the bar, so neither triggered. The fill after zq3-r31
must also:

- **include R31-1's tasks by4 and cy4 (both merged)**, or say why the run is worth it
  without them: by4 adds the probe diagnostics, a retry in
  `probe/installed.py` and a guest.py terminal line after a failed close,
  and keeps the fail-closed rule; cy4 (decided on 2026-12-12 under Paul's delegation)
  retries a probe that did not complete an observation (SSH, TIMEOUT,
  START, UNSTABLE) once, 200 ms later, inside the caller's remaining
  deadline (at least 5 s left, the retry bounded by min(10 s, what
  remains)), and fences on a second failure with class
  `GUEST_PROBE:<reason>:RETRY`. Inside a bridge `Prepare`'s shared 10 s
  bound the VIEW_ACK of R31-1 (first failure after about 2.3 s) retries
  when at least 5.2 s are left. Without them a
  VIEW_ACK in an ALL-scope recall can end the run again the same way, and
  the evidence cannot say why the probe failed (the runtime discards its
  stderr);
- **unload the modules by their new ids.** Phase 1a unloaded `fusefs.ko`
  and `fdescfs.ko` and the window loaded them again: `fdescfs.ko` is id 26
  and `fusefs.ko` id 27 now, loaded with no mount, until f3 reboots (take
  the fact, do not assume it);
- **take Rocky's facts anew.** Rocky was restarted by the run: bhyve PID
  9454, lstart `Sat Dec 12 06:28:27 2026` UTC, boot `bdc47857-…`, stock
  kernel `5.14.0-741.33.1.el9_9`. The r31 values (PID 20270, boot
  `c714e3c6-…`) are stale;
- **fix the Phase 9 LSM pattern (R31-4).** Linux 6.1.190 prints
  `LSM: Security Framework initializing`; `LSM: initializing` appears
  only with `lsm.debug`, so the sheet's pattern never matches;
- **decide whether to keep the tick-rate lines.** zq3-r31 measured 1.0000,
  1.0001 and 1.0000 with `mode=1` tick devices, and the workstation clock
  agreed to 0.13 s; that meets the condition in
  [run-sheet passes](Run-sheet-passes.md#guest-tick-rate-fv4) for dropping
  them. If they stay, the second line runs after the last case that ran
  (in r31 that was Phase 11 step 1c);
- **choose the candidate.** A candidate built from today's `main` runs
  live family mode (tx4) and carries qx4 and N3; it needs the live-mode
  observations in
  [internal/runtimeprep/README.md](../../internal/runtimeprep/README.md#live-mode-in-the-lab-what-the-first-run-must-observe-vv4-s6).

**zq3-r32 fill** (2026-12-12,
[filled plan](results/20261212-zq3-r32-filled-plan/README.md)): under
review, **no GO yet**. It carries out the list above: candidate
`349e7ec8…` from `e3440e6` (new daemon `b7b884b6…` with by4, cy4, qx4
and tx4; kernel and exporter reused), Phase 1a with ids 26 and 27,
Rocky's facts taken anew (PID 9454), the R31-4 LSM pattern, and live
family mode with its observations (the view ledger copies the sheet
already archives). The tick-rate and clock lines stay, as the brief for
this fill asked. Paul's GO decides the helper-refusal rule, GO condition
3 on both Phase 0b paths, live mode, the candidate and a run-day review.

**zq3-r35 fill** (2026-12-14,
[filled plan](results/20261214-zq3-r35-filled-plan/README.md)): under
review. Candidate `9d4d5af8…` from `5ecabfd8` (new daemon `dd18f811…`
with 225's Reserve hold evidence and 825's probe keepalive; kernel and
exporter reused). The candidate and `guest.py` changed, so z15's resume
and 125's delta review do not apply (PM-9): the run starts at T1 and the
fill gets a full review. It carries the 025 rehearsal legs, the 625 dry
run, the 725 guard budget, 925's T10 rule, 425's pod fixture and the
r35 obligations from 225 and 525 (release evidence, Phase 9 SELinux
label and boolean, T9 lease record, T10 signature).

Mid-release failure (T1-T5): the guest consumes the retention record before
its first unlink. If an unlink or the deadline then fails, part of the payload
can remain, `released-CASE.json` exists and the controller stays at
`release-dispatching-uncertain` with `error`. Do not re-release or replay:
root inspects the leaf against the inventory in `released-CASE.json`, keeps the
leftovers and evidence, marks T1-T5 incomplete, and any repeat uses a new run ID.

Case failure OBSERVE (T1-T4; yf4, zq3-r18): the run sheet's case-failure block
takes one fresh OBSERVE while the runtime still serves, so the failed case's
ce4 recall history is captured before Phase 11's SIGTERM drops it. It must be
the **direct** form, never the `obs` helper (`obs obs-$CASE-baseline
obs-$CASE-fail`): that helper goes through `correlate.py command`, which
refuses once the controller recorded an error ("run state differs or recorded
an error; inspect, never correlate"), i.e. exactly after a failed case. Fill
the line as

    tf3 observe <next> "doas -n $C --operation observe --runtime $U --sequence <next>" > $E/obs-$CASE-fail.json

where `<next>` is one above the last accepted OBSERVE sequence: `L+3` after a
T1 that failed after its `L+2` baseline (as in zq3-r18), one more if its
retained OBSERVE was also taken, and the matching table value for T2-T4. A
refused sequence is not consumed, so a wrong guess costs one retry; a failing
OBSERVE (runtime gone) is recorded, never retried. The block's later
`p11-fence.py` and `recalls.py` lines read `$E/obs-$CASE-fail.json` as before.

T9-T11 guest steps (u34) run only after every planned release (T1-T4 while
T5 is deferred: the controller's `syscall_batch_success` and the
`correlate.py` ARM precondition count the plan's cases, and the run state,
`status` and the T9/T11 records repeat the deferral while
`zq3_acceptance_complete` stays false), once each and in
order, through the same pinned `guest.py`. They admit their own domain (m0 for
T9/T10, m1 for T11) from mountinfo without touching it and record the other
as present or absent. Expect T9 not to show a clean MKDIR lost reply with the
current guest kernel: its path walk sends GETATTR and LOOKUP CALLs before
MKDIR, the fixture drops the first one (a background CALL on m0 could also
take it), and the guest then blocks m0's session with no userspace QUERY:
the CALL fails `EPROTO` and m0's later syscalls fail `EACCES` (a refused
credential capture) or `EHOSTDOWN` (R36-2). The correlator decides the leaf state from the unarmed m1 and
records that as `dropped-before-mutation` (or `fixture-not-fired`), and the
T10 RESTART is then expected to FENCE, which is the host loss T11 probes on
m1.

**MKDIR-targeted variant (d44, needs a rebuilt runtime).** No guest warm-up
can make MKDIR the first CALL: inside the one `mkdir(2)` the guest always
sends GETATTR(parent) for `may_lookup`, LOOKUP(name) because
`hfs_d_revalidate` never keeps a dentry, and GETATTR(parent) again for
`may_create`, all uncached and none affected by `cache=mmap` (the hfs mount
bypasses v9fs caching). Evidence with patch line numbers is in the
[guestbridge analysis](../../internal/guestbridge/README.md#targeting-the-mkdir-reply-d44).
d44 therefore adds per-operation arming to the runtime: ARM operation code 2,
`correlate.py command --operation arm-lost-reply --lost-intent MKDIR`, drops
only a CALL whose guest intent opcode is MKDIR and lets the earlier CALLs
through. The superseded `e0cca0c` candidate refuses the flag; the f44 rebuild
(`b203799e…`, source `defd974`) carries it, with its window pins rebuilt too,
and so do the r54 (`5eb42c50…`, t54) and w54 (`89c928d5…`, y54) candidates,
which reuse that daemon byte for byte, the z54 daemon rebuild (`2e0412a6…`,
daemon `39c92d01…` from `a20aca1`), whose source keeps d44, the 964 kernel
rebuild (`e01fab21…`), which reused that z54 daemon, the c64+d64 rebuild
(`66b5bb2b…`, daemon `9b7eed8d…` from `060dea0`), the y64 rebuild
(`867ede36…`, daemon `34fb05b2…` from `b869710`), the l84 rebuild
(`e585206a…`, daemon `868dc045…` from `e92eaa1`), the r84 rebuild
(`4712e479…`, daemon `34a5360b…` from `cc6beed`), the b94 rebuild
(`3b128cc6…`, daemon `bf86d805…` from `dfdcdd9`), the 5a4 rebuild
(`150deb29…`, daemon `e0981a0a…` from `1b0a306`), the xc4 rebuild
(`e9c77e5b…`, daemon `c959b708…` from `b7d107b`), the xd4 rebuild
(`3a7131dd…`), which reused that xc4 daemon, the r15 rebuild (`ac8020aa…`,
daemon `8668e5f0…` from `2f34b60`), the r16 rebuild (`a1af0bd7…`),
which reused that r15 daemon, the r17 rebuild (`f614d52a…`, daemon
`85900893…` from `3430758`), the r18 rebuild (`b2a4f69e…`, daemon
`086d7cde…` from `633509e`), the r19 rebuild (`09acd09d…`, daemon
`bb4ad73c…` from `e160370`), the r20 rebuild (`b37bcb06…`, daemon
`c04c519f…` from `d71ae02`), the first r21 rebuild (`1428d4db…`,
daemon `013515a8…` from `91b9ee1`), the second r21 rebuild
(`f21450ec…`, daemon `c7b89648…` from `3081d31`), the r22 rebuild
(`2c85b230…`, which reused that daemon), the r23 rebuild
(`21c49a55…`, daemon `43238fe9…` from `21d8478`), the r24 rebuild
(`c9500232…`, which reused that daemon), the r25 rebuild
(`a3eac923…`, daemon `43414d7f…` from `e9ae706`), the r26 rebuild
(`80cd01bb…`, daemon `024528a4…` from `9994339`), the r27 rebuild
(`63b9060b…`, daemon `3e7dc2a2…` from `0795549`), the r28 rebuild
(`86bc0cb7…`, daemon `6d8719af…` from `64a9e58`), the r29 rebuild
(`f4669d5f…`, daemon `1ff46ea3…` from `3564a52`), the r30 rebuild
(`3b349df5…`, daemon `26d1f3a7…` from `31e7803`), the r31 rebuild
(`b30c2d27…`, the same daemon bytes from `bf7cfd2`), the r32 rebuild
(`349e7ec8…`, daemon `b7b884b6…` from `e3440e6`), the r35 rebuild
(`9d4d5af8…`, daemon `dd18f811…` from `5ecabfd8`), the r38 rebuild
(`8a8770b9…`, daemon `8c936d1e…` from `43fbbcf5`), the r39 rebuild
(`9cd7f951…`, daemon `597d6ad7…` from `1a9c605b`) and the current d45
rebuild (`88f79061…`, daemon `6a367461…` from `80288f37`), whose sources
keep d44.
With it, the T9 expectation becomes `dropped-reply-effect-committed-and-visible`
(record `armed_intent`/`dropped_opcode` MKDIR, mkdir fails `EPROTO` in m0, m1
sees the directory, m0 still blocked with `EACCES` or `EHOSTDOWN`, empty
`errno_findings`; zq3-r36 showed exactly this shape), and T10 is still expected to FENCE because the
blocked guest never re-reads the dropped response. Without the rebuild, run
T9 unfiltered as above.

**What the next fill must do (u25, R36-2).** u25 changed only
`tools/lab/retained9p/correlate.py` (`armed_domain_blocked` is set by m0's
`EACCES` or `EHOSTDOWN`; the record gains `errno_findings`), so the fill
re-pins `correlate.py`'s SHA256 and takes the workstation tools snapshot from
a tree that has u25. `guest.py`, `controller.py`, the lock probe, the
candidate package and every guest or f3 pin are unchanged. The sheet's T9
expectation must read: mkdir `EPROTO`, m0 re-read `EACCES` or `EHOSTDOWN`,
`armed_domain_blocked` true, `errno_findings` empty; a non-empty
`errno_findings` is recorded as a finding, never waived.

**What the next fill must do (w25, T11 validity).** w25 changed only
`tools/lab/retained9p/correlate.py` (`k04` takes the optional pinned
`--guest-blocks`/`--guest-blocks-sha256` capture; the record's `probe` gains
`session`, `block_lines`, `blocked_errno_attempts` and `validity`, and
`probe_reached_host` is null when unproven) and `tools/lab/p10-dryrun.py`
(it requires the flag on the k04 line). The fill re-pins both, adds the
guest block capture line after `host_snapshot.py --label after` (`rocky
'dmesg | grep -E "hfs.*blocked|view control worker stopped|timed out behind
a recall" || echo no-hfs-block' | tee $E/t11-guest-blocks.txt`) and passes it
to `$CR k04` as `--guest-blocks $E/t11-guest-blocks.txt --guest-blocks-sha256
$(sha $E/t11-guest-blocks.txt)`. The sheet's T11 expectation must read:
`validity` `valid` and `k04_refusal_observed` true count as K04 observed;
`vacuous` (an m1 block line, as in zq3-r36) or `unproven` is recorded as T11
not observed, never a pass (superseded by 035 below: an m1 block line of
the `(-112), exporter ERROR 5` shape now gives the host-exchange basis).
`guest.py` is unchanged: its comments still say
the blocked m0 refuses with `EHOSTDOWN` and that the first after-loss attempt
reaches the host; both are stale (a blocked session refuses captures with
`EACCES`, and m1 can be blocked before the first attempt). Fix them the next
time `guest.py`'s pin moves anyway.

**What the next fill must do (035, T11 host exchange).** Task 035 changed
only `tools/lab/retained9p/correlate.py` (the k04 record gains `k04_basis`
and `host_exchange`, see the T11 row) and `tools/lab/p10-dryrun.py` (its
stand-in guest answers the block capture with zq3-r36's lines and its judge
requires `k04_basis` `host-exchange`). The fill re-pins both; `guest.py`,
`controller.py`, `host_snapshot.py`, the candidate and every guest or f3 pin
are unchanged, and the w25 sheet lines (the capture after `host_snapshot.py
--label after`, `--guest-blocks` on `$CR k04`) stay as they are. The sheet's
T11 expectation must read: after a FENCED T10, `k04_refusal_observed` true
with `k04_basis` `host-exchange`, `host_exchange.operation` as logged
(`VIEW_WAIT` in zq3-r36) and `probe.validity` `vacuous`, which is expected
and not a finding. Record it as **"K04 (host-exchange, weaker)"**: it
observes a refused VIEW_WAIT (the host side answered UNAVAILABLE after the
loss) plus an unchanged raw directory, not a refused guest write reaching
the host. `data-probe` also counts, as K04 observed. `k04_basis` null (`unproven`,
`other` or `vacuous`), or a basis with a host check failing
(`k04_refusal_observed` false), is T11 not observed, never a pass. Do not run anything between the RESTART and T11.
`guest.py`'s stale comments (w25 above) still wait for its next pin move.

**Lease kinds before T9's ARM and after T10's quiesce (task x35, R38-3;
fills from r39).** r38's post-quiesce OBSERVE showed view-controller
`Leases` 2 with no way to tell a Targeted DOMAIN READ observation lease from
PAGE/OBJECT leases. Since x35 the ledger evidence also carries
`LeaseKinds` (rows by access kind: `DOMAIN`, `OBJECT`, `PAGE`, `OTHER`),
`LeaseRows` (at most 8 rows, each `Domain` (session UUID), `Kind`, `Mode`,
`Targeted`, `Active`) and `LeasesOmitted`; all three are omitted when there
is no lease row. They carry no lease ID, capability token, handle,
credential hash, key or path. The fill prints them, as evidence and never a
gate, right after the `obs $RT t9-pre-arm` line (before the ARM command)
and right after the `t10-post-quiesce` OBSERVE (before `correlate.py
command --operation restart`), with this token-free jq line (it names
only those fields, so no other evidence field is printed):

```bash
jq -c '{seq: .sequence, leases: (.evidence.controller.ledger | {Leases, LeaseKinds, LeasesOmitted, rows: [.LeaseRows[]? | {Domain, Kind, Mode, Targeted, Active}]})}' $E/t9-pre-arm.json | tee $E/t9-pre-arm-leases.json   # x35: lease kinds before T9's ARM; evidence, never a gate
jq -c '{seq: .sequence, leases: (.evidence.controller.ledger | {Leases, LeaseKinds, LeasesOmitted, rows: [.LeaseRows[]? | {Domain, Kind, Mode, Targeted, Active}]})}' $E/t10-post-quiesce.json | tee $E/t10-post-quiesce-leases.json   # x35: lease kinds after T10's quiesce; evidence, never a gate
```

`LeasesOmitted` `null` means none omitted. A `null` `LeaseKinds` with
`Leases` above 0 means a daemon that predates x35: record it as "lease kinds unavailable", not as a finding. A T10
refusal from `correlate.py` now also prints the same summary, re-filtered
to that vocabulary. Read with w35's fence: a blocked m0 left with only
Targeted DOMAIN READ rows is the observation shape; a `PAGE` or `OBJECT`
row is not, and is recorded per session with its mode and active flag.

**T10 precondition after T9's block (task 925, r35 pre-mortem PM-7).**
T10 issues RESTART only when the post-quiesce OBSERVE shows view-controller
`Leases` 0, `Reservations` 0, no `Recall` and `Matches` true
(`correlate.py` `quiesced`). The exchanges themselves are exempt on a
blocked session: VIEW_RELEASE and VIEW_RETIRE are on the
`hfs_after_block_operation` list (patch 0002; dh4 added DRAIN_WRITE and
GAP_RESOLVE to it, hh4 ABANDON). The code path the quiesce drives does not
reach them on m0, though. `drop_caches` only evicts the cache entries;
`hfs_mmap_dispose` queues the view cleanup work, and that worker,
`hfs_mmap_cleanup`, returns early once `control->error` is set and keeps its
leases ("retained in control->cleanup", patch 0004). `hfs_mmap_fail` sets
`control->error` when the view worker's VIEW_WAIT fails, and VIEW_WAIT is
not exempt: on a blocked session the poll halt returns `-EHOSTDOWN` and
`hfs_mmap_poll_busy` does not retry once the session is blocked. So a lease
m0 still holds when T9 blocks it is expected to stay, as zq3-r26 showed
(Leases 1 and Tickets 4: "its view worker stopped with a lease still
held"). Only leases m0 released before its view worker stopped are gone.
`TestLifecycleT10PreconditionAfterBlockedLostReply`
(`internal/controlledruntime/lifecycle_lostreply_test.go`) pins what the
host does, with the real runtime, endpoint and C exporter fixture:

- a lease m0 released and retired before the lost reply, or held when it
  blocked and released and retired afterwards, leaves no row: the counts
  reach 0 with m0 blocked, and the RESTART is FENCED at `suspend` (the
  expected T10 outcome). The released-after-block subtest models a guest
  that still issues the release, for example one whose view worker had not
  stopped yet; the patched guest's quiesce does not do that once it has;
- a lease the blocked guest never releases stays: `Leases` stays 1, also
  after m1 traffic. No host path removes it: a participant fence needs no
  active lease, and fenced retirement (fh4) is a host API only, not on HSC1.

So `Leases` 0 at T10 depends on m0 holding no lease when its view worker
stopped. The pre-mortem guesses that (the block comes about 30 s after the
dropped reply, after the walk's observation leases were released), but no
run has shown it. zq3-r26's count does not answer it either: r26's fill had
`--step quiesce`, but r26 stopped at T1, so its count came from T1's
failure OBSERVE, without a quiesce. Run rule when the counts are not 0:

1. `correlate.py command --operation restart` refuses and writes nothing.
   That is the stop: no RESTART, **T10 and T11 unrun**. Never run the
   client's `--operation restart` by hand, repeat the quiesce, unmount m0,
   reboot the guest or retire a session to get the counts to 0.
2. Record the refused counts as printed and keep `$E/t10-post-quiesce.json`
   (the OBSERVE that holds them) with the T9 records, and point the record
   at m0's guest `dmesg` lines in the run's guest evidence. Then run T8
   (only if its request `$E/lock-m1-t8.json` exists) and Phase 11 through
   its guard-SIGTERM branch, as on any refused T10.
3. Classify a non-zero count as the expected PM-7 outcome: a lease held
   when T9 blocked m0, retained by the guest's view cleanup worker after
   its VIEW_WAIT failed. It is not a harness or procedure defect. Flag it
   as a finding only if the guest `dmesg` shows something else, for
   example a failed VIEW_RELEASE or VIEW_RETIRE (`unexpected lease release
   status`) or a run-owned process that pinned an inode on m0. The
   high-water mark does not move past the tests the run released before
   T10.
4. T10 cannot be resumed on its own (z15): it needs T9's blocked m0 in the
   same runtime, so a later run repeats T9 before T10.
5. Making T10 runnable in that case is a guest design question for Paul,
   not a run-time workaround: should the view cleanup worker
   (`hfs_mmap_cleanup`) still release and retire its leases through the
   exempt VIEW_RELEASE and VIEW_RETIRE after its VIEW_WAIT failed on a
   blocked session, instead of retaining them? That would be a guest
   kernel change and a candidate rebuild.

**R38-3 (task w35, 2026-12-16): a silent observer is fenced out of a
recall.** In zq3-r38 m0 held two leases (kinds not recorded) when T9
blocked it.
m1's re-read then started an ALL-scope `EXPECTED_TARGET` recall that waited
for m0's STOPPED for good, m1 timed out (errno 110) and `Recall` stayed
true. It is not a regression of the r38 daemon (`internal/viewcontrol` is
unchanged since the r35 candidate); in r36 m0 held no lease when it
blocked. The daemon now fences a participant that is silent in RECALL for
60 s (`StalledParticipantBound`) when all it holds are observation leases,
and revokes those leases in the same write, so a guest that was only
paused is refused on every later request. If r38's two leases were
observation leases, the recall now completes; a PAGE or OBJECT lease (for
example a w0 mmap) would still block it, as any other lease kind does. Cause, fix and limits:
[R38-3 note](R38-3-recall-blocked-domain.md). This changes one sentence
above: a host path now removes a blocked guest's **observation** lease,
but only as part of fencing it out of a peer's recall. For the next fill,
which needs a daemon rebuild:

- T9's re-read must start at least 70 s after the CALL step returns (r38:
  5.3 s). If m0 holds only observation leases, its recall is `EXPECTED_TARGET/VIEW_ACQUIRE` with scope ALL and
  ends COMPLETED with a `fenced` row for m0 in phase RECALL; m1 gets no
  errno 110. An earlier re-read waits for the 60 s and can still time out.
- In that case, T10's post-quiesce OBSERVE shows `Recall` false and `Fenced` 1. m0's
  inactive lease rows stay, so `Leases` is expected non-zero and the
  RESTART is refused for that one reason: the PM-7 outcome above, T10 and
  T11 unrun.
- r38 ran T7 before T9 and left w0 in place; a w0 still using m0 is the
  likely source of m0's two leases, and the record cannot rule it out.
  Before T9's ARM record whether a T7 container is running, and record
  m0's lease kinds from the post-CALL OBSERVE. A PAGE or OBJECT lease (a
  w0 mapping) is not fenced away: the recall then waits.
- An OPEN ALL-scope recall that waits more than 60 s for a silent domain is
  still a finding (the domain holds a non-observation lease or an open
  reservation).

**R40-1 (task 745, 2026-12-16): no new CALL_CONFLICT exemption.**
zq3-r40's one CALL_CONFLICT recall (`MKDIR`, ALL, requested by m0, 6.27
s, COMPLETED) came 1.3-3.0 s after T4's admission ended, with no
`re-check failed` line in either session. The namespace case has no
cross-domain step. It was most likely a peer conflict with m1's
observation lease from the admission's own `stat-root[1]`, whose
VIEW_RELEASE was still queued on the guest's cleanup worker (no log line).
That is not proven: it cannot be told apart from a vj4 self-exemption
failure (m0's own admission lease not exempted), which gives the same
recall, timing and counters. So the ce4 rule stays as it is: a
CALL_CONFLICT without a qualifying peer re-check line is still a finding
against vj4. An exemption for a post-admission window would be blind to
a vj4 regression on the first mutation after admission. The way to settle
it is a deferred diagnostic, a recall-history field naming the conflicting
lease. Analysis and limits: [R40-1 note](R40-1-call-conflict-in-T4.md).

A step deadline ends the step as failed and uncertain; it is never
recorded as an errno or a refusal. See the
[probe tools](../../tools/lab/retained9p/README.md#guest-lifecycle-steps-zq3-g10-g11).

Not runnable in this run and reported as unrun: PTE/TLB/busy-pin/GUP
exclusion and funded drains (**GAP G14**: no admitted pin primitive),
distributed SAME-volume writers (ov3/pv3).

#### Guest-log findings (z25)

The guest kernel logs its own refusals. Every fill collects them with one
block grep, at Phase 9, after any failed step, around T8 and before the
Phase 11 unmount:

```sh
dmesg | grep -E "hfs.*blocked|view control worker stopped|timed out behind a recall|eagain-exit|did not settle before" || echo no-hfs-block
```

Fills made before z25 lack the last two patterns. A fill for a candidate
with the z25 guest patches must have them.

- **`eagain-exit`** (z25, PM-1). The kernel prints
  `9p-hfs: session <uuid> eagain-exit op=<OP> site=<site> number=<n> (-EAGAIN)`
  on every exit that hands `-EAGAIN` to a syscall and had no line before.
  The sites are listed in
  [R34-1-release-eagain.md](R34-1-release-eagain.md#the-exits-audit-of-patches-0003-and-0004).
- **Every `eagain-exit` line is a finding.** No planned case expects one.
  Record the whole line (session, `op`, `site`, `number`) in the run
  record, next to the step that was running, even if that step passed.
- **A guest `EAGAIN` with such a line** is attributed from it: name the
  site in the finding. Line it up with the host's recall history as
  before, and time the errno as in the next point.
- **Run-day note for r38: time an errno from its reply, not from
  `last_failure.wall_ns`** (task r35, 2026-12-16). The probe stamps
  `last_failure.wall_ns` at its `failure` event, after the fd cleanup.
  In r37 that was reportedly 8.4 s after the `create-exclusive` reply
  that carried errno 11, which made R37-1 look aligned with a recall's
  end instead of its start
  ([R34-1 note](R34-1-release-eagain.md#observer-analysis-2026-12-16-task-r35)).
  Time an errno from the reply event's `monotonic_ns` only when a
  reviewed, token-safe tool outputs that time. Nobody opens a
  `ctrl-run/*/stdout.log` for it: those files hold release tokens.
  From the first fill that pins task s35's `controller.py`,
  `transport.json` carries that time: `last_failed_reply_monotonic_ns`
  (the failed reply's guest `CLOCK_MONOTONIC`) and
  `last_failure_monotonic_ns` (the failure event's), both copied only as
  non-negative integers. The errno came at
  `last_failed_reply_monotonic_ns`; its distance to the failure is the
  difference of the two (same guest clock), and `last_failure.wall_ns`
  minus that distance gives the errno's guest wall-clock time to line
  up with the host's recall history. A value is `null` when its event
  is missing or carried no valid stamp, and `monotonic_ns_absent` says
  which and why; then, and for fills that pin an older `controller.py`
  (r38 to r40 and d45), record that the errno came at or before
  `last_failure.wall_ns`, by an unknown margin, and do not claim an
  alignment from it. `p10-admission-*.json` gives only the failure and
  terminal offsets.
- **A guest `EAGAIN` with no such line** is a finding of its own: the audit
  missed an exit. Say so in the record.
- **`did not settle before its request could be stamped (-ETIMEDOUT)`** and
  **`registration timed out behind a recall (-ETIMEDOUT)`** (z25). A
  syscall waited 30 s for a recall to end. Each is a finding. The second
  one means the host committed a result the guest did not adopt.
- Each `site=` value has its own rate limit (10 lines per 5 s), so a burst
  at one site may show fewer lines than failures, but cannot hide a line
  of another site. Treat a site's count as a lower bound. Different
  operations at one site share its limit.
- A refused `VIEW_WAIT` or `VIEW_ACK` prints no `eagain-exit` line. The
  poll worker retries a `VIEW_WAIT` and prints `view control worker
  stopped` if it gives up. The event executor retries a `VIEW_ACK` without
  a bound and prints nothing; a stuck ACK shows only as the waiting
  syscalls' `-ETIMEDOUT` lines.
- Sites that end in `-internal` come from steps no syscall waits for, or
  from retried ones: worker exchanges (retirement, release, the executor's
  `DIRTY_FREEZE`), the executor's one-shot `DRAIN_WRITE`
  (`drain-write-internal`), a page fault's lease exchange (`VIEW_ACQUIRE`,
  `DIRTY_RESERVE`) and the mount bootstrap's `VIEW_ACQUIRE`. None of them
  prints at a syscall's site, so their retries cannot hide a syscall's
  line. A `mount(2)` that fails `EAGAIN` has only `-internal` lines. They
  are still findings.
- `close(2)` and the cleanup calls (`DESCRIPTION_CLOSE`,
  `DESCRIPTION_RELEASE`, `FORGET`, `PROCESS_EXIT`) print at the syscall
  sites, fence sites included.
- The block grep's old rule stands: `no-hfs-block` means a clean guest log,
  and any other output at a step that expects none is a finding.

### Phase 11: cleanup (f3 + Rocky, within A1/A4/A5/A6)

Order matters; each step needs the previous one confirmed.

1. Collect all controller, runtime, observer and guest evidence off the hosts
   into private storage. Each case `stdout.log` contains that case's
   `release_token`: spent once its release succeeded, still live for a case
   never released. Before anything is copied into `docs/lab/results`, redact
   the tokens or record next to each one whether it is spent; the unredacted
   originals (whose hashes `state.json` records) stay private. Each dispatch
   folder's `transport.json` (y15) carries no token and diagnoses a lost or
   timed-out dispatch without `stdout.log`. From task s35 it also carries
   `last_failed_reply_monotonic_ns` and `last_failure_monotonic_ns` (guest
   `CLOCK_MONOTONIC`, non-negative integers or `null` with the reason in
   `monotonic_ns_absent`), so a guest errno is timed without `stdout.log`.
2. Guest (still under the custom kernel): close probes; normal `umount` of
   `m0`/`m1` (busy: stop and preserve). Remove the observer line with
   `observer_key.py remove --run-id zq3-r1 --expect-sha256 <enrol after_sha256>`:
   it deletes only that exact line and must report `restored_pre_run: true`
   (file SHA256 equals the pre-run value). If unrelated keys changed meanwhile,
   it refuses; only an explicit rerun with the current hash removes just its
   line and reports `restored_pre_run: false` for Paul to review. Verify
   `grub2-editenv list`: `next_entry` empty (consumed by the Phase 8 boot) and
   `saved_entry` unchanged; if `next_entry` is somehow still set, run U1 now.
3. Guest: `systemctl poweroff`. On f3 confirm the bhyve child exited (runtime
   reports exit; no process; if the runtime already exited, wait for the child).
   Never kill the child.
4. f3: `host.py cleanup --record … --record-sha256 … --child-pid <exporter PID
   from runtime evidence>` (G4): refuses while that PID exists or any process
   carries the name `hfs-zq3-r1`, and never signals anything. Otherwise it
   destroys `/dev/vmm/hfs-zq3-r1` only if `/dev/vmm` was empty before setup
   and the name is no vm-bhyve guest, destroys the pinned tap only if its
   description is the run label, reports the inert nmdm nodes, keeps the vars
   copy with its hash and checks the original vars are unchanged. Then normal
   unmount of the native FUSE mount (busy: preserve). This is a required
   step, not a safety net: the runtime never unmounts, so its clean exit 0
   leaves the mount listed whenever it got as far as mounting (R30-2, task
   2y4). Only a run that stopped before the mount has nothing to unmount.
   Then delete the observer private key file.
5. f3: `fdescfs-window.py restore …`: normal `unmount` by exact FSID; compares
   final state with the post-load baseline, accepting only the plan-declared
   `fusefs.ko` (exact path, registered `fusefs` module, on-disk SHA256
   `b207adf6…`) as an extra loaded file (j44). Any other module difference,
   a missing `fdescfs.ko` or a changed mount table refuses and retains
   `owned.json`. `restoration-summary.json` states that `fdescfs` stays loaded
   and records the loaded `fusefs.ko` (`window_module_loaded`), which also
   stays loaded. Since 3y4 the restore refuses first: after its unchanged
   `plan.json`, no `restore.intent.json` and owned-descriptor checks, it
   reads `mount -p`, drops the one window row setup added, and refuses
   before writing `restore.intent.json` or unmounting anything, as it does
   when the listing fails. Each kind of difference gets its own advice,
   rows joined by ` | `, kinds joined by `; ` when mixed, and every refusal
   of a mount difference ends `; nothing dispatched` (task 4y4; a failed
   listing refuses with the command's own error):
   - extra row: `mount not in the normal baseline still listed: <row> | <row>;
     unmount it normally first (never forced), then rerun restore`;
   - missing baseline row: `missing baseline row: <row>; a mount of the
     normal baseline has vanished; do not rerun restore blindly, investigate
     and restore it`;
   - order or duplicate rows: `mount table differs from baseline in order
     or duplicates (no mount to unmount for that); investigate before any
     rerun`;
   - setup evidence without exactly one window row: `setup evidence lacks
     exactly one window row (inspect after.json against
     module-baseline.json); no unmount, nothing dispatched`.

   It uses the
   same mount-table predicate as the final comparison, so any mount, the
   run's native one or a foreign one, that would make the final check
   refuse stops it here instead, and a rerun after the normal unmount
   still has its one shot (zq3-r29, R29-5, lost `restoration-summary.json`
   that way). The sheet's `pneed p11-unmounted` in front of the restore
   line (pu4) stays the first line of defence: two independent
   protections.
- Failure: a busy unmount, surviving child or changed FSID stops cleanup;
  Rocky's normal start waits until the child is positively gone.

### Phase 12: normal restoration and final state (A1, A3)

1. f3: `tools/lab/vms.sh --approved-action start-rocky` (normal vm-bhyve
   12 GiB config, unchanged). GRUB boots the stock default **only because** the
   Phase 8 boot consumed `next_entry` and Phase 11 step 2 verified it empty.
   Without that verification (abort before the Phase 8 boot, or a guest that
   could not be inspected), use U3 instead of this step.
2. Rocky: verify running kernel equals the Phase 1 default, `saved_entry`
   unchanged, `next_entry` empty, SELinux enforcing, `authorized_keys` hash
   equals pre-run, memory as before, `/.autorelabel` absent (R7: a mark here
   means a boot ran without SELinux).
3. Remove the custom kernel (U2), unless Paul chose to keep it.
4. f3: delete the staging prefix after evidence is safe (or keep, if chosen).
5. Final inventory: Rocky running with a new PID, `freebsd` and `hfs-test0..2`
   stopped, no `/dev/vmm/hfs-*`, no extra tap, `/dev/fd` devfs, `fdescfs` and
   `fusefs` loaded (disclosed), no fuse mounts, pool headroom as before.

Expected final state: identical to the baseline except for the two loaded
kernel modules on f3, the new Rocky PID, the consumed one-shot boot record,
and retained evidence files (plus anything Paul chose to keep).

## Boot selection and recovery

Rocky's kernel choice lives in its own disk's grubenv. GRUB clears
`next_entry` while loading its configuration, before it boots anything, so a
one-shot entry is consumed by the first boot that reaches GRUB, whatever kernel
that boot then runs. The 2026-10-25 9p run used the same `grub2-reboot`
mechanism with the ELRepo kernel and Rocky returned to its stock default.

Entry points (G5, implemented in r34): `rocky_kernel.py cancel` (U1),
`remove` (U2), `check --expect test|stock|any` (U3 step 3, Phase 11 step 2,
Phase 12 step 2) and `reboot-to-stock` (U3 step 4). A journal intent without
a result blocks install, select, remove, reboot-to-stock and admission until
root inspects and records it with `reconcile`; `cancel`, `check` and `status`
still run. install, select and remove require exactly the pinned stock
release to be running (another installed kernel, such as ELRepo 7.0.3,
refuses); admission and reboot-to-stock require exactly the test kernel.

- **U1, cancel the one-shot (Rocky running):** `grub2-editenv - unset
  next_entry`; verify `next_entry` empty, `saved_entry` and `grubby
  --default-kernel` unchanged. Mandatory for any failure before Rocky is stopped
  once Phase 5 step 2 has run. `cancel` also runs with a torn journal; if even
  it cannot run, the manual fallback is exactly `grub2-editenv - unset
  next_entry` followed by `grub2-editenv - list` and `grubby --default-kernel`.
- **U2, remove the custom kernel (Rocky running its stock kernel):**
  `grubby --remove-kernel=/boot/vmlinuz-6.1.190-hfs-xz3`; remove the copied
  `/boot` files, the initramfs, the kdump initramfs
  `/boot/initramfs-6.1.190-hfs-xz3kdump.img` if kdump created it in a
  test-kernel boot, `/lib/modules/6.1.190-hfs-xz3` and
  `/etc/homelabfs/installed-admission-v1.json`; the SHA256 of every removed
  file is recorded. Verify `grubby --info=ALL` equals the pre-run listing.
  Never while running the test kernel itself; refused while `next_entry` is
  set (run U1 first) and, before deleting anything, if the module tree holds
  anything the plan or depmod did not create.
- **U3, recovery after Rocky stopped with `next_entry` still set** (aborts in
  Phases 5 step 3 to 8 before the controlled boot reached GRUB). There is no way
  to edit grubenv while Rocky is stopped without touching its disk from f3,
  which this plan does not do. Honest recovery path, approved as part of A3:
  1. Confirm no candidate bhyve child or `/dev/vmm/hfs-zq3-<run>` exists.
  2. `tools/lab/vms.sh --approved-action start-rocky`: the normal 12 GiB
     config. GRUB consumes `next_entry` and boots `6.1.190-hfs-xz3` **once**,
     now under the normal config (with the unused PoC 9p device and normal
     network; no HomelabFS controller exists, so the provider stays unenrolled;
     services that need modules the test kernel lacks may fail for this boot).
  3. Wait (bounded, 10 minutes) for pinned root SSH; record `uname -r`; verify
     `next_entry` empty and `saved_entry` unchanged.
  4. `systemctl reboot` (clean); verify Rocky comes back on the Phase 1 default
     kernel; then U2 and the Phase 12 checks. `reboot-to-stock` requires a
     passing `check --expect test` in the same boot and refuses once the
     admission manifest exists. That is its only marker: it cannot itself tell
     a U3 boot from the controlled Phase 8 boot (which ends with Phase 11's
     poweroff, never a reboot). A Phase 8 boot that failed before admission
     leaves no manifest, and a manifest written by mistake in a U3 boot makes
     it refuse wrongly. **The operator must know which boot they are in.**
  - Alternative U3-b (also needs Paul's yes, a human at the console): during
    step 2, open the Rocky VNC console (`127.0.0.1:5900` on f3) and choose the
    stock entry in the GRUB menu. `next_entry` is already cleared at that point,
    so Rocky boots stock directly, without the test-kernel boot.
  - If the test kernel does not come up in step 3 (hang or panic), a clean
    guest shutdown is impossible; getting out needs a forced power-off
    (`vm poweroff -f`), which this plan never does on its own. It stops and asks
    Paul for that specific action.

Not chosen: booting the controlled launch through `grub-bhyve` with an explicit
kernel would avoid touching Rocky's grubenv, but needs a package installed on
f3 and a different firmware/boot path than Rocky's UEFI setup. It can be
proposed if Paul prefers no grubenv change.

## Rocky downtime

Normal Rocky is unavailable from Phase 5 step 3 (the stop) to Phase 12. The
figures are estimates counted from that stop; no tool enforces them:

| Part | Expected |
|---|---|
| Clean stop | 1-2 min |
| Host setup, runtime start, bootstrap | 5 min (120 s bootstrap bound, then about 100 s for the `usable` gate with its b84 claim check) |
| Gate matrix T1-T11 | 25-35 min |
| Cleanup | 5-10 min |
| Normal start | 2 min |
| **Total** | **about 45-60 min; planning estimate up to 75 min** |
| U3 instead of a normal start (abort before the controlled boot) | about 10 more minutes (one test-kernel boot plus a clean reboot) |

Exception: after an uncertain failure, normal Rocky stays stopped until the
candidate bhyve child and its vmm context are positively gone. That has no
fixed bound; it ends when root reconciles it. A hung test kernel during U3
also stops until Paul decides on a forced power-off.

## Risks

- R1 Memory: the 13.75 GiB bar (enforced guard ceilings plus 3 GiB reserve)
  leaves about 0.7 GB over the zq3-r1 fresh-boot measurement: free +
  inactive 15.31 GB plus about 166 MB of ARC above `arcstats.c_min` (about
  527 MB; `vfs.zfs.arc_min` 0 means the default floor, not none). Phase 6
  measures it and refuses otherwise.
- R2 The custom kernel fails to boot (initramfs/LVM). The one-shot entry was
  consumed when GRUB ran, so the next normal start boots stock. But a hung or
  panicked guest cannot be shut down from inside; ending that child (in Phase 8
  or in U3) needs a forced power-off, which requires Paul's separate explicit
  approval at that time. The runtime bootstrap times out and preserves
  resources meanwhile.
- R2b Abort after the Phase 5 stop but before the controlled boot reaches GRUB:
  `next_entry` is unconsumed and a plain normal start would boot the test
  kernel. Recovery is U3 (one test-kernel boot, then a clean reboot), or U3-b.
- R3 Disk image shared: the direct launch uses Rocky's real disk. vm-bhyve must
  not start `rocky` while the child runs (a concurrent start would corrupt it).
  `vms.sh start-rocky` and `start-lab` refuse, before any `vm start`, while any
  `/dev/vmm/hfs-zq3-*` context or process title token `hfs-zq3-*` exists, and
  never kill anything (b44; offline test `tools/lab/test_vms_sh.py`). A manual
  `vm start rocky` stays unguarded. AUTO=yes only acts on an f3 boot, which also
  ends the child.
- R4 A RESTART FENCE ends the runtime while the bhyve child keeps running;
  Phase 11 shuts the guest down from inside.
- R5 Retained `fdescfs`/`fusefs` modules change f3's kernel state until reboot.
- R6 If the host path of the old PoC line is gone on f3, vm-bhyve cannot start
  Rocky normally in Phase 12. Phase 1 must confirm it exists, or the run waits
  for a separately approved config decision. This plan does not edit
  `rocky.conf`.
- R7 Guest SELinux. Rocky marks `/.autorelabel` on every boot that runs
  without SELinux (`selinux-autorelabel-mark.service`), and the next boot with
  SELinux then relabels the whole root filesystem and reboots. The pre-c64
  kernels (through `e01fab21`) booted without SELinux, so each earlier test
  boot left that mark and forced a relabel plus an extra reboot on the next
  stock start. With the c64 recipe the test kernel initialises SELinux and
  should leave no mark. If a mark is present before the run, the Phase 8 test
  boot itself would relabel and reboot, consuming the one-shot boot: Phase 1
  stops and the relabel needs its own approved stock reboot first. In the
  booted test kernel, `/sys/kernel/security/lsm` must list `selinux` and
  `/sys/fs/selinux/enforce` must read `1`; otherwise the gate cases refuse
  and the run stops with the guest preserved. The 9p mounts carry no
  `security.selinux` xattr support (`CONFIG_9P_FS_SECURITY` off); they get
  their label from the policy's `genfscon 9p` rule, checked only against the
  workstation's Fedora targeted policy, not Rocky's (see T7).

## Implementation gaps

These do not exist yet; the run is not executable until each is implemented,
reviewed and pinned, and this plan is re-filled:

- G1 Bootstrap orchestrator for Phase 8, inside 120 s: the root SSH round
  trip running `rocky_kernel.py admission` (manifest SHA256, boot ID, provider
  nonce), filling the enrollment request, sign, provision, enrollment
  transfer, the runtime's observation, bind, two mounts, then the post-READY
  `usable` gate (k64). **Implemented (x34),
  locally tested only**: `tools/lab/retained9p/bootstrap.py` with its remote
  half `bootstrap_remote.py` ([README](../../tools/lab/retained9p/README.md#phase-8-bootstrap-orchestrator-zq3-g1));
  tests `test_bootstrap.py` (against real signer output) and
  `test_bootstrap_remote.py`. Still needed at run time: the filled bootstrap
  plan and its SHA256 (it pins `bootstrap_remote.py` and the bundle's
  template and runtime config, whose `BootstrapSeconds` must equal the plan's),
  the handoff directory created in Phase 7, a doas rule for `python3.12 -I -B
  -c` on f3 (effectively unrestricted root for `paul`: only for the run window,
  or accepted explicitly), the operator ready to sign twice inside the 120 s
  (A7), and review/pinning of the two scripts.
- G2 Generator for the `controlled-runtime/1` config, enrollment/bind request
  templates (completed in Phase 8 step 0 with `BootID`, `ProviderNonce` and
  `Observer.ManifestHash`) and per-session keys. **Implemented in s34**
  (`cmd/hfs-runtime-prep`, [README](../../internal/runtimeprep/README.md));
  needs review and a pinned build. It validates the config through the actual
  runtime validator, never reads the operator key, and fills the requests with
  `enroll-request`/`bind-request`. `check-argv` binds the config to the G4
  record (order in Phase 0). The admission package caps the runtime's pools
  at 4 GiB, so `Budget.HostBytes` cannot carry the proposal's 6 GiB envelope
  (see Limits).
- G3 Source-matching volume/node initialisation helper. **Implemented in s34**
  as a separate pinned helper, so the xz3 candidate needs no rebuild:
  `tools/lab/build-init-helper.sh` (reproducible FreeBSD build of the actual
  `cmd/homelabfs` from `e0cca0c`) plus `tools/lab/runtime-volume-init.py`;
  needs review, and the Phase 0 rebuild must reproduce the recorded hash.
- G4 Pinned direct bhyve argv reconstructed from the current launch facts, plus
  the tap/nmdm/UEFI-vars setup and post-exit cleanup script. **Prepared** in
  [`tools/lab/directlaunch`](../../tools/lab/directlaunch/README.md) (task t34,
  local simulated tests only). The first Phase 1 `facts` run (2026-11-08)
  refused the package firmware symlink; task h44 pins exactly that link (text,
  target confined to `/usr/local/share`, target hash; every other symlink
  still refuses, setup re-checks). Still needed: fresh `host.py facts` from f3
  for the current Rocky launch block and vars hash, a chosen tap unit, the G2
  session UUIDs, then `argv.py generate` and review of the record.
- G5 **Implemented (r34), locally tested only:** Rocky kernel
  install/one-shot/removal script and the `installed-admission-v1.json`
  generator, `tools/lab/retained9p/rocky_kernel.py` (`plan`, `install`,
  `select`, `cancel`, `remove`, `check`, `reboot-to-stock`, `admission`).
  Still to pin at run time: the script's SHA256, the filled plan and the
  Rocky tool paths it assumes (Phase 1 records them).
- G6 **Implemented (q34)**: [`tools/lab/retained9p/observer_key.py`](../../tools/lab/retained9p/observer_key.py)
  `stage`/`enrol`/`status`/`remove`, run on Rocky as root (Phases 3, 4, 11);
  local tests in `test_observer_key.py`. Still needs, at run time, the Phase 1
  interpreter and `authorized_keys` hashes and Paul's A6 approval.
- G7 **Implemented (u34)**: [`tools/lab/retained9p/correlate.py`](../../tools/lab/retained9p/correlate.py)
  `case` builds `homelabfs-retained9p-host-correlation/1` from two OBSERVE
  replies per case (runtime/cut/epoch, plan boot/provider/sessions,
  journal/ledger/transport identities, advanced applied position, chain to
  the previous release); local tests feed its records to the real `release`
  (`test_correlate.py`). The filled plan pins its SHA256.
- G8 **Implemented (q34)**: `controller.py` accepts only the IQ primaries
  f3 `10.20.0.133` and Rocky `10.20.0.123` (the retained `192.168.1.x` aliases
  refuse with an explicit reason) and checks pin file content against the
  reviewed Ed25519 fingerprints; pins in [`f3-host-known_hosts`](f3-host-known_hosts)
  and [`rocky-known_hosts`](rocky-known_hosts); local tests in
  `test_controller_targets.py`.
- G9 **Implemented (w34)**: [`tools/lab/retained9p/pod_fixture.py`](../../tools/lab/retained9p/pod_fixture.py)
  `manifest`/`build`/`run` with the container side in
  [`pod_workload.py`](../../tools/lab/retained9p/pod_workload.py) (pinned by the
  driver; stage both side by side); local tests in `test_pod_fixture.py`. At run time it still needs,
  from Phase 1: the SHA256 of `pod_fixture.py` (the operator checks it before
  each invocation) and of `/usr/bin/podman`, `/usr/bin/crun`, `/usr/bin/conmon`,
  `/usr/share/containers/seccomp.json`; the podman and crun NEVRAs (`rpm -qf`,
  filled into the request's `runtime_nevra`, see
  [the pod request fields](#pod-request-runtime-pins-e94)); conmon's NEVRA; a readable
  `/var/log/audit/audit.log`; and the read-only `pod_fixture.py manifest` digest
  for Paul's review. `build` must later reproduce that exact digest (Phase 3 or
  before T7). The request also needs `m0`'s Phase 8 mount ID. Plus Paul's A8
  approval.
- G10 **Implemented (u34)**: `guest.py` lifecycle steps `lost-reply-call`,
  `lost-reply-reread`, `quiesce`, dispatched by `controller.py lifecycle`;
  `correlate.py lost-reply` and `command` (ARM/RESTART argv, RESTART only after
  an observed quiesce); local tests in `test_lifecycle_steps.py`,
  `test_correlate.py`. The guest-kernel limit on T9 above stays unless the
  d44 MKDIR filter is used, which needs a rebuilt runtime candidate.
- G11 **Implemented (u34)**: `guest.py` step `after-loss`, read-only
  [`host_snapshot.py`](../../tools/lab/retained9p/host_snapshot.py) on f3
  (pinned python3.12, root) and `correlate.py k04`, probing m1 (T9 blocks m0)
  and flagging a probe the guest refused locally as vacuous (w25: only a
  guest block capture without an m1 block line makes it valid; no capture
  leaves it unproven). Since task 035 K04 can also rest on m1's own
  after-loss exchange (`k04_basis` `host-exchange`: one m1 `(-112),
  exporter ERROR 5` block line, see the T11 row), the basis a FENCED T10
  is expected to give. It is weaker: it observes a refused VIEW_WAIT
  (the host side answered UNAVAILABLE after the loss) plus an unchanged
  raw directory, not a refused guest write reaching the host, and is
  recorded as "K04 (host-exchange, weaker)". Needs the
  runtime's FUSE mount point path from the G2 config at fill time.
- G12 *Prepared (v34)*: rebuilt, reproducible `controlledruntime.test`
  `0d59d871…` and `fdescfs-namespace` `5fc9aff8…` from `e3440e6`, r32
  rebuild (the recipe ends with exit 0 since 3u4; earlier `f4def3d3…`/`ac0c3bbb…` from `bf7cfd2`, r31 rebuild, `e0516ce1…`/`a8deca4e…` from `31e7803`, r30 rebuild, `7489e8f2…`/`6be45a09…` from `3564a52`, r29 rebuild, whose last record step exited 1 on the gone `sysroot.tar.gz`, `899753f8…`/`3b77c39c…` from `64a9e58`, r28 rebuild, `0ca744a0…`/`972428f0…` from `0795549`, r27 rebuild, `b0d563df…`/`e47d07f2…` from `9994339`, r26 rebuild, `29e9e160…`/`2202e6b5…` from `e9ae706`, r25 rebuild, `d58fedc4…`/`6d54858c…` from `21d8478`, r23 rebuild, reused by r24, `0129385e…`/`2157b861…` from `3081d31`, second r21
  rebuild, reused by r22, `88073c2c…`/`c14cc4d2…` from `91b9ee1`, first r21 rebuild, `1b7e68d8…`/`edae7dc3…` from `d71ae02`, r20,
  `408cdafd…`/`d2ca3ab6…` from `e160370`, r19,
  `42def98f…`/`f84bf4cf…` from `633509e`, r18,
  `1f042fd6…`/`6d78b1de…` from `3430758`, r17,
  `9d9f0f01…`/`d6f2e4d0…` from `2f34b60`, r15, reused by
  r16, `8194ebe0…`/`8c43fd06…` from `b7d107b`, xc4, reused by
  xd4, `dafcc121…`/`c05b2e24…` from `1b0a306`, 5a4,
  `8abf53bc…`/`62d0d3fa…` from `dfdcdd9`, b94,
  `72fffd3a…`/`5c709a35…` from `cc6beed`, r84,
  `30ba40be…`/`50d823be…` from `e92eaa1`, l84,
  `f71f0bb8…`/`3d992cdf…` from `b869710`, y64,
  `56e87332…`/`45f2d59a…` from `060dea0`, c64+d64,
  `97fb5c07…`/`cc92bcde…` from `a20aca1`, z54, reused by 964,
  and `9e046c20…`/`a773f3ef…` from `defd974`, f44; recipe
  cross-checked by reproducing the candidate daemon), reviewed window pins and
  the run-time plan filler. Open until run time: the read-only host facts
  (python3.12 and base command hashes, `ldd` closure, controller `facts`)
  that the filler needs to emit the exact plan hash.
- G13 *Prepared (v34)*: `tools/lab/runtime-guard.py`, outer RSS/time/disk/
  memory/VM-context guard for the runtime and its bhyve child; tested
  offline only, never run on FreeBSD.
- G14 PTE/TLB/GUP exclusion fixtures (no admitted pin primitive): unrun.
- G15 This run is root-orchestrated with intent records, not the full
  plan-bound, crash-resumable runner from `docs/Test-automation.md`.

## Decisions needed from Paul

See the [summary](zq3-plan-summary.md#the-decisions-you-need-to-make) for the
plain-language yes/no list (A1-A8 above, plus: keep or remove the custom kernel
afterwards, and confirm the w24 guest-window interpretation).
