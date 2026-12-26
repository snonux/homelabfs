# Emergency daemon wiring (EW1b, task e65)

> **What:** how `replication-serve` wires the emergency registry, the boot
> gate, the launch evidence verifier and the apply key (EW1b steps C1 to
> C5), every key off by default, with the defaults taken. **When:** before changing or testing a
> daemon emergency key, the binding or witness files, or the approval
> replay state. **Sections:** Keys; Binding file (C2); Status and
> previews (C2); Boot gate (C3); Launch evidence verifier (C4); Apply key
> (C5); Tests. This summary is not normative; the text below decides.

Status: wired in `replication-serve`, off by default, steps C1 to C5
of the [EW1b plan](../design/Emergency-EW1b-plan.md), 2026-12-19; C4's
verifier is a library the daemon cannot reach yet. *Defaults taken
under Paul's standing rule (fail closed, smallest scope, feature deferred);
the owner may override.* This page extends
[Administration, EW1 daemon dispatch](Administration.md#ew1-daemon-dispatch).
Nothing here has run on the lab. Code: `internal/emergency/hostreg`,
`internal/daemoncli/emergency.go`, `bootgate.go`, `emergencyapply.go`,
`normalnode.Config.Emergency`.

## Keys

| Key | Needs | Effect |
|---|---|---|
| `all_origin_emergency_control` (clean absolute path) | `all_origin_emergency` | load the binding, open the enrolled registry read-only, before the node starts |
| `all_origin_emergency_boot_gate` (bool) | the control key | run the boot gate before any replication state or listener |
| `all_origin_emergency_launch_id` (UUID) | the boot-gate key | this launch's ID, the only source of it |
| `all_origin_emergency_apply` (bool) | the boot-gate key | emergency audit lines and the durable approval replay state (C5) |

Each key absent means the behaviour before it existed. `serve`, `mount` and
`nfs-serve` refuse all four, like every W1 key.

## Binding file (C2)

`homelabfs.emergency-binding/1`: one strict canonical JSON object, at most
16 KiB, checked like the policy file (no symlink, regular, owned by the
daemon UID, no group or other write). Fields, all required: `registry`,
`cluster`, `run`, `minor`, `members` (the three enrolled members, a sorted
set; added in C3), `frontier_key_id`, `frontier_public_key`, `host_boot`,
`host_store`, `audit_store`, `witness`, `journal`, `broker_policy_sha256`,
`broker_allowlist_sha256`, `broker_attestation_key_sha256`. It holds no
private key. Each directory must exist as a real directory, mode 0700,
owned by the daemon UID, outside `volume_dir`, `mountpoint`, `control_dir`
and each other. The daemon creates none of them.

The registry is opened once per start with no signer and no approval
verifier. A defect, a registry never enrolled or lost continuity refuses
the start. A pending publish opens and stays pending: nothing reconciles
it but an authorized resume (C5). With `all_origin_takeover` each takeover ask
[reads it again](Takeover/12-participant-messages.md#the-one-door), read-only too.

## Status and previews (C2)

`emergency-status` answers `registry_installed` true with `state` (`ready`,
or `pending` and nothing else), `mode`, `revision`, `phase`, `transition`,
`generation`, `designated`, `control_sha256` (the current Control, the last
durable progress), `boot_gate` (`NORMAL`, `BARRED`, `RECOVERING_EMERGENCY`,
or `not-installed` without the gate key) and `witness` (the control
revision this boot made durable, or `not-installed`).

A preview checks its plan with `Registry.Preview` and returns the plan
document; the plan must answer the request (action, node, closures).
*Defaults:* the daemon has no plan source and no `loss_hold` source, so its
previews refuse by name; `loss: true` previews are refused; approve, apply
and resume stay denied and audited (a listed recovery principal is told the
registry is read-only); the accept-loss command reads the emergency state
through `registry.LossObserver`.

## Boot gate (C3)

`normalnode.Start` calls the gate once the incarnation is fixed and before
replication state, the endpoint or the listener exist. The gate loads the
binding's members, the witness `<witness>/BOOT`, the exact current Control
bytes and the launch guard, calls `gate.Decide` and acts on its outcome:

| Outcome | Written | Listener | Sessions |
|---|---|---|---|
| Refuse | nothing in the registry or witness directories | none; the start fails, so no admin socket either | none |
| NORMAL | the witness, if it changed, durable before anything else | opens | the normal Authorizer behind `gate.Authorizer` |
| BARRED | the witness | opens | no normal session is negotiated; every enrolled peer is pinned out at the endpoint; no normal authority is installed at startup or later, so the node is never READY and dials nobody |
| RECOVERING_EMERGENCY | the witness | opens | as BARRED; serving waits for C9 |

A refused start still leaves the incarnation record that `cluster.Start`
wrote, as any failed start does.

Defaults and consequences:

- **Launch ID.** Only `all_origin_emergency_launch_id`. Absent or
  malformed: "no launch id configured". Never the hostname, the machine ID,
  a PID or another file (owner default, 2026-12-18).
- **Guard.** The daemon has no launch-guard source until the broker store
  exists (C4, below), and the guard is checked before the phase. So outside tests
  **every start with the boot-gate key refuses**, a normal one included.
- **Witness** (`homelabfs.emergency-witness/1`, canonical JSON: registry,
  revision, control length and digest, guard revision). Replaced by
  temporary file, sync, rename, directory sync. A missing witness refuses
  (plan Q7): the enrollment step writes the first one. A failed write
  refuses, and the old witness stays the witness.
- **Grant sessions.** The gate admits the transfer kinds of a current
  recovery-only grant, but a Normal endpoint negotiates no session outside
  normal mode. How a grantee's session is bound is C7's question.
- No enrollment tool exists; no lab run enrolls a registry until a reviewed
  fill says where it lives (plan Q2).

## Launch evidence verifier (C4)

**Decision (observer, through the orchestrator, 2026-12-19, standing
rule):** the three format questions found on 2026-12-18 take the fail-closed
default each. They are defaults, not spec text from Takeover; a later spec
may replace them, and every one only refuses more.

1. **Coverage: one attestation per old launch.** The `attestation` Artifact
   of a LaunchEvidence is an *attestation set*:
   `"HFS-LAUNCH-ATTESTATIONS-1\0" || count:u16 || (length:u32 || bytes)*`,
   big endian, no trailing bytes. `count` equals the Plan's `old_launches`,
   and entry *i* is the signed `native-vm-stop-v1` form-2 attestation whose
   request targets exactly old launch *i* (enrolled VM of that node, same
   incarnation and launch). A missing, extra, repeated or reordered entry
   refuses. No attestation is inferred from another.
2. **Guard: derived from exactly the fenced VMs' tombstones.** Every VM the
   Plan fences must have its own broker tombstone (`guard/<vm>`) that
   revokes the fenced launch and equals the binding its attestation signed.
   The one guard is `revision` = the sum of those tombstones' revisions and
   `sha256` = SHA-256 over `"HFS-LAUNCH-GUARD-1\0" || count:u16` and, sorted
   by VM, `vm || guard || revision:u64 || tombstone SHA-256`. The evidence's
   `guard_revision` and `guard_sha256` must equal it. A VM never fenced, a
   missing or moved tombstone, a mismatch, or a later launch that was allowed before the end
   was seen (`FirstCheck`) refuses.
3. **Pins: exact, no defaults.** The request's `run` must equal the Plan's
   `run`, which must equal the binding's `run`; its `recovery` must equal
   the Plan's `transition` (the per-attempt identifier, as the attempt UUID
   is in form 1; accepted in review round 3 and stated in
   [Takeover part 9](Takeover/09-v1-authority-and-fence.md); the owner may
   override). The form-2 binding
   (Plan reference, fence predecessors, successor references, descriptors),
   serving generations and views must equal what the Plan names for that
   launch's domain. The policy, allowlist and attestation-key digests and
   the host boot come from the binding file. Anything else refuses.

Code: `internal/emergency/launchverify` (`New`, `EncodeSet`, `DeriveGuard`,
`PlanGuard`), read-only `fencebroker.ReadGuard` and `FirstCheck`, and
`hostreg.Installed.LaunchVerifier`. Only verifier version 2 with coverage
form 2 and request 2.0 is admitted; everything else stays
`ErrVerifierUnimplemented`. The verifier is built only from the binding's
pins and a read-only broker store; with a pin or the store missing it is
the refusing default. No key selects it (D11).

**Off by default, and not reachable in the daemon:** the daemon has no
broker store (the file store of 8b5 exists, nothing opens it), so it builds no pinned
verifier and still has no guard source (`ErrNoGuardSource`). Every start
with the boot-gate key therefore still refuses outside tests, and the apply
key's code below is reached only through test seams.

Steps that wait for the broker process and its signing side (task W9): C6
(the activation controller needs a broker store for the verifier and the
guard, a broker-signed approval and `Exclusion`), C7 (admission and
revocation run on the activated registry and use LaunchEvidence), C8 (exit
follows an activation). C9 (the local-only path) is opened only by C6's
activator, and it also waits for the mapping from the service's v1 frames
to emergency-format frames (plan Q1), which no spec defines; it was not
started.

## Apply key (C5)

With `all_origin_emergency_apply`, Recovery-level emergency requests are
audited as `EmergencyEvent` lines in the admin audit file and the approval
replay state is durable. Without the key they are denied as before.

- **Audit before effect.** A denied request writes one `denied` line. An
  apply writes `requested` before anything is checked, consumed or done,
  then `applied` or `rejected`. If the first append fails the request is
  denied and nothing else happens.
- **Replay state** in `<witness>/approvals`: one file per consumed approval,
  named by its nonce (`homelabfs.emergency-approval-replay/1`, canonical
  JSON: nonce, transition, plan and approval digests, audit ordinal;
  exclusive create, file sync, directory sync), then `ORDINAL`, the highest
  consumed ordinal (temporary file, sync, rename, directory sync). An
  approval is admitted only after both are durable, and the effect starts
  only after that. A restart loads the records: a consumed approval stays
  consumed, a transition stays bound to its plan, the ordinal never goes
  back. At most 1024 records; a full state refuses and forgets nothing.
- **Recovery.** A record above `ORDINAL` is the crash between the two
  writes and counts as consumed. `ORDINAL` above every record, a missing
  directory or pointer, a torn, noncanonical, misnamed, foreign-owned or
  stray file: the state is unknown, so apply is rejected. The start is not
  refused. The enrollment step makes the directory (mode 0700) and
  `ORDINAL` (`0`); the daemon never creates or deletes either.
- **Defaults (fail closed, feature deferred):**
  - `emergency-approve` is denied: the spec has the host broker's
    administrative socket sign approvals, and this process holds no key.
  - Apply is rejected with "no approval verifier": no broker key is pinned
    here, so a signature cannot be checked. Rejected before the approval
    is consumed.
  - With a verifier, apply would still be rejected with "no activation
    controller" (C6, which waits for the broker store), again before consumption.
  - `emergency-resume` is denied until that controller exists.
  The verifier and the effect are test-only seams, nil in the daemon.

## Tests

`internal/daemoncli`: `emergency_control_test.go` (C2), `bootgate_test.go`
(C3: `TestBootGateBarredAdmitsNoNormalSession`,
`TestBootGateRefuseOpensNoListener`, `TestBootGateNormalBootKeepsNormalSessions`,
`TestBootGateKeyAbsentBuildsNoGate`). `internal/normalnode`:
`emergency_gate_test.go` (`TestBootGateAbsentKeepsNormalAuthorizer` and the
hook's order and refusals). `internal/emergency/hostreg`: binding, open,
witness (`TestWitnessPersistedBeforeActing`), launch-ID and replay-store
tests (`replay_test.go`). C5: `internal/admin/emergencyadmin/replay_test.go`
(`TestApprovalReplayRefusedAfterRestart`) and
`internal/daemoncli/emergency_apply_test.go` (`TestAuditUnavailableDeniesEffect`,
`TestReplayRecordSyncedBeforeEffect`, `TestApplyRefusals`). C4:
`internal/emergency/launchverify/verify_test.go`
(`TestLaunchVerifierAcceptsPinnedForm2`, `TestLaunchVerifierRefusals` with
one row per refusal, `TestLaunchVerifierAdmitsOnlyVersion2Form2`,
`TestVerifierComesOnlyFromPins`, `TestDeriveGuard`, `FuzzDecodeSet`),
`internal/fencebroker/guardread_test.go` (`TestReadGuard`) and
`internal/emergency/hostreg/launch_test.go`.
