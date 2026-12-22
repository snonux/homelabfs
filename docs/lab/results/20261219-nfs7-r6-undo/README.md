# NFS7 undo-w3 dry run for r6 (from r5), 2026-12-19: round 1 STOP (B7), round 2 PASS, round 3 applied (PASS)

> **What:** the dry run of `nfs7-window.sh undo-w3 --run nfs7-20261219-r6
> --from nfs7-20261218-r5` on the real hosts (main `07c1ea20`, B6 merged),
> with r6's `plan.json`, compared line by line with D4
> ([NFS7-r5-fixes](../../NFS7-r5-fixes.md)). Nothing was applied.
> **When:** before any `undo-w3 --apply`. **Sections:** round 1
> (outcome; comparison with D4; the defect; components; replication;
> artifacts); round 2 (after B7, in `round2/`); round 3 (the reviewed
> apply, in `round3-dry/` and `apply/`).

**Round 1 outcome: the dry run STOPs at its second step and does not match D4.**
`undo-w3.log`: `FAIL slot check: want exactly one virtio-net (network0),
found: 0:5:0 0:5:1`, then `RESULT STOP undo-w3 (dry run: nothing to roll
back)`, rc 1. Nothing was changed: no stop, no start, no write on f3,
Rocky or f2. No key material was read. iom1-3, f0, f1, r0-r2 and the f2
sink were not touched. No NFS mount. SSH to Rocky worked throughout.
Operator: local lab agent, 02:39-02:41Z.

## Comparison with D4 (and the driver's `undo_w3`)

| D4 step | Expected | Dry run | Verdict |
|---|---|---|---|
| (pre) r5's evidence | `from_evidence` finds one folder naming r5; `conf_sha` `c101adf1…`, kernel 741.35.1, W3 in r5's journal | no message; the run went on | MATCH |
| 1 pin check | `pin_state` clear | `pin-check.log`: `RESULT NOT PINNED` | MATCH |
| (driver) `nfs7-net.sh status --run r5` | a read-only status of r5's network | read-only output: Rocky (51157), switch `hfsnfs` present, forwarding 0, the three `network1_*` keys, `rocky.conf` `b0ed1e08…`, pf, slots `0:5:0` and `0:5:1` virtio-net. Then `FAIL slot check`, exit 1 | **DIFFERENCE: STOP** |
| 2 W2's checks and a clean stop | replication idle, who empty, iormesh clean, `+ vms.sh … stop-rocky` | not reached | **missing** |
| 3 network rollback | `+ nfs7-net.sh rollback --run r5 --pin-clear --conf-sha c101adf1… --apply (Rocky stopped)` | not reached | **missing** |
| 4 admission and start | `+ vms.sh … start-rocky (section 2's admission, read after the stop)` | not reached | **missing** |
| 5 checks after the start | `+ wait for ssh; uname -r = 5.14.0-741.35.1.el9_9.x86_64; lan-check; boot-check` | not reached | **missing** |

## The defect (B7, for the fix round; nothing fixed here)

`undo_w3` calls `f3_tool nfs7-net.sh status --run "$FROM"`. `status`
runs `check_dry || true`, and `check_dry` ends with `slot_check`. That
check is W0's expectation, "exactly one virtio-net (network0), network1
free". `slot_check` fails through `fail`, which runs `exit 1`
(`nfs7-net.sh` line 62), so `|| true` cannot catch it. `status` therefore
exits 1 whenever network1 is present, and that is exactly the state
`undo-w3` exists to undo. The fakes evidently never ran `status` with
network1 present.

Possible fixes, not done:

- make `status` skip `slot_check`, or report it without exiting;
- or have `undo_w3` not depend on `status`'s exit code.

Either changes a tool hash, so r6's `plan.json` must be made again.

Two more gaps in the dry-run path, even once B7 is fixed (`undo_w3`,
`nfs7-window.sh` lines about 1316-1320):

- **G1:** in a dry run, step 3 is only printed. `nfs7-net.sh rollback`'s
  own dry run never runs, so its checks (the byte copy's SHA-256 against
  `--conf-sha`, the pin gate) are not exercised before `--apply`.
  - It could not pass while Rocky runs: component 2 below gives `REFUSED
    Rocky must be stopped to restore rocky.conf`.
  - Component 3 reads the copy read-only: SHA-256 `c101adf1…4c581`,
    equal to r5's W0 and to the recorded `.sha256`.
- **G2:** in a dry run, step 4 is only printed. Unlike W1b's dry run, it
  shows no projected §2 admission (W0's M0 + 12 GiB), so the reviewer sees
  no admission number before `--apply`.

## Components (read-only, after the STOP; `undo-w3-components.txt`)

These are not the reviewed dry run. They are each cut-off step in its
own tool's dry-run or read-only form:

1. `rocky_stop`, sourced, dry run: replication idle, who empty, iormesh
   clean, `+ vms.sh --approved-action stop-rocky`, rc 0. **Matches D4
   step 2.**
2. `nfs7-net.sh rollback --run r5 --pin-clear --conf-sha c101adf1…`,
   dry run: `REFUSED Rocky must be stopped to restore rocky.conf`, rc 2.
   This is expected while Rocky runs (G1).
3. f3 keep copy: SHA-256 `c101adf1…` equals `.sha256`. r5's
   `net.journal` holds switch-apply, nic-copy and nic-apply, each rc 0,
   with no rollback yet. This matches r5's state.
4. Rocky as it is now:
   - `lan-check --run r5`: PASS. enp0s5 is named by the `.link` and
     bound by MAC.
   - `boot-check --run r5`: FAIL. It sees `Wired connection 1` on
     enp0s5f1, wait-online failed, and wg0 came up 67 s after boot.
   - This is r5's known B6 state. After `undo-w3` removes network1, the
     card is gone, so boot-check should pass on the next boot.

## Replication (`replication.txt`)

The push job shows `Status: done` (Last Run 02:33:22Z), and `repl_done`
returns rc 0. Each dataset's newest snapshot has the same GUID on f3 and
f2: `@zrepl_20261219_023319_000` for the lab parent and hfs-test0..2,
`@…023318_000` for rocky. The first comparison used rocky's snapshot
name for every dataset. The lab datasets' snapshots carry `…023319…`, so
that try found nothing; the file records it.

## Artifacts and plan

- r6's `plan.json`: SHA-256
  `0014e9a64b85ab422445770812f2cd763f5bd34707685758c9fa98f1e24e090f`,
  `--expect-slot 5:1`, the same five `--repl` pairs.
- Binaries built from `07c1ea20`:
  - `homelabfs` `c48eccf2…`, reproducible with `go build -a`;
  - `nfsfront.test` `91a5fcc2…`;
  - `go env` and every tool hash are in `artifacts.txt`.
- `nfs7-net.sh` is `4e2c73d2…`. It is unchanged since r3, and r3 used
  this same tool for its applied rollback.
- **Note for r6's fill:** this folder's `plan.json` names run r6. If r6's
  fill uses another folder, two committed folders will name r6.
  `KEEP_PY`'s evidence lookup takes the first match, and `from_evidence`
  refuses more than one match. Reuse this folder for r6, or re-plan here.

## Round 2 (after B7): PASS, matches D4 (`round2/`)

The same dry run with B7 merged (5ba457f9, merged into this branch
without a rebase), 08:31:53-08:32:02Z, rc 0, `RESULT PASS undo-w3`.
Nothing was applied. r6 was re-planned here first, because the tool
hashes changed: `plan.json` and `plan.sha256` at the top of this folder
are round 2's (SHA-256 `8ad10298…5472`; round 1's `0014e9a6…` is in git
history). Round 1's other files stay as they were, because
`tools/lab/nfs7_recorded.py` and `test_nfs7_r6undo.py` read them. Round
2's output is in `round2/`. `verdict.txt` gives the verdict.

| D4 step | Dry run (`round2/undo-w3.log`) | Verdict |
|---|---|---|
| 0 r5's evidence, f3 snapshot, Rocky answers ssh | no message; `undo-w3-before.txt`; `true` rc 0 | MATCH |
| 1 pin check | `pin-check.log`: `RESULT NOT PINNED`; `test -e …PINNED` rc 1 | MATCH |
| 1 `undo-check` | slots `0:5:0`, `0:5:1` virtio-net and nothing else; three `network1_*` keys; `rocky.conf` `b0ed1e08…`; switch `hfsnfs` with member tap1; r5's journal switch-apply, nic-copy (`c101adf1…`), nic-apply, no rollback; `PASS undo-check` | MATCH |
| 2 W2's checks, clean stop | replication idle, `who` empty, iormesh clean (`undo-w3-iormesh.txt`); `+ vms.sh --approved-action stop-rocky` | MATCH |
| 3 rollback (G1) | `+ nfs7-net.sh rollback --run nfs7-20261218-r5 --pin-clear --conf-sha c101adf1…4c581 --apply`; the byte copy's SHA-256 was checked in `undo-check` | MATCH |
| 4 admission (G2), start | projected `available 27713719528 bytes` (M0 14828817640 read now with Rocky running + 12 GiB), at least 13 GiB; `+ vms.sh --approved-action start-rocky` | MATCH |
| 5 checks after the start | `+ wait for ssh; uname -r = 5.14.0-741.35.1.el9_9.x86_64; lan-check; boot-check` | MATCH |

Files in `round2/`:

- `undo-w3.log` holds everything the dry run printed. `plan.out` holds the plan's line.
- `undo-w3-before.txt`, `pin-snapshot.txt` and `undo-w3-admission.txt` are the three f3 snapshots.
- `undo-w3-admission-projected.txt` is the projection.
- `pin-check.log` and `undo-w3-iormesh.txt` are the remaining reads.
- `undo-check.out` holds the undo-check answer as cut from the log.
- `host-answers.txt` holds the five `read` rows of `tools/lab/testdata/nfs7-unrecorded.txt`, each with its rc, output and source. `true`, `who` and `test -e` print nothing in the driver, so they were repeated by hand, read-only, at 08:32:22Z.
- `artifacts.txt` holds the go env and the tool hashes. `homelabfs` is now `0934deb0…`, reproducible with `-a`. `nfsfront.test` is unchanged.

Observations (not differences from D4):

- **O1.** The projection is 27.7 GB, above f3's `hw.physmem` of 16.9 GB.
  Rocky's 12 GiB is evidently not all counted as used while it runs.
  The admission holds even without the +12 GiB, because 14.83 GB (13.8 GiB)
  is already at least 13 GiB. D4's "+ 12 GiB" overstates the projection
  but does not change the result here.
- **O2.** In `undo-w3-admission-projected.txt`, Rocky's row reads
  `… Running Stopped`: the columns are collapsed and the old state is
  left in. `vm_state_of` takes the last field, so this is cosmetic.
- **O3.** For whoever applies: `run_step` writes `undo-w3.log`,
  `pin-snapshot.txt`, `pin-check.log` and the snapshots at the top of
  this folder. Round 1's recorded files are among them. Move the apply's
  output out (as was done here), or the recorded tests read new data.

## Round 3: the reviewed apply, PASS (`round3-dry/`, `apply/`)

The steps of review item 5 (REVIEW-a55.md on a55-review-1 at 47def39)
were run from 3c66688 after the go. The plan was copied, not re-planned:
`apply/plan.json` is `8ad10298…5472`.

- **Fresh dry run** (`round3-dry/`), 08:47:20-08:47:30Z: rc 0,
  `RESULT PASS undo-w3`. The `PASS undo-check` line equals round 2's.
  M0 with Rocky running is 14828148408 bytes, at least 13958643712
  (13 GiB, the review's condition for O1).
- **Apply** (`apply/`), 08:47:46-08:48:26Z: rc 0, `RESULT PASS undo-w3`.
  - `apply/journal`: Rocky stopped 08:47:55-08:48:01Z with the clean ACPI
    stop. Rocky started 08:48:04Z, and `result rocky-started rc=0` came
    at 08:48:26Z.
  - `PASS byte copy` `c101adf1…4c581` = record = `--conf-sha`, then
    `cp -p` and `vm switch destroy hfsnfs`, then `PASS rollback` (the
    keep directory is kept).
  - Admission after the stop: available 15039472784 bytes.
  - `PASS lan-check` (enp0s5 by MAC) and `PASS boot-check: no private
    card; wait-online 48 ms; wg0 active 7087 ms after boot`. The kernel
    check passed: the driver stops on another kernel.
- **End state** (`apply/end-state.txt`, read by hand, read-only,
  08:48:38Z):
  - Rocky runs (pid 28201) with one NIC, virtio-net at 0:5:0; network1
    is gone.
  - `rocky.conf` has no network1 keys, and its SHA-256 equals the byte
    copy (`c101adf1…`).
  - Switch `hfsnfs` is absent; `vm switch list` shows public and hfslab.
  - r5's net.journal ends with rollback-conf and rollback-switch, both
    rc 0. Forwarding is 0.
  - On Rocky: `uname -r` is 5.14.0-741.35.1.el9_9.x86_64, `ip -br link`
    shows lo, enp0s5 and wg0, and `who` is empty.
- **Round 1's files** at the top are unchanged:
  `git diff --exit-code 3c66688` gives rc 0. `apply/journal` is
  copied to `journal` here, so the driver refuses W0-W9 for r6 in this
  folder (B7).
- **Cosmetic, O4:** the apply's log shows `DRY RUN: nothing is changed`
  once. That header is printed by `nfs7-net.sh undo-check`, which is
  always read-only; it is not the driver's mode.
- The `*.bin` copies in the two sub-folders were removed (`.gitignore`
  covers only the top level).
