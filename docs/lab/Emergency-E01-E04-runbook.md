# Emergency lab runs E01-E04: runbook (EW1, not run)

> **Summary (not normative; the text below decides).** What: the steps for
> the lab half of task EW1 (l15): the four emergency validation profiles
> E01-E04 of [Emergency, planned validation](../spec/Emergency/03-exit-retention-gates.md)
> on the three FreeBSD guests. Written 2026-12-18; nothing here has run.
> When: before a later window opens, and before writing the window's tools.
> Sections: status; preconditions; common start and stop; E01-E04; evidence.

## Status

Written by EW1's code turn; not run and not reviewed. zq3 is superseded and
gates nothing ([Direction](../Direction.md)). The daemon today installs no
emergency registry, no boot gate, no local-only path and no LaunchEvidence
verifier ([Administration, EW1 daemon dispatch](../spec/Administration.md#ew1-daemon-dispatch)),
so **every profile below can only show refusal today**: E01's expected
outcome holds trivially, E02-E04 need the deferred wiring first. Run E01 as
the first window; keep E02-E04 until their wiring lands, then review this
file again. Each run needs a reviewed fill (AGENTS.md hard rules).

## Preconditions (every window)

1. Read `docs/Lab-operations.md` and `docs/Test-automation.md`; follow
   `docs/Lab-replication.md` before touching snapshots.
2. Inspect actual VM state on f3. Rocky must be stopped (cleanly) before the
   three guests run; never run the guests with Rocky, never force-kill Rocky.
3. Guest SSH host keys pinned from `docs/lab/f3-known_hosts`; access via f3.
4. Disposable run-owned volume and control directories only; no production
   data, PVs, consumers or NFS; never the received sink or iormesh.
5. Build the daemon from the commit under test; record its hash.
6. Per guest, a policy file (`homelabfs.admin-policy/1`, canonical, mode
   0600, owned by the daemon UID): `read` = daemon UID and the recovery UID,
   `control` = daemon UID or empty, `recovery` = the recovery UID only.
   Configuration: `all_origin`, `all_origin_admin`,
   `all_origin_admin_policy` = that file, `all_origin_emergency`.

## Common start and stop

- Start `homelabfs replication-serve --config FILE` on each guest; record
  `homelabfs emergency --config FILE --status` (today
  `{"registry_installed":false}`).
- Stop with SIGTERM, wait for exit, unmount normally. On a failure, stop
  and preserve every resource (control directory, audit file, journal) for
  inspection; do not clean up.

## E01: activation without positive exclusion

1. Stop one guest cleanly (quorum loss of one), then a second.
2. On the survivor, as the recovery UID, send `emergency-preview-activate`
   for the survivor and the run's closures, then `emergency-approve` and
   `emergency-apply` with a hand-built plan.
3. Expect: preview refused, approve/apply refused, one `denied` audit line
   per Recovery request; the survivor's serving state and control directory
   unchanged (compare listings before and after).
4. Negatives on the same window: the daemon UID as caller (denied), a policy
   listing the daemon UID for recovery (startup refused), a symlinked or
   group-writable policy (startup refused).

## E02: survivor restart; old peers boot (needs registry and boot gate)

1. After an activation (not possible today), restart the survivor; check
   generation, designated node and deny policy before networking.
2. Boot the barred peers on their old state; expect refusal, no autojoin.

## E03: named admission and every exit edge (needs admit and exit wiring)

1. Admit one barred peer by `emergency-preview-admit` and apply; interrupt
   the baseline copy, the grant and the final barrier once each.
2. Expect recovery-only status throughout; both EXIT_COMMITTED before any
   gate opens; no local-only completion after NORMAL_REQUIRED.

## E04: capacity or survivor disk loss (needs retention wiring)

1. Fill the disposable volume toward its reserve on the survivor.
2. Expect stop-writes before the reserve, accepted outcomes kept, no trim
   without a verified archive.

## Evidence

Per run: the daemon hash, configurations and policy files (no key
material), `--status` replies, every reply of the requests above, the audit
files, control-directory listings before and after, and `uname -n` of each
guest. Results go to `docs/lab/results` with a line in `docs/Index.md`.
