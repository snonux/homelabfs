# Emergency daemon wiring (EW1b, task e65)

Status: wired in `replication-serve`, off by default, steps C1 to C3 of the
[EW1b plan](../design/Emergency-EW1b-plan.md), 2026-12-18. *Defaults taken
under Paul's standing rule (fail closed, smallest scope, feature deferred);
the owner may override.* This page extends
[Administration, EW1 daemon dispatch](Administration.md#ew1-daemon-dispatch).
Nothing here has run on the lab. Code: `internal/emergency/hostreg`,
`internal/daemoncli/emergency.go`, `internal/daemoncli/bootgate.go`,
`normalnode.Config.Emergency`.

## Keys

| Key | Needs | Effect |
|---|---|---|
| `all_origin_emergency_control` (clean absolute path) | `all_origin_emergency` | load the binding, open the enrolled registry read-only, before the node starts |
| `all_origin_emergency_boot_gate` (bool) | the control key | run the boot gate before any replication state or listener |
| `all_origin_emergency_launch_id` (UUID) | the boot-gate key | this launch's ID, the only source of it |

Each key absent means the behaviour before it existed. `serve`, `mount` and
`nfs-serve` refuse all three, like every W1 key.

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
it but an authorized resume (C5).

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

## C4 is not written: three decisions it needs

Plan step C4 (the pinned form-2 LaunchEvidence verifier and a read-only
guard reader) was stopped before any code. Its accept path needs three
mappings that no spec defines, and for each the only safe default is to
keep refusing, which is what the daemon does today
(`DefaultLaunchEvidenceVerifier`, `ErrNoGuardSource`). Found 2026-12-18.

1. **One attestation, several old launches.** A `native-vm-stop-v1`
   request names one `Target` (one VM, one launch), and the signed
   attestation embeds that one request
   ([Takeover](Takeover/09-v1-authority-and-fence.md)). A LaunchEvidence
   carries one `attestation` Artifact but must cover every `old_launches`
   entry of its Plan, and a three-member Plan has at least two. No format
   says how one Artifact proves several stops.
2. **The cluster guard.** The frontier, the witness and each CAS bind one
   `guard_revision` and `guard_sha256`. The broker keeps one tombstone per
   VM (`guard/<vm>`), each with its own revision, and none for a VM that
   was never fenced. No rule derives the one value from the many.
3. **The form-2 request's `run` and `recovery`.** The strict codec pins
   both. No text says which emergency identifiers they are (the binding's
   run, the Plan's transition, or others).

Until an owner decision fills these in, the verifier stays the refusing
default and the daemon has no guard source, so every start with the
boot-gate key refuses. C5 (approvals, replay, audit lines) does not depend
on C4 and can proceed with the test-only guard seam.

## Tests

`internal/daemoncli`: `emergency_control_test.go` (C2), `bootgate_test.go`
(C3: `TestBootGateBarredAdmitsNoNormalSession`,
`TestBootGateRefuseOpensNoListener`, `TestBootGateNormalBootKeepsNormalSessions`,
`TestBootGateKeyAbsentBuildsNoGate`). `internal/normalnode`:
`emergency_gate_test.go` (`TestBootGateAbsentKeepsNormalAuthorizer` and the
hook's order and refusals). `internal/emergency/hostreg`: binding, open,
witness (`TestWitnessPersistedBeforeActing`) and launch-ID tests.
