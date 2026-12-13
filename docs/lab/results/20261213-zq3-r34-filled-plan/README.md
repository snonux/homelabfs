# zq3-r34 filled run inputs (2026-12-13)

[Run sheet](run-sheet.md) · [Pins](pins.json) · [Phase 1 facts](facts/) ·
[Run plan](../../zq3-run-plan.md) · [Run-sheet passes](../../Run-sheet-passes.md) ·
[zq3-r33 fill](../20261213-zq3-r33-filled-plan/README.md) ·
[zq3-r33 record](../20261213-zq3-r33/README.md) ·
[r32 candidate](../../../../tools/integration/artifacts/evidence/xz3-20261212-r32/README.md)

These are the run inputs for `zq3-r34`, the thirty-fourth attempt of zq3:
Phases 0 and 1 of the [run plan](../../zq3-run-plan.md) only, made on the
workstation from the **new pin commit
`207720b09da86431c4a2f2d74d8ea62868cfc7e5`** (`main` after task y15).

**zq3-r34 is the zq3-r33 fill moved to the new pin commit.** zq3-r33 ran
on 2026-12-13: T1 passed, and T2 `sync` ended `dispatching-uncertain`
(R33-1) when the controller's guest SSH session timed out at
`ServerAliveInterval=3` and `ServerAliveCountMax=1`. Task y15 (merged on
`main` `207720b0`) changed `tools/lab/retained9p/controller.py`: the guest
and jump SSH keepalive is now 10 s × 6, and every dispatch writes a
token-free `transport.json`. That is a tools change, so the sheet's
plan-revision rule moves the pin commit and the tools snapshot to
`207720b0`, and everything that depends on them is re-pinned here. Rocky
also runs a new incarnation since zq3-r33's Phase 12 (bhyve PID 18064,
started 2026-12-13 20:05:19Z, boot `209010c8-…`), so the facts were taken
again (2026-12-13 21:08:28Z) and every Rocky-dependent pin moved.

**The GO.** Paul's advance GO for zq3-r34, typed 2026-12-13 20:14Z and
recorded on zq3. This fill does not reopen it:
- (a) the helper-refusal rule: yes;
- (b) the memory rule: yes, on both Phase 0b paths, with Phase 6 as the
  hard gate;
- (c) live family mode, `LiveFamilies` 92: yes;
- (d) the r32/r33 candidate `349e7ec8…`: reused as built;
- (e) a fresh review of this fill: yes.

Paul's standing approval of 2026-12-13 (`AGENTS.md`) means no further GO
or approval is asked. The GO takes effect when this fill's fresh review
passes; the operator key is copied only after that.

**This is a fill for review. Nothing here ran on f3 or Rocky.** The only
host contact was read-only: the facts below (one set at 21:08:28Z, with
one read-only run of the repository's iormesh check) and one read-only
trial of the run-day comparison script at 21:38:47Z (the same batches as
the facts, written to the private `scratch/`). Nothing was written on a
host. No VM was started, stopped or rebooted, and no module, swap or mount
changed. zq3-r33's leftover directories on f3 and Rocky were left alone.
No key file was opened, no `operator/` content was read, and no
`stdout.log` with release tokens was read.

| | |
|---|---|
| Cases that run, in order | T1, T2, T3, T4, T6, T7, T9, T10, T11, T8 (as zq3-r33) |
| Deferred | T5 `mapped-pressure` (z64). T6b stays recorded as unsupported |
| Family mode | **live, `LiveFamilies` 92** (tx4), as in zq3-r33. The watcher and Phase 8 stop the run rather than run legacy |
| Candidate | the r32 rebuild `349e7ec8…`, **reused as built** (package `/home/paul/tmp/claude/hfs-xz3-20261212-r32/package`); nothing re-staged for y15 |
| Controller | `controller.py` `9057ad67…` at `207720b0` (y15): keepalive 10 s × 6, `transport.json` per dispatch |
| Volume | **new**: volume `42e7228e-…`, sessions hfs0 `555ac350-…`, hfs1 `caafea66-…`, never zq3-r31's, the r32 fill's or zq3-r33's (lv4) |
| Run timing | **2026-12-14 or later.** At least one nightly dnf run (22:55 UTC) lies between these facts and the run; the [run-day refresh](#run-day-refresh) is a quick scripted comparison |

## What changed against the zq3-r33 fill, and why

Every file was regenerated with the r33 method, so every file that names
the run ID moved by the rename (`zq3-r33` → `zq3-r34`, the guard root
`hfs-20261213-zq3r34-fdq`, the fill paths). Beyond the rename:

| File | zq3-r33 → zq3-r34 | Why |
|---|---|---|
| tools snapshot `snapshot/` | `968128c` → **`207720b0`** | y15. The tools diff holds only `retained9p/controller.py` (`bf88ff5a…` → **`9057ad67…`**), `test_controller_transport.py` (new), `test_preparation.py`, the retained9p README and the unreferenced SN25 files `native-txn-plan.md`/`.py`. No staged file changed |
| `argv/bhyve-argv.json` | `809859f0…` → **`227f6da1…`** (args `598f9983…` → `579531b3…`) | UEFI vars `7bf64947…` → **`7d3441fc…`** (zq3-r33's restart of Rocky), the new sessions, the run ID paths |
| `kernel/rocky-kernel-plan.json` | `b23f1918…` → **`be58519b…`** | `run_id` only; the files equal the r33 plan's, stock default `741.34.1` unchanged |
| `bundle/` (spec, runtime config, request template, volume-init) | spec `fba77bd4…` → `2c12c638…`; config `7cf18a48…` → `8a2ebc80…`; request template `6031bba9…` → `c17aa241…`; volume-init `3714b1c6…` → `2830f274…` | a new volume and new sessions (lv4); the spec equals r33's renamed; `OperatorPublicKey` unchanged (`2f6d909c…`) |
| `session.sh` | `3d15db59…` → **`c0cbb4d7…`** | `RPID` 18064, `RLSTART` `Sun Dec 13 20:05:19 2026`, `NG`, `KP`, the `S` comment (`207720b0`), all 24 `hpin` lines and the watcher's pin |
| `sh/p5-recheck.py` | `c8d1df97…` → `bef5019a…` | Rocky's lstart `Sun Dec 13 20:05:19 2026` |
| `sh/p5-estimate.py` | `eb155569…` → `34101489…` | PID 18064 in the RSS line |
| `sh/n1-gate.py`, `sh/p0b-swap.py`, `sh/p1-f3.sh` | `1c50ae50…` → `8e4ef4d9…`; `b6aa1269…` → `d7a97c12…`; `e3a1c93c…` → `61cd9257…` | comments and texts only; **`FACTS_TOP` stays `(79, "2026-12-13 00:55")`** |
| `sh/p10-requests.py` | `ab262f3f…` → `0065c9f9…` | `fill-helper-pins.py refresh` rewrote its three template pins |
| the other `sh/*` helpers | see `pins.json` | the rename only |
| templates: bootstrap / batch / guard argv / pod / lock-probe m0 / m1-T8 | `ad214e31` → `0e3871f0`; `dedc68c7` → `1998229c`; `00b88d87` → `4f8ae145`; `ea56b1ad` → `8ae43108`; `43f9d8ac` → `0ab98996`; `5cd70db4` → `b7b5ad6c` | now derived from zq3-r33's (they ran there): sessions, the kernel plan, config and template hashes; guard, lock-probe and pod equal r33's renamed; the pod runtime pins equal r33's |
| filled bootstrap plan | `66de2346…` → `51ef86f8…` | as the templates |
| `fdescfs-pins/pins.json` | `930a1297…` → `7f58e505…` | renamed only; the committed pins are equal at `968128c` and `207720b0` |
| stage tarballs f3 / Rocky | `bd2ccd67…` / `4cf5cc6b…` → **`33dda339…` / `a5a971cb…`** | argv record, volume-init and runtime config (f3) and the kernel plan (Rocky) changed; the other 31 staged files have their r33 bytes |
| `bin/sign_watch.py` | `29f76440…` → `737408db…` | its comment only (no "built for zq3-r32"); `SIGNER_SHA256` and the live-mode rule unchanged |
| `run-sheet.md` | see below | header, GO record, facts, N1, Phase 0 list (+ `controller.py`), Phase 10 block 2 (+ `transport.json`), "New for zq3-r34" |
| `pins.json` | new | new values and a `refill_r34` section with every moved hash |

**Unchanged against the zq3-r33 fill** (checked):
- the candidate and every package and window artifact pin;
- `hfs-runtime-prep` `2fbe653d…` and the signer `8d7b70bc…`: the 968128c
  builds, copied (`cmp`-equal to r33's). **They are not rebuilt at
  `207720b0`**: their Go source must be the daemon's (`e3440e6`, which is
  Go-identical to `968128c`), and `207720b0` changes 45 non-test Go files
  in their dependency closure (`internal/journal/record`,
  `internal/journal/segment`, `internal/admin`,
  `internal/guestbridge/dispatch.go`,
  `internal/controlledvalidation/process_credentials.go`; the package
  list is in the private `scratch/r34/go-deps.txt`). The bundle's
  `generation.json` `Source` stays `968128c`;
- the init helper `8c02b98f…`, `okpin` (`observer_key.py` equal at both
  commits), the watcher's live-mode rule;
- dnf #79, the stock kernel, the pod runtime pins, python3.9
  `f52d9acc…`, `authorized_keys` `48ca9084…`;
- f3: its boot (1796721150), its `ssh` `6a9e5573…`, swap (0 used), the
  Phase 4 library and system hashes;
- the iormesh check: clean.

**In the sheet** (`scratch/sheet/make-sheet34.py` and `hand34.py`, which
`build-hand34.py` writes with every old text copied literally from the
r33 sheet; each hand edit matches exactly once):
- the header: the y15/R33-1 story, the advance GO, the run timing
  (2026-12-14 or later; the fill-day option is gone), the controller,
  Rocky's incarnation, module ids 27/28, the memory margin;
- the GO record (Phase 0, the rules, Phase 5 step 1c, Checklist A, the
  run log): Paul's advance GO of 20:14Z, in effect after this review;
- the Phase 0 `sha256sum` list pins `controller.py` (`9057ad67…`) too, and
  the tools paragraph says the diff from `207720b0` must be empty;
- **Phase 10 block 2** (the case-failure block) gains one local line:
  `jq -S . $OUT/$CASE/transport.json | tee $E/t-fail-transport.json`, and
  the failure list says how to read it (lost transport vs dispatch
  bound). It never reads `stdout.log`;
- the run-log template: a transport line (R33-1 check), the GO line;
- the N1 paragraphs: #79 still newest, this boot's journal ticks, the
  new gate tests;
- the r33 review's **non-blocking items are fixed**: the zq3-r5
  execution note's key-deletion line and both restore-summary paths now
  name `zq3-r34`; the `r32:` origin labels (Phase 5 block 2's two
  comments and its prose, Phase 6, Phase 10's T1-T4 budget and the ce4
  line, the "1b. ce4 recall history" comment, Phase 12) now say "since
  the zq3-r32 fill"; the watcher comment no longer says "built for
  zq3-r32";
- the new section "New for zq3-r34". "New for zq3-r33" and "New for
  zq3-r32" are kept as history, and so are the other execution notes and
  kept decisions (only the heading names zq3-r34).

**Found in the r33 fill (fixed here; reviewer, please confirm):** r33's
`scratch/verify-stage.sh` re-ran `tar` with `--mtime=2026-12-12`, while
`build-stage.sh` uses `2026-12-13`. So r33's "second tar run" did not
reproduce the tarballs (`7e359d88…` against `bd2ccd67…`), and the tar
recipes in r33's `pins.json` (`f3_tar_recipe`, `rocky_tar_recipe`) named
the wrong date. The tarballs themselves were built twice with equal
hashes, so the run was not affected. In r34 `verify-stage.sh` uses the
build's own date, its second run reproduces both tarballs, and
`pins.json`'s recipes match.

## Phase 1 facts (2026-12-13 21:08:28Z)

Read-only, with pinned host keys: `docs/lab/f3-host-known_hosts` with
`HostKeyAlias f3`, `docs/lab/rocky-known_hosts`, and
`docs/lab/f3-known_hosts`. `StrictHostKeyChecking=yes`, no global
known_hosts, and f3's tcsh got `sh` scripts on stdin
(`scratch/take-facts.sh`). The [public facts](facts/) are zq3-r33's set.
The Rocky Phase 1 batch, the raw iormesh listing and the stderr files
stay private. Compared against the r33 facts, only the expected things
moved: Rocky's restart, the module ids and the time-dependent readings.

**f3:**
- boot `1796721150` (2026-12-08 09:12:30 UTC), unchanged;
- `rocky` Running with **bhyve PID 18064**, lstart **Sun Dec 13 20:05:19
  2026**; every other VM is Stopped, and `/dev/vmm` = `rocky`;
- `fdescfs.ko` (**id 27**) and `fusefs.ko` (**id 28**) are loaded (zq3-r33's
  window loaded them after its Phase 1a unloaded ids 26 and 27), with no
  fuse or fdesc mount. Phase 1a unloads both;
- swap 0 of 2,097,152 KiB used: Phase 0b's skip;
- memory: free 2,643,816 pages, inactive 133,354, active 250,980, wired
  989,303; ARC 3,314,873,792 bytes (`c_min` 527,494,912). Free + inactive
  + reclaimable ARC is 2,540,178 pages above the 917,504-page floor.
  `active_based` is **+0.43 GB** above the Phase 6 bar (`p5-estimate.py`
  on this reading, with laundry and RSS at 0);
- `zroot` 340 GB free. The zq3-r34 staging, window and guard-root paths
  are absent; zq3-r33's stay. f3 `/usr/bin/ssh` is `6a9e5573…`;
- **UEFI vars `7d3441fc…`** (`7bf64947…` at the r33 fill; zq3-r33's
  restart changed them). `rocky.conf` `c101adf1…` is unchanged. The
  interface list is back to `… wg0 tap0`; bridge members `re0 tap0`;
- the five python3.12 library hashes and the system files equal the r33
  fill's.

**Rocky:**
- **boot ID `209010c8-8af8-4a02-a03e-1247091e4bda`**, up 1 h 03 min
  (zq3-r33's Phase 12 `start-rocky` at 20:05:18Z);
- **running kernel = grub default = `saved_entry` =
  `5.14.0-741.34.1.el9_9`**, and `next_entry` is empty;
- Enforcing. There is no `hfs-xz3` boot file and no `/etc/homelabfs`.
  zq3-r33's `/root/hfs-zq3-zq3-r33-*` and `/var/tmp/hfs-zq3-zq3-r33` stay
  as its evidence;
- `authorized_keys` `48ca9084…` (657 bytes, unchanged; mtime
  2026-12-13 20:03:58Z from zq3-r33's Phase 11 observer removal);
  python3.9 `f52d9acc…`;
- stamp `2026-12-13` (written 00:59:03 EET); newest dnf transaction
  **#79** (2026-12-13 00:55, 18 packages);
- the pod runtime hashes and NEVRAs equal zq3-r33's;
- this boot's upgrade journal has the `OnBootSec` tick (22:15:30 EET) and
  the hourly tick (22:55:00 EET), each "reboot deferred"; no dnf ran.
  `needs-restarting -r`: no reboot needed;
- **iormesh (`rocky-iormesh-check.sh`):** exit 0, `iormesh-check: clean`;
  142 processes read, one systemd unit's own network namespace (PID 768)
  recorded, 15 eBPF programs, all systemd's.

## Run-day refresh

The facts above are of 2026-12-13 21:08Z. **The run is on 2026-12-14 or
later.** Rocky's `dnf-automatic` runs every night at 22:55 UTC, so at
least one nightly run lies between these facts and the run, and the
newest transaction may be #80 or later. Do not rely on the nightly run
having found nothing: the run day compares, quickly and by script.

**Every run follows this one order**, the same as in the
[run sheet](run-sheet.md):
1. **That day's dnf stamp:** the nightly run (22:55 UTC the evening
   before) has stamped the run day's local date.
2. **Phase 0.** Also `git diff --stat 207720b09da86431c4a2f2d74d8ea62868cfc7e5 <main> -- tools/ internal/controlledruntime/probe docs/lab/f3-host-known_hosts docs/lab/rocky-known_hosts docs/lab/zq3-fdescfs-window`:
   it must be empty or show tests and docs only.
3. **Read-only facts, for comparison only,** against the fill's facts.
   Save them outside `$E`. They are never Phase 1 records, so no `p1begin`
   and no `memgate`.
4. **Any update or new fill that a difference needs, then its review**
   (below). With no difference, there is nothing to do here.
5. **Phase 0 again.**
6. **Paul's GO.** The operator key is copied only after it.
7. **Phase 0b** (the skip at 0 used, otherwise the one swap cycle,
   behind its own `p1begin`), **then a new Phase 1** (`p1begin` first), **then
   Phase 1a straight away.** A difference found here stops the run; start
   again at step 1.

**Step 3, the quick comparison (about 1 minute, read-only, workstation
bash):**

```bash
D=/home/paul/tmp/claude/hfs-xz3-20261213-r34/zq3-r34-fill
bash $D/scratch/runday-compare.sh $D/runday-$(date -u +%Y%m%d)        # same read-only batches as the facts, pinned keys; refuses an existing directory or one under evidence/ or facts/
python3 -I -B $D/scratch/runday-diff.py $D/runday-$(date -u +%Y%m%d); echo rc=$?
```

`runday-diff.py` prints each facts file as `SAME` or `CHANGED`. In a
changed file each line is `expected` (clocks, uptime, memory and disk
figures, the timer and journal lines, process counts, the stamp's mtime
and its bare date line, the launch facts' own collection processes) or
`CHECK`. Every Rocky journal line counts as `expected`; that is safe
because the dnf rows, grub, the running kernel and `needs-restarting` are
compared on their own lines and in the verdicts. Then it prints six verdicts:
dnf newest is #79, the stamp is today's local date, Rocky's boot ID,
bhyve PID 18064 with its lstart, module ids 27/28, swap 0 used. **rc 0
(no `CHECK` line, every verdict OK) means no difference: go to step 5.**
The fill's own trial at 21:38:47Z gave rc 0. Read the `CHECK` lines
against this table:

| Read again (step 3) | If it differs from the fill | Pins that change |
|---|---|---|
| `dnf history` newest transaction (#79 at the fill) | **#80 or later: stop for the small reviewed update below**, even if nothing pinned changed | `sh/n1-gate.py` (`FACTS_TOP`) and the sheet's N1 lines; then `session.sh` (its `hpin`); then `session.sh`'s hash in the sheet and in `pins.json`; then the checks again. hpin refuses a stale pin |
| the upgrade stamp | it must read the run day's local date | none (Phase 1 requires that day's stamp) |
| running kernel against the grub default | **the kernel split** (the transaction installed a `kernel` package): under Paul's standing approval the orchestrator may reboot Rocky cleanly onto it; then a new fill and its review | the kernel plan (stock default), the argv record, `session.sh` (`STOCK`, `RPID`, `RLSTART`, `NG`), `p5-recheck.py`, `p0b-swap.py`, the stage tarballs |
| `python3.9` SHA256 (`f52d9acc…`) | a reviewed update | its pin in Phases 1, 3 and 4 and the observer's interpreter pin; the pod rootfs digest is then no longer expected to be zq3-r33's |
| `podman`, `crun`, `conmon`, `seccomp.json` (SHA256 and NEVRA) | a reviewed update | `pod/pod-request.TEMPLATE.json` (derived again), then `fill-helper-pins.py refresh` (never by hand), then `hpin`, `session.sh`'s pin, `pins.json` |
| Rocky's PID (18064), start time (20:05:19Z) and boot ID (`209010c8-…`) | a Rocky restart: a new fill and its review | as for the kernel split, without the kernel plan |
| `authorized_keys` hash (`48ca9084…`) | stop and ask Paul | its pin in Phases 1, 4, 5x and 12 |
| the iormesh check (Phase 0 block 2) | a finding line (exit 1): the run waits, and the orchestrator coordinates | none |

On f3 the same step reads the boot time, the VM list, the modules, swap,
memory, the UEFI vars and `ssh`:
- **an f3 reboot or changed UEFI vars (`7d3441fc…`):** a new fill and its
  review. Changed UEFI vars also need a new argv record. After an f3
  reboot both modules are gone, which changes D1 and Phase 1a;
- **a changed pod runtime or f3 `ssh`:** update the affected template or
  plan and its pins, then get it reviewed;
- **changed tools or workstation `ssh`:** follow the sheet's plan-revision
  or refill rule, then get it reviewed;
- **a module state other than both loaded, or swap in use after Phase
  0b:** the stops in Phase 1 apply;
- **iormesh VMs on f3, or an iormesh run inside Rocky:** the run waits and
  the orchestrator coordinates. The sheet never touches them.

**Step 4, the small reviewed update when dnf #80 (or later) changed
nothing pinned.** Enter it only when all of these hold; anything else
follows the table:
- the `dnf newest transaction is #79` verdict says `DIFF` and every other
  verdict says `OK`;
- the only `CHECK` lines are in `rocky-upgrade` and `rocky-dnflast`:
  the new top dnf row(s) and the bottom row(s) they push out of the
  three-row list, and in `rocky-dnflast` the new transaction's
  `Transaction ID`, `Begin time` and package lines replacing #79's;
- none of the new transaction's package lines names a pinned package
  (`kernel*`, `python3*`, `podman`, `crun`, `conmon`,
  `containers-common`);
- the `needs-restarting` lines are unchanged (no `CHECK` line there).
1. Record `rocky 'dnf history info <ID>'` (read-only) beside the
   comparison.
2. In `$D/sh/n1-gate.py` set `FACTS_TOP = (<ID>, "<YYYY-MM-DD HH:MM>")`
   from the new top row, and its comment.
3. In `$D/scratch/make-session34.py` change the header text `HEAD_NEW`
   so that `session.sh`'s comment stays true: replace "n1-gate.py,
   p0b-swap.py and p1-f3.sh comments only" with "n1-gate.py FACTS_TOP
   for dnf #<ID>; p0b-swap.py and p1-f3.sh comments only". Then
   `mv $D/session.sh $D/scratch/session.sh.before-<ID>` and
   `python3 -I -B $D/scratch/make-session34.py $D/session.sh`: it
   rebuilds `session.sh` with the new `n1-gate.py` hash in `hpin` and
   prints the new hash. (Run unchanged into another path, it reproduces
   today's `session.sh` byte for byte.)
4. In `$D/run-sheet.md` replace the old `session.sh` hash (Phase 0
   block 1 and the session-setup summary) and the "#79" expectations
   (header list, N1, Phase 1's `p1-upgrade.json` line). In
   `$D/make-pins.py` update the #79 texts to #<ID>: the facts summary at
   the top, `rocky_facts`' `stamp` and `dnf_newest`, the iormesh/dnf
   check note, `unchanged_facts`, and rename `if_dnf_newest_is_not_79`
   with its text. Then `mv $D/pins.json $D/scratch/` and
   `python3 -I -B $D/make-pins.py $D/pins.json`.
5. Update the checkers to #<ID>: in `$D/scratch/runday-diff.py` the
   verdict's `"79"` and its label; in `$D/scratch/gate-tests.py` the
   default `top` row of `up()` (the new top row, verbatim) and the "#79"
   labels and docstring. Run again: `scratch/gate-tests.py`, `fill-helper-pins.py check $D` and `requests`,
   `f3-csh-lint.py run-sheet.md session.sh`, and `scratch/p0-run.sh`
   (the sheet's Phase 0 block 1). All must pass.
6. Publish the changed `run-sheet.md`, `pins.json` and this README with
   the diff, and get it reviewed (a fresh reviewer, answer (e)) before
   step 5 of the order.

A second Phase 1 needs `p1begin` and a new label. Never reuse passes, `EA`,
window plans, boot entry IDs or readings from an earlier attempt.

The N1 gate refuses a Phase 5 start sooner than 35 minutes after the nightly
run, and later than 21:25 UTC on the run day. Phase 2 does not start before
then either. **The sheet's fixed UTC cutoffs assume winter time (EET,
UTC+2).**

## Inputs

[pins.json](pins.json) (`0bddfc54…`) holds the full hashes. The main
ones:

| Input | SHA256 |
|---|---|
| Pin commit / tools snapshot | `207720b09da86431c4a2f2d74d8ea62868cfc7e5` (git archive tar `de11b6ce…`) |
| `controller.py` (y15) | `9057ad67473caccd35a4e1e4b626aa0e205f4e01d660c86a1ef08b44544b9f27` |
| Candidate manifest | `349e7ec8dea9d819f05281211c2ec392346173a285d9b17f88c75fb4d98f8ef9` (reused) |
| Daemon / kernel `feefd6ba…` build ID / exporter | `b7b884b6…` / bzImage `c95c5de8…` / `4be8a0b9…` (unchanged) |
| `hfs-runtime-prep` / signer | `2fbe653d…` / `8d7b70bc…` (go1.27.4 at `968128c`, kept) |
| Spec | `2c12c638…` (LiveFamilies 92) |
| Bundle: runtime config / request template / volume-init | `8a2ebc80…` / `c17aa241…` / `2830f274…` |
| Argv record | `227f6da19ad4efd083c40f88442a81752b01e63f0a35651c3ae8a0a639cbaac6`, args `579531b3…` (UEFI vars `7d3441fc…`) |
| Kernel plan | `be58519b0aab7141c3e28f8d9a89f676f014afe3f7b4c8cf87a99b336f6c4833` (stock default `5.14.0-741.34.1.el9_9`) |
| Bootstrap template / filled plan | `0e3871f0…` / `51ef86f8…` |
| Batch template / synthetic check copy (not a pin) | `1998229c…` / `cd65bde7…` |
| Guard argv / pod template | `4f8ae145…` / `8ae43108…` |
| Lock-probe templates m0 / m1-T8 | `0ab98996…` / `b7b5ad6c…` |
| Window pins | `7f58e505…` |
| Staging tarballs f3 / Rocky | `33dda33948a5a5e51ecf2a2817faa8505864ac3251be7895774dbcf3ddc9e0ef` / `a5a971cbccef6ff9bd224f598bced483daf5766242fbf0fb9277f5f1f8b81ed4` |
| `session.sh` / watcher | `c0cbb4d7069fd844e28ce3dde74ac58d78e0ab9315aad0034cf7540295e14238` / `737408db…` |
| `n1-gate.py` / `p5-recheck.py` / `p0b-swap.py` / `p10-requests.py` | `8e4ef4d9…` / `bef5019a…` / `d7a97c12…` / `0065c9f9…` |
| Rocky `authorized_keys` | `48ca9084…` (unchanged) |

The private keys, the runtime config and the tarballs are never
committed. The operator key path is
`/home/paul/tmp/claude/hfs-xz3-20261213-r34/zq3-r34-fill/operator/operator-signing-key`.
The bundle's request template names this path. The empty `0700`
directory exists and was never opened by the fill. The orchestrator
copies the key there only after this fill's review passes, and removes
the copy in Phase 12 block 3 and on every stop path after the copy.

## Checks

All checks ran on the workstation; the only host contact is named at the
top. Heavy steps ran in memory-capped scopes (`systemd-run --user --scope
-p MemoryMax=… -p MemorySwapMax=0`). No scope was killed.

- **The sheet's own Phase 0 block 1** (`scratch/p0-run.sh`, extracted
  between its markers) passed every line: `argv.py verify` and
  `check-argv` (`verified: true`, `227f6da1…`); `bootstrap.py check`
  (`51ef86f8…`); `check-retained9p.sh check` with the y15 controller on
  the synthetic copy (four cases, mapped-pressure deferred); workstation
  `ssh` `d4c70b09…`; `hpin`, `okpin` and the **twelve**-file `sha256sum`
  list (all OK, `controller.py` included); `f3-csh-lint.py` (rc 0);
  `fill-helper-pins.py check` (`24 helpers, 4 pins, 0 findings`) and
  `requests` (`"pass": true`, three requests); the `LiveFamilies` `jq`
  line (`true`).
- **Helper pins (0y4):** `refresh` rewrote `p10-requests.py`'s three
  template pins before `hpin`; a second `refresh` found nothing.
- **Every `sh/*` helper that can run at fill time**
  (`scratch/helper-tests.sh`, `scratch/helpers-run.sh`), now on zq3-r31's
  **and zq3-r33's** real records:
  - `p4-observer.py` passes zq3-r31's record renamed with daemon
    `b7b884b6…` and zq3-r33's record renamed (its own daemon); it refuses
    them unrenamed and with daemon `26d1f3a7…`;
  - **`p5-recheck.py` passes `Sun Dec 13 20:05:19 2026` and refuses
    zq3-r31's lstart, the r32 fill's `Sat Dec 12 06:28:27 2026` and
    zq3-r33's `Sun Dec 13 18:59:19 2026`**; it refuses zq3-r29's boot;
  - `p5-estimate.py` reproduces zq3-r31's and zq3-r33's two estimates
    byte for byte; `p11-fence.py` reads both runs' Phase 11 and T2
    inputs (`fenced: false`);
  - the NG line passes the native guard's `parse_args`/`check_request`
    with `18064 'Sun Dec 13 20:05:19 2026'`;
  - dropped against r33: the `p10-admission.py` runs on real
    `ctrl-run/*/stdout.log` files and the renamed copy of zq3-r31's run
    directory, because those logs hold release tokens.
- **N1 gate (`scratch/gate-tests.py`): ALL-OK, 27 cases.** The real
  21:08Z records give GO at 21:15Z and 21:25Z and STOP at 21:26Z; the
  13th's records STOP on the 14th; a fresh Phase 1 on the 14th (and two
  days after the fill) with that day's stamp and #79 gives GO; the 14th
  at 21:26Z STOP; 25 minutes after the upgrade STOP, 35 minutes GO; a
  synthetic #80 and real #78 and #76 give `dnf_unchanged` false (exit 3)
  and the gate STOP; the r32 fill's and zq3-r29's gates refuse the real
  #79.
- **Run-day comparison:** `runday-diff.py` on the read-only trial gave
  rc 0 (`--today 2026-12-13`). After the round-1 fix (the bare stamp date
  line is `expected`; the clock pattern takes `AM `/`PM `), each case run
  with `--today 2026-12-14` (copies made by
  `scratch/r34/make-runday-cases.py`):
  - the next day with no dnf change (stamp mtime and date line on the
    14th, clocks a day on): rc 0, no `CHECK` line, every verdict `OK`;
  - the next day with a #80 (new top row, #77 pushed out, `rocky-dnflast`
    showing #80's `tzdata` upgrade): rc 1, the dnf verdict `DIFF`, and
    the only `CHECK` lines are those two rows and the `rocky-dnflast`
    transaction lines, as step 4's entry condition expects;
  - a morning clock line (`Mon Dec 14 09:38:50 AM UTC 2026`): `expected`,
    rc 0;
  - still flagged: the trial itself (stamp of the 13th) gives the stamp
    verdict `DIFF`, rc 1; the old copy with a synthetic #80 row and a
    changed UEFI vars hash prints both as `CHECK`, rc 1.
  - `make-session34.py` run into another path reproduces `session.sh`
    byte for byte, so step 4.3's command is the build's own.
- **Fill tests (ported to r34):** `budget-tests.py` ALL-OK (32 cases);
  `p0b-swap-tests.py` 31 OK (new: the r33 fill's reading also takes the
  skip); `mem-floor-tests.py` 9 OK; `evpick-tests.py` 11 OK;
  `r29-1-tests.py` 8 OK, `r29-2-tests.py` 12 OK, `r29-3-tests.py` 7 OK;
  `text3-tests.py` and `text4-tests.py` (12 OK) after the README; step 8
  gate (`scratch/step8-sheet34.py`) 16 OK, all six restore lines gated.
- **Repository tests at `207720b0`:** the sheet-pass tests
  (`test_sheet_pass`, `_lines`, `_step8`) **80 OK**; the retained9p
  suite, run from inside `tools/lab/retained9p` with `/usr/bin/python3 -m
  unittest`, **479 OK**, `test_controller_transport` 14 OK.
- **Live family mode:** `scratch/family-mode-check.py` 0 findings;
  `scratch/watch-test.py` 9/9 PASS.
- **Plans and negatives** (`scratch/check-plans.sh`): the bootstrap
  template refuses and the filled plan passes; the batch template refuses
  as designed and the synthetic copy passes `controller.py check` at
  `207720b0`; the kernel plan passes and r31's package `b30c2d27`
  refuses; the guard argv equals `bootstrap.py`'s; pod and boot `fd_attr`
  negatives refuse.
- **Fresh volume (lv4):** `make-pins.py` checks the volume and session
  IDs against zq3-r31's, the r32 fill's and zq3-r33's generation. They
  differ.
- **Window (synthetic fills):** passes with the r32 artifacts; r31 and
  older artifacts refuse; the modules-loaded state refuses.
- **Staging:** both tarballs built twice with equal hashes; 35 files
  matched; every entry 0/0, no parent entry; the second `tar` run with
  the build's own date reproduces both; against r33 exactly the four
  named files differ.
- **Secrets:** `scratch/secret-scan.py` and `gitleaks` (see the commit).

## Open risks

The risks of the r33 fill stand where zq3-r33 did not retire them
([r33 README](../20261213-zq3-r33-filled-plan/README.md#open-risks)):
cy4's probe retry has not run in the lab (no probe failed in zq3-r33);
sheet lines from T3 on have not run on a real host since r30; no measured
timeline past T4; iormesh; `p10-retained.py` ran only to its designed
refusals. Retired by zq3-r33: the first live-mode run and the daemon's
first run on f3.

What is new:
- **R1 R33-1 is not confirmed.** The record's guess is a short guest
  pause against a 3 s × 1 keepalive; nobody has read T2's `stdout.log`.
  y15 makes the session tolerate up to about 60 s of silence and records
  `transport.json`. If T2 is uncertain again, the new record says how the
  transport ended, but the cause of a guest pause would still need guest
  evidence.
- **R2 the Go tools stay at `968128c`** while the pin commit is
  `207720b0` (above). The signer and `hfs-runtime-prep` are the bytes
  zq3-r33 ran.
- **R3 run timing.** The run is on 2026-12-14 or later, after at least
  one nightly dnf run. Step 3's script decides quickly; a #80 that
  changed nothing pinned needs the small update and its review.
- **R4 Rocky's incarnation.** The fill pins PID 18064, boot `209010c8-…`
  and UEFI vars `7d3441fc…`. Any restart before the run needs a new fill.
- **R5 memory.** `active_based` was +0.43 GB at the facts; the drain and
  Phase 6, the hard gate, decide.

## Reviewer checklist

1. The facts in `pins.json`, `session.sh`, `sh/p5-recheck.py`,
   `sh/p5-estimate.py` and the sheet agree with [facts/](facts/): PID
   18064, lstart `Sun Dec 13 20:05:19 2026`, boot `209010c8-…`, UEFI vars
   `7d3441fc…`, module ids 27 and 28, dnf #79 of 2026-12-13 00:55, f3 boot
   1796721150.
2. **The pin commit is `207720b0`** and the tools snapshot is its `git
   archive`; `git diff --stat 968128c 207720b0` over the pinned paths shows
   only the files named above, and only `controller.py` is a run input.
3. **The candidate is reused unchanged** (manifest `349e7ec8…`; the
   kernel plan's files equal r33's), and nothing was re-staged for y15:
   `controller.py` is in no tarball.
4. The Go tools decision (kept at `968128c`) and its reason.
5. Every moved hash in the table above is in `pins.json`'s `refill_r34`,
   and nothing else moved apart from the rename.
6. The GO record (header, rules, Phase 0, Phase 5 step 1c, run log)
   states Paul's advance GO of 20:14Z with answers (a) to (e), in effect
   after this review.
7. Phase 10 block 2's new `transport.json` line and the failure-list
   text; the Phase 0 list's `controller.py` pin.
8. The r33 review's non-blocking items are fixed (`grep -n
   'zq3-r32/observer\|fdescfs-windows/zq3-r32\|# r32:\|(r32;'
   run-sheet.md` prints nothing).
9. The run-day refresh: `runday-compare.sh` runs only read-only
   commands, `runday-diff.py`'s `expected` patterns hide no pinned value,
   and the step 4 recipe is complete.
10. The verify-stage date fix and the r33 recipe defect.
11. No key material or token is in the commit; `operator/` was never
    opened.
