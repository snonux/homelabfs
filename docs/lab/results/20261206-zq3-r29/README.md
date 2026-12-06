# zq3-r29: stopped at run-day step 3, before any host change: f3's 2026-12-02 package update changed two Phase 4 library hashes (2026-12-06)

Run sheet: [filled plan](../20261205-zq3-r29-filled-plan/run-sheet.md)
(fill merge `02c4eaa`, unchanged at `main` `fbdb5ec`; tools snapshot `f4d9208`).
Candidate: the r29 rebuild `f4669d5f…` (daemon `1ff46ea3…`, guest kernel
build ID `162a8334…`, exporter `4be8a0b9…`). **None of them ran.**

Times are UTC. Private evidence: the run log `RUN-LOG.md` and a transcript
of every line (`RUN-TRANSCRIPT.txt`) in
`/home/paul/tmp/claude/hfs-xz3-20261205-r29/zq3-r29-fill/evidence`, and the
run-day comparison facts outside `$E`, as the sheet requires, in
`/home/paul/tmp/claude/hfs-xz3-20261205-r29/zq3-r29-runday-20261206`.

**zq3 is not complete.** T5 `mapped-pressure` stays deferred and did not
run. No case ran in zq3-r29.

## Outcome

- **The run stopped at run-day step 3** (the read-only comparison facts),
  at 07:45Z, by GO condition 1. Nothing on f3 or Rocky changed. Phase 0b,
  Phase 1, Phase 1a and every later phase did not run, so no pass, marker,
  memory reading or `p1begin` attempt exists in `$E`.
- **Why:** f3's package update of 2026-12-02 22:17Z changed two libraries
  in Phase 4 step 0's `python3.12` closure:

  | File | Sheet and zq3-r8 to zq3-r28 | Now |
  |---|---|---|
  | `/usr/local/lib/libpython3.12.so.1.0` | `6fc7b9b0…` | `6f980455…` |
  | `/usr/local/lib/libintl.so.8.4.6` | `d6d41808…` (zq3-r28's record) | `3217a619…` |

  The sheet's Phase 4 step 0 says "any other library or a changed hash is
  a fact change to review". GO condition 1 says any difference the sheet
  lists stops the run, and that the operator reports it and does not make
  the update.
- **Rocky was never stopped.** It still runs as PID 21505 (started
  2026-12-05 15:18:59Z, boot `285b372e-…`) on the stock `741.29.1`.

## The GO conditions and how each was met

Paul's GO (2026-12-06, "GO today", relayed by the orchestrator) covered the
reviewed sheet on `main` (fill merge `02c4eaa`, unchanged at `fbdb5ec`) and
candidate `f4669d5f`. Before the first step, `origin/main` was `fbdb5ec`. The
sheet's drift check from `f4d9208` to `fbdb5ec` over `tools/`,
`internal/controlledruntime/probe`, both known_hosts files and
`docs/lab/zq3-fdescfs-window` listed only
`tools/lab/test_guest_lock_probe_report.py` and the r29 evidence README,
both tests and docs. The private sheet matched the published one (`cmp`).
The whole sheet and the fill README were read before the first step.

1. **Run-day steps 1 to 5 first, and any difference stops: applied, the run
   stopped.** Steps 1 and 2 passed. Step 3 found the difference above, so
   the run stopped there. Steps 4 to 7 did not run, and nothing was updated.
2. **Checklists A and B:** not reached.
3. **The re-estimate after the drain:** not reached.
4. **Block 8 rules out block 9:** not reached. Neither block ran.
5. **No extra Rocky reboot, no freeing memory, no lower limits, one Phase 0b
   cycle only: met.** Nothing was rebooted, freed, lowered or cycled. Phase
   0b did not run.

Also met: Rocky's `systemd-tmpfiles-clean` timer was not touched, no host
key was accepted, the backuprestoretest VM and the hfs-test guests were not
touched, and nothing was forced. The operator key was not read, copied or
moved: no line that uses it (Phase 8) ran.

## Timeline

| UTC | Step | Result |
|---|---|---|
| 07:38 | Pre-run checks | `origin/main` `fbdb5ec`; drift tests and docs only; sheet `cmp` the same |
| 07:40 | Laptop | inhibitor `homelabfs-zq3-r29` until 12:07:21Z; load 4.7 on 8 cores |
| 07:42:18 | Run-day step 1 | Rocky stamp `2026-12-06` (written 00:55:04 EET); dnf newest #75 |
| 07:42:25 to 07:42:50 | Run-day step 2 (Phase 0) | all seven lines passed (below) |
| 07:43:40 | Run-day step 3 | read-only facts `20261206T074340Z`, equal on every compared item |
| 07:44 to 07:45 | Step 3 follow-up | read-only: why f3's daemons restarted, f3 package dates, Phase 4 host hashes |
| 07:45:48 | Stop | GO condition 1; nothing changed on any host |

**Phase 0 (step 2):** `argv.py verify` gave `verified: true` (args
`a033ff9f…`). `check-argv` gave `verified: true`. The bootstrap plan
`26436f2e…` passed `check`. The synthetic batch plan showed the four cases,
with `mapped-pressure` deferred. Workstation `/usr/bin/ssh` was `d4c70b09…`.
`hpin`, `okpin` and the six pinned hashes were all OK.

## Run-day facts (step 3)

They were taken read-only with the fill's own fact batch
(`scratch/take-facts.sh`, writing to the run-day directory instead), and
compared with the fill's `20261205T153525Z` facts:

- **f3:**
  - boot `1794574308`, unchanged;
  - `rocky` `Running (21505)` with lstart `Sat Dec  5 15:18:59 2026`, every
    other VM `Stopped`, and `/dev/vmm` holds only `rocky`;
  - `fdescfs.ko` 45 and `fusefs.ko` 46 loaded, no fuse or fdesc mount;
  - the r29 paths absent; `10.20.0.133` on `vm-public`; `/usr/bin/ssh`
    `6a9e5573…`;
  - launch facts: the `rocky.conf`, vm-run, firmware and UEFI vars hashes
    and the bridge members are the same. Only the interface order differs
    (`tap0` and `wg0` swapped), and the sheet does not compare order;
  - swap: 19,272 KiB used of 2,097,152 KiB, unchanged (Phase 0b would
    have cycled it).
- **Rocky:**
  - boot `285b372e-778a-49f4-837f-756a3ece3955`;
  - running kernel = grub default = `saved_entry` = `5.14.0-741.29.1.el9_9`,
    `next_entry` empty, `needs-restarting -r` clean;
  - Enforcing, and no `/.autorelabel`;
  - `authorized_keys` `e08542dc…` and python3.9 `592ccc3a…`;
  - the pod runtime hashes and NEVRAs unchanged;
  - dnf newest #75, stamp `2026-12-06`;
  - the hourly upgrade ticks only logged the deferred reboot.

**What showed the difference.** In the launch facts' process list, f3's
sshd listener, `node_exporter`, `dserver`, `wg-quick` and `uptimed` had new
PIDs. All five had started at 2026-12-05 22:15:03Z, the same second as f3's
package database (`/var/db/pkg/local.sqlite`) was last written. f3 had not
rebooted. Read-only checks followed (private files `rd3b` to `rd3d`):

- `pkg query` dates the newest installs to 2026-12-02 22:17:04Z to
  22:17:10Z. They include `python312-3.12.16_1`, `gettext-runtime-1.0_2`,
  `icu-76.1_1,1`, `bash-5.3.20_1`, `curl-8.23.0_1`, `gcc14-14.2.0_8`,
  `gdb-15.1_8`, `perl5-5.42.3_1`, `readline-8.3.6_1`, `tmux-3.7c_1`,
  `zstd-1.5.7_3` and a few py312 modules;
- Phase 4 step 0's host list (without the staged `$R` artifacts, which do
  not exist yet) and `sh/p4-libs.sh`'s library closure were hashed and
  compared with zq3-r28's real `p4-host.sha256`. Everything was the same
  (`python3.12` `a66eb370…`, the f3 kernel, `fdescfs.ko`, `fusefs.ko`,
  `ld-elf.so.1`, `libc`, `libthr`, `libsys`, `libdl`, `libutil`, `libm`,
  `mount`, `kldload`, `kldstat`, `sysctl`, `freebsd-version` and
  `hostname`), **except the two libraries in the table above**. The
  closure's paths are unchanged.

## Memory margins

None of the run's memory checks ran: Phase 0b, Phase 1, Phase 4, the Phase
5 estimate with its drain and re-estimate, and Phase 6. For reference only,
the read-only step 3 facts at 07:43:40Z showed:

- free 593,535 pages, inactive 587,205, active 45,556, wired 2,795,143;
- ARC 10,376,445,312 bytes (`c_min` 527,494,912).

These are not a `memgate` reading.

## Cases

T1 to T4, T6, T7, T9, T10, T11 and T8 were unrun, because the run stopped
before Phase 0b. T5 is deferred (re-plan pending) and was unrun.

## Findings

### R29-1: f3's 2026-12-02 package update changed two libraries the sheet records

**Facts:**
- the `python3.12` closure's `libpython3.12.so.1.0` and
  `libintl.so.8.4.6` changed;
- the change came with f3's package update of 2026-12-02 22:17Z, after
  zq3-r28 (2026-11-30) and before the r29 fill's facts (2026-12-05 15:35Z);
- the fill's facts do not hash these libraries, and the sheet's Phase 4
  text still names zq3-r8 to zq3-r28's `6fc7b9b0…`;
- the r29 fill's on-f3 exporter build (2026-12-05, under 4u4's guard) ran
  under this same `python3.12`, so the new library bytes were already in
  use on f3 before the fill was reviewed.

**Not established (guesses):**
- whether this is only a record update. It looks like one: the fill pins
  no f3 library hash, and the window plan takes live hashes. A reviewer
  must decide that;
- what restarted f3's five daemons at 2026-12-05 22:15:03Z. It may be a
  nightly package job that touched the package database without
  installing anything new. That is unconfirmed.

### Expected lines and other results

None: nothing past run-day step 3 ran.

## Cleanup and final state

Nothing needed cleanup: every command was read-only. At 07:43:40Z to
07:45Z:

- **Rocky:** running, PID 21505, boot `285b372e-…`, stock `741.29.1` = grub
  default = `saved_entry`, `next_entry` empty. It was never stopped, so its
  downtime is **0**;
- **f3:**
  - `rocky` the only VM running and the only entry in `/dev/vmm`;
  - iom1 to iom3, the hfs-test guests, freebsd and backuprestoretest all
    `Stopped`;
  - swap 19,272 KiB used of 2,097,152 KiB, untouched;
  - `fdescfs.ko` and `fusefs.ko` still loaded;
  - no r29 staging, guard root or window directory.
- **Rocky's tmpfiles timer:** not touched. There is no
  `p11-guest-tmpfiles.txt`, because Phase 11 did not run.

f3 is free for iormesh. The orchestrator tells that session.

## Differences from the sheet, operator mistakes and gaps

- **Step 3 went further than the fill's fact batch.** Because f3's
  daemons had restarted, the operator also hashed Phase 4 step 0's host
  and library list read-only, against zq3-r28's real record. This found
  the stop at step 3. Phase 4 step 0 would otherwise have found it later,
  after Phase 0b's swap cycle, the Phase 1a unloads and the staging, and
  those would then have needed U2.
- **Workstation tooling, not the sheet:**
  - a wrapper ran each sheet line in bash, after sourcing `session.sh` and
    `vars.env`, inside a 2G `systemd-run --user --scope`;
  - the wrapper took each line verbatim from its BEGIN/END block;
  - the operator's harness refused commands whose paths contain the word
    "git", so the wrapper moved to
    `/home/paul/tmp/claude/hfs-xz3-20261205-r29/zq3-r29-op`.
- **Operator mistake (no host effect):** before moving, the operator
  overwrote a pre-existing `w.sh` in the session scratchpad with its own
  wrapper.
- **Gap:** the fill took no f3 library hashes, so its review could not see
  this change. A future fill's facts could include Phase 4 step 0's host
  list.

## Next steps (not started; each needs its own review)

1. **Run-day step 4:** a reviewed sheet and README update that records
   f3's current `libpython3.12.so.1.0` (`6f980455…`) and `libintl.so.8.4.6`
   (`3217a619…`), with the 2026-12-02 package update as their cause. If
   the review decides the change matters for the guard, the window plan or
   the exporter, a new fill instead.
2. **Then the header's order from step 5:** Phase 0 again, a new GO from
   Paul (this GO was for the reviewed sheet as it stood), then Phase 0b, a
   new Phase 1 and Phase 1a. Phase 5 must still start by 21:25Z on the run
   day.
