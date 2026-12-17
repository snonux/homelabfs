# Controlled-runtime run preparation (zq3 G2/G3)

> **Frozen since 2026-12-17:** the guest path is now [local NFS](../../docs/NFS-guest-path.md). This code stays
> unchanged as the way back and is removed after the NFS gate has passed (task `d55`).

`cmd/hfs-runtime-prep` prepares the inert inputs of one disposable
[controlled runtime](../controlledruntime/runtime.md) run. It is a workstation
tool: it never reads the operator private key (only records its path for the
signer), contacts a host, starts a runtime, initialises a volume or signs.
Nothing it writes carries native, guest, readiness or approval authority.
Preparation (s34) used no SSH, lab, VM, mount, install or private key.

## G2: generate

```
hfs-runtime-prep generate --spec /private/spec.json --output /private/new-bundle
```

The spec is a closed JSON schema (`Spec` in `spec.go`, exact Go field names,
duplicate/unknown/aliased keys refused) with every runtime capacity explicit;
[`testdata/zq3-spec.json`](testdata/zq3-spec.json) is a zq3-shaped example
that passes the actual runtime validation. The fresh `0700` bundle contains:

| File | Content |
|---|---|
| `runtime-config.json` | `homelabfs-controlled-runtime/1` config: two scopes, host receipt private keys, guest/operator public keys, resolved exporter argv |
| `keys/{host,guest}-N.key` | fresh Ed25519 seeds (lowercase hex, no newline: the signer's key form) |
| `volume-init.json` | G3 plan: helper pin, volume config/control/volume/mountpoint paths, fresh volume UUID |
| `request-template.json` | every signer field known now (key paths, sessions, public keys, mounts without device name/control nonce, guest budget, operator key path) |
| `generation.json` | review record: hashes of all files, sessions, public keys, VM, volume, `OperatorPrivateKeyRead:false` |

Before writing anything, the generated config goes through the **actual**
`controlledruntime.Run` on Linux (strict file decoder plus
`validateRuntimeConfig`, which then refuses with `Unsupported` before creating
any owner) with only VolumeConfig/OwnerDirectory/EnrollmentFile swapped for a
private sandbox. The sandbox (a `.v…` directory holding a transient copy of
the config) is created beside `--output`, not in `$TMPDIR`, and removed
afterwards. Because the runtime also checks the sandbox's lifecycle socket
against `sockaddr_un`, the parent of `--output` must be at most about 75
characters long; a longer one refuses with a clear message. The generator itself checks the real paths (clean, absolute,
disjoint, lifecycle socket within `sockaddr_un`) and the view controller's
enrollment-time work rule, which the runtime applies only inside the bootstrap
window. It also checks `Budget.Guest` against the guest floors
(`guestfloor.go`, w54), which the runtime does not check at all. zq3-r3's
`reservations` 32 failed every mount at bind_super. Two terminal mounts need
reservations ≥ 380 and received ≥ 60; the kernel provider refuses less at
provisioning. They also need about 280 MiB control and 242 MiB ordinary bytes,
a floor measured from the guest accounting, which the kernel enforces only at
mount. The example spec uses 1024/256 slots and 512/512 MiB, which raises
the guest accounting checked against `GuestBytes` from 772.5 to 1665.25 of
2048 MiB. On FreeBSD `generate` refuses: there `Run` would continue natively.
Build the tool from a commit whose `internal/` equals the candidate source
`e0cca0c` (true for `main` at `975cf80`); `generation.json` records the VCS
revision when stamped. The w54 floors change only `internal/runtimeprep`,
which the runtime daemon does not import, so its validation is unchanged.

Scopes: Session, GuestMount, Cluster, Export, OriginNode/OriginIncarnation,
user namespace, realm and ticket anchor/nonce are fresh UUIDs; VM is the argv
`-U` UUID; Volume is the planned volume. Configuration, Generation,
OriginJournal, ExporterIncarnation and FuseSession stay empty for the runtime's
actual proposal; GuestBoot stays empty for the signer. Authority/policy/registry
hashes are domain-separated run labels (the controlled profile has no normal
authority). OriginNode is not daemoncli's `node.json` ID; no controlled check
compares them. The mount idmap hash is SHA256 of the only admitted map,
`{"gid":[[0,0,4294967295]],"uid":[[0,0,4294967295]]}`.

### Exporter argv and the G4 record

The exporter argv is owned by G4
([`tools/lab/directlaunch`](../../tools/lab/directlaunch/README.md)), whose
`argv.py generate` needs the session UUIDs, while this generator draws them.
The order is therefore:

1. Spec `Exporter.Args` = the G4 controlled argv for the run and tap (the
   example spec holds the `zq3-r1`/`tap100` one), with `{{session:0}}` and
   `{{session:1}}` as the hfs0/hfs1 `hfs-controller` values.
   `hfs-runtime-prep generate` substitutes its fresh sessions.
2. `argv.py generate --session <hfs0> --session <hfs1>` with the sessions from
   `generation.json` (`Sessions[].DeviceTag`/`Session`).
3. Both must pass, and neither file is ever edited by hand:

```
python3 -I -B tools/lab/directlaunch/argv.py verify --record bhyve-argv.json \
  --record-sha256 SHA --runtime-config BUNDLE/runtime-config.json
hfs-runtime-prep check-argv --bundle BUNDLE --record bhyve-argv.json --record-sha256 SHA
```

`check-argv` requires the pinned record bytes, the bundle's run ID, the same
session for each share tag, the same exporter path and digest, the config's
`Exporter.Args` equal to the record's `args` element by element and in order,
and `args_sha256` recomputed as argv.py's canonical JSON. A mismatch means
regenerating from a corrected spec (new sessions, then a new record). The
test suite builds a genuine record with argv.py's own `build_record` from the
generated sessions and runs both checks.

`Exporter.Args` (without argv[0]) is parsed with bhyve's own getopt string.
It must define exactly two controlled 9p devices in this form:

```
-s 0:7:0,virtio-9p -o pci.0.7.0.sharename=hfs0 -o pci.0.7.0.hfs-controller={{session:0}}
-s 0:8:0,virtio-9p -o pci.0.8.0.sharename=hfs1 -o pci.0.8.0.hfs-controller={{session:1}}
```

bhyve's virtio-9p legacy option parser treats every `name=value` inside
`-s B:S:F,virtio-9p,...` as a share name, so the inline form
`virtio-9p,sharename=hfs0,hfs-controller=UUID` fails in bhyve ("more than one
share name") and is refused here. Also refused: stock/path or `ro` 9p exports,
`-k` config files, a PCI `-o` node before its `-s` or a `device` override, a
repeated slot, placeholders elsewhere, missing/invalid `-U`, more or fewer than
one VM name, more than 64 arguments or 64 KiB.

### Capacity notes

The admission package caps the runtime's aggregate pools at 4 GiB, so
`Budget.HostBytes` cannot exceed 4 GiB although the xz3 installation proposal
describes a 6 GiB host envelope. `Views` uses 6 MiB sources (room for the
4 MiB canary plus metadata).

`SourceBytes` is a budget for the volume's lifetime, not for its live tree
(task lv4). A source cut is the whole applied catalog plus every payload,
and the bounded store drops nothing: one receipt per applied operation,
every object ever created, a tombstone per removed name, released pins, and
the payload of an unlinked file. One modelled zq3 run
(`TestZQ3RunWorkloadFitsLifetimeBounds`, about 1,280 CALLs) ends with a cut
of about 4.3 MB (4,298,298 bytes in one run; the figure moves by a few
bytes with the width of the timestamps): T5's removed 4 MiB canary and
about 104 kB (101.6 KiB) of catalog. So a volume takes one such run; a
second T5 on the same volume would not fit. A made and removed directory
costs about 2,406 bytes (± a few, timestamp widths;
`internal/viewcontrol/source_bytes_lifetime_test.go`).

At the limit the volume degrades cleanly (task mv4): a mutation is refused
`NoSpace`, and cleanup still works. A FORGET or RELEASE of a last reference
journals its pin's release, about 137 bytes of catalog. The source
preflight keeps room for one such receipt, at its widest (about 154 bytes),
per pin that is still active, charged to the operation that takes the pin,
so a release always fits and no other operation can use those bytes. That
room is part of `SourceBytes`: at most `Limits.Pins` receipts (4,096 by
default, about 630 kB), in practice the pins held at one time. Before mv4 a
FORGET that no longer fit left its claim PENDING and its session answering
`WouldBlock` for good.

A catalog can still be short of that reserve: one that was filled before
mv4, or whose `SourceBytes` was lowered. What happens there (task sv4):

- A CALL that journals nothing is checked against the plain limit and
  still works: a LOOKUP of an object that is already pinned, a FORGET or
  DESCRIPTION_RELEASE that is not the last reference, SYNC,
  DESCRIPTION_CLOSE and PROCESS_EXIT. (Between mv4 and sv4 these were
  refused `NoSpace` too.)
- A FORGET or DESCRIPTION_RELEASE of a last reference still fits while its
  one receipt fits the plain limit. When not even that fits it ends
  TERMINAL `NoSpace` with nothing changed: the host keeps the grant and its
  pin. The Linux guest keeps the token's record, logs one rate-limited
  line and does not block the mount for a refused FORGET
  (`tools/integration/linux9p/README.md`, sv4); a refused
  DESCRIPTION_RELEASE still blocks its session.
- Recovery is never refused by the reserve: the pin of a create whose
  mutation was journaled before a crash is checked against the plain
  limit.
- Every mutation and every new pin is refused `NoSpace`.

`Views.Sources` must be at least `viewcontrol.MinSources(domains) = 2*domains
+ 4`, which is 8 for the two zq3 sessions (derivation in
`internal/viewcontrol/source_floor.go`). zq3-r7 had 2 and refused even
mount(8)'s PROCESS_EXIT with `NoSpace`. The generator refuses such a spec,
and so do the runtime and the controller.

The floor is not a workload budget. Admissions outside a recall drop cuts
that no lease or recall event pins, so lease-free I/O holds one cut however
long it runs. What uses Sources is cuts pinned by leases that a VIEW_RETIRE
has not compacted yet, and the drains of one recall. The o64 workload model
(below) peaks at 2 cuts. The example uses 10, the floor plus 2 (i64 used 12;
o64 moved two units to the provider window budgets).

Each source unit costs `3*SourceBytes` = 18 MiB of `LedgerBytes`. Its runtime
cost is 5x that (3x through `WorkBytes`, 2x through the lifecycle endpoint),
so 90 MiB of the 4 GiB host budget. Other fixed owners already take most of
that budget: the 1 GiB transport ledger, the 652 MiB C8 arenas, 4 copies of
each provider's budgets, the 274 MiB exporter and the 64 MiB guest copy.
So the example cuts the service share from 1 GiB to 192 MiB.

`Budget.ServiceBytes` is accounting only. No runtime owner reserves from it,
and neither the old 1 GiB nor the new 192 MiB has a measurement behind it. To
revisit it, measure the runtime's semantic-service memory during a zq3 batch
(peak RSS of the runtime minus its other owners, or a Go heap profile of
`fsservice`). Then set the share to that peak plus a margin, and take any
increase from `Views.Sources` at 90 MiB per unit, keeping the host total
within 4 GiB.

#### Provider and bridge bounds (task o64)

zq3-r8 would have failed early in T1: every CALL, reads included, takes one
provider claim with `SourceCreditBytes` and `ClaimCreditBytes`, and before o64
nothing ever returned them, so 16 MiB / 1 MiB refused m0's 17th CALL.
Retirement now recycles retired claims (`internal/controlledvalidation`
README), so the provider budgets bound the unretired window, and it prunes
the bridge's released grant tombstones, so `CapabilityIdentities` bounds live
grants plus tombstones awaiting retirement. `CredentialRevisions` (one row
per guest process and credential revision) counts, since rt4, the processes
that have not exited plus exited ones that still have an unretired claim or
earmark or a live PATH or DESCRIPTION grant bound to their credentials (ROOT
and DOMAIN grants keep no rows): the RETIRE that ends the
last such use drops the process's rows (`guestbridge/credential_recycle.go`).
The bridge's `Exited` markers are never dropped (the spec keeps the exited
marker), so they grow by one small entry (about 60 bytes) per exited process,
bounded only by the bridge's 8 MiB session-row budget. Since jt4 the provider's `processes` bucket (one row per process
that closes or exits, bounded by `Claims`) drops a process's row when its
PROCESS_EXIT completes, and the bridge drops that process's `CloseSequences`
rows at the same point, so both count processes that have not exited yet.

`TestZQ3RunWorkloadFitsLifetimeBounds` (`internal/viewcontrol`) drives one
zq3 run's CALLs at this spec's exact values and requires each bound to hold
twice the measured need. Measured per domain (m0, the busier one; about
+-25% against the guest kernel, see `zq3_workload_model_test.go`): 1076
CALLs over the run, 258 grants issued, 42 processes. With a 24-claim guest
window (the guest retires only when its own reserve fails):

| Bound | Need (m0) | Value |
|---|---|---|
| unretired claims: `RetainedBytes / ClaimCreditBytes`, `SourceBytes / SourceCreditBytes` | 24 + the kept snapshot owner = 25 | 65 MiB / 1.25 MiB = 6.5 MiB / 128 KiB = 52 |
| `ClaimCreditBytes` (one entry: plan, result, outcome, 2 bridge snapshot copies) | 610 KiB (a 64 KiB cross-domain READ) | 1.25 MiB |
| `SourceCreditBytes` (one mutation encoding) | 5.4 KiB measured; a full 64 KiB WRITE is about 69 KiB | 128 KiB |
| `Claims` (unretired entries and the `processes` bucket of processes not yet exited, jt4) | 42 processes | 128 |
| `CapabilityIdentities` (grant rows; each READDIR reserves 256) | 24 rows + 256 | 1024 |
| `Capabilities` (live grants; each READDIR reserves 256) | 22 live + 256 | 640 |
| `CredentialRevisions` (processes not yet recycled, rt4; the terminal tuple keeps 1) | 42 | 128 |

The guest kernel always sends READDIR with `"limit":256`, and the bridge
reserves the limit against both grant bounds for the call, so the old 64 /
128 refused every listing. A full 256-entry directory page would not fit
`ClaimCreditBytes`; the zq3 directories hold a few entries.

`ClaimCreditBytes` depends on the bridge snapshot, which every claim entry
stores twice (the planned entry and the protected snapshot copy). The plan
check is `entry + proposed result + snapshot + outcome + 4 KiB`, about
`2*S + 2*R + 4 KiB` with S the session snapshot (about 2 KiB per grant row,
0.6 KiB per credential row, 8.5 KiB for one with 1024 groups) and R the
result (128 KiB hex plus 87 KiB decoded for a 64 KiB READ). At 1.25 MiB, S
must stay below about 400 KiB, about 200 grant rows. `CapabilityIdentities`
1024 does not bound S that tightly, and it cannot: the READDIR reservation
forces it above 256 although the rows stay small (24 peak, S 101 KiB peak).
So the generator does not reject the pair; this dependency is the reason a
spec change must rerun `TestZQ3RunWorkloadFitsLifetimeBounds`.

Coverage: this spec covers a zq3-r8 run through bootstrap, the k64 gate,
Phase 9, T1-T4 and T6-T11 with 2x margin. T5's mapped dirtying (1024
dirty pages, each a DIRTY_RESERVE and a DIRTY_FREEZE view ticket) used to
need about 2050 view identities, because `Views.Identities` (64) counted
every ticket the controller ever admitted (about 630 MiB of host budget at
32 KiB of `LedgerBytes` each). Since task q64, VIEW_RETIRE recycles retired
tickets, and since f84 the ACK archive and recall UUIDs are pruned
(`viewcontrol/recycling.go`). `Identities` therefore bounds the view tickets
alive at once, not a lifetime count. `TestZQ3LeaseCyclesRecycleViewIdentities`
drives hundreds of lease cycles (1100 measured) at these exact Views
values. T5 itself stays deferred until it is re-planned and run; no T5
pass is claimed here.

`Views.ControlTickets` rose from 8 to 24 in task qe4 (zq3-r16 R16-1: T1's
m1 re-acquire met a control charge of 9 and was answered BLOCKED). 24 is
below the `LedgerBytes` ceiling of 28 at the other values and leaves more
than twice T1's peak. `TestZQ3SpecControlTicketsGrantT1Profile` and
`TestZQ3SpecControlTicketsSurviveElevenSteps` (`internal/viewcontrol`) replay
T1's control-ticket pattern at these exact Views values; they bound that
pattern only, not the other steps' workloads.

| Bound | Rule | Example |
|---|---|---|
| `ControlTickets` | answered releases stay charged until a VIEW_RETIRE passes them, plus one reserved release per lease holder; zq3-r16 T1 peaked at a charge of 9, including the re-acquire itself (R16-1) | 24 |
| `LedgerBytes` | >= 128 KiB x (Reservations + Tickets + ControlTickets) + 32 KiB x Identities + 3 x SourceBytes x Sources = 187.5 MiB | 188 MiB |
| `WorkBytes` | >= 3 x LedgerBytes + 6 x SourceBytes + 128 MiB = 728 MiB | 736 MiB |
| providers | 4 x (RetainedBytes + SourceBytes + 4 KiB x Claims + 16 MiB) per domain = 352 MiB | 704 MiB for 2 |
| host total | <= `HostBytes` 4 GiB | 4057.2 MiB (38.8 MiB spare) |

#### View families: legacy and live mode (tasks uv4, vv4)

This is the one place for choosing `Views.LiveFamilies` and for what an
operator sees when a family bound is reached; the specs, the package READMEs
and the [vv4 design](../../docs/design/vv4-family-retirement.md) link here.
The signed `Bounds.LiveFamilies` (`viewcontrol.Bounds`, omitempty) selects
the mode:

| | Legacy mode (no `LiveFamilies`; the zq3 spec before task tx4) | Live mode (`LiveFamilies` L, 2 to 4095; the zq3 spec since tx4, L = 92) |
|---|---|---|
| guest bound | 4096 families ever created per session (`HFS_VIEW_FAMILIES_MAX`), refusal `-ENOSPC` | L places held per session (`hfs_view_families_bound`), refusal `-ENOSPC`; a process's places come back when its record is released (PROCESS_EXIT answered, every family of it retired) |
| host bound | 4096 rows per session, never deleted (`MaxSessionFamilies`), refusal `ErrFamilyBound` (NoSpace) | L + 1 rows present per session (`familyRoom`); at the bound the sweep drops exited processes' retired families first (`sweepExitedFamilies`), then `ErrFamilyBound` |
| lease-taking processes | 2048 over the session's life (two families each) | L / 2 whose records the guest still holds, any number over the session's life |
| `LedgerBytes` floor | no family term, decided (task 1x4, below): a low-slack ledger can still overflow | `domains × (L + 1) × (FamilyRowBytes + SealRowBytes)` = `domains × (L + 1) × 2816` (`LiveFamiliesLedgerBytes`) |
| tested | Go tests, guest harnesses, every zq3 lab run so far | Go tests and guest harnesses only; **never run in the lab** (the lab part of vv4 S6) |

Live mode needs a host with vv4 S2 and S3 (tasks px4, qx4) and a guest
kernel with S4 (task rx4). An old host fails the operator signature of an
enrollment that carries the field (`New` answers Permission; the strict
decoders refuse the unknown field earlier), and an old guest refuses it
`-EPROTO`, so the mount fails cleanly instead of running mixed modes. The
lab candidates r30 and r31 were built before S3 and cannot serve it: r31's
bundle comes from the older legacy spec (`main` `bf7cfd2`) and stays legacy
mode; the next candidate built from `main` after tx4 runs live mode and
needs a rebuilt guest kernel and host.

##### Choosing `LiveFamilies`

The rule, checked by `validBounds` on the host and `hfs_go_bounds` on the
guest (both refuse an enrollment below it):

```
LedgerBytes >= today's floor (the rule above)
             + domains × (LiveFamilies + 1) × (1536 + 1280)
```

1536 is `viewcontrol.FamilyRowBytes` (a family row with its latest receipt,
measured 1442 bytes with live mode's `Process`), 1280 is `SealRowBytes` (the
row's copy in a terminal seal snapshot, measured 1245 bytes;
`TestFamilyRowBytesCoverTheEncodedRow`). The `+ 1` is the family of the
session's latest protected VIEW_RETIRE, which the host keeps beyond the
guest's count.

For this spec (2 domains, 524,288 bytes of slack above the floor;
`TestValidBoundsLiveFamiliesTerm` on the host and `mount_hello`
`enrollment-live-families` on the guest check the 92/93 edge):

| L | term `2 × (L + 1) × 2816` | at today's 188 MiB | lease-taking processes held at once |
|---|---|---|---|
| 64 | 366,080 | fits, 158,208 spare | 32 |
| 92 | 523,776 | fits, 512 spare | 46 |
| 93 | 529,408 | refused | 46 |
| 128 | 726,528 | refused, 202,240 short | 64 |

- **92 is the largest value that fits today's `LedgerBytes`**, the design's
  proposal, and what the zq3 spec sets (Paul's decision of 2026-12-11, task
  tx4; `TestZQ3SpecLiveMode` pins it, and `TestGenerateLiveFamiliesEdge`
  shows the generator refusing 93, 1 and 4096 through the actual runtime
  validation). The one family count from the lab is 70 rows, both sessions
  together, in a controller ledger copy saved about 45 s after zq3-r28's
  R28-1 T6 block (task 8r4's analysis,
  [tools/integration/linux9p/README.md](../../tools/integration/linux9p/README.md#a-closed-completion-package-returns-its-unused-slots-8r4),
  "What held the slots"; read from raw pages, so an older page copy is not
  ruled out). That is one moment of a run that stopped there, not a
  whole-run peak, but 92 live per session is above it; peak places held
  per session have never been measured.
- **93 or more needs `LedgerBytes` raised** by at least the shortfall.
  128 needs at least 202,240 bytes more; in practice 256 KiB, to
  188.25 MiB. At up to five host bytes per ledger byte (3 x `WorkBytes`, 2 x
  lifecycle endpoint) that is at most 1.25 MiB of the 38.8 MiB spare in
  `HostBytes`, and the `WorkBytes` rule then needs 728.75 MiB, still under
  the 736 MiB set.
- Any change of the zq3 spec changes its enrollment, so the bootstrap
  fixture (`tools/lab/retained9p/testdata/bootstrap/`) is regenerated with
  it (`TestExportBootstrapFixture`; tx4 did so for 92). Setting the value
  was step S6's repository part (task tx4); its lab run is still open.
  What that run must show is under "Live mode in the lab" below.

##### When a family bound is reached: what an operator sees and does

Read from the code, not run in the lab (live mode has never run there).

| What is seen | Mode | Cause | What to do |
|---|---|---|---|
| a process's lease is refused `-ENOSPC` by the guest; nothing is charged and the session is not blocked | legacy | the session created 4096 families (its 2049th lease-taking process) | permanent for this session: end it (unmount); a new session needs a new enrollment ("Filling the signer requests" below) |
| the same | live | the session holds L places: processes whose records are not released yet (live, or exited with a family not yet retired, or with an unanswered PROCESS_EXIT), plus families whose process has no record, which keep their place until teardown | transient: places come back as such processes exit and their families retire. If it recurs under the workload, raise L (a new spec and enrollment, see above). A record whose PROCESS_EXIT failed keeps its places until teardown; that session is blocked anyway |
| a lease's VIEW_ACQUIRE (or another first ticket of a new family) fails `-EPROTO` at once and the guest blocks the session; the host's transport ledger has that cell blocked with class `NO_SPACE` (`ErrFamilyBound`, final for its cell since task 6y4). `NO_SPACE` is the transport.db class only: on the wire the blocked cell's FETCH reads `fsapi.IO` (guestbridge `Transport.Read`), EIO through FUSE, which the exporter answers as ERROR INVALID (lib9p `hfs9p.c` `_error_reason`), which the guest turns into `-EPROTO` (`hfs_bridge_error`), so the guest's block line shows `exporter ERROR 1`, not NO_SPACE or CAPACITY; the host changed nothing (in live mode a sweep's drop may have been saved) | either | only a guest that does not keep its own bound reaches the host's (legacy: more than 4096 families; live: a place given back too early) | a guest defect: keep the evidence, end the session |
| the guest session blocks after a view exchange answered Unavailable, Permission or Stale at a new family | live | the exit read failed (`Provider.ExitedProcesses`: provider closed, no provider for the session, a scope that is not the provider's, or undecodable bridge snapshot). An availability failure, never NoSpace; nothing changed | treat as a provider failure: check the provider's state and logs; a Stale exit read means a damaged provider ledger |
| a resumed PROCESS_EXIT stays PENDING and every CALL of the session answers WouldBlock | either (provider) | the N3 merge of an older snapshot's exit marker did not fit the snapshot owner's retained credit even in its fallback form (`mergeExited` answers NoSpace) | nothing frees that credit: the session stays blocked and has to be ended (`TestExitMarkerOverCreditFailsClosed`) |
| every view exchange of every domain answers Unavailable after a ledger write was refused NoSpace | legacy | the family rows filled the `LedgerBytes` slack (376 rows here) before any session reached 4096: `save` refused and poisoned the controller for the rest of its life | the accepted legacy risk (task 1x4, below): end the sessions and enroll again, in live mode; live mode reserves its rows in the floor and cannot reach this through families |

A blocked guest session logs the raw reason in its session-block line
([protocol spec](../../docs/spec/Retained-9p-protocol.md), oc4).

##### Live mode in the lab: what the first run must observe (vv4 S6)

The zq3 workload under live mode should show, at L = 92, what the guest
harness case `controlled_received --scenario live-bound` (task 5y4,
`TestControlledReceivedActualLiveBoundSequential` and `...Concurrent`;
tools/integration/linux9p/README.md, "vv4 S3 and S4 together, past the
bound") and the host test `TestLiveFamiliesDropExitedLeaseProcesses`
(`internal/controlledruntime`) show at L = 8:

- **Enrollment.** The signed enrollment and proposal carry
  `"LiveFamilies":92` last in `Bounds`, and both guest sessions mount (an
  old guest refuses `-EPROTO`, an old host Permission: a candidate built
  before S3/S4 cannot run this spec).
- **The guest counting.** The guest exports no places counter outside the
  harness (`nr_view_families` has no sysfs or log line), so the lab sees
  the count only through its effects: no `-ENOSPC` from the family bound in
  any case, no session-block line, and the host's rows below. Peak places
  held per session (design Q1) can be bounded from the host's rows only
  (rows present <= places held + 1, precondition P-G); a direct
  measurement needs a guest counter that does not exist yet.
- **The host dropping rows.** Read from a read-only copy of the controller's
  view ledger (bbolt) taken between cases or after the stop, as the harness
  does (`readOpenViewLedger`): per session, `Families` rows present never
  above 93 (L + 1), each row naming its `Process`, `LastRetire` set; and,
  once a session has created more than 93 families (distinct family keys
  seen across checkpoints), families created exceed rows present, every dropped row being an exited process's retired
  family (the harness's 5y4 series: 40 created, 31 dropped in 4 sweeps,
  peak 9 = L + 1). The evidence archive must hold that ledger copy (or a
  count of it per checkpoint) for this to be checked; if it does not, the
  fill has to add it. The only lab count is 70 rows for both sessions in
  one ledger copy of zq3-r28 (taken after its T6 block, above), so zq3's
  matrix may never reach 93 in one session: a run that does not reach it
  shows live rows and retirement but no drop, and its record must say so
  rather than claim the sweep.
- **No failure path.** No transport cell blocked with class `NO_SPACE`
  (`ErrFamilyBound`), no exit read answered Unavailable, Permission or
  Stale, no PROCESS_EXIT left PENDING, no `LedgerBytes` NoSpace.

##### Decided (legacy mode): no family term in the `LedgerBytes` floor (tasks uv4, 1x4)

**Decision (2026-12-12, task 1x4, delegated by Paul):** no budget change
and no legacy-mode family term in the floor. Live mode is the fix: its
term (above) reserves every row a session can hold and each row's seal
copy, and the zq3 spec runs live mode (`LiveFamilies` 92, task tx4). An
enrollment in legacy mode keeps the documented risk below: its family rows
and seal copies use the slack above the floor, so a low-slack ledger can
exceed `LedgerBytes` before any session reaches 4096 families, which
stops the controller for every domain. New enrollments should set
`LiveFamilies`; legacy mode remains only so that existing enrollments keep
their bytes and ledgers.

What follows is the analysis behind the decision.

In legacy mode the controller keeps one row per view ticket family for
good, and since uv4 bounds them at 4096 per session
(`viewcontrol.MaxSessionFamilies`, the guest's HFS_VIEW_FAMILIES_MAX). Live
mode bounds the ledger for enrollments that set `LiveFamilies` (its term
above); legacy mode stays without a term (decided above). The `LedgerBytes` rule above
has no term for legacy rows, so they use the slack: 188 MiB less 187.5 MiB
is 524,288 bytes, 376 rows at the measured 1393 bytes (row plus retirement
receipt), 188 per session. Above that a protected write can exceed
`LedgerBytes`, which stops the controller for both sessions. The one lab
count, a zq3-r28 ledger copy after its T6 block, had 70 family rows for
both sessions (see "Choosing `LiveFamilies`"). A terminal seal also copies a sealed session's
rows into the ledger with no reserve in legacy mode (design 3.6, Q8).

uv4 did not add the term, and 1x4 decided against it, because it does not fit this example as it is:

| | Bytes |
|---|---|
| term, 2 sessions x 4096 x 1536 (`viewcontrol.FamilyRowBytes`) | 12 MiB |
| `LedgerBytes` rule with it | 199.5 MiB, so 200 MiB (now 188) |
| `WorkBytes` rule with it | 764 MiB (now 728 needed, 736 set) |
| host cost: 5 bytes per ledger byte (3 `WorkBytes`, 2 lifecycle endpoint) | 60 MiB; 52 MiB with `WorkBytes` at exactly 764 |
| spare in `HostBytes` | 38.8 MiB |

So adding it would need one of `Budget.ServiceBytes` (192 MiB, accounting
only), `Views.Sources` (10, the floor plus 2; one unit is 90 MiB of host
budget) or `HostBytes` to change, 52 to 60 MiB of host budget that does
not exist. With it go a regenerated
bootstrap fixture (`tools/lab/retained9p/testdata/bootstrap/`, whose bounds
must equal this spec's) and larger `Bounds` in every Go test rig (the term
is 6 MiB per domain; most rigs enroll 8 to 48 MiB). The guest's own bounds
check (`hfs_go_bounds`) would stay laxer and needs no rebuild.

## Filling the signer requests (after the runtime started)

```
hfs-runtime-prep enroll-request --template BUNDLE/request-template.json \
  --proposal /private/proposal-copy.json --boot-id UUID --provider-nonce UUID \
  --device-names virtioA,virtioB --observer /private/observer.json --output /private/enroll-request.json
hfs-retained9p-operator enroll --request /private/enroll-request.json --output /private/new-enrollment
hfs-runtime-prep bind-request --template BUNDLE/request-template.json \
  --provision /private/new-enrollment/provision.json --awaiting /private/awaiting-guest-bind.json \
  --output /private/bind-request.json
hfs-retained9p-operator bind --request /private/bind-request.json --output /private/new-binding
```

`enroll-request` refuses a proposal whose sessions, host/guest keys, volume or
domain order differ from this generation, a proposal boot other than the
measured one and ticket families that collide with the ordinary family. It
copies each proposal control nonce into its mount. Device names are the guest's
actual 9p virtio devices in domain order (`virtioN`, for example the directory
under `/sys/bus/virtio/drivers/9pnet_virtio/` whose `mount_tag` is `hfs0`).
The observer input is closed JSON (`ObserverInput`, version
`homelabfs-runtime-observer-input/1`) with hex hashes of the f3 SSH binary,
pinned Rocky known-hosts file and installed-admission manifest (G5), the
run-only identity path (G6) and the guest address. `bind-request` reads the
runtime's `AWAITING_GUEST_BIND` stdout line, requires `publication:null`,
recomputes the provision payload hash exactly as the runtime does and refuses a
mismatch, then takes the group ID from the single original group. Measuring
the boot/nonce/device names and transferring files remain G1 duties.

## G3: source-matching volume/node initialisation

Chosen: a **separate pinned helper**, not a runtime change, so the xz3
candidate needs no rebuild. The helper is the actual `cmd/homelabfs`
(`node-init`, `volume-init --disposable-validation`, `inspect`) built from the
candidate source commit:

```
tools/lab/build-init-helper.sh /private/new-helper-dir
```

It builds FreeBSD/amd64 with `CGO_ENABLED=0`, `-trimpath`, `GOPROXY=off`,
pinned `GOAMD64=v1` and `GOFIPS140=off` and the caller's `GOEXPERIMENT`
removed (the toolchain default, `nodwarf5`, is recorded), twice with
independent caches, and requires identical bytes. A rebuild with hostile
`GOAMD64`/`GOEXPERIMENT`/`GOFIPS140` exported gave the same hash. On 2026-11-08 it
reproduced SHA256
`8c02b98fca3781cba6d64e9e5ba6caa0bb70b461298f85805bef2e77dd2c6e80` (Go
`go1.26.10-X:nodwarf5`; the same go.mod/go.sum hashes as the candidate daemon).
The helper is kept at that hash: the candidate daemon is built with
`go1.27.4-X:nodwarf5` since the 2026-11-24 Fedora 45 re-pin, but the helper
is not package content and is not rebuilt for it (each candidate's evidence
says why it still applies).
It is only ever used for these three commands, never as a daemon; it is not the
quarantined CGO-disabled runtime.

On f3, as root, after staging the helper under the private prefix (`0500`, one
link):

```
/usr/local/bin/python3.12 -I -B tools/lab/runtime-volume-init.py \
  --plan BUNDLE-COPY/volume-init.json --plan-sha256 SHA256 --record NEW_RECORD
```

`runtime-volume-init.py` checks the plan pin and closed schema, requires every
target to be new under owner-controlled private parents, hashes the helper
(root-controlled ancestors, single link) before and after, writes an intent
record, runs node-init, writes the daemoncli config (planned volume UUID plus
the actual node ID), runs volume-init and inspect (identical output required),
creates the empty `0700` mountpoint the FUSE shell requires and writes a result
record with file hashes. Each command has a 30 s deadline and a 64 KiB output
cap; on a deadline only that exact helper child is killed and the attempt is
`uncertain`. Nothing is deleted on failure; retries need a new run directory.

## Local evidence

`go test ./internal/runtimeprep` generates from the example spec and validates
through the actual runtime entry point, initialises the planned volume with the
same daemoncli code and opens it with `daemoncli.OpenControlled` and the
generated limits (service volume equals the scope volume), and drives both fill
steps through the actual external signer with a throwaway operator key, checking
the signed bind's provision hash. It builds a G4 record with argv.py's own
`build_record` from the generated sessions and passes both `check-argv` and
`argv.py verify` (when `python3` is available; otherwise that test skips).
Negative cases cover every generator, argv, request, check-argv and
runtime-owned refusal listed above, including the 64-argument and 64 KiB
argv bounds. `tools/lab/test_runtime_volume_init.py`
covers the helper with a fake for failure paths and, with
`HFS_HOMELABFS_TEST_BINARY`, a real local `cmd/homelabfs`. Root, the f3
filesystem and the runtime's actual proposal/native identities are declared
boundaries; nothing here proves native FreeBSD behavior.
