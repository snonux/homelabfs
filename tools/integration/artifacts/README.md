# Owned controlled artifact builder (xz3)

This is a build and offline verification layer for disposable retained-9p
validation. Its selected tuple is terminal 1.4, body schema 5, features 32767,
msize 65536 and normal protocol 3.0. It includes the actual C1–C10 sources;
`Publication` remains null. Full source/build/package receipts and an inert
installation proposal are separate from installed-byte admission and native
acceptance. These tools contain no VM, mount, module-load, installation or
publication action.

Development status: the complete Linux kernel, image and configured modules
have passed two clean builds with byte-identical outputs, including actual
module CRC/vermagic checks. The full native bhyve exporter, matching owned
lib9p/libvmmapi archives and FreeBSD Go runtime also reproduce byte-for-byte
across clean builds. The candidate passes complete offline component admission.
These results establish build reproducibility; kernel boot and filesystem
behavior remain unverified. Older object receipts retain
their narrower component scope. Those historical daemon results describe the
quarantined CGO_ENABLED=0 daemon, which current admission refuses. The dynamic
CGO daemon must be rebuilt, reproduced and admitted on its own.

## Kernel and daemon recipes

`kernel.py` has four explicit stages: `configure`, `vmlinux`, `image-modules`,
and `collect`. Every invocation takes the same absolute `--source`, `--output`,
`--package` and `--operator-public`. The initial output/package roots must be
fresh and disjoint from the verified source tree. Each stage must run under the
coordinator's reviewed resource guard: two CPUs, 2 GiB descendant RSS,
20 minutes per stage, at least max(8 GiB,25% physical) MemAvailable and 8 GiB
aggregate allocated disk across **all** old/new roots, archives, caches,
temporaries and remote artifacts. Swap is telemetry only. Retain failed outputs.
Each `make` runs in its own process group with a 1190 s limit; on timeout the
whole group gets SIGTERM, then SIGKILL after 5 s, and the stage returns only
once the group is gone (bounded; a group surviving SIGKILL fails the stage).
Rerunning a timed-out stage therefore never overlaps leftover `make` children
writing the same `O=` tree (xz3-r26 hit that twice).

`kernel.config` is an unbooted x86_64 candidate resolved from allnoconfig. The
owned provider, guest 9p and virtio-9p are built into the complete custom kernel;
virtio-net is a matching in-tree module. Generic MM/GUP/page flag/THP and boot
identity changes are part of this full kernel ABI. A stock/ELRepo kernel plus
an external module cannot satisfy it. The recipe refuses disabled mandatory
symbols and retains the exact resolved configuration, compiler binaries and
loader dependencies, source inventory, timestamps, kernel/module outputs and
GNU build IDs. It does not assert that candidate firmware/storage/rootfs/security
choices match a currently running target.

Jiffies must follow the clocksource (1y4, zq3-r30 R30-3). allnoconfig
resolves to `HZ_PERIODIC` without `HIGH_RES_TIMERS`: one jiffy per delivered
timer interrupt. Under bhyve on f3 interrupts were merged and jiffies ran at
0.68 to 0.95 of HZ, so every guest deadline written as `N * HZ` ran long.
The fragment now sets `CONFIG_NO_HZ_IDLE=y` and `CONFIG_HIGH_RES_TIMERS=y`
and switches `CONFIG_HZ_PERIODIC` off by name (allnoconfig has already
written that choice into the `.config` the fragment is appended to;
olddefconfig reports "NO_HZ_IDLE changes choice state" and takes it). The
fragment's SHA-256 was `ae1cd44e…` from r31 to r37 (1y4); it was
`692ed3fa…` for every candidate from r21 to r30, whose recorded pins
stay as they are. a25 changed it again (cgroup BPF, below).
`assert_config` refuses a resolved config without
`NO_HZ_IDLE`, `HIGH_RES_TIMERS`, `TICK_ONESHOT`, `HPET_TIMER`,
`X86_LOCAL_APIC` or `X86_TSC` (`kernel.TICK_REQUIRED`), so the r30 candidate
and older ones no longer pass `abi.py` or `admit.py` from this tree: the
next candidate needs a rebuilt kernel. The kernel sources behind this, what
it does not fix and the local QEMU check are in the
[linux9p README](../linux9p/README.md#the-test-kernel-computes-jiffies-from-the-clock-1y4-zq3-r30-r30-3).

T7's pod needs cgroup v2 device control (a25, zq3-r37 review D2). On
cgroup v2, crun applies a container's device rules by loading a
`BPF_PROG_TYPE_CGROUP_DEVICE` program with `bpf()` and attaching it to the
container's cgroup; allnoconfig leaves `CONFIG_BPF_SYSCALL` and
`CONFIG_CGROUP_BPF` off, so w0's start was expected to fail. The fragment now
sets `CONFIG_BPF_SYSCALL=y`, `CONFIG_CGROUP_BPF=y` and `CONFIG_CGROUP_DEVICE=y`
(the v1 devices controller still exists in 6.1; v2 does not use it, it
matches Rocky's stock kernel) and nothing else. `CONFIG_SWAP` stays off:
`pod_fixture.py` expects the swapless guest (425, r35 PM-2). The fragment's
SHA-256 is now `b4f3a5a0237618b8e0a10383847de547a637dd68d7c5d7d4d58fb8af4f913510`.
`kernel.POD_REQUIRED` lists `BPF_SYSCALL` and `CGROUP_BPF`, so `abi.py` and
`admit.py` refuse every candidate up to r37: the next zq3 run needs a rebuilt
kernel (bundle it with z25's patch changes). What olddefconfig adds was
checked locally: the orchestrator's local `make olddefconfig` on the pinned
6.1.190 tree (tarball sha256 `4f3c00db…`) gave exactly these nine options:
the three set here plus `BPF_EVENTS`, `BPF_UNPRIV_DEFAULT_OFF`,
`NET_SOCK_MSG`, `PAGE_POOL`, `SOCK_CGROUP_DATA` and `TASKS_TRACE_RCU`; no
JIT, no `BPF_LSM`. Per option:

| Option | 6.1 Kconfig | olddefconfig effect |
|---|---|---|
| `BPF_SYSCALL` | `kernel/bpf/Kconfig`; no `depends on`; `select BPF, IRQ_WORK, TASKS_TRACE_RCU, BINARY_PRINTF`, `TASKS_RCU if PREEMPTION` (not with allnoconfig's `PREEMPT_NONE`), `NET_SOCK_MSG if NET`, `PAGE_POOL if NET` | those selects; `BPF_UNPRIV_DEFAULT_OFF=y` (default y); `BPF_EVENTS=y` if `UPROBE_EVENTS` or `KPROBE_EVENTS` is already on (default y, `depends on BPF_SYSCALL` and `PERF_EVENTS`); `BPF_JIT`, `BPF_PRELOAD`, `BPF_STREAM_PARSER`, `BPF_KPROBE_OVERRIDE` stay off (no default) |
| `CGROUP_BPF` | `init/Kconfig`, inside `if CGROUPS`; `depends on BPF_SYSCALL`; `select SOCK_CGROUP_DATA` | `SOCK_CGROUP_DATA=y` |
| `CGROUP_DEVICE` | `init/Kconfig`, inside `if CGROUPS`; no `depends on` or `select` | none |
| `BPF_LSM` | `depends on BPF_EVENTS, BPF_SYSCALL, SECURITY, BPF_JIT` | stays off (no JIT), so `bpf` in `CONFIG_LSM` is still skipped |

SELinux must be an active LSM, not only built. `kernel.py configure` appends
the fragment to an allnoconfig `.config`; allnoconfig has already written
`CONFIG_LSM` with its DAC-only default (no `selinux`), and olddefconfig keeps an
already-set string, so candidates up to `e01fab21` had `SECURITY_SELINUX=y`
but booted without SELinux (zq3-r6 preparation, c64). The fragment now assigns
`CONFIG_LSM="lockdown,yama,integrity,selinux,bpf,landlock"`, the RHEL 9 order
(Rocky's stock config excerpt in the 9p-boundary inventory has no `CONFIG_LSM`
line). Listed LSMs that are not built (lockdown, yama, landlock, bpf) are
skipped, so the active set is capability, integrity and selinux. The other
SELinux values (`BOOTPARAM`, `DEVELOP`, `AVC_STATS`, no runtime `DISABLE`,
`CHECKREQPROT_VALUE=0`, sidtab/sid2str sizes) are pinned to Rocky's stock values;
`DEVELOP` boots permissive until systemd loads the policy and applies
`/etc/selinux/config`. `assert_config` (shared by `kernel.py`, `abi.py` and
`admit.py`) refuses a resolved config whose quoted `CONFIG_LSM` lacks
`selinux`. It runs after the operator-key check, so the abi-negative
operator refusal text is unchanged. A `configure` run on the pinned source
(`/home/paul/tmp/claude/c64-config`, operator `2f6d909c…`) resolved a `.config`
that differs from candidate `e01fab21`'s `linux/config` only in the
`CONFIG_LSM` line. Only `security/security.c` (built in) reads `CONFIG_LSM`,
so the kernel image changes; the in-tree modules and `Module.symvers` should
not. The c64+d64 rebuild (candidate `66b5bb2b…`,
[evidence](evidence/xz3-20261110g/README.md)) confirmed both: the resolved
config is that same `28fe4a8e…`, and the five modules, `Module.symvers` and
`abi-negative.json` came out byte-identical to `e01fab21`. The y64 rebuild
(candidate `867ede36…`, [evidence](evidence/xz3-20261110h/README.md)) kept
that config; its g64+m64 patch series changed the image and the CRCs of the
hfs exports in `Module.symvers`, while the five modules and
`abi-negative.json` again came out byte-identical. The l84 rebuild for
zq3-r9 (candidate `e585206a…`, [evidence](evidence/xz3-20261114-r9/README.md))
rebuilt only the CGO daemon and reused that kernel package byte for byte.
The r84 rebuild for zq3-r10 (candidate `4712e479…`,
[evidence](evidence/xz3-20261114-r10/README.md)) kept the config again; its
p84 patch 0004 changed the image (build ID `d73c85da…`) and the CRCs of the
hfs exports, while the five modules and `abi-negative.json` came out
byte-identical once more. The b94 rebuild for zq3-r11 (candidate
`3b128cc6…`, [evidence](evidence/xz3-20261117-r11/README.md)) kept the
config too; its x84+z84 patches 0003-0005 changed the image (build ID
`c4e08f6f…`) and the same eight hfs export CRCs, and the five modules and
`abi-negative.json` again came out byte-identical. The 5a4 rebuild for
zq3-r12 (candidate `150deb29…`,
[evidence](evidence/xz3-20261118-r12/README.md)) kept the config as well;
its 1a4 patches 0003 and 0004 changed only the image (build ID
`8c1de1ed…`), while `Module.symvers`, the five modules and
`abi-negative.json` came out byte-identical. The xc4 rebuild for zq3-r13
(candidate `e9c77e5b…`, [evidence](evidence/xz3-20261118-r13/README.md))
rebuilt only the CGO daemon and reused that kernel package byte for byte,
after `compare_kernel.py` and `check_abi_mismatch.py` reproduced its
`clean-repro.json` and `abi-negative.json` under the current tooling. The
xd4 rebuild for zq3-r14 (candidate `3a7131dd…`,
[evidence](evidence/xz3-20261119-r14/README.md)) kept the config; its oc4
patches 0001-0004 changed the image (build ID `9b167690…`), seven hfs export
CRCs in `Module.symvers` and added the `hfs_control_flagged` export, while
the five modules and `abi-negative.json` came out byte-identical. It also
rebuilt the native exporter on f3 for pc4 and reused the xc4 daemon. The r15
rebuild for zq3-r15 (candidate `ac8020aa…`,
[evidence](evidence/xz3-20261119-r15/README.md)) rebuilt only the CGO
daemon (z94) and reused that kernel package and exporter byte for byte, after
`compare_kernel.py` and `check_abi_mismatch.py` reproduced its
`clean-repro.json` and `abi-negative.json` under the current tooling. The r16
rebuild for zq3-r16 (candidate `a1af0bd7…`,
[evidence](evidence/xz3-20261119-r16/README.md)) kept the config; its ie4
patches 0003/0004 changed the image (build ID `7a5bb8dc…`) and nine hfs
export CRCs in `Module.symvers`, while the five modules and
`abi-negative.json` came out byte-identical. It reused the r15 daemon and
the xd4 exporter. The r17 rebuild for zq3-r17 (candidate `f614d52a…`,
[evidence](evidence/xz3-20261120-r17/README.md)) kept the config; its re4
patch 0004 changed the image (build ID `360fbc6d…`) and the CRCs of the
same nine hfs exports, while the five modules and `abi-negative.json` came
out byte-identical. It also rebuilt the te4 daemon and, because of the 7e4
guard recipe change below, the native exporter on f3, which reproduced
`2fd7e32f…` byte for byte. The r18 rebuild for zq3-r18 (candidate
`b2a4f69e…`, [evidence](evidence/xz3-20261121-r18/README.md)) kept the
config; its 2f4 patches 0004/0005 changed the image (build ID
`020acb2e…`) and `Module.symvers`, while the five modules and
`abi-negative.json` came out byte-identical. It also rebuilt the daemon
(je4, ce4, e84) and reused the r17 exporter through its records. The r19
rebuild for zq3-r19 (candidate `09acd09d…`,
[evidence](evidence/xz3-20261121-r19/README.md)) kept the config; its vf4
patch 0003 changed the image (build ID `e3d474df…`), while the five
modules, `Module.symvers` and `abi-negative.json` came out byte-identical.
It also rebuilt the daemon (wf4) and again reused the r17 exporter through
its records. The r20 rebuild for zq3-r20 (candidate `b37bcb06…`,
[evidence](evidence/xz3-20261122-r20/README.md)) kept the config; its 1h4
and 4h4 patches (0002-0005) changed the image (build ID `b4d6cd69…`) and
nine hfs export CRCs in `Module.symvers`, while the five modules and
`abi-negative.json` came out byte-identical. It also rebuilt the daemon
(3h4) and again reused the r17 exporter through its records. The r21
rebuild for zq3-r21 (candidate `1428d4db…`,
[evidence](evidence/xz3-20261123-r21/README.md)) kept the config; its tj4
patches (0003/0004) changed the image (build ID `f9518177…`), while the five
modules and `abi-negative.json` came out byte-identical (`Module.symvers` changed only in hfs export CRCs). It
also rebuilt the daemon (sj4 and six more merges) and, for 9h4, the
exporter on f3 under the same guard recipe (`368a021d…`). The second r21
rebuild for zq3-r21 (candidate `f21450ec…`,
[evidence](evidence/xz3-20261125-r21/README.md)) is the first built on
Fedora 45: binutils 2.47 changed only `CONFIG_AS_VERSION` and
`CONFIG_LD_VERSION` in the config, its patches 0002-0005 (s64, hh4, dh4,
5f4, kn1, wj4) changed the image (build ID `bd4fa753…`), and the five
modules and `abi-negative.json` again came out byte-identical. The daemon
was built with go1.27.4 (`daemon.py` `GO_RELEASE`, re-pinned from go1.26.10
in `3081d31`) and the exporter rebuilt on f3 for s64 and hh4 (`8cadae40…`).
The r22 rebuild for zq3-r22 (candidate `2c85b230…`,
[evidence](evidence/xz3-20261126-r22/README.md)) kept that config; its 6m4
patches 0003/0004 changed the image (build ID `c34dc6fb…`) and the CRCs of
the same nine hfs exports. The five modules and `abi-negative.json` again
came out byte-identical. It reused the `3081d31` daemon `c7b89648…` and the
exporter `8cadae40…` byte for byte, so its repository baseline is `3081d31`
with `inputs/repository-changes.patch` (the r16 method).
The r23 rebuild for zq3-r23 (candidate `21c49a55…`,
[evidence](evidence/xz3-20261126-r23/README.md)) kept that config too; km4's
patch 0003 log line changed the image (build ID `2435216f…`) but no export
CRC, so `Module.symvers`, the five modules and `abi-negative.json` came out
byte-identical. km4 also changed the daemon, so it was rebuilt at `21d8478`
(`43238fe9…`, go1.27.4), which is the repository baseline, and only the
exporter `8cadae40…` was reused.
The r24 rebuild for zq3-r24 (candidate `c9500232…`,
[evidence](evidence/xz3-20261127-r24/README.md)) kept that config too;
9n4's patches 0003/0004/0005 changed the image (build ID `8ce8bd6e…`) but
no export CRC, so `Module.symvers`, the five modules and
`abi-negative.json` again came out byte-identical. It reused the `21d8478`
daemon `43238fe9…` and the exporter `8cadae40…` byte for byte, so its
repository baseline is `21d8478` with `inputs/repository-changes.patch`
(the r16 method, as in the r22 rebuild).
The r25 rebuild for zq3-r25 (candidate `a3eac923…`,
[evidence](evidence/xz3-20261127-r25/README.md)) kept that config too;
gn4's patches 0003/0004 changed the image (build ID `8c70915f…`) but no
export CRC, so `Module.symvers`, the five modules and `abi-negative.json`
again came out byte-identical. gn4 also changed the daemon, so it was
rebuilt at `e9ae706` (`43414d7f…`, go1.27.4), which is the repository
baseline, and only the exporter `8cadae40…` was reused (as in the r23
rebuild).
The r26 rebuild for zq3-r26 (candidate `80cd01bb…`,
[evidence](evidence/xz3-20261127-r26/README.md)) kept that config too;
hp4 changed only comments in patches 0003/0004, yet the image changed
(build ID `899cc101…`): one `__bug_table` line number moved, so `vmlinux`
and `bzImage` differ from the r25 build, while `System.map`,
`Module.symvers`, the five modules and `abi-negative.json` came out
byte-identical. hp4 also changed the daemon, so it was rebuilt at
`9994339` (`024528a4…`, go1.27.4), which is the repository baseline, and
only the exporter `8cadae40…` was reused (as in the r25 rebuild).
The r27 rebuild for zq3-r27 (candidate `63b9060b…`,
[evidence](evidence/xz3-20261128-r27/README.md)) kept that config and the
patches; it rebuilt the kernel only because yp4 changed `kernel.py`, whose
digest `build.json` records as `inputs.recipe_sha256` and `assemble.py`
checks. Both builds at the same O path reproduced the r26 image byte for
byte (`vmlinux`, `bzImage`, `System.map`, `Module.symvers` and the five
modules, `abi.json` and `abi-negative.json`; build ID `899cc101…`); only
`build.json` (the recipe hash and the run root in its paths) and
`clean-repro.json` changed. zp4 changed the daemon, so it was rebuilt at
`0795549` (`3e7dc2a2…`, go1.27.4), which is the repository baseline, and
only the exporter `8cadae40…` was reused (as in the r26 rebuild).
The r28 rebuild for zq3-r28 (candidate `86bc0cb7…`,
[evidence](evidence/xz3-20261128-r28/README.md)) kept that config and
`kernel.py`; 3q4 and 5q4 changed patch 0004 (`hfs_mmap.c`), so the kernel
was rebuilt from a fresh prepared tree: `vmlinux`, `bzImage`,
`System.map` and `abi.json` changed (build ID `1817bbb3…`), while
`config`, `Module.symvers`, the five modules and `abi-negative.json` came
out byte-identical to the r27 build. 1q4 and 7q4 changed the daemon, so it was rebuilt at `64a9e58` (`6d8719af…`,
go1.27.4), which is the repository baseline, and only the exporter
`8cadae40…` was reused (as in the r27 rebuild).
The r29 rebuild for zq3-r29 (candidate `f4669d5f…`,
[evidence](evidence/xz3-20261205-r29/README.md)) kept that config and
`kernel.py`; 8r4, kt4/et4 and at4 changed patches 0002, 0003 and 0005,
so the kernel was rebuilt from a fresh prepared tree: `vmlinux`,
`bzImage`, `System.map`, `Module.symvers` (new `hfs_*` exports) and
`abi.json` changed (build ID `162a8334…`), while `config` and the five
modules came out byte-identical to the r28 build. jt4, kt4 and the
module path move changed the daemon, rebuilt at `3564a52` (`1ff46ea3…`,
go1.27.4), which is the repository baseline. br4 changed the owned
`hfs9p.c`/`hfs9p.h`, so the exporter was rebuilt on f3 (`4be8a0b9…`)
under 4u4's guard; nothing was reused but 25 Linux inputs.
The r30 rebuild for zq3-r30 (candidate `3b349df5…`,
[evidence](evidence/xz3-20261211-r30/README.md)) kept that config and
`kernel.py`; dt4, bu4, bt4, ct4 and sv4 changed patches 0003, 0004 and
0005, so the kernel was rebuilt from a fresh prepared tree (build ID
`d121fed2…`), while `config` and the five modules came out
byte-identical to the r29 build. ou4, rt4, mv4, sv4, uv4, tv4 and px4
S2 changed the daemon, rebuilt at `31e7803` (`26d1f3a7…`, go1.27.4),
which is the repository baseline. No owned lib9p input changed, so the
exporter `4be8a0b9…` was reused byte for byte with the r29 build's
records.
The r31 rebuild for zq3-r31 (candidate `b30c2d27…`,
[evidence](evidence/xz3-20261211-r31/README.md)) is the first with 1y4's
`kernel.config` (`NO_HZ_IDLE`, `HIGH_RES_TIMERS`) and `kernel.py`
(`TICK_REQUIRED`); rx4 and zx4 changed patches 0003, 0004 and 0005. The
kernel was rebuilt from a fresh prepared tree (build ID `feefd6ba…`,
`config` `1a4d2db1…`); the five modules have new bytes. The daemon
rebuilt at `bf7cfd2`, the repository baseline, is byte-identical to the
r30 build's (`26d1f3a7…`). No owned lib9p input changed (xx4 only
refreshed two pins in `owned-inputs.json`), so the exporter
`4be8a0b9…` was reused byte for byte with the r29 build's records.
The r32 rebuild for zq3-r32 (candidate `349e7ec8…`,
[evidence](evidence/xz3-20261212-r32/README.md)) uses the r15 method: only
the daemon was rebuilt, at `e3440e6`, the repository baseline
(`b7b884b6…`, two forced builds identical; qx4, by4, cy4, tx4). Nothing
the guest kernel or the exporter is built from changed since `bf7cfd2`,
so the r31 kernel (build ID `feefd6ba…`) and the exporter `4be8a0b9…` are
reused byte for byte; the kernel checks were rerun under the `e3440e6`
tooling (`compare_kernel.py` and `check_abi_mismatch.py` records equal the
packaged ones).
The r35 rebuild for zq3-r35 (candidate `9d4d5af8…`,
[evidence](evidence/xz3-20261214-r35/README.md)) uses the r15 method
again: only the daemon was rebuilt, at `5ecabfd8`, the repository
baseline (`dd18f811…`, two forced builds identical; 225, 825). Nothing
the guest kernel or the exporter is built from changed since `e3440e6`,
so the r31 kernel and the exporter are reused byte for byte from
`349e7ec8…`; the kernel checks were rerun under the `5ecabfd8` tooling.
The r38 rebuild for the next zq3 run (candidate `8a8770b9…`,
[evidence](evidence/xz3-20261215-r38/README.md), task 735) uses the r31
method at `43fbbcf5`, the repository baseline. The guest kernel was
rebuilt from a fresh prepared tree, with a25's fragment above and z25's
patches 0003 and 0004 (the eagain-exit line). Its build ID is
`04b09fb2…`, and two builds at the same O path were byte-identical. The
daemon was rebuilt too (`8c936d1e…`, two forced builds identical), and
the exporter `4be8a0b9…` is reused byte for byte. The resolved config
adds exactly the nine options listed above, plus the hidden
`TASKS_RCU_GENERIC`. The kernel booted in zq3-r38.
The r39 rebuild for the next zq3 run (candidate `9cd7f951…`,
[evidence](evidence/xz3-20261216-r39/README.md), task y35) uses the r35
method at `1a9c605b`, the repository baseline: only the daemon was
rebuilt (`597d6ad7…`, two forced builds identical; w35, x35, 435).
Nothing the guest kernel or the exporter is built from changed since
`43fbbcf5`, so the r38 kernel and the exporter are reused byte for byte
from `8a8770b9…`; the kernel checks were rerun under the `1a9c605b`
tooling.
The d45 rebuild for the d45 recall timing diagnostic (candidate
`88f79061…`, [evidence](evidence/xz3-20261217-d45/README.md), task j45)
rebuilds all three parts at `80288f37`, the repository baseline (the r29
method): the guest kernel from a fresh prepared tree with f45's patches
0004 and 0005 (build ID `eb36cc33…`, two builds at the same O path
byte-identical, config and modules equal to r38's), the exporter on f3
with f45's `hfs9p.c` (`05d73364…`, two clean builds equal, lib9p
`native-verify.sh` passed), and the daemon with c45, g45 and 6z4
(`6a367461…`, two forced builds identical).

The ordinary namespace fixture selects a rootful OCI runtime in the initial
user namespace, VFS image storage and a newly created private network namespace
with loopback only. Mount, PID, network, UTS and IPC namespaces must actually
differ from the guest's initial namespaces; host-network or host-only probes do
not satisfy it. `kernel.py` and component admission share the same resolved
config checks, including namespace, numeric multiuser credentials, local locks,
memory/PID cgroups, proc/sys/tmpfs/devpts, seccomp and SELinux/audit primitives.
In selected Linux `init/Kconfig`, NAMESPACES depends on MULTIUSER; IPC_NS depends
on SYSVIPC or POSIX_MQUEUE; NET_NS depends on NET; CGROUP_PIDS and MEMCG live
under CGROUPS. There is no separate MNT_NS switch. TMPFS_XATTR (selected by the
maintained TMPFS_POSIX_ACL) supports security labels on runtime tmpfs mounts.
UTS_NS and CGROUP_PIDS repair previously disabled prerequisites; IPC_NS is now
explicit instead of relying on its default. Resolved configs reject missing,
disabled, modular or duplicate required entries. The maintained fragment alone
does not establish Kconfig resolution.

Overlay, veth, bridge, NAT/CNI and Kubernetes scheduling are outside this
fixture's capability claim; they are not prerequisites for VFS/private-loopback
OCI namespaces. This choice preserves the mandatory namespace/pod filesystem
gate. The [fixture requirements](../../../docs/lab/Retained-9p-fixtures.md#ordinary-pod-namespace-profile)
still demand a pinned isolated runtime/image, actual namespace observations,
numeric IDs/full groups, SELinux enforcing and shared-bind lock evidence.
USER_NS enables a foreign-userns refusal control, never foreign-userns guest
attestation. Actual full image/modules rebuild and clean reproduction belong
to xz3 after config and runtime repairs; installed boot and actual pod acceptance
remain zq3. Historical candidate reproducibility does not cover this config.

`daemon.py --package ABS --cc-wrapper ABS --sysroot ABS --clang ABS --lld ABS`
cross-builds the actual `cmd/hfs-controlled-runtime` for FreeBSD/amd64 with
**cgo enabled**. CGO is mandatory: with `CGO_ENABLED=0` the FreeBSD build
compiles `process_freebsd_nocgo.go`, whose `observeProcess` always returns
`Unsupported`. The runtime starts bhyve before observing it, so such a daemon
can never reach native READY. The cgo build compiles `process_freebsd.go` and
`process_freebsd.h` against the FreeBSD libc ABI.

The wrapper, clang, `ld.lld` and sysroot are explicit absolute arguments;
nothing defaults to a local path. The wrapper must name exactly the given
clang, `ld.lld` and sysroot, use `--no-default-config` and target
`x86_64-unknown-freebsd15.1`. The sysroot is a closed capture: `capture.json`
must list exactly its files and their hashes. Some host inputs lie outside the
sysroot and are derived rather than passed: clang's resource directory (from
the wrapper's `-print-resource-dir`; it is searched before the sysroot, so
e.g. `stddef.h` comes from there) and the host shared libraries loaded by
clang, `ld.lld` and the wrapper's `#!` interpreter (via `ldd`). Every resource
file is hashed. The wrapper's effective header search list (`-E -v`) must stay
inside that resource directory and the sysroot. All of this is measured before
and after the build and must be unchanged. Admission cannot re-hash these
unpackaged host files; it only requires that they were recorded. The record
keeps wrapper bytes, clang/lld hashes, versions and library closures, the
resource tree hashes, the header search list, the capture manifest hash and
platform, explicit
`CGO_CFLAGS`/`CGO_LDFLAGS` and Go's embedded build settings. It also records
the binary's runtime closure: PT_INTERP `/libexec/ld-elf.so.1`, exact DT_NEEDED
order and every transitive base library, with sysroot path and hash. These
libraries stay external and are not redistributed. A sysroot prefix map keeps
capture paths out of C debug info.

`-trimpath -buildvcs=false`, a forced `-a` rebuild, an explicit private
`GOMODCACHE` and `GOPROXY=off` remain. `--prepare` downloads only the selected
target dependencies there first, using the same cgo environment, so the source
closure matches. Other projects’ module caches are not inputs. The record
keeps the Go source/dependency/license closure, including runtime/cgo C files,
and the Go build ID. A Go build ID is not assumed to be a GNU note. The builder
parses the binary and never starts it.

The external operator's fresh disposable **public** key is a kernel input.
The private key stays outside the repository, package and runtime process.
A candidate public pin does not constitute external consent, endpoint
provisioning, guest attestation, a release signer or normal authority.

## Package and component checks

`package.py seal` writes one fresh immutable manifest from actual package files
and a path-to-kind JSON inventory. `package.py check` requires an independently
supplied manifest SHA256, operator public key and repository source revision;
it checks the closed tuple/policy, exact file set, bytes and digests. It rejects
extra files, symlinks, path escapes, duplicate JSON keys and mismatched identity.
This is a container check, not proof that arbitrary labelled files form a
working filesystem.

`admit.py` additionally requires the actual full linked Linux kernel, complete
configured in-tree module inventory and matching source/config/build records;
the complete FreeBSD exporter with strong production controller/bootstrap
symbols; and the actual dynamic CGO FreeBSD Go runtime. Daemon admission
requires a `homelabfs-daemon-build/2` record with cgo enabled. Version 1
records describe the CGO0 daemon and are always refused. Go's embedded build
information must show `CGO_ENABLED=1`, freebsd/amd64, `-trimpath` and the
recorded Go version. The binary must define `x_cgo_init` and the Go and C cgo
trampolines for `C.hfs_process`. Build constraints make that observer and the
nocgo stub mutually exclusive, and the recorded source closure must contain
`process_freebsd.go`/`.h` but not `process_freebsd_nocgo.go`. PT_INTERP must be
`/libexec/ld-elf.so.1`. DT_NEEDED must equal the recorded list exactly. The
recorded transitive closure must be fully reachable, and every library and the
loader must match the packaged sysroot capture, whose hash is in the record. A
packaged copy of the cc wrapper must match its recorded hash. The admission
refuses a stripped binary, a CGO0 binary, a foreign loader, extra or missing
DT_NEEDED entries and any sysroot hash mismatch. It distinguishes source-owned
FreeBSD inputs from exactly hashed installed **binary sysroot** inputs. OS
version strings cannot supply invented source ancestry for installed libraries.
Neither successful verifier changes installed/booted/native acceptance to true.
The complete package must first exist before this verifier can pass.

`native_bundle.py` retains the entire selected native source and complete
upstream notices, including per-file license text. Admission expands this
bounded archive and checks every source hash against the actual native build.
The original archive remains pinned by URL, commit and captured hash; its first
capture was explicitly TOFU, not a previously published checksum. Installed
sysroot/runtime libraries are measured external inputs and are not bundled.

`assemble.py --package ABS --evidence-root ABS --operator-public HEX
--physical-bytes N` consumes completed component outputs and retained proof
records. It never substitutes successful object tests for full builds. It
copies the recorded cc wrapper to `inputs/build-recipes/freebsd-cc` and the
sysroot `capture.json` to `inputs/freebsd-cgo-sysroot-capture.json` after
checking their recorded hashes. Both daemon recipes (`daemon.py`,
`daemon_cgo.py`) must match the retained builder bindings. The
recorded repository revision is the actual Go builder's baseline; the owned
source changes and new recipes have separate hashes and retained bytes. The
baseline alone does not claim to contain those changes.

`check_candidate.py` exercises the real assembled package and mutations of a
private copy, including source/patch disagreement, old features, foreign ELF,
false rebuild evidence and authority claims. Daemon cases cover a real
`CGO_ENABLED=0` daemon supplied read-only via `--cgo0-daemon`, a CGO0 record,
the nocgo stub in the source closure, renamed observer symbols, and a foreign
loader. They also cover extra or missing DT_NEEDED, a sysroot library hash
mismatch, an unlinked capture, unrecorded clang resource headers or tool
library closure, and a foreign cc wrapper. It restores the copy and rechecks
both it and the immutable original. Small unit fixtures cover parser boundaries;
they are not component or runtime acceptance evidence.

The package includes every configured module. The later installed manifest must
separately select the exact actual loaded subset, with immutable absolute paths,
file hashes and GNU build IDs. The existing controlled runtime installed probe
requires equality with the complete live `/proc/modules` inventory and checks
kernel notes, boot/provider nonce and all-domain scope/protocol state. Packaging
all drivers is not permission to ignore unknown or mismatched loaded modules.

## Native build and placement boundaries

Native FreeBSD source preparation/full bhyve build must use one fresh private
Paul-owned `/var/tmp` root and the exact reviewed source/dependency closure.
No buildworld, global source tree, system package installation, privilege or VM
operation is needed or authorized. The native guard must constrain one CPU,
512 MiB **aggregate descendants**, 20 minutes per stage, the same global 8 GiB
local-plus-remote disk bound, and the exact current VM/process invariant. The
configured 12 GiB Rocky plus 3 GiB host reserve leaves only about 738 MiB on
f3; a 2 GiB compiler is inadmissible despite a transient free-page sample.
Exact native commands/path/guard need coordinator review before remote writes.

Guard recipe change (7e4, 2026-11-20): every native build up to xz3-r14 ran
`native_guard.py` `228c91f3…` (recorded as `native_guard_v3.py` in the
evidence bindings). Its disk walk failed closed when make renamed a temporary
object mid-walk, which stopped xd4's first second-build attempt
([r14 evidence](evidence/xz3-20261119-r14/README.md)). The current recipe,
`34ddf37c98e4f634ada902fed708ec9dc3ec49baa3ec1f764017d0140d49b2ea`, counts
an entry that vanished during the walk as 0 bytes and still fails closed on
every other walk or `lstat()` error. The next native build stages and binds
this new hash; `assemble.py` compares the guard against that build's own
bindings. Historical evidence keeps `228c91f3…` unchanged. Consequence:
`assemble.py` at this revision refuses to assemble a candidate that reuses
the xd4 exporter `2fd7e32f…` through its native build records, because those
bindings still name `228c91f3…`. Copying the packaged files byte for byte
from the previous package (as r15 and r16 did) does not avoid this:
`copy_native_inputs` still reads the guard binding from the reused
`native-final-source-and-first-seal.json`, as the r17 rebuild for zq3-r17
found at `3430758`. r17 therefore rebuilt the exporter on f3 under
`34ddf37c…`, which reproduced `2fd7e32f…` byte for byte
([r17 evidence](evidence/xz3-20261120-r17/README.md)); later candidates can
reuse it through that build's records, as the r18 rebuild for zq3-r18
did at `633509e` ([r18 evidence](evidence/xz3-20261121-r18/README.md)) and
the r19 rebuild for zq3-r19 at `e160370`
([r19 evidence](evidence/xz3-20261121-r19/README.md)) and the r20 rebuild
for zq3-r20 at `d71ae02` ([r20 evidence](evidence/xz3-20261122-r20/README.md)).
The r21 rebuild for zq3-r21 at `91b9ee1` rebuilt the exporter on f3 under
`34ddf37c…` again, because 9h4 changed the owned lib9p sources (`368a021d…`,
[r21 evidence](evidence/xz3-20261123-r21/README.md)). The second r21
rebuild at `3081d31` rebuilt it again for s64 `_args` and the hh4 ABANDON
forwarder in `hfs9p.c` (`8cadae40…`,
[evidence](evidence/xz3-20261125-r21/README.md)). The r22 rebuild at
`de9df35` reused that exporter through its records
([r22 evidence](evidence/xz3-20261126-r22/README.md)).
Within one sample the walk can still
miss a file renamed into a directory it has already passed; the guard
samples repeatedly.

Guard memory rule change (4u4, Paul's decision 2026-12-05): in every
sample, the guard counts free pages (`vm.stats.vm.v_free_count` × page size)
**plus reclaimable ZFS ARC** against the unchanged 3 GiB + 512 MiB floor
(the 3 GiB nonbuilder host reserve plus the 512 MiB builder bound).
Reclaimable ARC is `kstat.zfs.misc.arcstats.size` −
`kstat.zfs.misc.arcstats.c_min`, clamped at 0, because FreeBSD shrinks the
ARC under pressure down to `c_min`. All five values come from one
`sysctl -i -e` call; when ZFS is not loaded both ARC OIDs are absent and
reclaimable ARC is 0; one ARC OID without the other, a missing page OID or
any non-decimal value is refused. Inactive pages are recorded, never
counted. Before 4u4 free pages alone had to cover the floor: on f3 the
9.8 GB ARC takes free pages within a second of any write, so r29's guarded
exporter build was refused twice and once stopped 1.7 s into copying the
366 MB archive (free 4.42 → 3.52 → 3.17 GiB). Each sample's
`physical_observation` and, for a memory refusal, the receipt's
`memory_refusal` record `free_pages`, `inactive_pages`, `arc_size`,
`arc_c_min`, `reclaimable_arc_bytes` and the counted total
`counted_free_bytes`. The recipe is now
`e8d1b04e9fad67d70ec50a0fadd63f04a064c0d7c38cdc1ebefb6f46004f0193`; as
with 7e4, `assemble.py` refuses a candidate that reuses a native build bound
to `34ddf37c…`, so the next exporter build must run under the new hash.

`proposal.py --physical-bytes N` emits inert memory arithmetic. Adding
`--package ABS --operator-public HEX` pins the actual component artifacts to an
inert installation envelope, with proposed time/disk limits and a private host
staging prefix. Its execution authority remains false. Its alternative
requires a separately approved clean shutdown/RAM change/boot window, with
native guests stopped. It retains the full 4 MiB canary and 2 GiB signed guest
ceiling, funds the separate 1 GiB C8 mmap/serializer ownership in addition to
652 MiB transport arenas, and includes service/recovery, actual provider copies,
controller/exporter and guest owners. Arithmetic fit never admits actual memory
pressure, allocator peaks, PTE/TLB behavior, source/drain progress or a VM plan.

C10 readiness still requires one actual VM/boot/process/endpoint, all pending
devices and exact signed scope inventory, fd6 HSB1/fd7 parent, strong startup
once, all HSM5 device claims, protected funded HELLO and fresh measurements.
C9 restoration remains limited to the same surviving owner/current cut;
replacement FUSE/exporter and guest RESUME remain blocked. `zq3` owns actual
single-node deployed acceptance; later `tr3` release packaging is independent.
