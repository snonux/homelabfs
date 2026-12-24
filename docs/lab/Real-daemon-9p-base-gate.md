# Real single-node retained-9p base gate

> **History since 2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md).
> 9p, the custom kernel and zq3 are frozen. Start no new work from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.


Before any controlled native startup, admit the actual
[`fdescfs`/`nodup` descriptor execution prerequisite](Descriptor-execution-window.md)
and native process observer. Missing support refuses before service creation,
exporter pinning, child launch or native mount. The W24 temporary host setup plan
and bounded child qualification do not complete this base gate or authorize a
SYSTEM mount/module change. Requalify the final daemon bytes and actual platform
profile after pending runtime changes.

Preparation at source `59acf153f8148001d41167a058e7050b9cecddfd`, task `zq3`.
This assessment records source facts and a proposed operational scope. It is
not lab execution, installation authority or a compatibility pass. The task
retains all original credential, namespace/pod, permission/special-bit, sync,
cache, recovery, fencing and K04 requirements. The selected lock limitation and
explicit unsupported replacement-native/guest-RESUME paths are the established
exceptions; other missing behavior is not waived.

The base gate uses one actual initialized disposable service/journal/state cut,
one real FreeBSD FUSE owner and patched exporter, and two independent negotiated
guest mount/cache domains sharing the same volume. NORMAL_PUBLIC remains
refused and Publication remains null. It cannot prove later all-origin
replication, remote-origin durable plus owner-RAM protection or distributed
cache coherence. Any admitted node's eligibility to originate writes is unchanged.

## Existing actual components and operational gaps

**Actual candidate daemon cannot admit a native exporter.** The xz3 daemon was
built with `CGO_ENABLED=0`. The selected
[`process_freebsd_nocgo.go`](../../internal/controlledruntime/process_freebsd_nocgo.go)
explicitly returns `fsapi.Unsupported` from `observeProcess`. In that candidate's `Supervisor.launch` (source `13fbad9`), the child
starts before this observation; failure retains the child and closes management
channels. Thus compilation/reproducibility of that pure-Go artifact proves no
native runtime readiness, and installing it cannot complete bootstrap. Prepare
and admit a separately versioned actual FreeBSD cgo daemon with the selected
libc/sysctl ABI (or a real, separately validated pure-Go observer), preserving
the old candidate and its narrower offline evidence unchanged. Do not execute
a known-impossible VM bootstrap to rediscover this source-proven prerequisite.

Root quarantined the old candidate in commit
`ad2a8527eca50abeaefe4ec9a1cc03425d23ccd6` and reopened xz3. Task r24 owns
actual native process qualification and unsupported prelaunch refusal; s24 owns
bounded exporter diagnostics. Separate follow-up prerequisites retain the private
C9/evidence control (u24) and actual response-exposure lost-reply (v24) requirements.
Task r24 is now complete: source `c520332` refuses unsupported observation before
launch effects, and its actual CGO daemon passed native read-only qualification.
See [observer evidence](results/20261105-r24-observer/README.md). This qualifies
those observer bytes only. On 2026-11-08 the rebuilt xz3 daemon `53598737…`
(now superseded) and then the f44 daemon `174949c1…` each passed the same
exact-byte native observer check (see the xz3 evidence below). The z54
daemon `39c92d01…` (2026-11-09) passed it in zq3-r5 (Phase 4 step 1a), and the
964 kernel rebuild reused those bytes. The d64 daemon `9b7eed8d…` (c64+d64
rebuild) was never checked. The y64 daemon `34fb05b2…` passed it in zq3-r8
(Phase 4 step 1a), the l84 daemon `868dc045…` passed it in zq3-r9, the
r84 daemon `34a5360b…` in zq3-r10, the b94 daemon `bf86d805…` in
zq3-r11, the 5a4 daemon `e0981a0a…` in zq3-r12 and the xc4 daemon
`c959b708…` (xc4 rebuild for zq3-r13, 2026-11-18, reused byte for byte by
the xd4 rebuild for zq3-r14) in zq3-r13
([record](results/20261119-zq3-r13/README.md)) and again in zq3-r14
([record](results/20261119-zq3-r14/README.md)). The r15 daemon `8668e5f0…` (zq3-r15 candidate `ac8020aa…`, reused
byte for byte by the r16 candidate `a1af0bd7…`) passed it in zq3-r15 ([record](results/20261119-zq3-r15/README.md))
and again in zq3-r16 ([record](results/20261120-zq3-r16/README.md)). The r17 daemon
`85900893…` (zq3-r17 candidate `f614d52a…`) passed it in zq3-r17
([record](results/20261120-zq3-r17/README.md)). The r18 daemon
`086d7cde…` (zq3-r18 candidate `b2a4f69e…`) passed it in zq3-r18
([record](results/20261121-zq3-r18/README.md)). The r19 daemon
`bb4ad73c…` (zq3-r19 candidate `09acd09d…`) passed it in zq3-r19
([record](results/20261121-zq3-r19/README.md)). The r20 daemon
`c04c519f…` (zq3-r20 candidate `b37bcb06…`) passed it in zq3-r20
([record](results/20261122-zq3-r20/README.md)). The first r21 daemon
`013515a8…` (candidate `1428d4db…`) never ran. The daemon `c7b89648…`
(built with go1.27.4 on Fedora 45 for the second r21 rebuild, candidate
`f21450ec…`, and reused byte for byte by the r22 rebuild, candidate
`2c85b230…`) passed it in zq3-r21
([record](results/20261126-zq3-r21/README.md)). The daemon
`43238fe9…` (km4, rebuilt for the r23 rebuild, candidate `21c49a55…`, and
reused byte for byte by the r24 rebuild, candidate `c9500232…`) passed it in
zq3-r23 ([record](results/20261127-zq3-r23/README.md)) and zq3-r24
([record](results/20261127-zq3-r24/README.md)). The daemon `43414d7f…`
(gn4, rebuilt for the r25 rebuild, candidate `a3eac923…`) passed it in
zq3-r25 ([record](results/20261127-zq3-r25/README.md)). The daemon
`024528a4…` (hp4, rebuilt for the r26 rebuild, candidate `80cd01bb…`)
passed it in zq3-r26 ([record](results/20261128-zq3-r26/README.md)). The
daemon `3e7dc2a2…` (zp4, rebuilt for the r27 rebuild, candidate
`63b9060b…`) passed it in zq3-r27
([record](results/20261128-zq3-r27/README.md)). The daemon
`6d8719af…` (1q4/7q4, rebuilt for the r28 rebuild, candidate
`86bc0cb7…`) passed it in zq3-r28 (pid 42362,
[record](results/20261130-zq3-r28/README.md)). The daemon
`1ff46ea3…` (jt4/kt4, rebuilt for the r29 rebuild, candidate
`f4669d5f…`) passed it in zq3-r29
([record](results/20261206-zq3-r29/README.md)). The current daemon
`26d1f3a7…` (ou4 and others, rebuilt for the r30 rebuild, candidate
`3b349df5…`, and with the same bytes for the r31 rebuild, candidate
`b30c2d27…`) passed it in zq3-r30 (pid 9676,
[record](results/20261211-zq3-r30/README.md)) and again in zq3-r31. The
daemon `b7b884b6…` (qx4, by4, cy4, tx4; rebuilt for the r32 rebuild,
candidate `349e7ec8…`) passed it in zq3-r33 and zq3-r34
([record](results/20261214-zq3-r34/README.md)). The daemon `dd18f811…`
(225, 825; rebuilt for the r35 rebuild, candidate `9d4d5af8…`) passed it
in zq3-r35 to zq3-r37. The daemon `8c936d1e…` (e25 and the off-by-default
R10/R11 wiring; rebuilt for the r38 rebuild, candidate `8a8770b9…`) passed
it in zq3-r38. The daemon `597d6ad7…` (w35, x35 and the off-by-default R11
serve path; rebuilt for the r39 rebuild, candidate `9cd7f951…`) passed
it in zq3-r39 and zq3-r40. The daemon `6a367461…` (c45, g45 and 6z4's
off-by-default R20 wiring; rebuilt for the d45 rebuild, candidate
`88f79061…`) has not been checked on f3 yet; every run repeats the check. f3-host descriptor execution still awaits the
approved zq3 fdescfs window. The old candidate remains unchanged.
The local preparation controller refuses the quarantined exact manifest before
any SSH. All old build proofs remain preserved, and no different digest alone
establishes native eligibility. This preparation changes no runtime APIs.

[`runRuntimeWithOS`](../../internal/controlledruntime/driver.go) composes the real
service, supervisor, native shell, Facts, original providers/router/controller,
Producer and durable C8 endpoint. Its initial proposal records actual native
identities and current journal/state cut. Complete externally signed provisioning,
all pending-device claims and all protected funded HELLOs precede READY.
The live observer independently measures the installed/booted kernel, complete
loaded module set, provider nonce and every original domain. No plan assertion
or a syscall-only probe may replace these checks.

The current command's runtime interface is foreground `--config` plus staged
EnrollmentFile. After READY it waits for owner channel loss or cancellation
and serves the private [lifecycle endpoint](../../internal/controlledruntime/lifecycle.md)
(task u24): a peer-UID checked AF_UNIX socket in the owner root whose RESTART
invokes the real
[`SuspendEndpoint`, `Restart.Reopen`, `Restart.Activate`](../../internal/controlledruntime/restart.go)
sequence on the actual in-process owners, and whose OBSERVE refreshes every
Admission and captures actual journal/source, provider/controller/C8 ledger and
cut identities. Neither operation accepts decoded state files or caller facts.
This is local component evidence only; native FreeBSD execution remains zq3.
Guest-wire RESUME and replacement FUSE/exporter remain blocked. The harness must
record and safely test those refusals without claiming daemon restart continuity.

`Supervisor.launch` now wires separate bounded stdout/stderr drains into exclusive
owned files outside actual runtime volume roots. Each retains at most256KiB,
then continues consuming output while recording overflow/incomplete evidence;
a fixed4KiB status cell distinguishes process exit from actual pipe EOF.
Supervisor.Close checkpoints without joining, closing active drains or killing
a VM. Actual FreeBSD output uses bounded socketpairs with inherited
SO_NOSIGPIPE, so daemon exit/crash does not newly signal the surviving child;
EPIPE and incomplete capture remain visible. Linux pipe fixtures cannot prove
that native property. See [diagnostic ownership and limits](../../internal/controlledruntime/runtime.md#bounded-exporter-diagnostics).
This source change needs focused review and a rebuilt exact-byte
artifact; it supplies no actual native/bootstrap acceptance. The separate
actual FreeBSD full-launch fixture failed at `/dev/fd/4` execution on the host
without fdescfs. Task w24 preserves FD-exec capability/preflight, reviewed host
setup/restoration and native launch qualification as an xz3/zq3 prerequisite.
On 2026-11-08 that full launch passed in disposable guest hfs-test0 with
fdescfs `nodup` ([evidence](results/20261108-native-fd-qualification/)); the
f3 host window and a host rerun belong to the zq3 window once Paul approves it.
The distinct diagnostic socket component fixture uses test-only private pinned
pathname exec and cannot pass that full-launch requirement. Required evidence
overflow remains incomplete, and no generic journal/data file-size limit applies.

Minimum proposed additional runtime adapter, requiring its own focused review.
Items 1-3 are implemented by u24's [lifecycle endpoint](../../internal/controlledruntime/lifecycle.md)
and item 4 by v24's [lost-reply fixture](../../internal/controlledruntime/lifecycle.md#lost-reply-fixture-v24)
(component tests only; native acceptance unrun, zq3):

1. One private, bounded, peer-credential checked local control endpoint in the
   explicit disposable runtime only, owned by that actual process. No guest or
   network listener and no caller-supplied Facts, native handles or source claims.
2. A single-use bounded C9 operation calls the existing real Suspend/Reopen/Activate
   sequence using the retained actual Supervisor/Producer/Transport. It replaces
   assembly owners only after protected activation; on error retain and close
   nonnil partial owners, preserve evidence and leave forwarding fenced.
3. A bounded observation operation refreshes actual complete Admission and
   captures actual current service journal/source, provider/controller/C8 state
   and mutation/barrier identifiers. It emits no acceptance flag. The independent
   external invocation/reply oracle correlates these real records.
4. Any lost-reply/error fixture controls the actual native response exposure or
   journal error path, is pre-funded, exact one-shot and disposable-only. It must
   preserve the original accepted effect and uncertain result; fabricated success,
   permissive Facts or model I/O cannot stand in for an actual lost reply.

The [guest admission ABI](../spec/Retained-9p-guest-admission.md) exposes immutable
`admission_v1`, one-time `provision_v1` and `bind_v1`. It does not expose a pause
recall or acquire-GUP-pin command. Actual mmap aliases can be created with real
Linux processes; busy/GUP/PTE/TLB fixtures need an actual admitted external pin
primitive or a separately reviewed narrow diagnostic adapter. A missing such
fixture remains unrun. Timestamps, TTL zero, a successful fsync and an absent
process listing cannot prove physical exclusion.

The provider requires real `init_user_ns` and its exact numeric map. New user
namespaces refuse; ordinary pod mount/PID/network namespaces may retain the
initial user namespace and must be exercised. An actual foreign-userns refusal
is useful boundary evidence but cannot by itself satisfy mandatory namespace
compatibility. Pinned isolated runtime/image, explicit numeric pod securityContext,
groups, bind sharing, policy and SELinux enforcing/audit observations remain needed.

`RuntimeConfig.VolumeConfig` requires an initialized volume. The xz3 package
contains the runtime but no `homelabfs node-init/volume-init` executable. Build
and pin a source-matching small initialization helper, or package the existing
actual `cmd/homelabfs` initialization command as a separate helper. Never fabricate
genesis, APPLIED or journal/state-cut files. s34 chose the second option: a
reproducible pinned `cmd/homelabfs` build from the candidate source driven by
`tools/lab/runtime-volume-init.py`
([runtimeprep](../../internal/runtimeprep/README.md)), with no runtime rebuild. The external staged signer is
implemented separately in [`tools/lab/retained9p`](../../tools/lab/retained9p/README.md);
it changes neither immutable candidate bytes nor runtime authority.

The current [`GuestObserver.runProbe`](../../internal/controlledruntime/guest_observer.go)
executes SSH **from the FreeBSD runtime host**, requires an actual private
Identity file, stages its bytes privately and strips the child environment.
The workstation ProxyCommand and agent cannot supply this authentication. The
critical security plan must provide a newly generated run-only observer SSH key
and scoped public authorization on Rocky, or a reviewed alternative transport.
Never copy Paul's private SSH keys. If restricting the temporary public key to
a forced read-only observer command, pin that exact wrapper/probe behavior and
keep it compatible with both full and phase observations. Enroll/remove only
the run-owned authorization entry and preserve unrelated authorized keys. This
SSH credential is distinct from operator/host/guest Ed25519 receipt signers.

## Exact installation plan inputs

The current xz3 candidate is the d45 rebuild for the d45 recall timing
diagnostic (built 2026-12-17, task j45), retained at
`/home/paul/tmp/claude/hfs-xz3-20261217-d45/package`, manifest SHA256
`88f79061489ab26150d1bc2c96dbd6457d11b974a66407046a49884efa900a0d`,
assembled from source checkout and repository baseline `80288f37` (no
`inputs/repository-changes.patch`); see its
[evidence](../../tools/integration/artifacts/evidence/xz3-20261217-d45/README.md).
All three parts are new: the guest kernel (`eb36cc33…`, f45's recall
timing records and `recall_timing_v1`), the exporter (`05d73364…`, f45's
`forwarder/timing`) and the daemon (`6a367461…`, c45, g45 and 6z4's
off-by-default R20 wiring). The previous candidate, the r39 rebuild for
the next zq3 run (built 2026-12-16, task y35, now superseded), is retained at
`/home/paul/tmp/claude/hfs-xz3-20261216-r39/package`, manifest SHA256
`9cd7f9511f3c48b450f07751624fc377ffbff3ccb6c2334b3471a9ed4f55b716`,
assembled from source checkout and repository baseline `1a9c605b` (no
`inputs/repository-changes.patch`); see its
[evidence](../../tools/integration/artifacts/evidence/xz3-20261216-r39/README.md).
Only its CGO daemon has new bytes (`597d6ad7…`: w35's recall fence of a
silent observer, x35's lease summary, 435's off-by-default R11 serve
path); the guest kernel and the br4 exporter are the r38 rebuild's,
reused byte for byte. The previous r38 rebuild (`8a8770b9…`, baseline
`43fbbcf5`, superseded, ran in zq3-r38) rebuilt the guest kernel (build
ID `04b09fb2…`, a25's pod config and z25's `eagain-exit` line) and the
CGO daemon (`8c936d1e…`) and reused the br4 exporter. The r35
rebuild (`9d4d5af8…`, baseline `5ecabfd8`, superseded, ran in zq3-r35 to
zq3-r37) rebuilt only the CGO daemon (`dd18f811…`, go1.27.4: 225's Reserve
hold evidence in OBSERVE and 825's 5 s × 2 probe keepalive); the guest
kernel and the br4 exporter are the r31 rebuild's, reused byte for byte,
as in the previous r32 rebuild (`349e7ec8…`, baseline `e3440e6`, ran in
zq3-r33 and zq3-r34, now superseded;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261212-r32/README.md)),
whose only new bytes were the daemon `b7b884b6…` (go1.27.4: qx4's
mergeExited, by4's guest probe diagnostics, cy4's one probe retry, tx4's
live families). The r31 rebuild (`b30c2d27…`,
baseline `bf7cfd2`, ran in zq3-r31, now superseded;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261211-r31/README.md))
had new bytes only in the guest kernel: it was rebuilt from 1y4's
`kernel.config` (`NO_HZ_IDLE`, `HIGH_RES_TIMERS`; zq3-r30 R30-3) with rx4
and zx4 (patches 0003, 0004, 0005; `bzImage` `c95c5de8…`, `vmlinux`
`5d5eca9c…`, GNU build ID `feefd6ba…`, `System.map` `0a848d37…`,
`Module.symvers` `32929a84…`, `config` `1a4d2db1…`; the five modules have
new bytes; two builds at the same O path were identical). The CGO daemon
rebuilt from `bf7cfd2` is byte-identical to the r30 rebuild's
(`26d1f3a7…`), and the br4 exporter `4be8a0b9…` is reused byte for byte.
The previous r30 rebuild (`3b349df5…`, baseline `31e7803`, ran in
zq3-r30, now superseded; [evidence](../../tools/integration/artifacts/evidence/xz3-20261211-r30/README.md))
rebuilt the guest kernel for dt4, bu4, bt4, ct4 and sv4 (patches
0003, 0004, 0005; `bzImage` `92901308…`, `vmlinux` `e7cb95ed…`, GNU build
ID `d121fed2…`, `System.map` `c7b3ce62…`, `Module.symvers` `0d3da615…`;
`config` `692ed3fa…` and the five modules are byte-identical to
`f4669d5f…`; two builds at the same O path were identical), and the CGO
daemon as `26d1f3a7…` for ou4, rt4, mv4, sv4, uv4, tv4 and px4 S2
(go1.27.4) with the window artifacts. The br4 exporter `4be8a0b9…` is
reused byte for byte. The previous r29 rebuild (`f4669d5f…`, baseline
`3564a52`, ran in zq3-r29, now superseded;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261205-r29/README.md))
rebuilt all three parts: the guest kernel for 8r4, kt4/et4 and at4
(patches 0002, 0003, 0005; `bzImage` `c3148d83…`, `vmlinux` `4ffe2453…`,
GNU build ID `162a8334…`, `System.map` `4a12b997…`, `Module.symvers`
`3e0cd91f…`; `config` `692ed3fa…` and the five modules are byte-identical
to `86bc0cb7…`; two builds at the same O path were identical), the CGO
daemon `1ff46ea3…` for jt4, kt4 and the module path move (go1.27.4) with
the window artifacts, and the exporter `4be8a0b9…` on f3 for br4 (an
inner endpoint refusal is answered `UNAVAILABLE`). The previous r28
rebuild (`86bc0cb7…`, baseline `64a9e58`, ran in zq3-r28, now superseded;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261128-r28/README.md)):
3q4 and 5q4 (zq3-r27 R27-2) changed guest patch 0004 (an advance refused
after a reinstall, or while the view left LIVE, is requested again), so
the kernel was rebuilt: `bzImage` `cc8ad991…`, `vmlinux` `ef427aba…`, GNU
build ID `1817bbb3…`, `System.map` `dd24f024…`; `config` `692ed3fa…`,
`Module.symvers` `b68cf94a…` and the five modules are byte-identical to
`63b9060b…`, and two builds at the same O path were identical. 1q4 and 7q4
changed the daemon, rebuilt as the CGO daemon `6d8719af…` (go1.27.4; every READDIR page
refusal is a definite IO refusal, checked before any grant, that ends the
claim TERMINAL/IO) with the window artifacts. The exporter `8cadae40…` is
reused byte for byte from the r27 rebuild (`63b9060b…`, source and
repository baseline `0795549`;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261128-r27/README.md)),
which zq3-r27 ran and which is now refused as superseded. In it zp4
(zq3-r26 R26-1) changed the daemon, rebuilt as the CGO daemon
`3e7dc2a2…` (go1.27.4; a READDIR result carries the listed directory's
attributes, and `guestbridge` refuses a page without them) with the window
artifacts. The guest patches did not change, but yp4 changed `kernel.py`,
whose digest the kernel package records, so the kernel was rebuilt with
the current recipe; two builds at the same O path reproduced the r26 image
byte for byte: `bzImage` `8515701f…`, `vmlinux` `cefad6e3…`, GNU build ID
`899cc101…`, `System.map` `d1ec01e8…`, `config` `692ed3fa…`,
`Module.symvers` `b68cf94a…` and the five modules. Its exporter
`8cadae40…` was reused byte for byte from the r26 rebuild (`80cd01bb…`,
source and repository baseline `9994339`;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261127-r26/README.md)),
which zq3-r26 ran and which is also refused as superseded. In it hp4
(zq3-r25 R25-1) changed the daemon and only comments in the guest patches
0003/0004, so both were rebuilt: the CGO daemon `024528a4…` (go1.27.4;
`checkRetire` refuses only a range holding the GRANTED acquisition of a
still active lease) with the window artifacts, and the kernel for the new
source pin: `bzImage` `8515701f…`, `vmlinux` `cefad6e3…`, GNU build ID
`899cc101…` (it differs from the r25 build only in one `__bug_table` line
number and the build ID note); `System.map` `d1ec01e8…`, `config`
`692ed3fa…`, `Module.symvers` `b68cf94a…` and the five modules are
byte-identical to `a3eac923…`. Its exporter was reused byte for byte from
the r25 rebuild (`a3eac923…`, source and repository baseline `e9ae706`;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261127-r25/README.md)),
which zq3-r25 ran and which is also refused as superseded. In it gn4
(zq3-r24 R24-1) changed the guest kernel and the daemon, so both were
rebuilt: the kernel (patches 0003/0004: a lease's control release ticket is
charged before the VIEW_ACQUIRE, and a charge's retire round also retires
the caller's view tickets): `bzImage` `ee650e63…`, `vmlinux` `c416af7e…`,
GNU build ID `8c70915f…`, `System.map` `d1ec01e8…`; `config` `692ed3fa…`,
`Module.symvers` `b68cf94a…` and the five modules are byte-identical to
`c9500232…`; and the CGO daemon `43414d7f…` (go1.27.4; `checkRetire`
refused for an active lease only with the retiring family's credentials)
with the window artifacts. Its exporter was reused byte for byte from the
r24 rebuild (`c9500232…`, source `f6119d5`, repository baseline `21d8478`;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261127-r24/README.md)),
which zq3-r24 ran and which is also refused as superseded. In it
only the guest kernel was rebuilt, for 9n4 (a charge whose retire round
waited out a concurrent round that freed requests earns the one retry, and
the retire line names the lane and its usage; zq3-r23 R23-1): `bzImage`
`0a384db7…`, `vmlinux` `595941c6…`, GNU build ID `8ce8bd6e…`, `System.map`
`5a455b45…`; `config` `692ed3fa…`, `Module.symvers` `b68cf94a…` and the five modules are byte-identical to `21c49a55…`, and two builds at the
same O path were identical. The CGO daemon `43238fe9…`, the window
artifacts and the exporter `8cadae40…` were reused byte for byte from the
r23 rebuild (`21c49a55…`, source and repository baseline `21d8478`;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261126-r23/README.md)),
which zq3-r23 ran and which is also refused as superseded. In it
km4 (zq3-r22 R22-1) changed the daemon and the guest kernel, so both were
rebuilt: the CGO daemon `43238fe9…` (a domain-wide VIEW_RETIRE refusal is
answered BLOCKED) with the window artifacts, and the kernel (patch 0003
logs each retire-and-retry round): `bzImage` `049b1367…`, `vmlinux`
`1aa83d82…`, GNU build ID `2435216f…`, `System.map` `1a80593f…`; `config`
`692ed3fa…`, `Module.symvers` `b68cf94a…` and the five modules are
byte-identical to `2c85b230…`, and two builds at the same O path were
identical. The exporter `8cadae40…` is reused byte for byte from the r22
rebuild (`2c85b230…`, source `de9df35`, repository baseline `3081d31`;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261126-r22/README.md)),
which zq3-r22 ran and which is now refused as superseded. In it only the
guest kernel was rebuilt, for 6m4 (call and view-ticket charges
reserve all parts together and retire across every session of the provider
before one retry; zq3-r21 R21-1): `bzImage` `f51aff35…`, `vmlinux`
`95a7e7fe…`, GNU build ID `c34dc6fb…`, `System.map` `c710fd4c…`, `config`
`692ed3fa…` unchanged; two builds at the same O path were identical, the
five modules came out byte-identical to `f21450ec…`, and `Module.symvers`
changed only in hfs export CRCs. The CGO daemon `c7b89648…`, the window
artifacts and the native exporter `8cadae40…` are reused byte for byte from
the second r21 rebuild (`f21450ec…`, source and repository baseline
`3081d31`;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261125-r21/README.md)),
which zq3-r21 ran and which is now refused as superseded. That candidate
was the first built on Fedora 45 (go1.27.4, binutils 2.47,
clang 23) and the first in `controller.FD_ATTR`. The guest kernel was
rebuilt for the guest merges since `91b9ee1` (patches 0002-0005: s64
`hfs_fdattr`, hh4 ABANDON, dh4, 5f4, kn1 and wj4 item 1): `bzImage`
`74728cac…`, `vmlinux` `5cb3ef3a…`, GNU build ID `bd4fa753…`, `System.map`
`debb6bda…`, `config` `692ed3fa…` (only `CONFIG_AS_VERSION` and
`CONFIG_LD_VERSION` differ from `28fe4a8e…`); two builds at the same O path
were identical, the five modules came out byte-identical to `1428d4db…`,
and `Module.symvers` changed only in hfs export CRCs. The CGO daemon was
rebuilt for vj4, dh4, s64 host and hh4 host: `c7b89648…`, GNU build ID
`9694935d…`; two forced builds and the window build gave the same bytes, and
the window artifacts were rebuilt with it (`controlledruntime.test`
`0129385e…`, `fdescfs-namespace` `2157b861…`). The native exporter was
rebuilt on f3 for s64 `_args` and the hh4 ABANDON forwarder under the 7e4
guard recipe: `bhyve` `8cadae40…`, GNU build ID `03b06c86…`; two clean
builds were equal in all 83 files. The first r21 rebuild (`1428d4db…`,
source and repository baseline `91b9ee1`, never run;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261123-r21/README.md))
is now refused as superseded. In it the guest kernel was rebuilt for tj4 (the cacheless test counts only mmapped inodes, so a mount with registered roots can send the xf4 advance; in zq3-r20 it was never sent): `bzImage` `b3f2f72b…`, `vmlinux`
`796da1c9…`, GNU build ID `f9518177…`, `System.map` `35111e72…`, `config`
`28fe4a8e…` unchanged; two builds at the same O path were identical, the
five modules came out byte-identical, and `Module.symvers` changed only in hfs export CRCs. The CGO daemon was rebuilt
for sj4 (revalidatePath keeps the ancestor identity re-walk but drops the per-ancestor search check, so a non-owner can walk below the 0700 root; zq3-r20 R20-1), 2h4 (per-ticket BLOCKED reasons in OBSERVE), 0a4 (a recall participant silent for 60 s after STOPPED is fenced so the others REOPEN), fh4 (operator-signed retirement of a fenced session releases its shared charges), a84 (refusal traces), l64 (claim age) and nj4 (the pinned exporter copy is written under `syscall.ForkLock`): `013515a8…`, GNU build ID `0366a6fb…`; two forced builds and the window build
gave the same bytes, and the window artifacts were rebuilt with it
(`controlledruntime.test` `88073c2c…`, `fdescfs-namespace` `c14cc4d2…`). The native
exporter was rebuilt on f3 for 9h4 (the controlled C bootstrap waits out backend-mutex contention, `EAGAIN`, up to 10 s per call, instead of fencing itself under CPU load) under the 7e4 guard recipe: `bhyve`
`368a021d…`, GNU build ID `d421d44c…`; two clean builds were equal in all 83 files.
The r20 rebuild for zq3-r20 (`b37bcb06…`, source and repository baseline
`d71ae02`;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261122-r20/README.md))
was refused as superseded then. In r20 the guest kernel was rebuilt for 1h4 (a BLOCKED for the expected target is re-checked after a reinstall, and a busy local retirement round is waited for instead of being counted against the re4 retry cap; zq3-r19 R19-1) and 4h4 (xf4 step B: a cacheless observation asks for an advance and adopts the host's current target under a bounded re-check, else releases the grant unadopted, `-EXDEV`): `bzImage` `2b8880a8…`, `vmlinux`
`3d3a9424…`, GNU build ID `b4d6cd69…`, `System.map` `c726e252…`, `config`
`28fe4a8e…` unchanged; two builds at the same O path were identical, the
five modules came out byte-identical, and `Module.symvers` changed only in
nine hfs export CRCs. The CGO daemon was rebuilt for 3h4 (xf4 step A: a `VIEW_ACQUIRE` with `advance: true` gets a targeted DOMAIN READ lease on the current cut instead of a recall when wf4 would scope the recall to the requester, capacity fits and the requester is clean): `c04c519f…`, GNU
build ID `42f2732a…`; two forced builds and the window build gave the same
bytes, and the window artifacts were rebuilt with it
(`controlledruntime.test` `1b7e68d8…`, `fdescfs-namespace` `edae7dc3…`).
The pc4 native exporter `2fd7e32f…` and its r17 f3 build records were
reused byte for byte again. The r19 rebuild for zq3-r19 (`09acd09d…`,
source and repository baseline `e160370`;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261121-r19/README.md))
was refused as superseded then. In r19 the guest kernel was rebuilt for vf4 (`hfs_setattr` accepts the
`ATTR_KILL_*` bits every chown/fchown of a regular file carries, so fchown
no longer fails with `EOPNOTSUPP`, zq3-r18 R18-1; dentry ops are set once;
link and the create EEXIST path `d_drop` before the re-lookup): `bzImage`
`e5add01e…`, `vmlinux` `2223612b…`, GNU build ID `e3d474df…`, `System.map`
`91e970f0…`, `config` `28fe4a8e…` unchanged; two builds at the same O path
were identical, and the five modules and `Module.symvers` came out
byte-identical. The CGO daemon was rebuilt for wf4 (an expected-target
recall is scoped to the requesting domain when no peer holds a lease or an
open reservation): `bb4ad73c…`, GNU build ID `841fe14d…`; two forced builds
and the window build gave the same bytes, and the window artifacts were
rebuilt with it (`controlledruntime.test` `408cdafd…`, `fdescfs-namespace`
`d2ca3ab6…`). The pc4 native exporter `2fd7e32f…` and its r17 f3 build
records were reused byte for byte again. The r18 rebuild for zq3-r18
(`b2a4f69e…`, source and repository baseline `633509e`;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261121-r18/README.md))
was refused as superseded then. In r18 the guest kernel was rebuilt for 2f4 (a verified GRANTED VIEW_QUERY reply
that is not yet current waits for the REOPENED ACK's fence raise and is
queried again instead of blocking the session; passed grants are decoded
unadopted and only released; zq3-r17 R17-1): `bzImage` `f04c03e0…`,
`vmlinux` `a5d320c7…`, GNU build ID `020acb2e…`, `System.map` `8088881e…`,
`config` `28fe4a8e…` unchanged; two builds at the same O path were
identical and the five modules came out byte-identical. The CGO daemon was
rebuilt for je4 (the last holder's release of a clean targeted DOMAIN READ
observation lease answers RELEASED without a recall), ce4 (bounded recall
history in OBSERVE) and e84 (a pin-only target mismatch recalls only the
requesting domain): `086d7cde…`, GNU build ID `3fb0a610…`; two forced
builds and the window build gave the same bytes, and the window artifacts
were rebuilt with it (`controlledruntime.test` `42def98f…`,
`fdescfs-namespace` `f84bf4cf…`). The pc4 native exporter `2fd7e32f…` and
its r17 f3 build records were reused byte for byte. The r17 rebuild for
zq3-r17 (`f614d52a…`, source and repository baseline `3430758`;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261120-r17/README.md))
was refused as superseded then. In r17 all three components were rebuilt. The guest kernel was rebuilt for re4 (a
host BLOCKED observation VIEW_ACQUIRE releases the held lease and retries
only after retirement progress, at most 3 retries and 4 tickets per
syscall; refused retirements are re-sent; zq3-r16 R16-1): `bzImage`
`bf789b06…`, `vmlinux` `0c3a4d14…`, GNU build ID `360fbc6d…`, `System.map`
`fc2565c4…`, `config` `28fe4a8e…` unchanged; two builds at the same O path
were identical and the five modules came out byte-identical. The CGO daemon
was rebuilt for te4 (incremental journal verification, indexed pending
claims; qe4's control-ticket accounting): `85900893…`, GNU build ID
`1809f399…`; two forced builds and the window build gave the same bytes,
and the window artifacts were rebuilt with it (`controlledruntime.test`
`1f042fd6…`, `fdescfs-namespace` `6d78b1de…`). The pc4 native exporter was
rebuilt on f3 under the 7e4 `native_guard.py` recipe `34ddf37c…` (two clean
builds equal) and reproduced `bhyve` `2fd7e32f…` byte for byte. The r16
rebuild for zq3-r16 (`a1af0bd7…`, source `707f3d1`, repository baseline
`2f34b60`;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261119-r16/README.md))
is now refused as superseded. In r16 only the guest kernel was rebuilt, for ie4 (an observation whose view a recall moved during VIEW_ACQUIRE acquires again instead of failing `-ESTALE`; GETATTR and LOOKUP re-issue on a moved target; zq3-r15 R15-1):
`bzImage` `7109ac49…`, `vmlinux` `3979898b…`, GNU build ID `7a5bb8dc…`,
`System.map` `95802ae3…`, `config` `28fe4a8e…` unchanged; two builds at the
same O path were identical and the five modules came out byte-identical.
Everything else in r16 was a byte-identical reuse from the r15 rebuild for zq3-r15
(`ac8020aa…`, source and repository baseline `2f34b60`;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261119-r15/README.md)),
now refused as superseded. In r15 only the CGO daemon was rebuilt, for z94 (a read-only OPEN conflicts like a
read, and the volume root's lifetime journals no pins, so a guest root OPEN
starts no recall; zq3-r14 R14-1, zq3-r11 R11-1): `8668e5f0…`, GNU build ID
`24a8935e…`; two forced builds and the window build gave the same bytes. These
daemon bytes passed native `--check-process-observer` on f3 in zq3-r15. The window
artifacts were rebuilt from `2f34b60` (`controlledruntime.test`
`9d9f0f01…`, `fdescfs-namespace` `d6f2e4d0…`). In r15 the guest kernel, its modules
and records and the native exporter were byte-identical reuses from the xd4
rebuild for zq3-r14 (`3a7131dd…`, source `942614a`, repository baseline
`b7d107b`;
[evidence](../../tools/integration/artifacts/evidence/xz3-20261119-r14/README.md)),
now refused as superseded; the r15 rebuild reproduced the kernel's
`clean-repro.json` and `abi-negative.json` under the current tooling. In xd4,
the guest kernel was rebuilt for oc4 (the guest maps the exporter's ERROR reason to an errno, RETIRED_CELL `-ESTALE` and the new UNAVAILABLE `-EHOSTDOWN`, and logs it; retries and polls stop once the session is blocked or its transport failed, with an explicit teardown exemption; the 9p reply wait is bounded to 30 s, so an unmount after the host is gone waits at most one deadline; zq3-r13 R13-1, zq3-r12 R12-1 guest side) (`bzImage` `e0daa57e…`, `vmlinux` `d2690b42…`, GNU build ID
`9b167690…`, `System.map` `dd88dfcb…`, `config` `28fe4a8e…` unchanged; two
builds at the same O path were identical and the five modules came out
byte-identical), and the native exporter on f3 for pc4 (a failed result read answers ERROR UNAVAILABLE (5) for EHOSTDOWN, and a well-formed exchange whose endpoint check fails gets ERROR UNAVAILABLE instead of no reply) (`bhyve`
`2fd7e32f…`, two clean builds equal). Its daemon and window artifacts
are byte-identical reuses from the xc4 rebuild for zq3-r13 (`e9c77e5b…`,
source `b7d107b`,
[evidence](../../tools/integration/artifacts/evidence/xz3-20261118-r13/README.md)),
now refused as superseded. Its daemon `c959b708…` adds nc4 (a retried
mapped cell reuses the base recorded for it instead of fencing the guest
transport, and every transport fence records its reason; zq3-r12 R12-1) to
the 5a4 daemon; two forced builds and the window build gave the same bytes,
and they passed native `--check-process-observer` on f3 in zq3-r13. Its
guest kernel and native exporter were byte-identical reuses from the 5a4
rebuild (`150deb29…`, source `1b0a306`,
[evidence](../../tools/integration/artifacts/evidence/xz3-20261118-r12/README.md)),
now refused as superseded. Its kernel (`bzImage` `803a35b9…`, `vmlinux`
`862b41a9…`, GNU build ID `8c1de1ed…`, `config` `28fe4a8e…` unchanged)
adds 1a4 (`hfs_view_enter` waits at most 30 s and then fails `-ETIMEDOUT`,
so a wedged recall no longer holds stat and `umount` in D, zq3-r11 R11-2;
final mmap faults get SIGBUS; the view-worker stop log names session, phase
and status); two builds at the same O path were identical, and
`Module.symvers` and the five modules came out byte-identical, and xc4
reproduced its `clean-repro.json` and `abi-negative.json` under the current
tooling. Its daemon `e0981a0a…` added y94 (an early DRAINED during
INSTALL_DRAIN is answered BLOCKED, not STALE; R11-1/R11-2 host side) to the
b94 daemon. Before it came the b94 rebuild (`3b128cc6…`,
source `dfdcdd9`,
[evidence](../../tools/integration/artifacts/evidence/xz3-20261117-r11/README.md)),
which rebuilt the kernel for x84 and z84 (build ID `c4e08f6f…`) and the
daemon for 194 (`bf86d805…`), the r84 rebuild (`4712e479…`, source `cc6beed`,
[evidence](../../tools/integration/artifacts/evidence/xz3-20261114-r10/README.md)),
which rebuilt the kernel for p84 (build ID `d73c85da…`) and the daemon for
o84 and q84 (`34a5360b…`), the l84 rebuild (`e585206a…`, source
`e92eaa1`,
[evidence](../../tools/integration/artifacts/evidence/xz3-20261114-r9/README.md)),
which rebuilt only the daemon (`868dc045…`: 784, 884, d84, g84, h84, b84,
q64/f84) and reused the y64 kernel and exporter, and the y64 rebuild
(`867ede36…`, source `b869710`,
[evidence](../../tools/integration/artifacts/evidence/xz3-20261110h/README.md)),
all now refused as superseded. In y64 the guest kernel, the daemon and the native
exporter were all rebuilt. The kernel (`bzImage` `40afad22…`, `vmlinux` `d2d3e5ab…`, GNU build ID
`870bb9d1…`, `config` `28fe4a8e…` unchanged from c64) carries the g64 and m64
patch series (hfs `show_options`, exact `cache=mmap`, the Sources floor and
fault-block logging); the five modules came out byte-identical. The CGO
FreeBSD daemon `34fb05b2…` carried i64 through x64. The bhyve exporter `ef8f17de…` was built
natively on f3 from the 564/e64/p64/w64 lib9p sources, and a second clean
build matched it in all 83 files. Before y64 came the c64+d64 candidate (`66b5bb2b…`, source
`060dea0`,
[evidence](../../tools/integration/artifacts/evidence/xz3-20261110g/README.md)),
the 964 candidate (`e01fab21…`, source `06c27a8`,
[evidence](../../tools/integration/artifacts/evidence/xz3-20261110f/README.md))
and the z54 daemon rebuild (`2e0412a6…`, source `a20aca1`,
[evidence](../../tools/integration/artifacts/evidence/xz3-20261109e/README.md)). The w54 kernel fixes are kept (`89c928d5…`, source `ff866c5`,
[evidence](../../tools/integration/artifacts/evidence/xz3-20261109d/README.md)),
and the earlier native FreeBSD exporter `36423b6d…` was carried from the f44
candidate (`b203799e…`, source `defd974`,
[evidence](../../tools/integration/artifacts/evidence/xz3-20261108b/README.md))
through r54 (`5eb42c50…`, source `ca920a2`,
[evidence](../../tools/integration/artifacts/evidence/xz3-20261109c/README.md)),
w54, z54, 964 and c64+d64 until y64 rebuilt it. The c64+d64, 964, z54, w54,
r54 and f44 candidates are now refused as superseded together with the earlier
`3f770a88…`.
The earlier `7e962627b1ec9aed913a28ee652bd9ed2f110f3369232c684994c709be2dce5b`
candidate (CGO-disabled daemon) stays quarantined and must not be installed.
Any later source change requires a new rebuild and admission.
Operator public key is `2f6d909c8bfa020c43dd460dcc03fd9d1fd78e03cdb61f51aa693f77de89a635`;
the actual private key remains outside repository/runtime/guest and must not be
read during preparation. Full custom Linux6.1.190-hfs-xz3 plus all matching
configured modules is mandatory because generic MM ABI changed. An out-of-tree
module on stock/ELRepo is not a substitute.

Root collects one fresh bounded read-only facts batch, through the existing
exact SSH pins, stdout/stderr separate, no opportunistic retry/config tuning:

| Target | Required actual facts |
|---|---|
| f3 lifetime | hardware/physical RAM, every VM and exact process PID/start/executable/argv, /dev/vmm, all native guests stopped, existing Rocky config/hash, current mounts, active exporter/native consumers |
| f3 storage | healthy pool, free/unreserved bytes, sync, quota/refquota/reservation/refreservation/usedbysnapshots, staging source ownership, complete run/disk inventory |
| f3 native | kernel/base, loaded fusefs path/hash, actual candidate native loader/shared-library closure and hashes, pinned mount helper, limits and process credentials/groups |
| direct candidate launch | actual full bhyve hardware argv, network tap/bridge management, console/UEFI firmware and vars files, vm-bhyve launch/stop/cleanup scripts and ownership |
| Rocky | actual running/default/one-shot kernels, complete commandline, boot/EFI/root storage identifiers and free bytes, rollback kernel/modules/initramfs, dracut/depmod/grub tools, four CPU allocation and RAM, loaded modules, SELinux/policy/audit, namespace support, isolated runtime/image availability |
| recovery | exact normal console/stop path, rollback config/artifacts and their preserved source; snapshot GUID/ownership where relevant without modifying received sink or retention |

Root's completed read-only facts from2026-11-05 are retained outside Git at
`/home/paul/tmp/codex/hfs-zq3-20261105-28zoa18c/{f3,rocky}-readonly-facts.json`.
Both commands completed with exit0 and no reported SSH incident. They observed
only Rocky `/dev/vmm`, PID6444,4CPUs/12GiB and unchanged config SHA256
`c101adf10d58d8e021faaa1c3dd98ccb7777c2b78b7931f478e71b526814c581`;
all four FreeBSD VMs were stopped. Host physical RAM was16,879,837,184bytes;
pool ONLINE and available361,878,417,408bytes. Rocky booted
`5.14.0-687.61.1.el9_8.x86_64`, but its actual configured restoration default is
the newer `5.14.0-687.65.1.el9_8.x86_64`, with an empty one-shot entry. Preserve
that actual default, rather than historical defaults. Observed free bytes were
410,304,512 on `/boot`,619,917,312 on EFI and24,276,848,640 on root. SELinux was
enforcing, Python3.9.25, and podman/crun/docker executables were present; their
mere presence proves no images, initialized runtime or supported pod profile.

Candidate UTS_NS, CGROUP_PIDS, OVERLAY_FS, VETH and BRIDGE are disabled. Do not
claim reduced namespace/container fixtures pass mandatory ordinary pod
compatibility. Scoped implementation/configuration prerequisites must preserve
the original gate rather than substituting a smaller profile. The failed
`kldstat -n fusefs` query and absent `/dev/fuse` in these facts do not establish
the complete module state; root must inspect the full loaded inventory.

Root's completed `f3-readonly-followup.json` supplies that full inventory:
fusefs is not loaded. The existing `/boot/kernel/fusefs.ko` is216,032bytes,
SHA256 `b207adf6383bee8e022fa6115044508b7c64da07e73865e5ea71594d524cc4bd`.
Any module loading belongs in the separately approved exact host setup; do not
change persistent autoload policy. `/usr/local/bin/go` is absent on f3, so a
native-capable daemon recipe must not assume an installed Go compiler there.
The actual540,672-byte `uefi-vars.fd` hashes to
`e78b91441ff0458645e14972cf9f548e74b9d9d6397f6d2e8ed8ac4ac7ee3444`;
the3,653,632-byte bootrom hashes to
`6b48e9673915110037a54835dca217bcb262c1de3606a482f0ff3890687499e2`.
The retained vm-bhyve log records the hardware command from the current
Nov2 launch, including NVMe slot0:4:0, virtio-net slot0:5:0, fbuf slot0:6:0,
historical PoC slot0:7:0, UUID/MAC, firmware and com1 device. These historical
launch bytes supplement current config/process facts; the new controlled launch
must replace the PoC device with exact dedicated sessions and use6GiB, without
claiming log text is an actual new process observation.

Current network/console facts are tap0 on vm-public and
`/dev/nmdm-rocky.1B`; the NVMe image is the existing200GiB logical
`/zroot/bhyve/rocky/disk0.img`. `procstat -c` reports only the rewritten title
`bhyve: rocky`, not the hardware argv. Retained vm-run source specifies the
actual UEFI vars pathname `uefi-vars.fd` and default firmware
`/usr/local/share/uefi-firmware/BHYVE_UEFI.fd`; the original query for
`BHYVE_UEFI_VARS.fd` used a different name. Obtain actual file metadata/hashes
and reconstruct/pin hardware arguments before any direct launch.

Source review found no child kill in `Supervisor.launch` or Close: launch uses
`exec.Command` without context cancellation and retains a started child even on
observation failure; Close closes management/bootstrap/recovery descriptors.
Owned C startup errors fence the dedicated branch and management channel,
without exiting bhyve. The separate GuestObserver CommandContext controls only
its SSH subprocess. This is a source finding, not a live lifecycle proof.
Retained vm-bhyve vm-run destroys taps and the vmm context after its child exits;
a direct runtime-owned launch needs explicit guarded post-exit cleanup. Never
start the normal12GiB Rocky while a retained/uncertain6GiB child may still run.

The proposal's6GiB host runtime +6GiB configured Rocky +3GiB host reserve is
15GiB, and the signed provider/workload ceiling remains2GiB. This is arithmetic,
not measured allocation/MM pressure admission. (Superseded for zq3 admission by g54: Phase 6 of the
[run plan](zq3-run-plan.md) counts the enforced guard ceilings, 13.75 GiB.) The original4MiB canary and
every native guest's2GiB allocation remain unchanged. Retain a60-minute total
window,4GiB host run disk and2GiB guest run disk ceiling, plus8GiB unreserved
host and2GiB guest free headroom. Count all retained old/new/cache/tmp/remote
footprints in the independent global preparation budget. Swap is telemetry.

## Staged critical-window proposal

The concrete phased proposal for one disposable run with candidate `9cd7f951…`,
including the remaining implementation gaps and Paul's decisions, is
[zq3-run-plan.md](zq3-run-plan.md) ([plain-language summary](zq3-plan-summary.md)).
The guest probe now retains each successful payload until an authenticated
release after host correlation (see the [probe tools](../../tools/lab/retained9p/README.md)).

Before seeking critical approval, finish and verify exact helper binaries,
configuration, run UUIDs/seeds/paths, all artifact checksums, signed limits and
the current facts-bound admission/normal restoration scripts. Preserve failures;
routine bounded local verification already has standing approval.

1. Stage immutable candidate bytes and separately pinned helper inputs in new
   private run directories; verify actual bytes. Preserve exact original config,
   stock kernel/default/initramfs/modules and console access. No system bhyve or
   library replacement. Guest boot/install paths must be fresh and refuse reuse.
2. Prepare the full custom kernel/modules/initramfs/temporary boot entry from
   actual NVMe/GPT/EFI/LVM/XFS/security facts. Check root drivers, SELinux,
   virtio-net and every expected loaded module/build ID against the candidate.
   Preserve stock default; no kernel pruning, disk resizing or source-sink edits.
3. In the separately approved critical window cleanly stop exact Rocky through
   its normal path and positively verify that VM lifetime stopped. Do not kill,
   force-unmount or treat timeout/SSH loss as success. Native guests stay stopped.
4. Launch the exact source-pinned controlled bhyve as the runtime's own child,
   with6GiB and both dedicated pending-device sessions. A possible route keeps
   original12GiB vm-bhyve config unchanged and uses an explicitly pinned direct
   launch argv/transient tap/console setup; it needs actual launch/cleanup facts
   first. Existing running Rocky cannot be attached/enrolled as that child.
5. The120-second staged bootstrap requires pre-staged signer/transfers and
   known boot timing: actual boot/provider/domain inventory → signed complete
   provision write → atomic host enrollment → actual controller bind write →
   both real hfs1.4 mounts/HELLO. Missing/late/changed records refuse and retain
   native/guest resources; no device falls back to stock filesystem callbacks.
6. Execute the bounded original matrix with external syscall/reply oracle and
   actual host journal/source/error/cache/fence correlations. Stop dependent
   probes on first failure. Distinguish pass/fail/unsupported/unrun/uncertain;
   a partial gate never completes `zq3` or unblocks `4r3`.
7. Collect all logs/oracles outside target. Close owned probes/mappings, normally
   unmount exact guest mounts before host FUSE, and positively inspect owned
   mount/process/native obligations. Preserve busy/failed resources; no recursive
   deletion through mounts. Restore exact original boot default/config and normal
   Rocky state only through approved clean lifecycle, verifying actual pins,
   kernel/modules, memory, VM/PID/mount/storage inventory. No native guest starts.

No step above is authorized by an `--approved-run` flag, this proposal or an
offline artifact admission. Root owns actual lab operations and the concrete
critical-window approval request. Native FUSE/private-inode/direct-I/O, original
credential/sync/cache/error matrix, full dirty-canary/funded drains/PTE/TLB,
same-client locks, safe restart/refusal and K04 acceptance all remain unproven.
