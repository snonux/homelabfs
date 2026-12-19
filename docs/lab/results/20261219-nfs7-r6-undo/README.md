# NFS7 undo-w3 dry run for r6 (from r5), 2026-12-19: STOP, does not match D4

> **What:** the dry run of `nfs7-window.sh undo-w3 --run nfs7-20261219-r6
> --from nfs7-20261218-r5` on the real hosts (main `07c1ea20`, B6 merged),
> with r6's `plan.json`, compared line by line with D4
> ([NFS7-r5-fixes](../../NFS7-r5-fixes.md)). Nothing was applied.
> **When:** before any `undo-w3 --apply`. **Sections:** outcome;
> comparison with D4; the defect; components; replication; artifacts.

**Outcome: the dry run STOPs at its second step and does not match D4.**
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
