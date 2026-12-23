# et4: cleanup can never be refused for lack of capacity on the guest lane or the host claim window (design)

> **History since 2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md).
> 9p, the custom kernel and zq3 are frozen. Start no new work from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.


Status: **design only, for Paul's approval.** Nothing here is implemented.
No product code, test, patch or pin changes with this document. No r29 runs
until this design is implemented and reviewed (Paul, 2026-12-04).

**Scope of the guarantee.** "Never refused for lack of capacity" covers the
guest's lane (slots, Received, bytes) and the host's claim window (claim
identities, retained and source credit). It does **not** cover two other host
tables that a cleanup can fill: the per-domain process lock-owner tokens and
the per-session close sequences (4.4). Those are tracked as a separate task,
outside et4.

**Revision 3.** Review round 2 blocked revision 2 (`1c9e14e`) with three doc
findings. Revision 3 makes these changes:

- **The host can hold one claim more than the guest counts.** Its bridge
  snapshot owner keeps one retired claim's credit, so the host's count is at
  most `nr_requests + 1`. runtimeprep now requires a host window of at least
  **49**, and fallback (b) is recomputed (4.5).
- **T12's ordinary-only variant is fixed.** At r28's budget it could neither
  go red nor reach the window. It now runs at the harness default budget, and
  T12 asserts the window invariant directly.
- **Two more host limits are listed** in 4.4 and 8.3, as outside et4:
  process lock-owner tokens and `CloseSequences`.
- **Non-blocking fixes.** 8r4 has merged; the gap row now covers the DECLINED
  QUERY; a refused earmark returns `-ENOSPC`; T12's cleanups past the window
  are expected to fail; 4.2 points to a new process's first close; the "+1"
  is advisory; and two settled-sounding items are now decisions for Paul (D14,
  D15).

**Revision 2.** Review round 1 blocked revision 1 (`e8f2da1`). Revision 2
made these changes:

- **Host claim window.** It adds the host's per-domain claim window, which
  revision 1 missed (4.5), and the guest-side window rule G11.
- **Per-package slot limit.** It specifies one limit per package (3.5).
  8r4's code assumes 16 slot credits.
- **Corrected figures.** It corrects the capacity levers in section 1 and adds
  the spec's own w54 floor section to the change list.
- **Non-blocking corrections.** It applies them all: ABANDONED gaps, the
  scratch-buffer code change, the dup'd-close path, every place a unit is
  returned, refusals after numbering, MaxCapabilities 640, the r29 headroom,
  and a source for every figure.

It follows zq3-r28 R28-1
([run record](../lab/results/20261130-zq3-r28/README.md#r28-1-m0-blocked-in-t6-after-an-ordinary-lane-charge-failed-at-501-of-512-slots))
and task 8r4. 8r4's partial fix has merged into main as `936f72f`; its patch
is byte-identical to `1ff0e7f`, which this design was sized against. It makes
a closed completion package return its unused slots. It does not reserve
anything for cleanup.
Paul chose the mix on 2026-12-04:

- one full ordinary reserve per mount;
- a small, fixed-size cleanup reserve, charged when the grant is made, for
  every held object whose cleanup needs a request: DESCRIPTION_CLOSE and
  DESCRIPTION_RELEASE for a description, FORGET for a path token, and
  PROCESS_EXIT for a process record.

**Where the facts come from.** Each number is tagged:

- **[M] measured**: by a harness run or a lab run, with its source named;
- **[C] derived from the code**: from the patches at `c3b8193` plus `1ff0e7f`,
  the Go daemon, or `internal/runtimeprep/testdata/zq3-spec.json`, with the
  arithmetic shown;
- **[A] assumed**: an estimate, with the reason given.

The arithmetic was checked with small scripts, run under a 2 GiB memory cap
and not committed. Their formulas are the ones in `hfs_completion.inc` and
`hfs_received.inc` (appendix A). With x86_64 struct sizes they reproduce two
charges measured earlier **to the byte**:

- a full ordinary request, 36,559,105 bytes ([M], 8r4 review `lim-real`; w54);
- a view release ticket, 26,786,357 bytes ([M], gn4).

## 1. Summary

- **What a cleanup costs today.** Each cleanup call takes a fresh full
  ordinary request when it runs: 18 slots, 3 Received and 36,559,105 bytes
  ([M]). On a full lane that charge is refused. A refused DESCRIPTION_RELEASE,
  FORGET or PROCESS_EXIT blocks the mount. A refused DESCRIPTION_CLOSE only
  makes `close(2)` fail.
- **The design.** A cleanup call only needs a small, fixed package: its reply
  is closed and at most 9,699 bytes ([C]).
  - **The cleanup unit.** A request record of 128 KiB plus a *cleanup-profile*
    completion package with its own 5-slot limit. That is **7 slots,
    2 Received and 3,085,789 bytes (2.94 MiB)** ([C]), about 1/12 of a full
    request.
  - **Charged before the grant is sent.** A full lane therefore refuses the
    `open`, `lookup` or `mkdir` with ENOSPC before any native bytes, rather
    than the cleanup later. This is the same pattern as gn4's view release
    tickets.
  - **One unit per cleanup.** A path token holds 1 unit, a description 2 (its
    first close and its release), a live process record 1.
  - **Used once.** The cleanup uses its own unit as its request charge, and
    the unit returns when the host retires that cleanup request.
- **The host's claim window needs a bound of its own** (4.5).
  - **The window is 52.** Every ALLOCATE reserves host claim credit until the
    claim is retired. In zq3's spec that allows at most **52** unretired claims
    per domain ([C]).
  - **Revision 1 could exceed it.** The guest retires only when a lane charge
    fails, so cleanups alone could pass 52 and block the mount on the host.
  - **The recommendation.** A guest-side window: each unit also holds one claim
    slot in a per-session window of **48**. A full window first runs
    `hfs_retire` on the session's own retirement lane, then refuses the
    *grant* or ordinary call. In addition, `runtimeprep` refuses a spec whose
    host window is below **49**: the host keeps one retired claim more than
    the guest counts (its bridge snapshot owner). zq3's 52 passes, so its
    Providers stay as they are.
- **Other host limits stay outside et4.** Process lock-owner tokens (128 per
  domain in zq3, never recycled) can block a mount at the 129th distinct
  process that closes or exits. Close sequences (128 per session) can fail a
  `close(2)`. Both are listed in 4.4 and tracked separately.
- **The per-mount reserve** (18 slots, 3 Received, 34.9 MiB) becomes an
  overflow pool for paths beyond the normal cleanup:
  - gap resolution after a REJECTED cleanup, when the cleanup's own package
    cannot hold it (as built, it can: see T6 and section 6);
  - a second uncertain retry;
  - the Received-copy fallback.

  A healthy cleanup never needs it (section 6).
- **The guarantee holds through a BLOCKED or delayed retirement**, on the
  guest lane and the host claim window. Every live object still holds its own unused unit and its window
  slot. What retirement delays is the *next grant*, which then fails with a
  clear ENOSPC.
- **The capacity cost is real** (section 7). On r28's budget (512 ordinary
  slots, 128 Received and 512 MiB for both mounts), on top of the T6 replay
  baseline:

  | Additional objects | Today | et4 | + D4 | + D3 | + D3 and D4 |
  |---|---|---|---|---|---|
  | path tokens | 106 | **34** | 35 | 34 (no effect) | 35 |
  | open files | 53 | **12** | 13 | 17 | 17 |

  - **r28's own T6 state still fits:** 466 of 512 slots and 107 of 128
    Received.
  - **The headroom is thin.** It is about 2 ordinary requests, 4 tokens or 5
    processes. With 13 live processes instead of the 6 assumed, it no longer
    fits. **So at4 should land before r29** (D13).
- **Where the change lands.** The guest kernel (patches 0003 and 0005),
  `internal/runtimeprep/guestfloor.go` (the floor and the new window check),
  docs and tests. The daemon, exporter and wire protocol do not change.

## 2. Why cleanup fails today ([C])

`hfs_flush`, `hfs_release`, `hfs_forget_work` and `hfs_process_exit_work` all
call `hfs_call(..., control=true)`. `hfs_call_control_bytes` maps the four
cleanup opcodes of both controlled tuples to the **ordinary** byte lane.
`hfs_call_once` → `hfs_call_reserve` then takes two charges:

- a fresh 4 MiB request reservation (1 slot);
- a full `hfs_completion_new(..., HFS_BODY_MAX)` package (17 slots, 3
  Received).

Both are retried once after `hfs_retire_shared`. If the lane cannot supply
them, the call fails with ENOSPC before it is numbered. Then:

- `hfs_release`, `hfs_forget_work` and `hfs_process_exit_work` call
  `hfs_session_block`;
- `hfs_flush` only returns the error to `close(2)`.

The cleanup request stays in `session->requests` until a RETIRE moves the
floor past it (`hfs_retire`). Until then:

- its lane charge stays held;
- on the host, its claim credit stays reserved too (4.5).

So the charge returns only after the host retires the cleanup. That is why a
single per-mount reserve (option A) cannot guarantee the next cleanup.

## 3. Sizing

### 3.1 What one cleanup call does ([C])

The four opcodes follow the same path: `hfs_call` → `hfs_request_run`.

1. **ALLOCATE** (`hfs_request_allocate`). It takes a transient carrier and a
   Received owner R1. R1 is kept as `request->allocation_receipt` until the
   request is freed. Nothing in the guest reads it; it is only freed. On the
   host, ALLOCATE reserves the claim's retained and source credit (4.5).
2. **CALL.** A transient carrier and a Received owner R2. R2 is freed after
   the parse, unless the reply is REJECTED; then it is kept as
   `request->refusal`.
3. **QUERY,** polled every 10 ms for up to 30 s. Each poll takes a transient
   carrier and a Received owner. The TERMINAL reply R3 is kept as
   `request->response`.
4. **Two copies of the result.** `request->result` is a Received copy, kept
   until retirement. The caller's borrow copy is freed at once by the caller.
5. **Retirement** (`hfs_retire`) frees the request, closes its package and
   unreserves its record. The RETIRE itself is paid for by the preowned
   retirement lane.
6. **Only after a gap:** retirement calls `hfs_controlled_resolve_gap`. A gap
   is set by REJECTED, or by an hh4 ABANDONED answer to ABANDON, which sets
   `request->gap`. Gap resolution takes four things:
   - a scratch buffer, today `2 × HFS_BODY_MAX`;
   - a GAP_RESOLVE carrier;
   - a Received owner R4 (`gap_response`);
   - a proof copy.

Every exchange finds the request's own package through `hfs_completion_find`
(matched by claim, credentials and intent). RELEASE_CELL uses the control
lane's progress package. So after its request charge, a cleanup touches no
lane capacity except `hfs_received_copy`'s fallback to `provider->reserve`
once the package is full.

**What a cleanup does not need ([C]).** These hold for all four opcodes:

- no cookie and no `hfs_begin`, because cleanup callers call `hfs_call`
  directly;
- no view stamp, because `control=true` skips `hfs_view_snapshot_target`;
- no view ticket and no family;
- no capability in the reply. The guest's `hfs_result_validate` sets
  `wanted = 0` for these opcodes, and the host's `capNeeds` returns 0. A
  cleanup therefore never creates another object that needs cleanup.

### 3.2 Request and reply sizes per opcode ([C])

**The request.** The payload of ALLOCATE, CALL and GAP is
`{"claim":…,"credentials":…,"intent":{"args":…,"opcode":…}}`. Its parts are
bounded by the guest's own buffers:

- claim: at most 4,096 bytes (`hfs_buf_init(&request->claim, 4096)`). The
  real maximum is 2,317 bytes with a 1,024-byte subject.
- credentials: at most 16,384 bytes (the buffer). The real maximum is 11,542
  bytes with 1,024 groups.
- a capability: at most `HFS_CAP_MAX`, 8,192 bytes (checked in
  `hfs_cap_parse`).
- the envelope: the code's own checked bound is `payload + context + 1024`.

| Opcode | args (max, bytes) | payload (max) | command (max) |
|---|---|---|---|
| DESCRIPTION_CLOSE `{close_sequence, description, process}` | 8,295 | 28,848 | 33,968 |
| DESCRIPTION_RELEASE `{description, release_sequence}` | 8,248 | 28,803 | 33,923 |
| FORGET `{count, object}` | 8,232 | 28,774 | 33,894 |
| PROCESS_EXIT `{exit_sequence, process}` | 68 | 20,616 | 25,736 |

**The replies.**

- **ALLOCATE** answers `{claim, status:ALLOCATED}`, **CALL** answers
  `{claim, code, status}`, and **GAP_RESOLVE** answers
  `{claim, proof_hash, status}`. All three carry no receipt (`producer.go`
  returns none for them). The code already caps them at
  `HFS_CONTEXT_MAX + 4096 + 1024` = 9,216 bytes (`hfs_control_request`), as
  the admission spec says.
- **QUERY PENDING or INDETERMINATE** has `result:null` and is smaller still.
- **QUERY TERMINAL**:
  `{"cell":…,"context":CTX,"op":"QUERY","payload":{"claim":CLAIM,"result":RESULT,"status":"TERMINAL"},"protocol":P,"verification":null}`.

  **Why the cleanup QUERY reply is at most 9,699 bytes:**
  - *The host's result is closed.* For these four opcodes, `fsservice` returns
    a `Result` with only `Position` set: `execute.go` for the Release and
    Forget branches, and `locks.go` `lockCommand` for DescriptorClose and
    ProcessExit. `controlled.go` adds `Generation`.
  - `guestbridge/result.go` `encodeResult` then writes `attributes:null`,
    `capabilities:[]` (`capNeeds` is 0), `capacity:null`, `count:0`,
    `data:""` and `entries:[]` (only READDIR has entries). The rest is an
    `id` of 64 hex digits and a publication. The longest code is
    `TooManyLinks`.
  - *The publication is bounded.* `validatePublication` fixes its 8 keys and
    the 12 keys of `result_ref`. With every UUID, hash and u64 at its maximum
    it is 1,070 bytes, so the whole result is at most 1,265 bytes.
  - *There is no receipt.* `controlledruntime/producer.go` `produce` returns
    no receipt for QUERY, so `verification` is `null` on both the mapped
    (16383) and terminal (32767) tuples (`finishMapped`).
  - *The guest's envelope check fixes the rest.* `hfs_reply_scope` requires
    exactly these 6 fields. With the guest's caps of 4,096 bytes on the
    context and on the claim, the total is 4,096 + 4,096 + 1,265 + 126 fixed
    + 116 protocol text = **9,699 bytes**.
- **Why the guest never holds a bigger reply,** whatever the host sends:
  - `hfs_transport_chunk` refuses `body_len > response.max_body` with EPROTO
    before it calls `kvmalloc`;
  - `hfs_control_request` checks `json->len > retained_body` again.

  The guest's memory is therefore bounded by its own cap, not by the host's
  good behaviour. A larger reply is a protocol error: the call fails and the
  mount blocks, as any EPROTO does today.
- **The design adds one check** (D8, section 10). For these four opcodes the
  guest also requires the exact closed result shape: `attributes`, `capacity`
  null, `count` 0, `data` empty, `capabilities` and `entries` empty. That
  turns the host's behaviour into a checked contract.

### 3.3 The cleanup profile and the unit ([C])

**Proposed constants.** Every request with a cleanup opcode uses them,
whether prepaid or not (patch 0005):

| Constant | Value | Why |
|---|---|---|
| `HFS_CLEANUP_PAYLOAD_MAX` | 32,768 | ≥ 28,848, the largest payload |
| `HFS_CLEANUP_COMMAND_MAX` | 37,888 | payload + `HFS_CONTEXT_MAX` + 1,024, the code's own envelope bound |
| `HFS_CLEANUP_BODY_MAX` | 12,288 | `HFS_CONTEXT_MAX` + 4,096 + 4,096 ≥ 9,699, the largest QUERY reply |
| `HFS_CLEANUP_REQUEST_BYTES` | 131,072 | the record and its buffers; see below |
| `HFS_CLEANUP_SLOTS` | 5 | the package's own slot limit (3.5) |
| `HFS_CLEANUP_RECEIVED` | 2 | Received children at once; see the phase table |

**Code changes the profile needs.** These sit beside the new package
parameters:

- **Package fields.** `struct hfs_completion` gets `slot_limit` (3.5) and a
  `command` cap.
- **Carrier charge.** `hfs_control_request` charges and allocates the command
  buffer at the package's command cap instead of `HFS_BODY_MAX`.
- **Payload buffer.** `hfs_call_prepare` allocates the payload at
  `HFS_CLEANUP_PAYLOAD_MAX` for cleanup opcodes.
- **Gap buffers.** The gap path shrinks to the cleanup payload cap:
  - `hfs_controlled_resolve_gap`'s scratch `hfs_completion_reserve(...,
    2 × HFS_BODY_MAX)` and its `expected` buffer;
  - `hfs_request_resolve_gap`'s payload buffer.

  For a cleanup request all three become `2 × HFS_CLEANUP_PAYLOAD_MAX`
  (64 KiB) and `HFS_CLEANUP_PAYLOAD_MAX`. **Without this change the gap path
  needs about 2 MiB more**, and the 715,098-byte overflow figure below would
  be wrong.
- **Reply cap.** The QUERY reply cap follows from the package body through the
  existing `hfs_completion_body` clamp.

**The request record.** Its buffers are:

| Item | Bytes |
|---|---|
| the record itself | ≤ 1,024 [A] |
| claim | 4,096 |
| intent (args + 64) | ≤ 8,359 |
| credentials | 16,384 |
| original context | 4,096 |
| payload | 32,768 |
| **total** | **66,727** |

That is 74,752 bytes after kmalloc rounds each buffer up to a power of two.
A 128 KiB allowance leaves at least 56 KiB of margin.

**The building blocks** ([C], appendix A):

| Piece | Bytes |
|---|---|
| carrier, QUERY reply (command 37,888, reply 12,288) | 456,432 |
| carrier, small reply (ALLOCATE/CALL/GAP, 9,216) | 401,136 |
| Received owner, QUERY reply (`rcap(9,216, 12,288)`) | 607,707 |
| Received owner, ALLOCATE/CALL/GAP reply (`rcap(37,888, 9,216)`) | 1,015,259 |
| result copy (`rcopy(12,288)`) | 209,057 |

**What is live in each phase.** "Ch" counts the children of the package that
are live at once:

| Phase | Live children | Ch | Received | Bytes |
|---|---|---|---|---|
| ALLOCATE | R1, carrier | 2 | 1 | 1,416,395 |
| CALL | R1, carrier, R2 | 3 | 2 | 2,431,654 |
| QUERY poll | R1, carrier, owner | 3 | 2 | 2,079,398 |
| QUERY retry beside one retained uncertain carrier | R1, old carrier, new carrier, R3 | 4 | 2 | 2,535,830 |
| final | R1, R3, result copy, borrow copy, one retained uncertain carrier | 5 | 2 | 2,497,512 |
| CALL REJECTED | R1, R2 (refusal), temporary copy | 3 | 2 | < 2.1 M |
| *gap resolution (REJECTED; a cleanup is never ABANDONed, see T6), with the scratch buffers shrunk: the GAP_RESOLVE exchange* | *R1, R2 if present, scratch, GAP carrier, R4, proof copy* | *6* | *3* | *≤ 3,669,282* |
| *after the GAP, the DECLINED QUERY* | *R1, scratch, R4, proof copy, QUERY carrier, QUERY owner* | *6* | *3* | *3,317,026* |

**The package's capacity** is the largest normal phase plus one carrier:
R1 + R3 + 2 copies + 2 carriers + 5 credit records = **2,954,184 bytes**. It
covers every normal phase above.

**The two gap rows do not fit** by one child, one Received and at most
715,098 bytes. The DECLINED QUERY row stays within that bound: 3,317,026 ≤
3,669,282. The gap path draws the remainder from the per-mount overflow pool
(section 6).

**The unit's charge** ([C]):

| Part | Slots | Received | Bytes |
|---|---|---|---|
| request record (128 KiB + one 48-byte credit) | 1 | 0 | 131,120 |
| package parent (capacity + struct + credit) | 1 | 0 | 2,954,424 |
| 5 slot credits (2 of them Received) | 5 | 2 | 245 |
| **unit** | **7** | **2** | **3,085,789** (2.94 MiB) |

**The full-lifecycle alternative,** which prepays the gap row and drops the
pool, rebuilt from the same pieces ([C]):

- normal phase: R1 + owner + 2 copies + carrier = 2,497,512;
- gap formula of today's full package, with the shrunk scratch:
  2 × 1,015,259 + 607,707 + 456,432 + 2 × 401,136 + 2 × 32,768 = 3,962,465.

The capacity is max(normal, gap) + 8 × 48 = 3,962,849. The charge is
131,120 + (3,962,849 + 192 + 48) + 8 × 49 = **4,094,601 bytes, with 10 slots
and 3 Received**.

**At rest, a unit costs almost no RAM** ([C]). It is accounting, not memory:
7 credit records of 48 bytes and one 192-byte completion, about 0.6 KiB per
unit. Real allocations happen only while the cleanup runs.

### 3.4 The per-mount reserve, floors and memory

**The per-mount reserve.** As Paul chose, it is one full ordinary request
charge: 18 slots, 3 Received and 36,559,105 bytes ([M]). Both mounts together
take 36 slots, 6 Received and 73,118,210 bytes (69.7 MiB). Only its package
part is ever used (section 6). D2 asks whether to shrink it to the package
alone: 17 slots, 3 Received and 32,364,753 bytes ([C]).

**Floors ([C], extending w54's derivation in `hfs_controlled_internal.h`,
`guestfloor.go` and the spec's "Mount slot floor (w54)").** The floor is what
stays charged while each mount is bound, bootstrapped and serving its first
operation. Per mount, it gains:

- the per-mount reserve: 18 slots, 3 Received;
- 2 PROCESS_EXIT units, for the mount process and the first operation's
  process;
- up to 3 grant units, if the first operation is a CREATE: 1 token and 2 for
  the description. A worst case is chosen, because the floor cannot know the
  first operation.

| Per mount | Today | With et4 |
|---|---|---|
| ordinary slots | 75 | 75 + 18 + 5 × 7 = **128** |
| ordinary Received | 12 | 12 + 3 + 5 × 2 = **25** |
| ordinary bytes | 126,724,304 (121 MiB) | 126,724,304 + 36,559,105 + 5 × 3,085,789 = 178,712,354 → **171 MiB** |
| claim-window slots (new, 4.5) | – | ROOT + first operation + 5 units = 7 of 48 |
| control (unchanged) | 95 slots, 15 Received, 132 MiB | same |

**The ordinary floor now sets the provisioning minimum** (today the control
floor does):

| Mounts | Reservations | Received | Ordinary bytes |
|---|---|---|---|
| two terminal mounts (today) | 380 | 60 | – |
| two terminal mounts (et4) | 2 × 2 × 128 = **512** | 2 × 2 × 25 = **100** | **342 MiB** |
| the spec's four-mount fixture (et4) | 4 × 2 × 128 = **1,024** | 4 × 2 × 25 = 200 | – |

The four-mount fixture is the derived positive in the admission spec. Its
1,024 reservations would sit **exactly** at the new floor (8.1). r28's budget
(1,024, 256 and 512 MiB) passes for two mounts.

**The worst case.** The lane is shared by both mounts, and the claim window
(4.5) adds a per-mount cap:

| Limit | Units |
|---|---|
| lane, slots: (512 − 36) / 7 | 68 |
| lane, Received: (128 − 6) / 2 | **61**, for both mounts together |
| lane, bytes: (536,870,912 − 73,118,210) / 3,085,789 | 150 |
| claim window, per mount: 48 − at least 1 request | **47** |

So one mount holds at most 47 units. That is 145,032,083 bytes, or
173.2 MiB with its own reserve. Both mounts together hold at most 61 units
and both reserves: 249.2 MiB.

**Total memory.**

- **The ceiling is unchanged** at the ordinary lane cap, 512 MiB in r28.
- **Idle, the reserves cost almost nothing:** under 40 KiB of credit records.
- **If every cleanup ran at once,** the allocations are bounded by the
  charges. The 13% to 15% allocator rounding quoted in the brief was not
  measured here ([A]). Applied to the 249.2 MiB worst case it gives 282 to
  287 MiB, still under the cap.

### 3.5 The per-package slot limit ([C], blocking fix)

**Today's package code assumes 16 slot credits per package:**

- `hfs_completion_create` reserves all `HFS_COMPLETION_SLOTS` (16) credits;
- `hfs_completion_reserve` admits children until `nr_slots == 16`;
- 8r4's `hfs_completion_take_unused` walks all 16 positions from 15 down;
- `hfs_completion_release_slots` walks all 16 too.

**What breaks with 5 credits.** Positions 5 to 15 are NULL. Two failures follow:

1. **A 6th child gets no slot.** `reserve` would admit 11 more children than
   there are slot credits.
2. **A close can release credits still in use.** `take_unused` would spend its
   keep budget (`keep = nr_slots`) on the 11 empty positions first, then
   release the real credits of live children. The lane would undercount the
   slots in use.

**Specification:**

- `struct hfs_completion` gets `u32 slot_limit`, with `1 ≤ slot_limit ≤
  HFS_COMPLETION_SLOTS` and `received_limit ≤ slot_limit`.
  `hfs_completion_create` takes it as a parameter:
  - existing callers pass `HFS_COMPLETION_SLOTS`, so nothing changes for them;
  - the cleanup profile passes `HFS_CLEANUP_SLOTS`;
  - the overflow pool passes 16.
- **create** reserves exactly `slot_limit` credits; the first `received_limit`
  of them are Received.
- **reserve** refuses with `-ENOSPC` when `nr_slots == slot_limit`. The
  Received check is unchanged.
- **take_unused** walks `for (i = slot_limit; i-- > 0;)`. Positions at or
  above `slot_limit` are never read and never spend the keep budget. The
  plain slots are `slot_limit − received_limit`. The rule that a plain child
  may use a Received slot once the plain ones run out is unchanged, measured
  against that count.
- **release_slots** walks `i < slot_limit`. It keeps its NULL skip.
- **capacity** counts `slot_limit × sizeof(credit)` for the child records.
- `_Static_assert(HFS_CLEANUP_RECEIVED <= HFS_CLEANUP_SLOTS &&
  HFS_CLEANUP_SLOTS <= HFS_COMPLETION_SLOTS)`.

The tests and mutations are T13 and M20 to M23 in section 9.

## 4. The guarantee

### 4.1 Rules that must always hold

- **G1 Prepay.** A request that can return a grant needing cleanup charges
  that grant's units before it is numbered. That covers LOOKUP, CREATE,
  MKDIR and SYMLINK for a PATH token, OPEN and CREATE for a DESCRIPTION, and
  the first capture of a process. Each unit holds a lane charge **and one
  claim-window slot** (G11).
  - If the charge fails, the grant fails with ENOSPC: no claim, no cell, no
    native bytes. The usual one `hfs_retire_shared` round runs first, and for
    the window one own-session `hfs_retire`.
  - ROOT and DOMAIN need no unit: ROOT's forget count is 0, and DOMAIN has no
    cleanup opcode.
  - READDIR entries (minor 4) are already paid for by READDIR_CLEANUP from
    their parent request.
- **G2 One owner.** Every unit has exactly one owner at a time: the charging
  caller, the held object, or the cleanup request. Ownership moves as a
  pointer, under `session->lock`, and the old field is cleared in the same
  critical section. A unit is never copied.
- **G3 Dedicated.** A unit is used only by the cleanup claim of its own
  object and opcode. It is never offered to `hfs_retire`, to a pressure round,
  to another opcode or to another object. An idle unit is not a request, so
  retirement cannot free it.
- **G4 No fresh charge at cleanup time.** A mandatory cleanup takes no slot,
  no Received slot, no byte and no window slot. Mandatory means
  DESCRIPTION_RELEASE, FORGET, PROCESS_EXIT and a description's first
  DESCRIPTION_CLOSE. Its request record and package *are* the unit. On the
  normal path, every exchange, Received owner and copy draws from that
  package.
- **G5 The unit covers the normal path.** The phase table in 3.3 proves it,
  including one retained uncertain carrier with a retry beside it. The
  package's own slot limit (3.5) enforces it. A reply above 12,288 bytes is
  refused before allocation (3.2).
- **G6 No recursion.** A cleanup reply carries no capability, so a cleanup
  never creates an object that needs cleanup. Retirement frees requests and
  JSON only, never an inode or file reference, so it never starts a cleanup.
- **G7 Returned exactly once.** A unit returns to the lane and the window in
  exactly one of these ways:
  - unused, at one of the put sites in 5.3;
  - with its cleanup request, when `hfs_retire` frees it (existing code), or
    at `hfs_session_free`.

  A retained session keeps it forever, like every other charge it holds.
- **G8 Overflow only beyond the normal path.** The per-mount reserve is drawn
  only for the gap row, for a second uncertainty and for the copy fallback.
  It is never used as a whole request. If it is exhausted, a gap's retirement
  waits one round; a healthy cleanup is never refused because of it.
- **G9 The guest lane is conserved.** At every moment, the ordinary lane holds
  at least the units of all live objects plus the units inside unretired
  cleanup requests. A cleanup only *moves* a charge from an object to a
  request; it never adds one. A late retirement can therefore fail the next
  *grant*, but never the lane charge of a live object's cleanup.
  - **G9 alone says nothing about the host.** That is G11's job.
- **G10 One claim per object.** Each object's cleanup is sent as a fresh claim
  at most once. A retry after an unclear reply is the same claim: an exact
  retry, or 614's authenticated QUERY continuation. It finds the same package
  through `hfs_completion_find` and needs no new unit.
  - **When a mandatory cleanup finds no unit,** it logs a WARN and falls back
    to a fresh charge (today's behaviour), and the WARN fails the tests.
  - **These cleanups have no unit by design, so the WARN excludes them:** a
    DESCRIPTION_CLOSE that is not the description's first (5.2), the legacy
    minor < 3 FORGETs from `hfs_readdir_forget`, and every session without
    the controlled provider.
- **G11 The claim window is conserved** (4.5). Per session, at every moment:

  ```text
  nr_requests + window_units <= HFS_CLAIM_WINDOW (48)
  ```

  - `window_units` counts the session's unused units.
  - Charging a unit adds to it. A prepaid cleanup's numbering moves one unit
    into `nr_requests`, so the sum does not change. A put subtracts.
  - Every other numbering (ordinary, earmark, or a cleanup without a unit)
    needs one free window slot.
  - `nr_requests` counts every numbered, unretired request; the host counts
    only allocated ones. **But the host keeps one claim more** ([C]). On a
    RETIRE, `recycleRetired` (`recycle.go:77-85`) skips the session's bridge
    snapshot owner. That claim keeps its entry and its credit, although the
    guest has already freed its request (`hfs_session.c:3933`, the only place
    `nr_requests` goes down). Every claim that writes bridge state becomes the
    owner (`ledger.go:218`), so there is at most one such claim per session.
  - **So the host's count of unretired credited claims for the domain never
    passes 48 + 1 = 49.** `runtimeprep` guarantees that the host allows at
    least 49.

### 4.2 Why capacity cannot refuse a cleanup

By G1 a held object exists only if its units were charged, each with a lane
charge and a window slot. By G2 and G3 they are still its own when the
cleanup starts. By G4 and G5 the cleanup needs nothing else from the guest.
So `hfs_call` for a mandatory cleanup cannot meet:

- `-ENOSPC` from the slot, Received or byte limits;
- an ENOSPC from a package suballocation, on the normal path;
- a guest window refusal.

By G11, and the `runtimeprep` check (a host window of at least 49), its
ALLOCATE cannot meet the host's `NoSpace` for claim identities or for retained
or source credit.

This covers the *mandatory* cleanup's own charges only. Two other things are
outside it:

- **A new process's first close.** When `hfs_flush` runs in a process with no
  record yet, `hfs_capture` charges that process's PROCESS_EXIT unit, and a
  full lane or window refuses it. Only `close(2)` fails (7.3).
- **Two host tables outside et4:** process lock-owner tokens and close
  sequences (4.4).

### 4.3 The cases named in the brief

- **A BLOCKED or delayed retirement.** The used units of cleanup requests stay
  charged, on the guest lane, in the window and in host claim credit, until
  the host retires them. Every object that is still live keeps its own unused
  unit and window slot (G3, G9, G11). The next cleanup therefore runs, however
  long RETIRE stays BLOCKED.
  - What fails is new grants and ordinary calls: ENOSPC at open or lookup
    (7.3), after one own-session `hfs_retire` attempt.
  - When retirement resumes, the units return (G7).
- **Many grants released at once.** Examples are an inode evicted with N
  tokens (N FORGETs), umount evicting every inode, or many processes exiting.
  - Each cleanup brings its own unit and window slot, so the cleanups do not
    compete for lane or host credit.
  - They still share bounded waits that are not capacity (4.4): the x84
    allocation fence (FIFO, 30 s per call), the control workqueue
    (`max_active` 2, for FORGET and PROCESS_EXIT), the final `fput`s that run
    in task context, and 64 ordinary and 16 reserved cells.
  - **Without G11, the host window would be the weak point.** A burst of up
    to 61 released objects on one mount passes zq3's 52, while the 30 s fence
    only orders them. With G11 a mount never holds more than 48.
  - T4 measures the fence waits and the ALLOCATE round trips up to the unit
    cap.
- **Cleanup inside a pressure round.** A cleanup never starts a pressure
  round, because it charges nothing. A round started by another caller (or
  for another mount) never touches idle units (G3). It may retire *finished*
  cleanup requests, which returns their units to the lane and the window
  (G7). Charging a unit at grant time may itself run the usual one round. If
  that round still falls short, the grant fails with ENOSPC.
- **Nested cleanup.** Examples:
  - PROCESS_EXIT runs while the exiting task's final `fput` sends
    DESCRIPTION_RELEASE (x84's case);
  - a release drops the last inode reference, and eviction queues FORGETs.

  Each object brings its own unit, and by G6 no cleanup needs a unit for
  another object.
- **A retry after an unclear reply.** The cleanup exchange becomes uncertain,
  and the session blocks, as today. The request keeps its whole package (an
  uncertain package keeps everything), and the unit stays consumed inside it.
  A retry is the same claim (G10). It draws from the same package, whose
  profile covers one retained uncertain carrier beside a new one. A further
  retry draws from the overflow pool. If the pool is empty, that exchange
  fails with ENOSPC on an already blocked session.

### 4.4 What still makes a cleanup fail (outside the guest lane and the host claim window)

None of the causes in the first table is a capacity refusal. Each leaves the object with its
capability, and the mount blocks as it does today (a refused
DESCRIPTION_CLOSE only fails `close(2)`).

| Cause | Where (code) | Errno today | Before or after numbering |
|---|---|---|---|
| session already blocked: non-reserved ALLOCATE and CALL are refused | `hfs_control_request` | `-EHOSTDOWN` | **after** today; before under the proposed pre-numbering check (below) |
| session closing or unmounting: provider ingress is closed | `hfs_controlled_before_send` | `-ESTALE` | today before, because `hfs_call_reserve`'s `hfs_controlled_live` refuses. A prepaid call skips that reserve, so it would be **after** without the pre-numbering check |
| uncertain ALLOCATE fence (`allocation_uncertain`), refused at once | `hfs_call_admit_locked` | `-EAGAIN` | before |
| x84 fence wait past 30 s | `hfs_call_admit` | `-EAGAIN` | before |
| transport loss: no FETCH or SEND acceptance, `transport_failed` | `hfs_transport`, `hfs_session_poll_halt` | `-ETIMEDOUT`, `-EHOSTDOWN` | after |
| host refusal: REJECTED, or a non-OK code such as Stale for a close after PROCESS_EXIT (task 194), or Permission | `hfs_request_run` | the code's errno | after |
| QUERY stays PENDING for 30 s, for example behind a recall, or a release waiting on view obligations | `hfs_request_run` | `-ETIMEDOUT` | after |
| protocol error, including a reply above the cap | `hfs_transport_chunk`, the parse | `-EPROTO` | after |
| no free transport cell (64 ordinary, 16 reserved) | `hfs_control_request` | `-EAGAIN` | after |
| kernel allocation failure: charges bound requests, not residency (admission spec) | kzalloc and kvmalloc sites | `-ENOMEM` | either |
| host claim window: `NoSpace` at ALLOCATE | `controlledvalidation/claims.go` | today it leaves the allocation fence held, and later calls get `-EAGAIN` (x84) | after; **excluded by G11** together with the `runtimeprep` check (≥ 49) |

**Host capacity limits outside et4 ([C]).** Two host tables can refuse a
cleanup for lack of space. et4 does not bound them, and **the design claims no
guarantee for them**. They are tracked as a separate task.

| Table | Where | Limit (zq3) | Recycled? | What it causes |
|---|---|---|---|---|
| process lock-owner tokens: `processes` bucket, one stable token per process that sends a DESCRIPTION_CLOSE or PROCESS_EXIT | `processLockOwner`, `controlledvalidation/execution.go:447-460` | `MaxClaims`, 128 per domain | **never**: a lifetime count (controlledvalidation README) | the 129th distinct process to close or exit on a domain gets `NoSpace`. Its PROCESS_EXIT fails, and **the mount blocks**. Its DESCRIPTION_CLOSE only fails `close(2)` |
| `CloseSequences`: one entry per (description, process) pair that closed | `guestbridge/dispatch.go:395-397` | `CredentialRevisions`, 128 per session | only when the description's DESCRIPTION_RELEASE retires | a first close by a new (description, process) pair gets `NoSpace`, so `close(2)` fails. No block |

**Update (jt4).** Both tables now drop a process's rows when its PROCESS_EXIT
completes: the provider in the transaction that records the exit's OK outcome
(`controlledvalidation/process_owner.go`, and the freed token is reused), the
bridge where it sets the Exited marker (`dropExitedCloses`). The bridge refuses
every later DESCRIPTION_CLOSE or PROCESS_EXIT of an exited process, so neither
row guards anything after the exit. The limits above now count processes that
have not exited (and their pairs), not lifetime totals. A process that never
sends PROCESS_EXIT keeps its rows, and `CloseSequences` can still fill with
pairs of live processes (for example 13 live processes on 10 live
descriptions); that refusal still fails only `close(2)`.

**Update (rt4).** The bridge's `CredentialRevisions` table (one row per
process and credential revision, 128 per session) was a lifetime count, so
about the 128th distinct process revision of a session got `NoSpace` at
credential admission. The RETIRE that retires an exited process's last
claim now drops its rows, once no unretired claim or earmark carries its
credentials and no live PATH or DESCRIPTION grant is bound to them (ROOT
and DOMAIN grants keep no rows; the specs' only uses of an
exited issuer's retained credentials: exited cleanup, GAP_RESOLVE, RETIRE,
DRAIN_WRITE, a RESERVED continuation). The provider does it in the Retire
transaction (`controlledvalidation/process_credentials.go`), the bridge
reloads the snapshot, and the restore check accepts a row saved before the
prune (`guestbridge/credential_recycle.go`). The `Exited` markers stay for
the session, as the protocol spec requires, bounded only by the 8 MiB
session-row budget at about 60 bytes per exited process.

r29's evidence records the `processes` count per domain (9.5), so a run can
see how close it comes to 128.

**Where the unit ends up after a refusal:**

- **Before numbering,** the unit stays with its object and returns at the
  object's put site or at session free.
- **After numbering,** the unit is inside a request that will never reach a
  terminal result. The request is numbered and never allocated, or it is
  uncertain. That request stays until `hfs_session_free` (or forever, in a
  retained session), so the unit is **not** returned with its object.

**The proposed pre-numbering check.** For a prepaid cleanup, `hfs_call_admit`
refuses before numbering when the session is closing (`-ESTALE`) or blocked
(`-EHOSTDOWN`). The unit then stays with the object, and no claim number is
spent on a request that cannot be sent. This also keeps today's ordering for
closing sessions. Section 4.4 of revision 1 had this wrong.

### 4.5 The host's claim window (blocking fix)

**What the host enforces ([C]).** There is one `controlledvalidation`
provider per domain (`controlledruntime/assembly.go`), so in zq3 there is one
per mount. `allocate` refuses with `NoSpace` in three cases (`claims.go`):

- `identityCount` (claims plus unbound earmarks) reaches `MaxClaims`;
- `reserveOriginalCredit` cannot reserve `ClaimCreditBytes` of retained
  credit;
- it cannot reserve `SourceCreditBytes` of source credit.

The credits come back only when RETIRE recycles the claim's number
(`recycle.go`), or with ABANDON (hh4).

**zq3's window ([C], `zq3-spec.json` Providers):**

| Limit | Value | Claims |
|---|---|---|
| `Claims` | 128 | 128 |
| retained credit: 68,157,440 / 1,310,720 | | **52** |
| source credit: 6,815,744 / 131,072 | | **52** |

So **52 unretired allocated claims per domain**.

**Why today stays under it, and revision 1 did not ([C]).** The guest retires
only when a lane charge fails (`hfs_call_reserve` → `hfs_retire_shared`).

- **Today:** an unretired ordinary request holds 18 slots, so the lane alone
  caps unretired requests at about 512 / 18 = 28 for both mounts, plus at
  most 17 control-lane earmarks.
- **Revision 1:** a prepaid cleanup charges nothing, and its unit is only
  7 slots. One mount could hold 51 to 55 used units on the clean baseline
  (51 by Received, 55 by slots), and 61 to 68 in the worst case. **That is
  above 52.**
- **The result:** the 53rd cleanup's ALLOCATE is refused `NoSpace`. Today
  that leaves the allocation fence held, so every later call gets `-EAGAIN`,
  and the cleanup caller blocks the mount. That is R28-1 moved to the host.

**How the guest knows its count ([C]).** `session->nr_requests` counts every
numbered, unretired request, including earmarks
(`hfs_request_earmark` adds them). The host counts allocated claims and
unbound earmarks. Its set is a subset of the guest's:

- the guest frees a request only after the host's RETIRED reply, and the host
  recycles the same numbers in the same transaction;
- a numbered request that is never allocated counts only on the guest;
- an abandoned claim keeps its guest request until retirement, while its host
  credit is already zero.

**There is one exception: the bridge snapshot owner (review round 2).**

- On a RETIRE, `recycleRetired` (`recycle.go:77-85`) recycles every number up
  to the floor *except* the session's bridge snapshot owner. That claim keeps
  its entry and its retained and source credit.
- The guest frees the request anyway: `hfs_retire` removes everything up to
  the floor (`hfs_session.c:3933`, the only place `nr_requests` goes down).
- The owner moves to each later claim that writes bridge state
  (`ledger.go:218`), so at most one such claim exists per session.

So the host's credited claims for the domain are at most **`nr_requests + 1`**.
That +1 is why the host window must be at least 49, not 48.

**How the guest knows the window.** It has two possible sources:

- **a compile-time constant** `HFS_CLAIM_WINDOW`, mirrored in `runtimeprep`
  the way `guestfloor.go` mirrors the slot floor;
- **a new signed field** in the guest provision budget. The guest parses that
  budget with an exact key set (`hfs_controlled_artifacts.c`), so this is a
  provision-schema change across the kernel, `runtimeprep` and signing.

**The options:**

| | (a) Retire trigger only (the reviewer's option a) | (b) Provisioning only | **(c) Window prepay + runtimeprep check (recommended)** |
|---|---|---|---|
| Guest change | before numbering a prepaid cleanup, if `nr_requests ≥ W − margin`, run `hfs_retire` on its own session. That uses the retirement lane, so it needs no lane charge | none | G11: a per-session window of W = 48 counted with units. Every non-prepaid numbering, and every unit charge, checks it and runs `hfs_retire` once on a shortfall |
| Host or provisioning change | a check that the host window is at least W + 1 | a `runtimeprep` check that the host window is at least the guest's maximum unretired claims per domain plus the owner: 61 cleanups + 17 earmarks + 1 = **79** (86 with D4). zq3's Providers must rise to RetainedBytes ≥ 103,546,880 (98.75 MiB; 112,721,920 with D4) and SourceBytes ≥ 10,354,688 (11,272,192 with D4), with Claims 128 | the same check with W + 1 = **49**. zq3's 52 passes, so **no Providers change** |
| If retirement is BLOCKED, stuck behind an unretirable prefix (a held dirty earmark, an unadopted or uncertain request) or delayed | the trigger frees nothing. Once `nr_requests` reaches the window, a cleanup's ALLOCATE gets `NoSpace` and the mount blocks. **No guarantee** in exactly Paul's case | cannot happen: the guest lane cannot hold more unretired requests than the host allows | prepaid cleanups still fit by G11. Grants and ordinary calls get a clean ENOSPC after one `hfs_retire` attempt |
| Cost | lowest guest code. More RETIRE rounds near the window | no guest code. Host retained credit about +50% per domain (logical accounting, plus the host ledger's on-disk and page-cache share [A]). Ties the host spec to the guest lane arithmetic: a bigger guest budget (D6) or a cheaper unit (D5) silently needs a bigger host window, unless runtimeprep recomputes it | a counter and checks in the guest's exactly-once machinery. A per-mount object cap of 47 units, which the lane (about 34 tokens for both mounts) reaches first today. More own-session RETIRE rounds |
| Also fixes | – | – | **only at budgets above r28's:** an ordinary ALLOCATE refused `NoSpace` that leaves the fence held and every later call failing `-EAGAIN` becomes a local ENOSPC before numbering. At r28's budget the lane refuses first (about the 26th to 28th unretired ordinary request, at 18 slots and 3 Received each). Filling 52 ordinary claims needs about 52 × 18 = 936 ordinary slots, a budget of at least about 1,872 reservations |
| Remaining risk | the whole BLOCKED case | the mirror in runtimeprep is wrong or stale | a stuck retirement prefix turns a mount's new grants into ENOSPC until it clears, with cleanups unaffected. A refused mmap dirty earmark must return **`-ENOSPC`, never `-EAGAIN`**: the faulting caller retries `-EAGAIN` itself and would spin while RETIRE is BLOCKED. The earmark refusal is plain, with no `hfs_retire` in fault context |

**Recommendation: (c), the window prepay, plus (b)'s consistency check with
W + 1 = 49.**

- The guest constant is `HFS_CLAIM_WINDOW = 48`. zq3's 52 leaves a margin of 4
  above it:
  - **1 of the 4 is required:** the bridge snapshot owner ([C]);
  - **the other 3 are spare** ([A]: robustness against future host identity
    rules).
- `runtimeprep generate` refuses a spec with `min(Claims, RetainedBytes /
  ClaimCreditBytes, SourceBytes / SourceCreditBytes) < HFS_CLAIM_WINDOW + 1`
  (49) per domain.
- zq3's Providers do not change.
- **(b) alone is a reasonable fallback** if Paul prefers no new guest counter,
  at the cost of raising zq3's Providers to about 99 MiB retained credit per
  domain and keeping the runtimeprep mirror in step.

**Mechanics of (c) ([C], proposed):**

- `session->window_units` is protected by `session->lock`.
- **Charging k units** for one grant: under `session->lock`, require
  `nr_requests + window_units + k + 1 ≤ W`. The +1 is the grant's own request,
  and it is **advisory**. The grant numbers later, under its own check. If a
  race fills the window in between, the grant is refused and its units go
  back through put site P1, so G11 never breaks. Then add k. On a shortfall, drop the lock, run `hfs_retire(session)` once
  (retirement mutex, retirement lane, a bounded wait for the holder's
  exchange), recheck, and otherwise refuse with ENOSPC.
- **Every other numbering** (`hfs_call_number_locked`, earmark admission):
  require `nr_requests + window_units + 1 ≤ W` in the same critical section
  that numbers.
  - For `hfs_call`: on a shortfall, release the lock and take the x84-style
    retry once after `hfs_retire`, then refuse with ENOSPC.
  - For a dirty earmark: refuse at once with `-ENOSPC`, with no `hfs_retire`
    in fault context and never `-EAGAIN`.
- **A prepaid cleanup's numbering** moves one unit (`window_units − 1`,
  `nr_requests + 1`). It needs no check.
- **A put** subtracts one from `window_units`, under `session->lock`.
- **Retirement** lowers `nr_requests`, as today.

## 5. Charging and returning each unit exactly once

### 5.1 Lifecycle

| Step | When | Code (proposed) |
|---|---|---|
| **charge** | before the granting request is numbered | `hfs_cleanup_reserve_new(session, &unit)`: the window check (4.5), then `provider->reserve(HFS_CLEANUP_REQUEST_BYTES, ordinary)` plus `hfs_completion_new_cleanup`, with one `hfs_retire_shared` retry as in `hfs_call_reserve`. The unit records its session, so it can be put without an inode |
| **transfer to object** | on a definite reply that issued the grant | path token: `hfs_inode_get` moves it into `seed.forget->reserve`. Description: `hfs_description_prepare` charges `close_reserve` and `release_reserve`, and the description keeps them. Process: `hfs_capture_owned` charges `candidate->exit_reserve` before taking `processes_lock` |
| **use** | the cleanup request is numbered | in `hfs_call_number_locked`, under `session->lock`: `request->reservation = unit->reservation`, `request->completion = unit->completion`, `window_units−−`, then the unit slot is set to NULL |
| **return used** | `hfs_retire` frees the cleanup request, or `hfs_session_free` does | existing `hfs_completion_close` and `unreserve`, unchanged |
| **return unused** | the put sites in 5.3 | `hfs_cleanup_reserve_put` (it subtracts from the window and unreserves), never under a spinlock and never in RCU context |

The cleanup call is passed the object's unit slot
(`hfs_call_cleanup(session, opcode, args, cred, &obj->unit, &out)`). It does
not take the unit until it numbers the request.

- Any failure before numbering leaves the unit where it was: an x84 wait or
  retry, a `-ENOMEM` in prepare, an admission refusal, the pre-numbering
  check (4.4) or a fatal signal. So there is nothing to undo.
- This reverses one x84 detail on purpose. Today an x84 retry drops its fresh
  reservation, because "the credit may be what the fence owner's exchange
  needs". A unit is of no use to anyone else, so it stays.

### 5.2 Events

| Event | What happens to the units |
|---|---|
| **refused grant** (local ENOSPC, admission refusal, host REJECTED or a non-OK code such as CREATE's EEXIST) | the caller puts the units it charged. The CREATE's description and its 2 units go through `hfs_description_discard`. An EEXIST without `O_EXCL` falls back to `hfs_create_exists`, and the later LOOKUP and OPEN charge their own units |
| **unclear grant reply** (LOOKUP or OPEN uncertain, the session blocks) | the caller puts the units. The guest never parsed the capability, so it can never send a cleanup for it; no controlled path adopts an ordinary result later (614's continuation is for cleanup claims only). The host grant stays until session retirement, as today |
| **cancelled call** (a fatal signal in the x84 wait) | always before numbering: the caller puts the units (grant side), or the object keeps them (cleanup side) |
| **unclear cleanup reply** | the unit is already in the request, which is retained with its whole package. The object holds no unit. A retry is the same claim (G10). Returned at retirement or session free |
| **cleanup refused after numbering** (4.4) | the unit sits in a dead request until `hfs_session_free`, not with the object |
| **duplicate or late reply** | replies never move units; only the caller's return path does, once per call. An exact duplicate TERMINAL is revalidated and dropped (`hfs_request_run`'s existing snapshot rule) |
| **reconnect** | the 9p transport has no reconnect. `transport_failed` stops the session, and cleanups fail (4.4). A view REOPEN or recall does not touch units |
| **process exit** | PROCESS_EXIT uses the process's unit. The final `fput`s use the descriptions' RELEASE units. The last exiting thread skips `hfs_flush` (existing), and the unused CLOSE unit returns at discard. Evictions use the token units |
| **close of a dup'd fd** | below |
| **CREATE with PATH and DESCRIPTION** | 1 token unit and 2 description units, all charged before the CREATE is numbered |
| **ETARGET_MOVED re-issued LOOKUP (ie4)** | `hfs_inode_get_fail` links the first issue's forget record, which keeps its unit. The re-issue charges its own unit (one unit per issue) |
| **session teardown** (`hfs_session_free`) | puts every unit still on a description, forget record or process record, and frees requests as today |
| **retained session** (failed mount, kill_sb retain) | nothing is returned, by the existing rule ("retention never authorizes a blanket ledger reset") |

**Closes of a dup'd or forked fd, in detail.**

1. Under `session->lock`, `hfs_flush` moves `close_reserve` into a local
   variable. That makes it the owner (G2).
2. If the local is non-NULL, the flush calls `hfs_call_cleanup(..., &local)`.
   - If the call fails before numbering, the local is moved back under
     `session->lock`. The slot is NULL at that point, because only one close
     unit exists.
   - After numbering the local is NULL.
3. If the local was NULL from the start (a later close), the flush takes the
   **non-prepaid** path. It makes a fresh charge in the cleanup profile
   (`hfs_call_reserve` with that profile) and needs one free window slot.
   - On a full lane or window it returns `-ENOSPC` to `close(2)`. The session
     is not blocked, nothing is sent and no WARN is logged (G10).
   - The guest sends no lock RPCs (locks stay in the VFS), so a refused
     DESCRIPTION_CLOSE releases nothing the host holds. Its only visible
     effect is the `close(2)` error.

**Why only the first close is covered.** The filesystem gets no callback at
`dup(2)` or `fork(2)`, so it cannot charge a unit per fd. "First close only"
is therefore narrower than Paul's request. It is decision D12.

### 5.3 Every put site ([C])

A unit can be unused in each of these places. Each must put it exactly once,
in process context.

| # | Site | Who puts |
|---|---|---|
| P1 | grant refused, failed or uncertain; NotFound; CREATE EEXIST | the caller, after the call |
| P2 | `hfs_inode_get` fails early: `hfs_reply_cap`, `hfs_object_ino`, the issuer `kmemdup` or the forget `kzalloc` | the caller (it still owns the unit) |
| P3 | `iget5_locked` returns NULL | `hfs_inode_get`, before it frees the seed |
| P4 | `hfs_inode_get_fail` when it does not keep the record (`!keep`) | `hfs_inode_get_fail` |
| P5 | `hfs_evict_inode`: a forget record with no session or with count 0 | `hfs_evict_inode`, in its free branch |
| P6 | `hfs_description_publish` or `hfs_description_bind` fails, or the open or create fails | `hfs_description_discard`: both units |
| P7 | a description released without its first close (the last exiting thread) | `hfs_description_discard`: the unused CLOSE unit |
| P8 | `hfs_capture_owned` loses the race for a new process | after `processes_lock` is dropped |
| P9 | `hfs_session_free`: descriptions, the `forgets` list, process records | `hfs_session_free` |
| P10 | a mount fails after units were charged | `hfs_mount_fail` → `hfs_session_free`, unless the session is retained |
| P11 | `hfs_flush` with a borrowed close unit that failed before numbering | moved back to the description (not a put) |

**Never in `hfs_free_inode`.** It is the `.free_inode` super operation, which
runs as an **RCU callback**, so it must not take a mutex. Putting a unit takes
`session->lock` and `hfs_controlled_lock`. So:

- `hfs_evict_inode` moves every unit off the inode's forget chain (P5, or into
  queued work);
- `hfs_free_inode` only checks, with a `WARN_ON_ONCE`, that no unit is left.

Each site gets a leak mutation (M24 to M33).

### 5.4 Lock order and concurrency ([C])

**Lock order, unchanged:** `session->retirement` → `session->lock` →
`hfs_controlled_lock` (the provider lock, a leaf).

- `hfs_retire` already closes packages and unreserves under `session->lock`.
- Unit slots and `window_units` are read and moved only under
  `session->lock`. That includes `process->exit_reserve`, which is written
  before the process is published and then moved only under `session->lock`,
  never under the `processes_lock` spinlock.
- `put` is never called under a spinlock (`processes_lock`, `inode->i_lock`)
  or in RCU context.
- The window's `hfs_retire` runs with no session lock held. It takes the
  retirement mutex first, as `hfs_retire_shared` does.

**What can run at the same time, and why it is safe:**

| Concurrent paths | Why it is safe |
|---|---|
| two `hfs_flush` calls on dup'd fds | the first moves `close_reserve` under the lock; the second sees NULL and takes the non-prepaid path |
| `hfs_capture_owned` racing for one new process | both candidates charge a unit; the loser puts its own (P8) |
| FORGET or PROCESS_EXIT work vs teardown | `destroy_workqueue` flushes the work before the free |
| a pressure round on mount A retiring mount B's cleanup requests while B runs another cleanup | retirement frees only numbered requests; B's running cleanup uses its own unit (G3) |
| window `hfs_retire` vs a running pressure round on the same session | both serialize on the retirement mutex. 9n4's generation counter lets the second see the first's progress |
| a late borrower on a retired cleanup package | 8r4's existing `closed` and detach rule |
| several borrowers on the overflow pool | `hfs_completion_reserve` under `hfs_controlled_lock`; exhaustion returns `-ENOSPC` (6) |

## 6. The per-mount reserve

**With a unit on every object, it has no part in the normal path** (G4, G5).
Its remaining jobs, all beyond the normal path:

1. **Gap resolution** after a REJECTED cleanup, as a backstop only.
   - **As built (kt4, 2026-12-05):** a REJECTED cleanup's gap stays inside its
     own package, using the unit's second Received slot, so the pool is not
     used (peak 0; `Et4RejectedCloseGap` pins it). With one Received slot per
     unit the gap would borrow one pool child (441,252 bytes measured).
   - **No ABANDONED gap reaches the pool.** Cleanups are never ABANDONed (T6,
     Paul 2026-12-05), and an ordinary claim's ABANDONED gap never reaches a
     cleanup package or the pool: `hfs_completion_reserve` returns before the
     pool for a non-cleanup completion.
   - The extra need is one child, one Received slot and at most 715,098 bytes,
     with the scratch buffers shrunk (3.3).
   - `hfs_retire` resolves gaps one by one, under the retirement mutex, so a
     mount has at most one gap borrower from retirement at a time.
2. **A second uncertain exchange** on the same cleanup. The session is
   already blocked by then.
3. **`hfs_received_copy`'s fallback** for a cleanup package. Today that
   fallback goes to the fresh lane. Under et4 it tries the pool first, then
   the lane.

**How it is used.** It is created at `hfs_controlled_bind_super`, next to the
progress lanes, as an idle package with 16 slots. A cleanup package whose
`hfs_completion_reserve` fails with `-ENOSPC` retries on
`session->cleanup_overflow`. The borrowed credit records its own completion,
so release goes back to the pool. It is closed only at `hfs_session_free`.
It holds no claim-window slot, because it never becomes a request.

**What if it is already in use or exhausted?** It holds 16 children,
3 Received and 32.4 MB, so it serves at least 3 borrowers at once. If it
still runs out:

- a gap resolution fails that round. `hfs_retire` stops the prefix at that
  request and retries next round. There is no block;
- an extra uncertain retry fails with ENOSPC on a session that is already
  blocked.

No healthy-path cleanup waits for it. That is the difference from option A.

**Could it be dropped?** Only by sizing every unit for the gap row (the
full-lifecycle unit: 10 slots, 3 Received, 4,094,601 bytes). Section 7 shows
that r28's T6 state would then not fit. D2 asks whether to shrink it to its
package part (17 slots, 30.9 MiB).

## 7. Capacity cost

### 7.1 Per-object cost on the ordinary lane

All values are on top of the per-mount reserves (both mounts: 36 slots,
6 Received, 69.7 MiB).

| Object | Before et4 (with 8r4) | et4 adds | After |
|---|---|---|---|
| held PATH token (LOOKUP, CREATE, MKDIR, SYMLINK) | 4 slots, 1 Received, 270,928 B [M] (8r4 review `lim-real`: one held LOOKUP 12→16 slots, 3→4 Received, 860,335→1,131,263 B) | 1 unit | 11, 3, 3.36 MB |
| held description | about 4, 1, 0.27 MB [C/A]: record, package parent, Received owner, capability copy | 2 units | 18, 5, 6.44 MB |
| open file (path token + description) | 8, 2, 0.54 MB | 3 units | 29, 8, 9.80 MB |
| live process record | ordinary: its family's slot, already in the T6 baseline [A]; control: 1 credit | 1 unit | +7, +2, +3.09 MB |
| exited process record | as above | 0 (its unit sits in its PROCESS_EXIT request until retired) | unchanged |
| view family | 1 ordinary + 1 control | 0 | unchanged |
| view tickets (acquire 18 ordinary; release on control, prepaid by gn4) | unchanged | 0 | unchanged |

Every unit also takes one claim-window slot (48 per mount).

**Without 8r4, a held token would cost 17 + 7 = 24 slots and 5 Received.**
et4 depends on 8r4's partial fix.

### 7.2 What fits, on r28's budget (both mounts share 512 slots, 128 Received, 512 MiB)

There are two baselines: the 8r4 review's measured lane maxima with the fix
([M]).

- **Clean:** 85 slots and 19 Received at T6's peak. Its bytes are taken as
  10 MB [A]; the 8r4 replay showed 7.15 MB after the reopen [M].
- **With r28's leftovers:** 178 slots and 29 Received. Its bytes are taken as
  r28's 36.85 MB at the failure [M].

Both include T6's own tokens, descriptions and 35 family credits. Neither
models processes, credential sets or cookies (8r4's "Not modelled").

Each cell gives the additional objects that fit on top of the baseline, and
the limit that binds. These counts are for both mounts together. The window
(47 units per mount) binds only if every object sits on one mount, and then
only for the process rows: 51 and 55 would become 47.

| Additional objects | Before (8r4 only) | et4 | et4 + D4 | et4 + D3 | et4 + D3 + D4 | full-lifecycle, no pool |
|---|---|---|---|---|---|---|
| **clean:** path tokens | 106 (slots) | 34 (Received) | 35 (slots) | 34 | 35 | 27 (Received) |
| **clean:** open files | 53 (slots) | 12 (Received) | 13 (slots) | 17 (slots) | 17 | 9 (Received) |
| **clean:** live processes (unit only) | – | 51 (Received) | 55 (slots) | 51 | 55 | 36 (Received) |
| **leftovers:** path tokens | 83 (slots) | 27 (slots) | 27 | 27 | 27 | 23 (slots) |
| **leftovers:** open files | 41 (slots) | 10 (slots) | 10 | 13 | 13 | 8 (slots) |
| **leftovers:** live processes (unit only) | – | 42 (slots) | 42 | 42 | 42 | 33 (slots) |

D3 does not help path tokens. D4 helps only where Received binds, which is
the clean baseline.

**r28's own T6 state with units.** At the failure it held:

- 5 descriptions on m0;
- 20 path tokens: 10 on m0 and 6 on m1 [M, ledger], plus the 4 likely dentry
  tokens [8r4: likely];
- P live process records [A].

That is 5 × 2 + 20 + P units:

| Live processes P | Clean baseline | With leftovers |
|---|---|---|
| 6 (revision 1's assumption) | 373 slots, 97 Received: fits | **466, 107: fits** (46 slots, 21 Received spare) |
| 8 | 387, 101 | 480, 111 |
| 10 | 401, 105 | 494, 115 |
| 12 | 415, 109 | **508, 119: fits by 4 slots** |
| 13 | 422, 111 | **515, 121: does not fit** |

**What the leftovers headroom buys.** 46 slots and 21 Received is:

- about **2 ordinary requests** (18 slots each);
- or **4 tokens** (11 slots each);
- or **5 to 6 processes** (7 slots each, 8 with a new family).

The clean baseline's bytes are 194,206,614 (185.2 MiB). That figure is the
assumed 10 MB base, plus both reserves (73,118,210 [M]), plus 36 units
(111,088,404 [C]). Bytes never bind.

r28 already shows at4's growth: 4 PATH tokens on `posix.lock` and 5 on
`flock.lock` [M, ledger]. **So r29 should not run on et4 alone. at4 should
land first** (D13). at4's per-inode bound turns those 9 tokens into about 2,
and gives back about 7 × 11 = 77 slots and 7 × 3 = 21 Received ([A]: assumes at4 keeps one token per lock file).

**The worst case** (the lane full of units only): 61 units for both mounts,
bound by Received; 47 per mount, bound by the window.

### 7.3 What fails earlier, and how

Every new refusal is a **grant-time or call-time ENOSPC**. Each one:

- comes after at most one pressure round and one own-session `hfs_retire`;
- leaves no claim, no cell and no native bytes;
- logs the existing gn4 line `charge still failed after the retry`, or a new
  window line, `claim window full: <n> requests + <u> units of 48`;
- never blocks the session.

| Syscall | Fails when |
|---|---|
| `open` or `creat` | the lane or the window cannot take 2 description units (+1 token unit for CREATE) |
| any path walk (LOOKUP), `mkdir`, `symlink` | they cannot take 1 unit |
| any ordinary call | the window is full of unretirable requests and units (new, 4.5). Today, above r28's budget, the host refuses that ALLOCATE `NoSpace` and the mount is stuck at the fence instead |
| a new process's first operation on the mount | it cannot take its PROCESS_EXIT unit. If that first operation is `close(2)` of an inherited fd, close returns ENOSPC |
| a second `close(2)` of a dup'd description | a full lane or window refuses it, as today; still no block |
| `mount` | the bind cannot take the per-mount reserve, or the provision is below the new floor, or runtimeprep finds the host window below 49. It fails clearly at bind or provision time |

**Proposed run-sheet change (decision D14, not settled).** The run sheets
call any `charge still failed after the retry` line a finding. The proposal:
under et4, such a line at a *grant* is expected after a deliberate fill. In a
normal case it stays a finding, and so does the window line.

### 7.4 The growth tasks at4 to ct4

- **at4 (a token per repeated lookup) gets worse.** Each token now costs 11
  slots, 3 Received and a window slot, not 4 and 1. A file held open and
  stat'ed fills the lane after about 34 lookups, not about 122. The refusal
  is now a clean ENOSPC on `stat` and never a block. **at4 should land before
  r29** (D13).
- **bt4 (cached and negative dentries): since fixed.** When this was
  written the expectation was "unchanged": a negative dentry keeps only its
  capability copy (8r4's package), its inode was evicted and its FORGET
  used its unit, which returns when that FORGET retires. bt4 then measured
  it: a removed name's negative dentry held 3 slots and 1 Received, and a
  cached positive dentry of a name stat'ed once held its inode, so 11
  slots, 3 Received and a window unit (the 37th such stat was refused
  ENOSPC with r28's budget). bt4's `hfs_d_delete` no longer keeps an unused
  dentry, so neither holds anything
  (`tools/integration/linux9p/README.md`, "An unused dentry is not kept").
- **ct4 (families and process records until teardown) is barely changed.**
  An exited process's unit is used by PROCESS_EXIT and returns at retirement.
  Only live processes hold a unit. Families hold none.

## 8. Spec, test and compatibility changes

### 8.1 Specs and docs

- **`docs/spec/Retained-9p-guest-admission.md`, section "Mount slot floor
  (`w54`)":**
  - "75 ordinary credits … 12 ordinary Received slots" becomes 128 and 25.
  - "Two32767 mounts need reservations ≥380 and received ≥60" becomes 512
    and 100.
  - Add the per-mount reserve, the 5 floor units and the window's floor share
    (7 of 48).
- **The same file, the four-mount fixture sentence.** "That positive also
  raises its 32 reservations/received to 1024/256, above the mount slot floor
  of its four mounts" would sit **exactly** on the new floor: 4 × 2 × 128 =
  1,024 reservations. Received is 200, below 256. Raise that test-only
  positive to 2,048/512, which changes its separately signed fixture, or
  state that it sits exactly at the floor. Which to do is decision D15.
- **The same file, C7:**
  - "Admission precharges16 reservation slots and3 Received slots for each
    request/ticket package. Controlled originals use4MiB request …" gains a
    cleanup profile: a 5-slot package limit, 2 Received, a 128 KiB request
    allowance and the caps in 3.3, prepaid by the object at grant time.
  - "Other QUERY/view data retain their full profile" gains an exception: the
    four cleanup QUERY replies are closed, at most context + claim cap +
    4,096 bytes.
  - "GAP adds retained complete GAP/QUERY and its two scratch buffers" now has
    cleanup scratch at the cleanup payload cap.
  - The cleanup identity gate is made concrete: rules G1 to G11, the
    per-mount overflow pool, and the per-package slot limit.
- **`docs/spec/Retained-9p-controlled.md`:** one sentence. The guest never
  holds more than 48 unretired numbered claims per session. The host keeps at
  most one more, the bridge snapshot owner, so its per-domain window must be
  at least 49 (checked by `runtimeprep`).
- **`docs/spec/Retained-9p-protocol.md`: no wire change.** Optionally, one
  sentence that the host's results for these four opcodes have the closed
  shape, because the guest will check it (D8).
- **`tools/integration/linux9p/README.md`:**
  - **w54:** the floor table, and "reservations ≥ 2 × 2 × 95 = 380" becomes
    512 and 100.
  - **614:** "cleanup admission slots … spending ordinary bytes for their
    full normal response profiles" becomes the cleanup profile.
  - **x84:** "The CALLERS_UNFUNDED/ENOSPC behaviour is unchanged: reservation
    failures are not fence waits." Prepaid cleanups no longer reserve at call
    time. The refusal moves to the grant, and an x84 retry keeps the unit.
  - **8r4:** the "Cleanup still needs fresh ordinary capacity" bullet is
    resolved.
  - **A new et4 section.**
- **`tests/controlled_received/README.md`:** the task 814 paragraph
  describes grant-time refusal.
- **`hfs_controlled_internal.h`:** the floor comment, `HFS_FLOOR_ORDINARY`,
  `HFS_FLOOR_ORDINARY_RECEIVED` and the new `HFS_CLAIM_WINDOW`.
  `_Static_assert`s in `hfs_completion.inc` tie the floor and the slot limits
  to the cleanup constants.
- **`internal/runtimeprep/guestfloor.go`:**
  - the ordinary floor constants: 128 slots, 25 Received, 171 MiB;
  - `guestClaimWindow = 48`. Each Providers window must be at least
    `guestClaimWindow + 1` = 49.

### 8.2 Tests that change

| Test | Today it requires | Under et4 |
|---|---|---|
| `TestControlledReceivedActualCleanupByteFunding` (scenario `cleanup`, task 814; host_test.go.txt:2162) | under ordinary `BYTE_PRESSURE`, every `CLEANUP_REQUEST` gives -28 with no native bytes. `CALLERS_UNFUNDED`: `hfs_flush` gives ENOSPC; `hfs_release` gives ENOSPC and blocks; `hfs_forget_work` and `hfs_process_exit_work` block | under full ordinary pressure (bytes, slots and Received, each separately), the **prepaid** production callers all succeed, the session stays unblocked, and the host sees exactly one CALL each. A second `hfs_flush` gives -ENOSPC with no block and no native bytes. A new `GRANT_UNFUNDED` step: CREATE, OPEN and LOOKUP under pressure give -28 with no claim, cell or bytes. `CLEANUP_REQUEST` asserts `hfs_completion_body(...) == HFS_CLEANUP_BODY_MAX` (today `HFS_BODY_MAX`). Its closing-session child still gets `-ESTALE` with no claim, now from the pre-numbering check |
| consumer.c `CALLERS_UNFUNDED`, `CLEANUP_OWNERS`, `CLEANUP_REQUEST` | `CLEANUP_OWNERS` creates a forget record with `kzalloc` and no unit | `CLEANUP_OWNERS` charges the token unit (descriptions get theirs from `hfs_description_prepare`). `CALLERS_UNFUNDED` becomes `CALLERS_PREPAID` |
| x84 (`x84_test.inc`, `CLEANUP_CALLER` in the cleanup scenario) | `hfs_release` fixtures; an x84 retry drops and retakes its reservation | the fixtures carry units. On a retry the unit stays (checked by counters). "An injected allocation failure ends it locally" still blocks, and the unit sits in the numbered request |
| `TestControlledReceivedActualExitThenCleanup` | passes with fresh charges | passes with prepaid units; also assert no fresh charge |
| 614 terminal tests (`TerminalDirtyActor`, `TerminalClean` and others) | count slots and bytes per mount | add the per-mount reserve and units to any exact count; behaviour is unchanged |
| 8r4's `ClosedPackageSlots` and its 11 close cases, `LockProbeSlots` | 16-slot packages only; one held LOOKUP 4 slots and 1 Received; peak 160 slots with leftovers | unchanged for 16-slot packages, plus the 5-slot cases (T13). 11 slots and 3 Received per held token; the new peak recorded |
| `provision-slot-floor` (startup), runtimeprep `guestfloor_test.go`, the admission spec's four-mount positive | floor 380 and 60; 121 MiB ordinary; 1,024/256 | 512 and 100; 171 MiB; the four-mount positive at 2,048/512. Oracle: floor − 1 refused, floor accepted. A new window case: a Providers window of 48 is refused, 49 accepted (`HFS_CLAIM_WINDOW` + 1, for the bridge snapshot owner), and zq3's 52 accepted |
| shims (`requests`, `controlled`, `capture`, `view --pressure`) | none | compat bodies for `hfs_cleanup_reserve_new/put`, `hfs_call_cleanup` and the window counter |

### 8.3 What the host and daemon accept ([C], checked)

**Nothing the guest sends changes.** These all stay byte for byte the same:
the cleanup payloads, `argKeys` in `guestbridge/schema.go`, the
ALLOCATE → CALL → QUERY order, the claims, the credentials (including the
exited-issuer rule of task 194) and 614's QUERY continuation
(`controlledvalidation/query_continuation.go`).

**The guest is stricter about things the host already does or allows:**

- the reply cap of 12,288 bytes, against the host's maximum of 9,699;
- the closed result shape (D8);
- at most 48 unretired claims per domain from the guest, plus the host's
  bridge snapshot owner: 49, against zq3's 52.

**Two host tables are not bounded by et4** (4.4):

- the process lock-owner tokens, `MaxClaims` 128 per domain, never
  recycled. The 129th distinct process to close or exit gets `NoSpace`, and
  its PROCESS_EXIT blocks the mount;
- `CloseSequences`, `CredentialRevisions` 128 per session, pruned only when
  the description's release retires. A first close past the limit fails only
  `close(2)`.

et4 does not change them, and claims no guarantee for them. They are a
separate task (D16).

**Host grant limits are untouched.** zq3 allows `Capabilities` 640 live grants
and `CapabilityIdentities` 1,024 per session. The guest's lane and window cap
its objects far below that.

**What must be rebuilt for the next candidate:**

| Component | Rebuilt? |
|---|---|
| guest kernel (patches 0003 and 0005; 0002 only if the D8 check sits in the codec policy) | yes |
| `hfs-runtime-prep` (floor and window check) | yes |
| daemon | no |
| exporter | no |
| window | no, unless its generation reruns `runtimeprep` |

A Go test should pin the host side: for each of the four opcodes,
`encodeResult` gives the closed shape, and the full QUERY reply is at most
9,699 bytes. That is a test only.

## 9. How to check it

### 9.1 Red-first tests (guest harness `controlled_received`, both feature sets)

- **T1 `FullLaneCleanup`.** Create a description, a token and a process, then
  fill the ordinary lane: slots only, then Received only, then bytes only.
  Run `hfs_flush`, `hfs_release`, `hfs_forget_work` and
  `hfs_process_exit_work`.
  - **Red today:** -28 and a block.
  - **Green:** all succeed, with no block and one CALL each. After RETIRE the
    counters are back at the exact baseline: slots, Received, bytes and
    window.
- **T2 `GrantUnfunded`.** The lane, or the window, is one unit short. OPEN,
  CREATE and LOOKUP give -28 with no claim, cell or native bytes, and no unit
  is left charged.
  - **Red today:** the OPEN succeeds, and its RELEASE later fails.
- **T3 `BlockedRetirementCleanup`.** The test host answers every RETIRE
  BLOCKED. Release N objects one after another.
  - Every cleanup succeeds. New grants fail with ENOSPC once the lane or the
    window is full of used units.
  - After the host unblocks, every unit returns, and the counters are exact.
  - **Red today:** the cleanup after the lane fills blocks.
- **T4 `ManyAtOnce`.** One mount fills to its unit cap: 47 by the window,
  up to 55 to 61 in the mutated variant without G11. Mix tokens on few
  inodes (FORGET bursts on eviction), descriptions (final `fput`s in task
  context) and processes (PROCESS_EXIT on the control workqueue,
  `max_active` 2). Release everything at once.
  - All cleanups succeed.
  - Record for every call: the x84 queue wait, the ALLOCATE round-trip time,
    the cell waits, and the host's unretired claim count.
- **T5 `UnclearCleanup`.** Drop the cleanup's QUERY reply.
  - The session blocks. The request keeps the unit (uncertain package), and
    the object holds none.
  - An exact retry or a continuation succeeds without any new charge.
  - At teardown each unit is returned exactly once (ASan and counters).
- **T6 `RejectedCloseGap`, and an ABANDONED variant.** The host REJECTS a
  DESCRIPTION_CLOSE.
  - `close(2)` errors and the session does not block.
  - RETIRE resolves the gap with the 64 KiB scratch. As built, it fits in the
    cleanup's own package (second Received slot), so the overflow pool stays
    idle throughout (peak 0, pinned). The pool is only a backstop (section 6).
  - The variant strands a never-prepared cleanup claim on a blocked session.
    Cleanups run as control requests, and hh4's `hfs_abandon_eligible` skips
    control requests, so the claim is **not** ABANDONed. It keeps its request
    and unit, and the mount stays blocked until retirement or session free
    (fail closed, as 5.2 rules for an unclear cleanup reply). The test pins
    that retention: the unit stays in the request and the overflow pool stays
    idle. Paul chose this over making cleanups abandon-eligible on
    2026-12-05 (kt4 review 1).
- **T7 `CleanupReplyCap`.** A test host sends a cleanup QUERY body of 12,289
  bytes: EPROTO before any allocation. 12,288 bytes are accepted. A
  non-empty `data` field gives EPROTO (D8).
- **T8 `CloseUnitOnce`.** Two flushes on dup'd fds, under pressure. The first
  uses the unit. The second gives -ENOSPC with no block and no WARN.
- **T9 `ExitRace`** (x84 and task 194). The exit work and the final RELEASE run
  at once. Both are prepaid, and both pass.
- **T10 floor and window oracles** (guest and runtimeprep). The window oracle: a Providers window of 48 is refused, 49 accepted, and zq3's 52 accepted.
- **T11 the T6 replay at r28's scale.** Run 8r4's `LockProbeSlots` with
  r28's leftovers and its **real token counts**: 4 tokens on `posix.lock`,
  5 on `flock.lock` and 1 leaf on m0; 6 on m1; and the 4 dentry tokens. Then
  add live processes from **6 to 12**.
  - With 12 processes it must fit with at least 4 slots spare.
  - A 13th process must give a clean grant-time ENOSPC, with no block.
  - Record the peak.
- **T12 `ClaimWindow`** (new, blocking 1). The host is the real
  `controlledvalidation` provider with zq3's Providers limits: `Claims` 128,
  RetainedBytes 68,157,440, ClaimCreditBytes 1,310,720, SourceBytes
  6,815,744 and SourceCreditBytes 131,072.
  - **Why the objects are granted before RETIRE is blocked (review round 3).**
    While retirement is BLOCKED, each grant's own request (a LOOKUP, for
    example) stays unretired. It holds 18 slots, 3 Received and a window slot
    on top of the token's unit, so one token costs about 25 slots,
    5 Received and 2 window slots. At r28's budget the lane then refuses after
    about 16 tokens (about 33 window slots), before the window fills. Even at
    8,192 step 1 reaches only about 23 objects, because each takes 2 window
    slots. So T12 grants while retirement works, and only then makes every
    RETIRE answer BLOCKED.
  - **Why all of T12 runs at the harness default budget of 8,192
    reservations.**
    - The red-first case needs more units on one mount than the host window
      takes. At r28's budget the lane caps one mount at about 51 process
      units (Received binds), and 51 cleanup claims plus the bridge snapshot
      owner exactly fill the host's 52. So revision 1 could not go red there.
    - At 8,192 the lane never binds first, so the test isolates the window.
    - The window does fit r28's budget ([C]): 47 process units on one mount,
      on the clean T6 baseline (85 slots, 19 Received [M]) and both reserves,
      take 85 + 36 + 47 × 7 = 450 slots and 19 + 6 + 47 × 2 = 119 Received,
      within 512 and 128. T3 and T11 cover r28's budget.
  - **After every step the test asserts `nr_requests + window_units ≤ 48`
    directly,** so M14 always fails.
  1. With retirement working, grant objects on one mount until the window
     refuses. Their own requests retire, so `nr_requests` falls back to about
     0, and `window_units` stops at 47: the unit check's advisory +1 leaves
     room for the grant's own request. Every later grant gets ENOSPC with no
     claim.
  2. Switch every RETIRE to BLOCKED.
  3. Run 55 to 61 cleanup attempts. Only the objects granted in step 1 hold
     a unit, at most 47. Each of those cleanups succeeds, and the host never
     answers `NoSpace`. Each one moves a unit into `nr_requests`, so the sum
     stays at 47. The remaining attempts have no prepaid unit (their grants
     were refused), so they are expected to get ENOSPC locally, with no claim
     and no block.
  4. With RETIRE still BLOCKED, send ordinary GETATTRs. The first one is
     still admitted: 47 + 0 + 1 = 48 before the cleanups, or with all 47
     units moved into `nr_requests`, 47 + 1 = 48. The second gets the
     window's local ENOSPC, with no claim.
  5. Unblock: every count returns, on the guest and on the host (claims,
     retained credit and source credit). The host may still hold one more
     claim, the bridge snapshot owner (4.5).
  - **Red first** on revision 1's design (no G11). Step 1 grants 55 to 61
    objects, because nothing stops it at 47. In step 3, the cleanup whose
    ALLOCATE would take the host past 52 gets `NoSpace`, and the mount
    blocks. That is the 52nd cleanup when the bridge snapshot owner is held,
    since a grant's result writes bridge state.
  - **An ordinary-only variant, also at 8,192.** It cannot run at r28's
    budget: an unretired ordinary request holds 18 slots and 3 Received, so
    the lane refuses at about the 26th to 28th call. Reaching 52 ordinary
    claims needs about 936 ordinary slots, a budget of at least about 1,872
    reservations.
    - Block RETIRE, then send GETATTRs. Today the host refuses the ALLOCATE
      that would take it past 52 (counting the owner), and the fence sticks
      with `-EAGAIN` (red).
    - With G11, the call that would make `nr_requests + window_units` pass 48
      gets a local ENOSPC.
- **T13 `CleanupPackageSlots`** (new, blocking 2). A 5-slot, 2-Received
  package:
  1. Close it with 1 to 5 live children, in every Received/plain mix (r = 0
     to 2 Received children, plus plain ones; 4 or 5 plain children spill
     into the Received slots).
  2. After each close, exactly the parent plus one credit per live child
     stay charged, of the right kind, and every other credit has returned
     once.
  3. Release the children one by one: each credit returns exactly once.
  4. A 6th child is refused `-ENOSPC`, with no counter change.
  - The same runs on an uncertain package, which keeps everything.

### 9.2 Interleavings that prove the guarantee

These are forced with the harness's existing hooks: allocation hooks, busy
retire threads and fork children.

| Interleaving | Must show |
|---|---|
| flush vs flush on the close unit | exactly one takes it |
| an x84 retry between the two admission checks | the unit is unmoved, then moved once |
| `hfs_retire` freeing a cleanup request vs a late borrower | 8r4's `closed_late` |
| teardown vs queued FORGET work | |
| two captures racing for one process | the loser's unit is returned |
| overflow pool: two gap borrowers and one uncertain borrower | the third gets ENOSPC and retries next round |
| a pressure round on mount A while B's cleanup runs, and while B's grant charges a unit | |
| two grants racing for the last window slots | exactly one gets them; the other retires once, then gets ENOSPC |
| the window's `hfs_retire` vs a pressure round on the same session | serialized on the retirement mutex |

### 9.3 Mutations (each must be killed)

| # | Mutation | Killed by |
|---|---|---|
| M1 | no prepay for LOOKUP | T1, T2 |
| M2 | a unit put twice | ASan, counters |
| M3 | a unit not put on a refused grant | |
| M4 | a prepaid cleanup charges fresh anyway | |
| M5 | the unit is not cleared from the object at numbering | |
| M6 | the cleanup package uses `HFS_BODY_MAX` | |
| M7 | `HFS_CLEANUP_SLOTS` = 4 | |
| M8 | `HFS_CLEANUP_RECEIVED` = 1 without D4 | |
| M9 | the normal path draws from the overflow pool | the pool must be idle after T1 |
| M10 | retirement frees idle units | |
| M11 | no closed-shape check | |
| M12 | a second close uses the overflow pool | |
| M13 | the per-mount reserve is not charged at bind | |
| M14 | ordinary numbering skips the window check | T12 ordinary variant |
| M15 | a prepaid cleanup also counts a window slot | spurious ENOSPC in T3 |
| M16 | a put does not subtract from `window_units` | the window shrinks; T10, T12 |
| M17 | `HFS_CLAIM_WINDOW` = 52, or runtimeprep checking `≥ HFS_CLAIM_WINDOW` without the +1 | T12, and T10 (a window of 48 accepted) |
| M18 | the gap scratch stays `2 × HFS_BODY_MAX` | T6 overflows the pool |
| M19 | the WARN fires for a non-first close | T8 |
| M20 | `take_unused` walks 16 positions | T13: credits of live children released |
| M21 | `reserve` limits at 16 | T13: the 6th child admitted |
| M22 | `create` reserves 16 | the unit costs 18 slots, not 7; T1, T13 |
| M23 | `release_slots` walks `slot_limit − 1` | leak, T13 |
| M24 to M33 | leak at each put site P1 to P10 | each site's own test (5.3) |
| M34 | a put in `hfs_free_inode` | lockdep or might-sleep under RCU; the WARN |

### 9.4 Memory-capped harness plan

- Run the `controlled_received` scenarios `slots`, `cleanup`, `exit-cleanup`,
  `package`, `interleaving` and `terminal-smoke`, plus T1 to T13, **one
  harness at a time**.
- Use r28's guest budget (1,024 reservations, 256 Received, 512 MiB per
  lane), not the harness default of 8,192.
- Use zq3's Providers limits for T12, and for T4's host.
- Wrap each run in `systemd-run --user --scope --quiet -p MemoryMax=2G -p
  MemorySwapMax=0 timeout -k 5 <s> nice -n 10 …`, with `-j2`. Check that
  `MemAvailable` is at least 8 GiB first.
- Then: a fresh `prepare.py` tree with zero fuzz; `build.py --module-objects`
  in both passes; `go test ./internal/runtimeprep/... ./internal/guestbridge/...
  ./internal/controlledvalidation/...`.

### 9.5 Evidence r29 should collect

- **Per mount, at the end of every case and at the block or stop:**
  - lane usage: slots, Received (dt4's field) and bytes;
  - unit counters: charged, held, used, returned and outstanding;
  - window usage: `nr_requests`, `window_units` and own-session RETIREs
    triggered by the window;
  - overflow-pool borrows and peak.

  This needs a new debug line at unmount and at each pressure line. Any
  **cleanup-unit WARN** must be 0.
- **Per domain, from the host at each OBSERVE and at the end:**
  - unretired claims (`claims` bucket count, `identityCount`);
  - retained and source credit in use, against 68,157,440 and 6,815,744;
  - the principal floor and the recycled floor;
  - any `NoSpace` from `allocate`, which must be 0;
  - the `processes` bucket count (process lock-owner tokens), against
    `MaxClaims` 128. It is never recycled, so record its growth per case (4.4);
  - the `CloseSequences` size per session, against `CredentialRevisions` 128.
- **Every grant-time or window ENOSPC,** with its opcode. Any such line
  outside a deliberate fill is a finding.
- **Zero block lines before T9.** In particular: no `DESCRIPTION_RELEASE
  failure`, `FORGET failure` or `process-exit failure`.
- **The host ledgers at each OBSERVE.** Live grants and descriptions should
  match the guest objects. Also record BLOCKED RETIRE counts and the live
  process count, which 7.2 only assumes.
- **The x84 fence-wait maximum and the ALLOCATE round trips** for cleanup
  calls, and the cell-exhaustion count.

## 10. Alternatives and open decisions

### 10.1 Alternatives

| Option | Cost | Guarantee |
|---|---|---|
| **A**: one full reserve per mount, used one call at a time | 18 slots, 3 Received, 34.9 MiB per mount | **no**: the reserve returns only when its cleanup retires, so a BLOCKED RETIRE leaves the next cleanup without one |
| **B**: a full reserve per grant | 18, 3, 34.9 MiB per object: about 13 to 14 objects for both mounts | yes on the lane, but unusable: r28 alone had 36 units' worth of objects |
| **C**: keep today's rule, with 8r4's fix | none | **no**: a full lane still blocks a mount at cleanup |
| **Mix, full-lifecycle unit** (gap row prepaid, no pool) | 10, 3, 4.09 MB per unit | yes on the lane, but r28's T6 state with its leftovers does not fit (538/512 slots) |
| **Mix, lean unit + overflow pool, without a window** (revision 1) | 7, 2, 3.09 MB per unit + 18, 3, 34.9 MiB per mount | the lane, yes; **the host claim window, no** (4.5) |
| **Mix, lean unit + overflow pool + window prepay (c)** (this revision) | the same + a 48-claim window per mount, and a host window of at least 49 | **yes**, for every capacity refusal on the guest lane and the host claim window. **Not** for the process lock-owner and close-sequence tables (4.4). r28's T6 state fits with up to 12 live processes |

### 10.2 Decisions for Paul

| # | Question | Recommendation |
|---|---|---|
| D1 | The unit profile | **The lean unit (7, 2, 3.09 MB) plus the per-mount overflow pool**, with the 5-slot package limit of 3.5 |
| D2 | The per-mount reserve: the full request charge Paul named (18, 3, 34.9 MiB), or its package only (17, 3, 30.9 MiB) | **Package only.** The 4 MiB request part has no job here. Small either way |
| D3 | A CLOSE unit for each description | **Keep it.** It is the one lever for open files: 12 → 17 on the clean baseline, 10 → 13 with leftovers. It does nothing for tokens |
| D4 | Free the never-read ALLOCATE receipt right after it is validated, for cleanup requests | **Yes, after a spec check.** The guest only stores and frees it. 1 Received and about 1 MB less per unit (7, 1, 2.07 MB). It helps only where Received binds: open files 12 → 13 and tokens 34 → 35 on the clean baseline, nothing with leftovers. Lower value than revision 1 claimed |
| D5 | Fold the request record into the package (−1 slot per unit) | **Not now.** `hfs_completion_find` matches on `request->reservation`, so the gain is small for the code it touches |
| D6 | Raise the lab's provisioned guest budgets | **Not for r29.** Land at4 instead (D13). Raising would also raise the host window that option (b) would need |
| D7 | Order of work | **8r4's partial fix has merged** (`936f72f`), as et4's sizing assumes. Next et4, then at4 before r29 (D13). bt4 and ct4 keep their priority. The process lock-owner and close-sequence limits (4.4) are a separate task |
| D8 | The guest checks the closed cleanup result shape, plus a host Go test pins it | **Yes.** No wire change and no daemon change |
| D9 | The x84 fence deadline for prepaid cleanups | **Keep 30 s.** Measure it in T4 and r29 |
| D10 | Process records from kill_sb's terminal capture | **No unit.** Closing refuses PROCESS_EXIT anyway |
| **D11 (new)** | How to keep the host claim window | **(c): the guest window prepay with `HFS_CLAIM_WINDOW` = 48 as a guest constant, plus a runtimeprep check that every domain's host window is at least 49** (48 + 1 for the bridge snapshot owner; of zq3's margin of 4, that 1 is required and 3 are spare). No zq3 Providers change. Fallback: (b), raising zq3 Providers to 103,546,880 bytes (98.75 MiB) of retained credit and 10,354,688 bytes of source credit per domain (79 claims; 86 with D4). Not (a): it fails exactly when retirement is BLOCKED |
| **D11a (new)** | Where the window comes from | **A constant mirrored in runtimeprep** (like the slot floor). A signed provision field is cleaner, but changes the provision schema. Revisit if lab specs vary |
| **D12 (new)** | "First close only": only a description's first DESCRIPTION_CLOSE is prepaid, because the filesystem gets no callback at `dup` or `fork` | **Accept it.** A later close can still get ENOSPC on a full lane or window, but only `close(2)` fails. The guest sends no lock RPCs, so the host holds nothing a close must release. Re-arming the unit when a close retires helps only while retirement works, so it is not proposed |
| **D13 (new)** | Must at4 land before r29? | **Yes.** On et4 alone r28's T6 state leaves 46 slots and 21 Received: about 2 ordinary requests, 4 tokens or 5 processes. r28 already had 9 repeat-lookup tokens on two lock files, and 13 live processes would not fit. at4's per-inode bound gives back about 77 slots and 21 Received ([A]). bt4 is not needed for r29: dentry leftovers cost only 8r4's 4 slots and no unit |
| **D14 (new)** | Run sheets: a grant-time `charge still failed after the retry` line (or the window line) is expected after a deliberate fill, and stays a finding otherwise (7.3) | **Yes**, for et4's fill cases only. That is a change to the sheets' "always a finding" rule, so it is Paul's call |
| **D15 (new)** | The admission spec's four-mount positive fixture would sit exactly on the new floor (1,024). Raise it to 2,048/512 (re-signing that test-only fixture), or keep 1,024/256 and state that it sits exactly at the floor | **Raise it.** A fixture at the exact floor breaks with the next floor change |
| **D16 (new)** | The host's process lock-owner tokens (128 per domain, never recycled) and close sequences (128 per session) are outside et4 (4.4) | **A separate task, jt4**, before any run with more than about 100 distinct processes closing or exiting on one domain. r29 records the `processes` count |

## Appendix A: formulas and struct sizes

**Formulas** (`hfs_completion.inc`, `hfs_received.inc`, patch 0005 at
`1ff0e7f`). `T` = sizeof(`hfs_token`) = 16 and `HDR` = 88.

```text
carrier(cmd, resp) = CAND + cmd + 2*resp + 2 + JSON
                     + 2*min(resp/2+1, 131072)*T + 6*(HDR + 32768 + 1)
rcap(cmd, body)    = KR + LINK + 3*JSON + cmd + 2*body + 3 + 131072
                     + (2*min(cmd/2+1, 131072) + 3*min(body/2+1, 131072))*T
rcopy(body)        = body + 1 + JSON + LINK + 2*min(body/2+1, 131072)*T
charge(owner)      = (reservation + CREDIT)
                     + (capacity + COMPLETION + CREDIT) + k*(1 + CREDIT)
```

`k` is the package's slot limit.

**Struct sizes.** These are the x86_64 (LP64) layouts of the patch's structs
([C]):

| Struct | Bytes |
|---|---|
| `hfs_json` | 80 |
| `hfs_candidate` | 104 |
| `hfs_kernel_received` | 104 |
| `hfs_received_link` | 48 |
| `hfs_controlled_credit` | 48 |
| `hfs_completion` | 192 |

**Check against measurements:**

- **full ordinary request:** reservation 4 MiB, capacity
  `hfs_completion_capacity(false, 1 MiB)` = 32,363,729, k = 16 → 36,559,105
  ([M] 36,559,105);
- **view release ticket:** reservation 1 MiB, capacity
  `hfs_completion_capacity(true, 128 KiB)` = 25,736,709, k = 16 → 26,786,357
  ([M] 26,786,357).

**Cleanup unit (lean):** reservation 131,072, k = 5:

```text
capacity = rcap(37,888, 9,216) + rcap(9,216, 12,288) + 2*rcopy(12,288)
           + 2*carrier(37,888, 12,288) + 5*48
         = 1,015,259 + 607,707 + 418,114 + 912,864 + 240
         = 2,954,184
charge   = 3,085,789
```

**Full-lifecycle unit:** k = 8, capacity = max(2,497,512, 3,962,465) + 384 =
3,962,849, charge 4,094,601 (3.3).

**Host window ([C], `zq3-spec.json` Providers):**

```text
min(128, 68,157,440 / 1,310,720, 6,815,744 / 131,072) = min(128, 52, 52) = 52
```

**The guest's lane bound on unretired claims, for option (b):**

```text
ordinary:  min((512 - 36) / 7, (128 - 6) / 2) = 61     (68 with D4)
earmarks:  min((512 - 190) / 18, (128 - 30) / 3) = 17
total:     78 (85 with D4) per domain at worst
+ 1        the bridge snapshot owner the host keeps (4.5)
window:    79 (86 with D4)
```

That needs 79 × 1,310,720 = 103,546,880 bytes of retained credit and 79 ×
131,072 = 10,354,688 bytes of source credit (112,721,920 and 11,272,192
with D4).

**Option (c)'s host window check:** `HFS_CLAIM_WINDOW + 1 = 49 ≤ 52` for zq3.
