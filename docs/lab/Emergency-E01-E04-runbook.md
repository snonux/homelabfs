# Emergency lab runs E01-E04: runbook (EW1a/EW1b, not run)

> **Summary (not normative; the text below decides).** What: the steps for
> the lab half of task EW1 (l15): the four emergency validation profiles
> E01-E04 of [Emergency, planned validation](../spec/Emergency/03-exit-retention-gates.md)
> on the three FreeBSD guests. Written 2026-12-18; nothing here has run.
> When: before a later window opens, and before writing the window's tools.
> Sections: status; preconditions; common start and stop; E01-E04; evidence.

## Status

Written by l15 (EW1a); not run and not reviewed for a window. zq3 is
superseded and gates nothing ([Direction](../Direction.md)). EW1 is split:
l15 (EW1a) wired only the admin policy and the refusing emergency operations
([Administration, EW1 daemon dispatch](../spec/Administration.md#ew1-daemon-dispatch));
the registry, boot gate, local-only path, LaunchEvidence verifier and
controllers are task e65 (EW1b). Only the daemon UID can use the shipped
client. So **E01 below tests only the reachable negatives**; E02-E04 wait
for e65 (and a recovery-administrator client, EW4), then this file is
reviewed again. Each run needs a reviewed fill (AGENTS.md hard rules).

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
   `control` = the daemon UID (keeps test-fault available on the socket),
   `recovery` = the recovery UID only.
   Configuration: `all_origin`, `all_origin_admin`,
   `all_origin_admin_policy` = that file, `all_origin_emergency`.

## Common start and stop

- Start `homelabfs replication-serve --config FILE` on each guest; record
  `homelabfs emergency --config FILE --status` (today
  `{"registry_installed":false}`).
- Stop with SIGTERM, wait for exit, unmount normally. On a failure, stop
  and preserve every resource (control directory, audit file, journal) for
  inspection; do not clean up.

## E01: activation without positive exclusion (reachable negatives)

1. Stop one guest cleanly (quorum loss of one), then a second.
2. On the survivor, as the **daemon UID**, send `emergency-preview-activate`
   for the survivor and the run's closures, then `emergency-approve` and
   `emergency-apply` with a hand-built plan.
   Expect: preview refused ("no registry installed"); approve and apply
   refused "control denied or unsupported" (the daemon UID is never a
   recovery principal), one `denied` audit line each.
3. As the **recovery UID**, run `homelabfs emergency --status` and one
   `--request` with `emergency-apply`.
   Expect: a local client refusal (directory, socket or config ownership:
   typically the private config file is unreadable, or "admin directory
   must be owned mode 0700"); no request reaches the daemon and **no audit
   line** is written (compare the audit file before and after). Record the
   exact error.
4. Policy startup refusals, one restart each with the guest's daemon
   stopped in between: a policy listing the daemon UID for recovery, a
   policy with another `daemon_uid`, a symlinked policy, a group-writable
   policy, a noncanonical policy. Expect: replication-serve exits with the
   named error and opens no socket.
5. Throughout: the survivor's serving state and control directory are
   unchanged except the audit lines of step 2 (listings before and after).

## E02: survivor restart; old peers boot (needs e65: registry and boot gate)

1. After an activation (not possible today), restart the survivor; check
   generation, designated node and deny policy before networking.
2. Boot the barred peers on their old state; expect refusal, no autojoin.

## E03: named admission and every exit edge (needs e65 and EW4)

1. Admit one barred peer by `emergency-preview-admit` and apply; interrupt
   the baseline copy, the grant and the final barrier once each.
2. Expect recovery-only status throughout; both EXIT_COMMITTED before any
   gate opens; no local-only completion after NORMAL_REQUIRED.

## E04: capacity or survivor disk loss (needs e65: retention)

1. Fill the disposable volume toward its reserve on the survivor.
2. Expect stop-writes before the reserve, accepted outcomes kept, no trim
   without a verified archive.

## Evidence

Per run: the daemon hash, configurations and policy files (no key
material), `--status` replies, every reply of the requests above, the audit
files, control-directory listings before and after, and `uname -n` of each
guest. Results go to `docs/lab/results` with a line in `docs/Index.md`.
