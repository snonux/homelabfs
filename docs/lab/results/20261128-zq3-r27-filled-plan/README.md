# zq3-r27 filled run inputs (2026-11-28)

[Run sheet](run-sheet.md) · [Pins](pins.json) · [Phase 1 facts](facts/) ·
[Run plan](../../zq3-run-plan.md) · [zq3-r26 fill](../20261128-zq3-r26-filled-plan/README.md) ·
[zq3-r26 record](../20261128-zq3-r26/README.md) ·
[r27 candidate](../../../../tools/integration/artifacts/evidence/xz3-20261128-r27/README.md) ·
[`hfs_fdattr`](../../../../tools/lab/retained9p/README.md#hfs_fdattr-mounts-bl4-s64)

These are the exact run inputs for `zq3-r27`, the twenty-seventh attempt of
zq3: Phases 0 and 1 of the [run plan](../../zq3-run-plan.md) only. They were
generated on the workstation with the committed tools at `main` `a10730c`
(the r27 candidate merge). They mirror the
[zq3-r26 fill](../20261128-zq3-r26-filled-plan/README.md). zq3-r26 ran on
2026-11-28: Phases 0 to 9 passed, and with hp4 T1 passed every probe
syscall and every retention `lstat` (no charge-pressure round ran at all,
R25-1 fixed). Then the inventory's `os.listdir` of the leaf, the first
READDIR through an hfs mount in any zq3 run, failed `EACCES`: m0 logged
`blocked by malformed READDIR page on READDIR (-71), exporter ERROR -`
(R26-1). Task zp4 proved the cause from the forwarder's retained reply: the
host's READDIR Result carried four well-formed entries but `"attributes":
null`, and the guest's `hfs_iterate` decodes the listed directory's
attributes before any entry. Phase 11 and 12 were clean.

**Run timing.** The facts are of **2026-11-28 14:28:45Z**, taken after that
day's nightly dnf run had stamped (`2026-11-28`, 00:55:05 EET = 22:55:05Z on
2026-11-27; it installed nothing, and no nightly has run since, so #69 is
still the newest transaction). **The run may happen today, 2026-11-28,
without a refresh**, provided Phase 5 starts no later than **21:25 UTC**
(the N1 gate's latest start) and the run ends before **tonight's 22:55 UTC
dnf run** (cutoffs: no new case or step after 22:15 UTC, fallback 22:35
UTC, guest poweroff before 22:45 UTC). Phase 0's recheck and the run's own
Phase 1 still come first. **On any later day, a run-day refresh comes
first**, as zq3-r23's (`78397a0`), after that day's 22:55 UTC dnf run has
stamped. The N1 gate refuses a Phase 5 start sooner than 35 minutes after
that run; do not start Phase 2 before then either. See
[Run-day refresh](#run-day-refresh-a-later-run-day-only).

The changes are:
- the run ID (`zq3-r27`) and the native guard root
  `/var/tmp/hfs-20261128-zq3r27-fdq` (fill date 2026-11-28);
- the **r27 candidate `63b9060b…`** (built from `0795549`, the zp4 merge,
  which is also the repository baseline; no
  `inputs/repository-changes.patch`):
  - **a NEW CGO daemon** `3e7dc2a2…` (zp4: `observeView` sets a READDIR
    result's `Attr` to the listed directory's attributes from the same cut,
    and `guestbridge.result` refuses a READDIR outcome without them, or
    with another object's, as IO before anything is protected; hp4's
    per-ticket VIEW_RETIRE rule stays). It has not been checked on f3, so
    **Phase 4 step 1a must qualify it**; the guard's `--runtime-sha256`,
    the bootstrap `runtime.sha256`, both candidate file lists, the staged
    f3 list and `sh/p4-observer.py` pin it;
  - **new window artifacts** built with it from `0795549`: test binary
    `0ca744a0…`, helper `972428f0…` (inspector = the daemon `3e7dc2a2…`);
  - **the guest kernel, byte-identical to zq3-r26's** (build ID
    `899cc101…`, bzImage `8515701f…`, vmlinux `cefad6e3…`, System.map
    `d1ec01e8…`, config, Module.symvers and the five modules): it was
    rebuilt with yp4's `kernel.py`, and only the package's `build.json` (the
    recipe hash) and `clean-repro.json` changed. **The kernel plan was
    regenerated** because it names the manifest; every kernel and module
    hash in it keeps its r26 value;
  - **reused byte for byte from `80cd01bb…`:** the exporter `8cadae40…`
    (the runtime config's `Exporter.SHA256` stays);
- **`hfs_fdattr` stays enabled** (decision below);
- `hfs-runtime-prep` and the signer rebuilt at `a10730c` with go1.27.4
  (they link `internal/fsservice` and `internal/guestbridge`, which zp4
  changed);
- a regenerated bundle (new sessions), argv record (the UEFI vars changed
  with zq3-r26's Phase 12 start), Rocky kernel plan, batch plan, bootstrap
  plan, staging tarballs, window pins and helper pins;
- re-pinned tools: `controller.py` `466fd5dc…` and `rocky_kernel.py`
  `36d99cf4…` (admit only `63b9060b…`; `80cd01bb…` is refused as
  superseded: "use the r27 rebuild (63b9060b)"). `guest.py` is unchanged
  (`e436ae72…`, the batch `probe_sha256`). `git diff 31d08d9 a10730c --
  tools/lab docs/lab/zq3-fdescfs-window internal/runtimeprep/testdata`
  changed nothing else that runs (the window `pins.json` and
  `build-record.json`, the window build recipe's default candidate, a
  README and tests);
- Rocky's new incarnation, from zq3-r26's Phase 12 start: PID `98423`,
  lstart `Sat Nov 28 10:38:08 2026` UTC, boot ID
  `38450180-2bc4-432c-b17f-bc507d1f543e`, in `NG`, `p5-recheck.py` and
  `p5-estimate.py`;
- the f3 modules left loaded by zq3-r26 are now ids 43 (`fdescfs.ko`) and
  44 (`fusefs.ko`): **Phase 1a runs**;
- `sh/n1-gate.py` still expects **#69** (2026-11-27 00:55), the fill's
  facts' newest transaction;
- **finding rules:** the gn4 and hp4 rules are kept (the guest log lines
  did not change): any `view retire` errno other than 0 or -11 is a
  finding, a control-lane `view retire -11` in T1 followed by `charge
  still failed after the retry` is R25-1 again, and `charge still failed
  after the retry` is always a finding. **New for zp4:** T1's retention
  inventory `listdir` is now **expected to pass**; **any `malformed
  READDIR page` guest line is a finding (R26-1 again)**, and so is **a
  READDIR the new host-side refusal answered** (below: it shows as an open
  READDIR claim at stage `PREPARING` and a guest `QUERY timeout on READDIR
  (-110)` block line, not as a `-71`). The 9n4 rules are kept;
- **the R25-2 lesson as commands (the zq3-r26 fill review):** the
  case-failure block's second owner snapshot, its check (`rc` recorded in
  a file, then `tar -tf`) and its one read-only retry are now Phase 10
  block 2b, between BEGIN/END markers, so the dry run runs them; a
  truncated first snapshot is renamed `.partial`, and **so is a truncated
  retry**, so Phase 11 step 1a's `*owner*.tar` glob never reads either;
- **the R23-2 wait rule is kept:** no Monitor, timer or task-notification
  wakeup for any wait, gate waits included; bounded foreground loops only
  (`timeout 540 sh -c 'until <check>; do sleep 5; done'`, repeated as
  needed; never `until ! pgrep -f …`). Phase 8 block 2a (R22-2) is kept.

Unchanged: the exporter, the guest kernel bytes, the pod template's runtime
pins (no dnf run since #69), both workstation and f3 ssh pins, the spec,
the init helper, the iormesh rule and every be4 bound.

Phase 1 ran for real, read-only, over the pinned host keys only (below).
Nothing else touched a host: no staging, no write on f3 or Rocky, no
kldload or kldunload, no VM lifecycle, no key enrolment, and the operator
private key was never read (the empty `0700` `operator/` directory exists).
**No authority follows from these files:** every class A step in the
[run sheet](run-sheet.md) still needs Paul's explicit final GO, including
the Phase 1a unload and T7 (A8). **zq3 acceptance stays incomplete by
design**, because T5 does not run.

The generated inputs live in the private directory
`/home/paul/tmp/claude/hfs-xz3-20261128-r27/zq3-r27-fill` (`0700`, under the
candidate's run root). This public directory holds only public hashes,
paths, argv and the read-only facts. These stay private and are never
committed:
- the per-session keys;
- the runtime config, which holds host receipt private keys;
- the staging tarballs that contain it.

## The `hfs_fdattr` decision

The retained9p README's
[`hfs_fdattr` section](../../../../tools/lab/retained9p/README.md#hfs_fdattr-mounts-bl4-s64)
sets the rule: the option is never implied, a plan asks for it, and only a
candidate in `controller.FD_ATTR` may. `FD_ATTR` now holds exactly
`63b9060b…`, whose guest kernel, exporter and daemon all carry s64. In
zq3-r21 to zq3-r26 both mountinfo rows showed the option once, right after
`cache=mmap`, and T1's fd-based `fstat`, `fchown` and `fchmod` returned 0.
zp4 did not touch the fd-attribute path (`hfs_fdattr` changes only the
GETATTR/SETATTR args, and R26-1's READDIR args do not change under it). So
**this run keeps it enabled**:
- **batch template:** `"fd_attr": true` at the top and in each of the four
  requests (release and step requests copy it);
- **bootstrap plan**, all three fields together (nl4):
  - `fd_attr_candidate_sha256` `63b9060b…`;
  - `fd_attr_candidate_manifest`
    `/home/paul/tmp/claude/hfs-xz3-20261128-r27/package/manifest.json`,
    read under that digest: its daemon is `runtime.sha256` (`3e7dc2a2…`)
    and its exporter the runtime config's `Exporter.SHA256` (`8cadae40…`);
  - `fd_attr_kernel_plan`, this fill's `kernel/rocky-kernel-plan.json`,
    read under `kernel.plan_sha256`; its `manifest_sha256` is the same
    candidate;
- **mounts:** `cache=mmap,hfs_fdattr`. Each mountinfo row must show
  `hfs_fdattr` once, right after `cache=mmap`;
- **T3** adds the VM-only s64 peer-rename guard: `stat` of the old name
  through m0 must fail `ENOENT`. It has not run for real yet.

Checked locally:
- `bootstrap.py check` passes the filled plan. It refuses:
  - a plan without `fd_attr_kernel_plan` (closed keys);
  - the r26 manifest `80cd01bb…` (superseded);
  - zq3-r26's kernel plan (its bytes differ from `kernel.plan_sha256`:
    same kernel, other manifest and run ID);
  - a missing manifest file;
  - the r26 hp4 daemon `024528a4…`, the r25 gn4 daemon `43414d7f…`, the
    r23/r24 km4 daemon `43238fe9…` and the r21/r22 daemon `c7b89648…` as
    `runtime.sha256` (not the candidate's daemon).
- `controller.py check` passes a zero-ID copy of the batch. It refuses:
  - `fd_attr` false;
  - a request without `fd_attr`;
  - requests with it under a plan without it;
  - the r26, r25, r24, r23, r22, second r21, first r21 and r20 candidates
    (superseded: "use the r27 rebuild (63b9060b; …)").
- The sheet dry run's `fill_plan.py batch` fills `fd_attr: true`. On a
  synthetic READY run whose mountinfo rows lack `hfs_fdattr` it refuses:
  "bootstrap plan names fd_attr candidate 63b9060b… but its mounts do not
  show hfs_fdattr".

## How a host-refused READDIR shows (zp4)

zp4's second half is a refusal: `guestbridge.result` answers IO for a
READDIR outcome whose directory attributes are missing, are not a
directory's, or name another object than the listed one
(`readdirEntries`, `internal/guestbridge/result.go`). With the observation
fix it should never fire, but if it does it must be recognised. Read from
the code at `a10730c` (not seen on a real run):
- in the private controlled provider (zq3's profile), the bridge's result
  is computed while the provider projects the plan
  (`controlledvalidation.projectPlan` calls
  `guestbridge.prepareValidationResult`), **after** the claim was marked
  `PREPARING` and **before** any plan, outcome, snapshot or fence is
  protected. An IO there is returned as an execution error; the bridge
  still answers the CALL `ADMITTED`/`OK` (`executeCall`), and the a84
  refusal trace skips the claim because it is no longer never-prepared;
- every QUERY resume then meets a stage other than `UNPREPARED`
  (`planAndProtect` answers WouldBlock), so the claim **never becomes
  TERMINAL**;
- **host records:** the READDIR claim stays open in the m0 (or m1)
  provider ledger: the OBSERVE claim summary shows `Open` ≥ 1, the claim's
  stage `PREPARING`, no a84 refusal class, and `runtime.stderr` stays
  empty (no fence). zq3-r26's claim #166 was `TERMINAL` instead;
- **guest log:** the READDIR's QUERY polls get no TERMINAL answer until
  the 30 s reply deadline, so the session blocks with **`blocked by QUERY
  timeout on READDIR (-110), exporter ERROR -`** and the `listdir` fails
  `ETIMEDOUT` (later calls `EACCES`/`EHOSTDOWN`). It never shows as the
  `-71` `malformed READDIR page` line, and the exporter sends no ERROR.

The run sheet's Phase 10 finding rules and the run log template say to
record the READDIR claim's number, status and stage from the failure
OBSERVE and the owner snapshots.

## Phase 1 facts (2026-11-28 14:28:45Z)

Read-only, one bounded batch per host, stdout and stderr kept apart:
- `ssh -F /dev/null` with `StrictHostKeyChecking=yes`, no global
  known_hosts, `BatchMode`;
- f3 with `docs/lab/f3-host-known_hosts` (alias `f3`);
- Rocky through f3 with `docs/lab/rocky-known_hosts` (alias `rocky`).

The only `doas` commands were `vm list`, `ls /dev/vmm`, `test -e` and
`host.py facts` from stdin. The Rocky batch also covered `dnf history info
last` (still #69), `needs-restarting -r`, `systemctl is-system-running` and
the boot list.

**f3:**
- boot `1794574308`, unchanged since Paul's 2026-11-13 reboot;
- `vm list`: `rocky` Running (PID 98423); `freebsd`, `hfs-test0..2` and
  **iom1, iom2, iom3 Stopped**; no iormesh k3s VM listed; `/dev/vmm` holds
  only `rocky`; `vm-public` members `tap0`, `re0`. The iormesh session
  messages before it starts one; the sheet never touches them;
- swap 0 used;
- memory (a record only, not a headroom judgement; Rocky up 3.8 hours):

  | Item | Value |
  |---|---|
  | physmem | 16,879,837,184 |
  | free | 961,751 pages, 3.94 GB |
  | inactive | 1.73 GB |
  | active | 0.29 GB |
  | wired | 10.50 GB |
  | ARC | 9.56 GB (`c_min` 0.53 GB) |

- `fdescfs.ko` (id 43) and `fusefs.ko` (id 44) still loaded, left by
  zq3-r26, with no fuse/fdesc mount: **Phase 1a runs**;
- the r27 paths are absent (guard root `hfs-20261128-zq3r27-fdq`);
- the PoC share is present, zroot is ONLINE with 341G free, and
  `/usr/bin/ssh` is `6a9e5573…` (unchanged, F1 holds);
- launch facts:
  - **UEFI vars `7c270026…`** (new: zq3-r26's Phase 12 start changed them;
    `44770067…` at the zq3-r26 fill);
  - `rocky.conf` `c101adf1…`, vm-run `43753bc8…` and firmware
    `6b48e967…`, all unchanged;
  - `tap100` is free.

**Rocky:**
- **runs the stock `5.14.0-741.27.1.el9_9.x86_64`**, which is also the
  grub default and `saved_entry`; `next_entry` is empty: **no kernel
  split**. Grub entries: 7.0.3 elrepo, 6.1.190 elrepo, 741.27.1, 741.24.1,
  741.22.1, rescue (byte-identical to zq3-r26's facts);
- PID `98423`, lstart `Sat Nov 28 10:38:08 2026` UTC, boot ID
  `38450180-2bc4-432c-b17f-bc507d1f543e` (zq3-r26's Phase 12 incarnation,
  as expected), up 3:50; systemd `running`;
- Enforcing, no `/.autorelabel`, no `hfs-xz3` file in `/boot`, no
  `/etc/homelabfs`;
- `authorized_keys` `e08542dc…` (one line), python3.9 `729ac37f…`;
- the zq3-r1 to zq3-r26 leftovers under `/root` and `/var/tmp` (evidence),
  no zq3-r27 path.

**Rocky's upgrade:**
- clock `Europe/Sofia (EET, +0200)`, synchronized;
- stamp `2026-11-28` (00:55:05 EET); newest dnf transaction still **#69**
  (2026-11-27 00:55, Upgrade, 2 packages: `rsync-3.2.7-4.el9_9` and
  `libgs-9.54.0-20.el9_9.1`): the 2026-11-27 22:55 UTC nightly run
  installed nothing; the next run is at 22:55 UTC today. **No #70**;
- `needs-restarting -r` is clean; the hourly ticks only log the deferred
  reboot;
- the pod runtime equals zq3-r26's (podman `8d94a8fb…` `5.8.5-5.el9_9`,
  crun, conmon, seccomp; `rocky-pod-runtime` byte-identical), so **the pod
  template's pins are unchanged**.

The public [facts/](facts/) holds the f3 launch facts, the Phase 1 batch
and network/modules, and Rocky grub, pod runtime, upgrade, dnf #69 (with
`needs-restarting` and the boot list) and uptime. The Rocky Phase 1 batch,
the stderr files and the f3 ssh hash line stay in the private fill.

## Run-day refresh (a later run day only)

**N1:** the gate computes the times on the run day; the bounds are always:

| Bound | Time (UTC, run day) |
|---|---|
| Earliest Phase 5 start (35 min after the 22:55 UTC dnf run of the evening before; the gate refuses sooner, and Phase 2 does not start before then either) | 23:30 the evening before |
| Latest Phase 5 start | **21:25** |
| No new case or step after | 22:15 |
| Fallback (observer removal and poweroff at once) | 22:35 |
| Guest poweroff before | 22:45 |

`n1-gate.py phase1` reports `dnf_unchanged: true` on the facts (#69), and
the fixed-time tests show the real 14:28Z records give GO at 14:40Z and
21:25Z, STOP at 21:26Z and STOP on any later day (fresh Phase 1 required).
**A run on 2026-11-28 needs no refresh.**

On a later run day, after that day's nightly dnf run has stamped, before
any class A step:
1. **Phase 0 block** of the sheet (pins, argv verify, `check-argv`,
   `bootstrap.py check`, workstation ssh) and `git diff --stat a10730c
   <main>` over the tools (must be empty or tests/docs only).
2. **Fresh read-only Phase 1 facts** (the sheet's Phase 1 block, or the
   fill's collector), compared with the 14:28Z facts:
   - **Rocky's running kernel must equal the grub default, both stock.** If
     the nightly dnf installed a new stock kernel as the default while
     Rocky still runs `741.27.1` (the N1 kernel split): **STOP and report.**
     Paul must approve a Rocky maintenance reboot into the new default (as
     on 2026-11-26 06:46Z), and the reboot means a refill (kernel plan stock
     default, UEFI vars, argv record, bundle and sessions, Rocky PID/lstart
     in `NG` and the Phase 5 helpers, staging);
   - a new transaction (#70 or later) that changed nothing pinned: refresh
     `sh/n1-gate.py`'s expected transaction and the sheet's N1 lines (the
     gate does not read it, so this is a record fix). Changing
     `sh/n1-gate.py` also means updating its hpin in `session.sh`, then
     `session.sh`'s pin in the Phase 0 `sha256sum` list and in `pins.json`
     (hpin refuses a stale pin, so a missed step fails closed);
   - a changed pod runtime: refill the pod template;
   - any Rocky restart (new PID, boot ID or UEFI vars) or f3 reboot: refill
     (an f3 reboot also unloads both modules, so Phase 1a changes);
   - **every iormesh VM Stopped and `/dev/vmm` = `rocky`**; if one runs,
     the run waits and the orchestrator coordinates with the iormesh
     session;
   - swap 0 used (no Phase 0b).
3. Paul's final GO on the (refreshed) sheet; the operator key is copied
   then.

## Inputs

| Input | Value |
|---|---|
| Candidate | r27 rebuild: manifest `63b9060b…`, package `/home/paul/tmp/claude/hfs-xz3-20261128-r27/package`, source checkout and repository baseline `0795549` (no `inputs/repository-changes.patch`) |
| New bytes | CGO daemon `3e7dc2a2…`; window artifacts `0ca744a0…`/`972428f0…` |
| Same bytes as zq3-r26 | the guest kernel (bzImage `8515701f…`, vmlinux `cefad6e3…`, build ID `899cc101…`, System.map `d1ec01e8…`, config `692ed3fa…`, Module.symvers `b68cf94a…`, the five modules and `modules.*`); exporter `8cadae40…`; the init helper `8c02b98f…` |
| Lab tools | re-pinned (`git diff 31d08d9 a10730c -- tools/lab docs/lab/zq3-fdescfs-window internal/runtimeprep/testdata`): `controller.py` `466fd5dc…` and `rocky_kernel.py` `36d99cf4…` (admit only `63b9060b…`; `FD_ATTR`); the window `pins.json` (the three artifact pins) |
| Unchanged tools | `guest.py` `e436ae72…`, `bootstrap.py` `b8714120…`, `bootstrap_remote.py` `5155ff08…`, `fill_plan.py` `1a32774d…`, `correlate.py` `d20f9753…`, `pod_fixture.py` `7c1e545f…`, `argv.py` `940d4787…`, `guest-lock-probe.py` `fd439897…`, `pod_workload.py` `c714370f…`, `observer.py` `2e1449dd…`, `observer_key.py` `cd7f38c2…`, `host.py` `738e1ca5…`, `host_snapshot.py` `b29ffed2…`, `fdescfs-window.py` `b00b19d1…`, `fdescfs-window-plan.py` `56ef5bb4…`, `runtime-guard.py` `fece96b3…`, native test guard `576d802a…`; every staged copy is re-hashed against main by `build-stage.sh` |
| Runtime spec | `internal/runtimeprep/testdata/zq3-spec.json` at `a10730c`, unchanged since `95f6d84` (exporter `8cadae40…`, `ControlTickets` 24). `make-spec.py` changes only the run ID and the operator key path |
| Facts | 2026-11-28 14:28:45Z (stamp `20261128T142845Z`), above |

## Prep compatibility with the candidate daemon

`hfs-runtime-prep` and the signer are built from `a10730c`; the daemon from
`0795549`. `git diff 0795549 a10730c -- internal cmd go.mod go.sum` touches
only `internal/guestbridge/README.md` (no Go source), so the prep code is
exactly the candidate daemon's (including the zp4 `fsservice`/`guestbridge`
changes both tools link).

The generated `generation.json`, `request-template.json` and
`volume-init.json` have exactly zq3-r26's key structure.
`runtime-config.json` differs only in its session-UUID map keys, and its
`Exporter.SHA256` is `8cadae40…`. `argv.py verify` and
`hfs-runtime-prep check-argv` pass. **No format change: no stop.**

## What was generated

| Step | Result | Key hashes |
|---|---|---|
| Tools | **Rebuilt** at `a10730c` with go1.27.4-X:nodwarf5 (`-trimpath`, CGO, VCS stamps, unmodified private clone, `vcs.modified=false`); a second build of each, forced with `-a`, gave the same bytes | prep `3be86b88…`, signer `43e6bf99…`, helper `8c02b98f…` |
| 1. Bundle | `hfs-runtime-prep generate` from the committed spec (`make-spec.py`); the spec equals zq3-r26's renamed | spec `b48a083b…`, request template `4ac1609c…`, runtime config `f02efed8…`, volume-init `900128ac…`; volume `2cf70f41-…`; sessions hfs0 `e13fba3f-…`, hfs1 `b9616211-…` |
| 1. Argv | `argv.py generate` from the 14:28:45Z launch facts (sessions, `tap100`), then `argv.py verify` **pass** and `hfs-runtime-prep check-argv` **pass** | record `99625ff8…`, args `4ee41f9d…`, vars `7c270026…`, exporter `8cadae40…` |
| 2. Kernel plan | `rocky_kernel.py plan` at main, stock default `/boot/vmlinuz-5.14.0-741.27.1.el9_9.x86_64`. Against zq3-r26's plan only `manifest_sha256` and `run_id` differ (every kernel and module hash equal). The r26 package `80cd01bb…` is refused ("superseded xz3 candidate manifest; use the r27 rebuild (63b9060b)") | plan `7be68185…`, build ID `899cc101…` |
| 3. Batch template | Derived from zq3-r26's by `derive-templates.py`: run ID, fill path, sessions, candidate `80cd01bb…` → `63b9060b…`; `probe_sha256` (guest.py `e436ae72…`), ssh `d4c70b09…` and **`fd_attr` true** (plan and requests) kept and checked. be4 seconds 240/255 kept (checked); **T5 stays deferred** with the r9 reason. `check` refuses the template as designed; a zero-ID copy **passes**; the refusals are listed in [pins](pins.json) `controller_batch.synthetic_checks` (the r26, r25, r24, r23, r22, r21, first-r21 and r20 candidates superseded, zq3-r14 seconds, no deferral, `credentials` deferred, the three fd_attr shapes) | template `4e2a33c2…`, synthetic `d70b13d8…` |
| 4. Bootstrap plan | Derived from zq3-r26's: new bundle, kernel plan, `rocky_kernel.py`, prep and the three fd_attr fields; **`runtime.sha256` → `3e7dc2a2…`** (checked against the package); `bootstrap_remote.py` and the ssh pins unchanged. The unfilled template refuses (`observer.ssh_sha256: SHA256 hex`); **F1 filled now** with `fill_plan.py bootstrap` from the 14:28Z f3 `sha256 -r /usr/bin/ssh` line (`6a9e5573…`, unchanged), then `bootstrap.py check` **pass** | template `06c99060…`, filled plan `af3f6e80…` |
| 5. Guard argv | zq3-r26's renamed, with **`--runtime-sha256 3e7dc2a2…`** and `--disposable-validation` once, last; equal to `bootstrap.py`'s own `SshRemote.guard_argv()` (shell string and argv) and passes `runtime-guard.py`'s `parse_args` and `check_command` | `9d6a95eb…` |
| 6. Pod template | zq3-r26's `/2` template, run ID renamed, runtime pins refilled from the facts (equal to zq3-r26's), `fixture_sha256` pl4's `7c1e545f…`. The committed `pod_fixture.py` accepts it and refuses the malformed variants and zq3-r20's fixture pin. **Expected rootfs manifest `34a71569…`** (an expectation, not a pin) | pod template `a1e7859a…` |
| 7. Lock-probe templates | zq3-r26's, run ID renamed (150/240); the filled requests pass `validate_request`, case 151 refuses | m0 `b6d0c05b…`, m1-T8 `f69005a9…` |
| 8. Staging | `build-stage.sh`: 17 f3 and 18 Rocky files, two deterministic tarballs (a second tar run gave the same hashes); a verification extract matched all 35 hashes; the f3 tarball holds only `0/0` entries, modes `0700`/`0500`/`0400`, no parent entry; extract deleted. Against zq3-r26: f3 daemon, `controlledruntime.test`, `fdescfs-namespace`, argv record, volume-init and runtime config; Rocky plan and `rocky_kernel.py` changed (the bzImage, System.map, config, the modules and the exporter are the same bytes) | f3 tar `60d0ba30…`, Rocky tar `2fe064d3…` |
| 9. Window pins | `docs/lab/zq3-fdescfs-window/pins.json` at main (the r27 rebuild moved its three artifact pins) with `zq3-r1` → `zq3-r27`; against zq3-r26's renamed exactly the three artifact pins differ, and they equal the r27 window build and package daemon. Synthetic fills (not pins): zq3-r8's real Phase 4 facts with the r27 hashes **pass**; the r26, r25, r24 (= r23), r22 (= r21), r20 or xc4 hashes **refuse** (`pinned artifact differs or missing`); facts with both modules loaded **refuse** (`fdescfs module present`): hence Phase 1a | r27 pins `8c3c6f6a…` |
| 10. Signing watcher | zq3-r26's with `D`, the comments and **the signer pin** changed; tested with a fake signer (wrong hash, command, action and repeat refused; both exact requests signed; the real pin refuses the fake binary) | `92475b18…` |
| 11. Process observer check | `sh/p4-observer.py` (**daemon pin `3e7dc2a2…`**, staged path renamed); zq3-r26's real records (pid 92299), renamed and with `3e7dc2a2…` substituted, **pass**; with their own daemon `024528a4…` they are refused for the `sha256`, unrenamed for the staged path too; the `$NG` line (Rocky PID `98423`) passes the native guard's `parse_args` and `check_request` | `be136c33…` |
| 12. N1 gate helper | `sh/n1-gate.py` with `FACTS_TOP` **#69 of 2026-11-27 00:55** (record lines updated for the 14:28Z facts and the zq3-r26 gates). Fixed-time tests on 2026-11-28: 12:30Z GO, the real 14:28Z records GO at 14:40Z and 21:25Z and STOP at 21:26Z, 21:20Z and 21:25Z GO, 21:30Z, 22:56Z and 23:10Z STOP, the next day with the old Phase 1 (synthetic or real) STOP, fresh GO, a stale stamp STOP, a fresh Phase 1 25 minutes after the upgrade STOP and 35 minutes after GO, 01:00Z GO; `phase1` true for the real facts (#69), false for #68 and a synthetic #70 (19 cases) | `7ebefd33…` |
| 13. Recall helper | `sh/recalls.py` unchanged in code; on zq3-r26's real OBSERVEs it reports 4 recalls (`RELEASE/VIEW_RELEASE`), advances 33, self_admissions 4; an existing output exits 2 | `09ca1efb…` |
| 14. Other helpers | `p5-recheck.py` and `p5-estimate.py` pin Rocky PID 98423 / lstart 10:38:08 (zq3-r26's real Phase 5 inputs: the lstart check refuses 15:50:35 and passes with 10:38:08; the estimate reproduces zq3-r26's `p5-estimate.json` byte for byte, margin +0.18 GB); `p10-requests.py` the three r27 templates; `p9-ready.py` refuses zq3-r26's real READY run (r26 socket); guard budget unchanged and retested on zq3-r26's real journal (its Phase 9 and T1 checks reproduce: they read 3494 s and 3461 s a fraction of a second into their printed second, and `--now` on that second gives 3495 s and 3462 s; every latest start GO, one second later STOP; malformed journals `rc=2`, 22 cases); `p1-f3.sh` checks the r27 paths | [pins](pins.json) `fill_helpers` |
| 15. Run sheet | [run-sheet.md](run-sheet.md): Phases 0-12 with every kept rule, the zq3-r26 run notes (R26-1, R26-2), "New for zq3-r27", the **R23-2 wait rule** (kept), **Phase 8 block 2a** (kept), the run timing (header, N1, Phase 0, Phase 1), BEGIN/END markers in all code blocks, the fd_attr expectations, Phase 4 step 1a required for the new daemon, the gn4 and hp4 finding rules (kept), **zp4's expectation** (the inventory `listdir` passes; a `malformed READDIR page` line or a host-refused READDIR is a finding, with how the latter shows), the **R25-2 owner-snapshot check as Phase 10 block 2b** (a truncated retry renamed `.partial` too), the 9n4 rules kept, the stock-kernel rule (Phase 3, 12), the iormesh rule and a run log template. `session.sh` `fcf94c52…` (hpin over 19 files) | [pins](pins.json) `fill_helpers` |

Staging recipe (both tarballs, deterministic):
`tar --sort=name --owner=0 --group=0 --numeric-owner --mtime=2026-11-28T00:00:00Z --format=gnu`.
The f3 tarball holds only `hfs-20261128-zq3r27-fdq` and
`hfs-validation-xz3/zq3-r27`, with **no entry for the existing parent**.

## Signing

As in zq3-r26: Paul delegated both signatures (A7) to Claude. In Phase 8 the
driver's stdout goes through `bin/sign_watch.py` (`92475b18…`). The
watcher runs the signer (`43e6bf99…`) only if:
- the printed command is exactly one of the two below;
- the request file's SHA256 equals the printed `request_sha256`;
- each command runs at most once.

Anything else is refused, and the driver then times out (fails closed):

```
/home/paul/tmp/claude/hfs-xz3-20261128-r27/zq3-r27-fill/bin/hfs-retained9p-operator enroll --request /home/paul/tmp/claude/hfs-xz3-20261128-r27/zq3-r27-fill/bootstrap-run/work/enroll-request.json --output /home/paul/tmp/claude/hfs-xz3-20261128-r27/zq3-r27-fill/bootstrap-run/work/signer-enrollment
/home/paul/tmp/claude/hfs-xz3-20261128-r27/zq3-r27-fill/bin/hfs-retained9p-operator bind --request /home/paul/tmp/claude/hfs-xz3-20261128-r27/zq3-r27-fill/bootstrap-run/work/bind-request.json --output /home/paul/tmp/claude/hfs-xz3-20261128-r27/zq3-r27-fill/bootstrap-run/work/signer-binding
```

The operator key goes to the bundle's path
`/home/paul/tmp/claude/hfs-xz3-20261128-r27/zq3-r27-fill/operator/operator-signing-key`
before the run (the empty `0700` directory exists; Paul's GO decides the
copy). Nothing in the fill read it.

## Run-time fills

As in the [zq3-r26 fill](../20261128-zq3-r26-filled-plan/README.md#run-time-fills),
with these values changed:

| Fill | When and source | Used by |
|---|---|---|
| N1 | Phase 1 (today, or fresh on a later day): `n1-gate.py phase1` expects **#69** (a newer transaction without drift means refreshing the helper, see above); the running kernel must equal the grub default **`741.27.1`** | Phase 1 Rocky gate, Phase 3 install, Phase 5 go/no-go, T7 |
| D1 | **D1-a, Phase 1a**: both modules are loaded (14:28Z: ids 43 and 44) | Phase 4 step 0 window plan fill |
| F1 f3 `/usr/bin/ssh` SHA256 | **filled at fill time** (`6a9e5573…`, from the 14:28Z fact); Phase 4 step 0 rechecks it | bootstrap `observer.ssh_sha256` (plan `af3f6e80…`) |
| F3 pod rootfs manifest digest (`PM`) | Phase 3: expect `34a71569…`; any other digest is explained before `build` | `build`, T7 request |
| F3a process observer record | Phase 4 step 1a; **pass required** for the NEW daemon `3e7dc2a2…` (not yet checked on f3) | go/no-go before setup |
| F11 Rocky PID and lstart | **fixed** from the 14:28Z facts (`98423`, `Sat Nov 28 10:38:08 2026` UTC; boot ID `38450180-2bc4-432c-b17f-bc507d1f543e` copied from the facts file) | native guard host profile, Phase 5 recheck |
| F21 swap | **No Phase 0b**: swap 0 at the facts; Phase 1 requires 0 used (else stop and ask Paul); Phase 6 requires swap unused | Phase 1, 5, 6 |
| F24 `hfs_fdattr` | **filled at fill time** in both plans (above); Phase 8's mountinfo rows and the batch fill check it at run time | Phase 8 mounts, batch fill, T1-T4, T9-T11 |

## Expectations

- **Through Phase 9 as in zq3-r26**, with `hfs_fdattr` on both mounts and
  Phase 9 within 5 minutes of READY (block 2a); **Phase 4 step 1a passes
  for the new daemon `3e7dc2a2…`**; the exporter `8cadae40…` launches
  cleanly.
- **T1 should pass:** with zp4 the host's READDIR page carries the listed
  directory's attributes, so the retention inventory's `os.listdir` of the
  leaf returns the payload names; everything zq3-r26 passed before it
  (every probe syscall, every retention `lstat`) passes again.
- **Then T2-T4, T6, T7, T9, T10, T11 and T8** within the guard budgets.
  None of T2-T11 has run for real. T3 adds the s64 peer-rename guard; T4
  and T11 list directories (READDIR again); T9-T11 exercise hh4 ABANDON
  and dh4 for the first time. T5 stays deferred.
- **Record:**
  - the admission timings;
  - recalls by trigger, `advances` and `self_admissions`;
  - the view controller's `Leases`/`Tickets` in the OBSERVEs around T1;
  - every guest re4/1h4/4h4/tj4/s64/hh4/6m4/km4/9n4/gn4 log line, in
    particular every `retired under charge pressure` line with its `view
    retire <errno>` and lane usage, every `charge still failed after the
    retry` line, and any `blocked by …` line with its errno;
  - every READDIR's outcome (T1's inventory, T4, T11), and for a failed
    one the claim's number, status and stage;
  - any `ENOSPC` (R21-1 to R25-1 again), `EACCES` (R20-1, or R26-1 after
    a `malformed READDIR page` line), `EAGAIN`, `EOPNOTSUPP`,
    `EKEYREJECTED`, `ESTALE` or `ETIMEDOUT` from a probe syscall or
    guest.py's retention inventory, as a finding with its named syscall
    (for a forked child the reply's `"syscall"`); a guest `blocked by
    uncertain control result on VIEW_RETIRE (-110)` line is R22-1 again.
- **What counts as a zp4 finding:**
  - a guest `blocked by malformed READDIR page on READDIR (-71)` line:
    **R26-1 again**;
  - a READDIR the host refused (an open READDIR claim at stage
    `PREPARING`, a guest `blocked by QUERY timeout on READDIR (-110)`
    line, `listdir` `ETIMEDOUT`): a finding against zp4's observation
    fix;
  - the gn4/hp4/9n4 rules are unchanged (`view retire 0` expected; `view
    retire -11` a finding only with a failed charge, R25-1 again on the
    control lane in T1; any other `view retire` errno a finding; `charge
    still failed after the retry` always a finding; `nothing freed, the
    charge fails` a finding).

Known risks, not fixed:
- **zp4's limits:** no harness runs the guest's `hfs_iterate` against a
  host-built page (the Go tests mirror its attribute checks); a READDIR
  that needs more than one page (cursor paging) has not run in a VM; a
  host-refused READDIR blocks the session after 30 s;
- **hp4's limits:** a VIEW_RETIRE range holding the GRANTED acquisition of
  a still active lease is still refused; an open dirty reservation still
  refuses domain-wide; a chain of 16 or more back-to-back observations
  sharing one lease would meet the host's Tickets bound of 16; the 178 MB
  control base is not decoded. gn4's and 9n4's limits stay;
- **ue4's other half** (retirement during a recall);
- **the daemon's first f3 run** (Phase 4 step 1a is its first check there);
- the rest of the s64 description path (T3's peer rename runs for the first
  time);
- a peer's observation in flight across a creating CALL, which still
  starts an all-domain CALL_CONFLICT recall.

**Guard budget.** Unchanged: the be4 worst cases (5025 s) do not fit the
3600 s guard, so a slow run STOPs early. Latest starts after the launch:

| Step | Latest start |
|---|---|
| Phase 9 | 52:00 |
| T1-T4 | 44:00 |
| T6 | 50:00 |
| T7 | 44:45 |
| T9 (with T10) | 38:30 |
| T10 | 48:30 |
| T8 | 46:00 |

## Phases 9-10 recheck

**Sheet dry run** (`dryrun/` in the private fill). The zq3-r26 harness ran
with the run ID renamed and the synthetic READY run's mountinfo showing
`hfs_fdattr`. It extracted 91 command lines of this sheet, from Phase 8
"After READY" to T8, plus the Phase 7 `k04` baseline and the two Phase 11
evidence lines. They ran in order under bash with:
- the real `fill_plan.py batch`, `check-retained9p.sh check`,
  `correlate.py`, `session.sh` and the `sh/` helpers;
- `controller.py` with faked guest dispatch;
- stub `f3`/`rocky` and a synthetic READY run with L = 2.

Every line passed (`HARNESS-DONE lines=91 L=2`). The filled batch plan
carries `fd_attr: true` in the plan and all four requests and names
`63b9060b…`. The case-failure block's direct OBSERVE line was run
separately against the same stub and `recalls.py` read its output. The
helper dry run had 38 cases, all as expected.

**New: Phase 10 block 2b** (`dryrun/ownersnap.py`). It extracts the
block's five lines from the sheet between their BEGIN/END markers and runs
each in its own bash, as the operator's wrapper does, against a stub `f3`
that writes a complete or a truncated owner archive. All four scenarios
end as designed (`OWNERSNAP-ALL-OK`):
- a complete first snapshot: kept, no retry;
- a truncated first snapshot (rc 1, short archive), then a complete retry:
  the first renamed `.partial`, `-2.tar` kept;
- both truncated: both renamed `.partial`, no `*owner*.tar` left;
- a complete archive with ssh rc 255: treated as failed, renamed and
  retried.

**Real-record checks** (zq3-r26's):
- `p9-ready.py` refused zq3-r26's real READY run (its control socket is
  the r26 path);
- `fill_plan.py batch` refused zq3-r26's real run for the r27 plan pin
  ("journal is not for the pinned bootstrap plan");
- `p10-admission.py` on zq3-r26's real T1 log reports `admission_ms`
  6626.9 and the failure `PermissionError` errno 13 "[Errno 13] Permission
  denied" (the inventory's `listdir`, R26-1);
- `p11-fence.py` on zq3-r26's Phase 11 evidence and on its case-failure
  inputs (`credentials-owner-after.tar`) reports `fenced: false`.

## Findings and open questions

- **Q0 N1 and the run day.** The facts were taken after the fill day's
  nightly dnf: a run today needs no refresh if Phase 5 starts by 21:25 UTC
  and the run ends before 22:55 UTC. On a later day: Phase 0 recheck and
  fresh Phase 1 facts after that day's nightly dnf has stamped; the N1
  gate refuses a Phase 5 start sooner than 35 minutes after it, and Phase 2
  does not start before then either; a kernel split (new stock default,
  Rocky still on `741.27.1`) **stops for Paul's maintenance-reboot
  approval** and a refill.
- **Q1 T5 deferred.** The run cannot complete zq3 acceptance.
- **Q2 the guard budget.** Worst cases 5025 s against 3600 s.
- **Q3 first run:** the daemon `3e7dc2a2…` (zp4). It has only builds, clean
  repros, the guest harnesses (`controlled_received --scenario both`, 21/21
  on the first try), the Go suites and offline admission behind it. The
  candidate's one `-race` run passed every package except one load flake
  in the restart fixture (`TestBarrieredTerminalRejectsIncompleteManifest/old-pending-phase`,
  task 0q4; alone it passed 3 times without and 5 times with `-race`). The
  daemon must pass Phase 4 step 1a before anything else uses it.
- **Q4 `hfs_fdattr`.** A mountinfo row without the option stops the run
  at Phase 8 (`changed`, mount kept). An errno from an fd-based call is a
  finding against s64.
- **Q5 the iormesh VMs.** The window needs iom1-3 and any iormesh k3s VM
  stopped and `/dev/vmm` = `rocky`. At the facts all were stopped; the
  iormesh session messages before it starts one. The sheet never stops or
  starts them.
- **Q6 memory.** The 14:28Z numbers are a record only. Phase 5's estimate,
  the drain and the Phase 6 bar decide at run time.
- **Q7 UEFI vars drift.** The record pins `7c270026…`. Any Rocky boot
  before Phase 7 changes it, and `host.py setup` then refuses (a
  maintenance reboot on the run day means a refill).
- **Q8 Phase 1a.** Every D1-a so far unloaded both modules; a refusal stops
  before staging.
- **Q9 the workstation ssh.** `d4c70b09…`. An openssh update before the run
  makes the batch fill refuse after READY: the Phase 0 recheck catches it
  first.
- **Q10 the pod rootfs manifest.** Expected `34a71569…` (zq3-r15's to
  zq3-r26's real digest; no dnf run since #69). Any other digest is
  explained before `build`.
- **Q11 the stock kernel.** Rocky's restored kernel at Phase 12 must be the
  stock default (`5.14.0-741.27.1.el9_9` unless a refreshed refill names a
  newer one). The custom `6.1.190-hfs-xz3` is only ever a one-shot
  `next_entry` (Phase 3 never uses `--make-default`), and U2 removes it.
- **Q12 R23-2.** The operator never arms a Monitor, timer or notification
  wakeup for a wait: bounded foreground loops decide (an N1 earliest time
  is waited out with repeated `timeout 540` loops on the clock), and block
  2a's polls start the after-READY lines at once. zq3-r24 to zq3-r26 kept
  to it. A line the shell tool moves to the background (R25-2, R26-2) is
  read from its own output file.
- **Q13 gn4 and hp4 outcomes.** `view retire 0` is expected and never a
  finding on its own; `view retire -11` is a finding only with a failed
  charge, and on the control lane in T1 followed by `charge still failed
  after the retry` it is R25-1 again; any other `view retire` errno is a
  finding; `charge still failed after the retry` (with its lane usage) is
  always a finding.
- **Q14 R25-2 owner snapshots.** Now Phase 10 block 2b: a truncated
  case-failure owner snapshot gets one read-only retry, and a truncated
  file, the retry included, is renamed `.partial` before Phase 11 step 1a
  reads `*owner*.tar`.
- **Q15 zp4 outcomes.** The inventory `listdir` is expected to pass. A
  `malformed READDIR page` line is R26-1 again; a host-refused READDIR
  shows as an open READDIR claim at stage `PREPARING` and a `QUERY timeout
  on READDIR (-110)` block line (read from the code, never seen on a real
  run).

## Local verification

At `a10730c` (an unmodified private clone of main), all passing:
- retained9p: 445 tests;
- directlaunch: 26 tests;
- `tools/lab` top level: 249 tests (3 skipped);
- `tools/integration/artifacts`: 50 tests;
- `go test -race` for `internal/runtimeprep` and the two tool packages.

The full Go suite and its `-race` pass are the candidate's (its evidence
README). Since `0795549` no Go source changed, and no Go code changed in
this commit.

`bash -n` and shellcheck are clean for `build-stage.sh` and (as `-s sh`, the
shell they are fed to) the `sh/` shell helpers. `session.sh` keeps its
intentional word splitting of `$O`, loads only in bash, and its `hpin` and
`okpin` pass.

**Phase 0 block** of the sheet, run for real (extracted between its
BEGIN/END markers): argv verify and `check-argv` pass, `bootstrap.py check`
passes, the synthetic batch check passes, the workstation ssh is
`d4c70b09…`, and `hpin`, `okpin` and the six `sha256sum -c` pins are OK.
