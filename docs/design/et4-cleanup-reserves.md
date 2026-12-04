# et4: cleanup can never be refused for lack of capacity (design)

Status: **design only, for Paul's approval.** Nothing here is implemented.
No product code, test, patch or pin changes with this document. No r29 runs
until this design is implemented and reviewed (Paul, 2026-12-04).

It follows zq3-r28 R28-1
([run record](../lab/results/20261130-zq3-r28/README.md#r28-1-m0-blocked-in-t6-after-an-ordinary-lane-charge-failed-at-501-of-512-slots))
and task 8r4. 8r4's partial fix (`1ff0e7f`, branch
`worktree-agent-abdb669484e2d5d77`, still in review) makes a closed completion
package return its unused slots. It does not reserve anything for cleanup.
Paul chose the mix on 2026-12-04:

- one full ordinary reserve per mount;
- a small, fixed-size cleanup reserve, charged when the grant is made, for
  every held object whose cleanup needs a request: DESCRIPTION_CLOSE and
  DESCRIPTION_RELEASE for a description, FORGET for a path token, and
  PROCESS_EXIT for a process record.

**Where the facts come from.** Each number is tagged:

- **[M] measured**: by a harness run or a lab run, with its source named;
- **[C] derived from the code**: from the patches at `c3b8193` plus `1ff0e7f`,
  or the Go daemon, with the arithmetic shown;
- **[A] assumed**: an estimate, with the reason given.

The arithmetic was checked with a small script (not committed). Its formulas
are the ones in `hfs_completion.inc` and `hfs_received.inc` (appendix A).
With x86_64 struct sizes, the script reproduces two charges measured earlier
**to the byte**:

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
    completion package. That is **7 slots, 2 Received and 3,085,789 bytes
    (2.94 MiB)** per unit ([C]), about 1/12 of a full request.
  - **Charged before the grant is sent.** A full lane therefore refuses the
    `open`, `lookup` or `mkdir` with ENOSPC before any native bytes, rather
    than the cleanup later. This is the same pattern as gn4's view release
    tickets.
  - **One unit per cleanup.** A path token holds 1 unit, a description 2 (its
    first close and its release), a live process record 1.
  - **Used once.** The cleanup call uses its own unit as its request charge,
    so it never takes fresh lane capacity. The unit returns to the lane when
    the host retires that cleanup request.
- **The per-mount reserve** (18 slots, 3 Received, 34.9 MiB) becomes an
  overflow pool. It serves only paths beyond the normal cleanup path:
  - resolving a gap after the host REJECTED a cleanup;
  - a second uncertain retry;
  - the Received-copy fallback.

  It is never needed for a cleanup on a healthy session (section 6).
- **The guarantee holds through a BLOCKED or delayed retirement.** Every live
  object still holds its own unused unit, so its cleanup can run. What
  retirement delays is the *next grant*, which then fails with a clear ENOSPC.
- **Capacity cost.** This is real. On r28's budget (512 ordinary slots, 128
  Received and 512 MiB for both mounts), on top of the T6 replay baseline:
  - additional held path tokens drop from 106 to 34;
  - additional open files (token plus description) drop from 53 to 12.

  r28's own T6 state still fits, with 46 slots and 21 Received to spare
  (section 7). Received is the scarcest budget. Two optional levers recover
  much of the loss: D3 and D4 in section 10.
- **Where the change lands.** Only the guest kernel (patches 0003 and 0005),
  the provisioning floor in `internal/runtimeprep/guestfloor.go` (a host
  tool), docs and tests change.
  - The daemon, exporter and wire protocol do not change.
  - The guest lowers its own reply cap for the four cleanup QUERYs from 1 MiB
    to 12 KiB. The host already never sends more than 9,699 bytes (section 3.2).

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

Nothing reserves this capacity earlier. A grant is held between its own
request and its cleanup, and its cleanup competes with every other caller.

The cleanup request stays in `session->requests` until a RETIRE moves the
floor past it (`hfs_retire`). Its charge therefore returns only after the host
retires it, which is why a single per-mount reserve (option A) cannot
guarantee the next cleanup.

## 3. Sizing

### 3.1 What one cleanup call does ([C])

The four opcodes follow the same path: `hfs_call` → `hfs_request_run`.

1. **ALLOCATE** (`hfs_request_allocate`). It takes a transient carrier and a
   Received owner R1. R1 is kept as `request->allocation_receipt` until the
   request is freed. Nothing in the guest reads it; it is only freed.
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
6. **Only after REJECTED:** retirement calls `hfs_controlled_resolve_gap`. It
   takes a scratch buffer of 2 × payload, a GAP_RESOLVE carrier, a Received
   owner R4 (`gap_response`) and a proof copy.

Every exchange finds the request's own package through `hfs_completion_find`
(matched by claim, credentials and intent). RELEASE_CELL uses the control
lane's progress package. So **a cleanup touches no lane capacity after its
request charge**, except for `hfs_received_copy`'s fallback to
`provider->reserve` once the package is full.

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
| `HFS_CLEANUP_PAYLOAD_MAX` | 32,768 | ≥ 28,848, the largest payload; used for the request payload, GAP payload and `expected` buffers |
| `HFS_CLEANUP_COMMAND_MAX` | 37,888 | payload + `HFS_CONTEXT_MAX` + 1,024, the code's own envelope bound |
| `HFS_CLEANUP_BODY_MAX` | 12,288 | `HFS_CONTEXT_MAX` + 4,096 + 4,096 ≥ 9,699, the largest QUERY reply |
| `HFS_CLEANUP_REQUEST_BYTES` | 131,072 | the record and its buffers; see below |
| `HFS_CLEANUP_SLOTS` | 5 | child slots; see the phase table |
| `HFS_CLEANUP_RECEIVED` | 2 | Received children at once; see the phase table |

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
A 128 KiB allowance leaves at least 56 KiB of margin. Today's allowance is
4 MiB, because the payload buffer is `HFS_BODY_MAX`.

**The package.** Today's full package has 16 child slots, 3 Received, a 1 MiB
reply body and 1 MiB command buffers. With the caps above, the building
blocks are ([C], appendix A):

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
| *gap resolution (only after REJECTED)* | *R1, R2, scratch, GAP carrier, R4, proof copy* | *6* | *3* | *≤ 3,669,282* |

**The package's capacity** is the largest normal phase plus one carrier:
R1 + R3 + 2 copies + 2 carriers + 5 credit records = **2,954,184 bytes**. It
covers every normal phase above, including one retained uncertain carrier
with a retry beside it.

**The gap row does not fit** by one child, one Received and at most 715,098
bytes. It draws that remainder from the per-mount overflow pool (section 6).
Sizing the unit for the gap row instead is the "full-lifecycle" alternative:
10 slots, 3 Received and 4,094,601 bytes.

**The unit's charge** ([C]):

| Part | Slots | Received | Bytes |
|---|---|---|---|
| request record (128 KiB + one 48-byte credit) | 1 | 0 | 131,120 |
| package parent (capacity + struct + credit) | 1 | 0 | 2,954,424 |
| 5 slot credits (2 of them Received) | 5 | 2 | 245 |
| **unit** | **7** | **2** | **3,085,789** (2.94 MiB) |

A full ordinary request is 18 slots, 3 Received and 36,559,105 bytes, so the
unit is 11.8 times smaller in bytes.

**At rest, a unit costs almost no RAM** ([C]). It is accounting, not memory:
7 credit records of 48 bytes and one 192-byte completion, about 0.6 KiB per
unit. Real allocations happen only while the cleanup runs, within the
package's charge.

### 3.4 The per-mount reserve, floors and memory

**The per-mount reserve.** As Paul chose, it is one full ordinary request
charge: 18 slots, 3 Received and 36,559,105 bytes ([M]). Both mounts together
take 36 slots, 6 Received and 73,118,210 bytes (69.7 MiB). Only its package
part is ever used (section 6). D2 asks whether to shrink it to the package
alone: 17 slots, 3 Received and 32,364,753 bytes ([C]).

**Floors ([C], extending w54's derivation in `hfs_controlled_internal.h` and
`guestfloor.go`).** The floor is what stays charged while each mount is
bound, bootstrapped and serving its first operation. Per mount, it gains:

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
| control (unchanged) | 95 slots, 15 Received, 132 MiB | same |

**The ordinary floor now sets the provisioning minimum** (today the control
floor does). Two terminal mounts need:

- reservations ≥ 2 × 2 × 128 = **512** (was 380);
- received ≥ 2 × 2 × 25 = **100** (was 60);
- ordinary bytes ≥ **342 MiB**.

r28's budget (1,024, 256 and 512 MiB) satisfies all three.

**The worst case per mount ([C]).** The lane is shared by both mounts. One
mount can therefore hold at most as many units as the lane has room for
after both reserves:

| Limit | Units |
|---|---|
| slots: (512 − 36) / 7 | 68 |
| Received: (128 − 6) / 2 | **61** (binds) |
| bytes: (536,870,912 − 73,118,210) / 3,085,789 | 150 |

So one mount holds at most 61 units:

- 61 units are 188,233,129 bytes (179.5 MiB);
- with its own reserve that is 214.4 MiB;
- both reserves and 61 units are 249.2 MiB.

**Total memory.**

- **The ceiling is unchanged** at the ordinary lane cap, 512 MiB in r28. et4
  only decides what is reserved inside it.
- **Idle, the reserves cost nothing measurable:** under 40 KiB of credit
  records for 61 units.
- **If every cleanup ran at once,** the allocations are bounded by the
  charge. The 13% to 15% that the brief quotes for allocator rounding was not
  measured here ([A]). Applied to the 249.2 MiB worst case it gives about
  282 to 287 MiB, still below the 512 MiB cap.
- **The real figure is lower,** because the charges are worst-case bounds:
  for example, a token arena sized for `body/2 + 1` tokens.

## 4. The guarantee

### 4.1 Rules that must always hold

- **G1 Prepay.** A request that can return a grant needing cleanup charges
  that grant's units before it is numbered. That covers LOOKUP, CREATE,
  MKDIR and SYMLINK for a PATH token, OPEN and CREATE for a DESCRIPTION, and
  the first capture of a process. If the charge fails (after the usual one
  `hfs_retire_shared` round), the grant fails with ENOSPC: no claim, no cell,
  no native bytes. ROOT and DOMAIN need no unit: ROOT's forget count is 0,
  and DOMAIN has no cleanup opcode. READDIR entries (minor 4) are already
  paid for by READDIR_CLEANUP from their parent request.
- **G2 One owner.** Every unit has exactly one owner at a time: the charging
  caller, the held object, or the cleanup request. Ownership moves as a
  pointer, under the owner's lock, and the old field is cleared in the same
  critical section. A unit is never copied.
- **G3 Dedicated.** A unit is used only by the cleanup claim of its own
  object and opcode. It is never offered to `hfs_retire`, to a pressure round,
  to another opcode or to another object. An idle unit is not a request, so
  retirement cannot free it.
- **G4 No fresh charge at cleanup time.** A mandatory cleanup takes no slot,
  no Received slot and no byte from the lane. Mandatory means
  DESCRIPTION_RELEASE, FORGET, PROCESS_EXIT and a description's first
  DESCRIPTION_CLOSE. Its request record and package *are* the unit. On the
  normal path, every exchange, Received owner and copy draws from that
  package.
- **G5 The unit covers the normal path.** The phase table in 3.3 proves it,
  including one retained uncertain carrier with a retry beside it. A reply
  above 12,288 bytes is refused before allocation (3.2).
- **G6 No recursion.** A cleanup reply carries no capability, so a cleanup
  never creates an object that needs cleanup. Retirement frees requests and
  JSON only, never an inode or file reference, so it never starts a cleanup.
- **G7 Returned exactly once.** A unit returns to the lane in exactly one of
  these ways:
  - unused, when its owner is discarded;
  - with its cleanup request, when `hfs_retire` frees it (existing code:
    `hfs_completion_close` and `unreserve`);
  - at `hfs_session_free`.

  A retained session keeps it forever, like every other charge it holds.
- **G8 Overflow only beyond the normal path.** The per-mount reserve is drawn
  only for the gap row, for a second uncertainty and for the copy fallback.
  It is never used as a whole request. If it is exhausted, a gap's retirement
  waits one round; a healthy cleanup is never refused because of it.
- **G9 The lane is conserved.** At every moment, the ordinary lane holds at
  least the units of all live objects plus the units inside unretired
  cleanup requests. A cleanup only *moves* a charge from an object to a
  request; it never adds one. A late retirement can therefore fail the next
  *grant*, but never the cleanup of a live object.
- **G10 One claim per object.** Each object's cleanup is sent as a fresh claim
  at most once. A retry after an unclear reply is the same claim: an exact
  retry, or 614's authenticated QUERY continuation. It finds the same package
  through `hfs_completion_find` and needs no new unit. If a later change
  tried a second fresh claim, it would find no unit. It would then log a
  WARN and fall back to a fresh charge, which is today's behaviour, and the
  WARN fails the tests.

### 4.2 Why capacity cannot refuse a cleanup

By G1 a held object exists only if its units were charged. By G2 and G3 they
are still its own when the cleanup starts. By G4 and G5 the cleanup needs
nothing else. So `hfs_call` for a mandatory cleanup cannot meet:

- `-ENOSPC` from a slot limit (`reservations/2`);
- `-ENOSPC` from the Received limit (`received/2`);
- `-ENOSPC` from the byte limit;
- an ENOSPC from a package suballocation, on the normal path.

None of those checks runs for it any more.

### 4.3 The cases named in the brief

- **A BLOCKED or delayed retirement.** The used units of cleanup requests stay
  charged until the host retires them. Every object that is still live keeps
  its own unused unit (G3, G9). The next cleanup therefore runs, however long
  RETIRE stays BLOCKED.
  - What fails is new grants: ENOSPC at open or lookup, as in 7.3.
  - When retirement resumes, the units return (G7).
  - Compare option A: there, the one reserve would be inside the first
    unretired cleanup, and the second cleanup would be refused.
- **Many grants released at once.** Examples are an inode evicted with N
  tokens (N FORGETs), umount evicting every inode, or many processes exiting.
  Each cleanup brings its own unit, so the cleanups do not compete for
  capacity. They still share:
  - the x84 allocation fence (FIFO, 30 s per call);
  - the control workqueue (`max_active` 2, for FORGET and PROCESS_EXIT);
  - 64 ordinary and 16 reserved cells.

  These are bounded waits, not capacity (4.4). [A]: at the lane's limit of
  about 61 units, and with ALLOCATE round trips well under 0.5 s, the FIFO
  drains within 30 s. Test 9.1-T4 and the r29 evidence check this.
- **Cleanup inside a pressure round.** A cleanup never starts a pressure
  round, because it charges nothing. A round started by another caller (or
  for another mount) never touches idle units (G3). It may retire *finished*
  cleanup requests, which returns their units to the lane (G7). Charging a
  unit at grant time may itself run the usual one round. If that round still
  falls short, the grant fails with ENOSPC.
- **Nested cleanup.** Examples:
  - PROCESS_EXIT runs while the exiting task's final `fput` sends
    DESCRIPTION_RELEASE (x84's case);
  - a release drops the last inode reference, and eviction queues FORGETs.

  Each object brings its own unit, and by G6 no cleanup needs a unit
  for another object.
- **A retry after an unclear reply.** The cleanup exchange becomes uncertain,
  and the session blocks, as today. The request keeps its whole package (an
  uncertain package keeps everything), and the unit stays consumed inside it.
  A retry is the same claim (G10). It draws from the same package, whose
  profile covers one retained uncertain carrier beside a new one. A further
  retry draws from the overflow pool. If the pool is empty, that exchange
  fails with ENOSPC on an already blocked session.

### 4.4 What still makes a cleanup fail (not capacity)

None of these is a capacity refusal. Each leaves the object with its
capability, and the mount blocks as it does today (a refused
DESCRIPTION_CLOSE only fails `close(2)`).

| Cause | Where (code) | Errno today |
|---|---|---|
| transport loss: no FETCH or SEND acceptance, `transport_failed` | `hfs_transport`, `hfs_session_poll_halt` | `-ETIMEDOUT`, `-EHOSTDOWN` |
| session already blocked (any earlier block or fence): non-reserved ALLOCATE and CALL are refused | `hfs_control_request` | `-EHOSTDOWN` |
| session closing or unmounting (kill_sb): provider ingress is closed | `hfs_controlled_before_send` | `-ESTALE` |
| host refusal: REJECTED, or a non-OK code such as Stale for a close after PROCESS_EXIT (task 194), or Permission | `hfs_request_run` | the code's errno |
| QUERY stays PENDING for 30 s, for example behind a recall, or a release waiting on view obligations | `hfs_request_run` | `-ETIMEDOUT` |
| protocol error, including a reply above the cap | `hfs_transport_chunk`, the parse | `-EPROTO` |
| uncertain ALLOCATE fence (`allocation_uncertain`), refused at once | `hfs_call_admit_locked` | `-EAGAIN` |
| x84 fence wait past 30 s | `hfs_call_admit` | `-EAGAIN` |
| no free transport cell (64 ordinary, 16 reserved) | `hfs_control_request` | `-EAGAIN` |
| kernel allocation failure: charges bound requests, not residency (admission spec) | kzalloc and kvmalloc sites | `-ENOMEM` |
| per-session request count (13,312 control requests) | `hfs_request_admit` | `-ENOSPC`, unreachable before the slot limit |

Not a failure, but a change: when the cleanup is refused *before* it is
numbered, the unit stays with its object, and returns at session free.

## 5. Charging and returning each unit exactly once

### 5.1 Lifecycle

| Step | When | Code (proposed) |
|---|---|---|
| **charge** | before the granting request is numbered | `hfs_cleanup_reserve_new(session, &unit)`: `provider->reserve(HFS_CLEANUP_REQUEST_BYTES, ordinary)` plus `hfs_completion_new_cleanup`, one `hfs_retire_shared` retry, as `hfs_call_reserve` does |
| **transfer to object** | on a definite reply that issued the grant | path token: `hfs_inode_get` moves it into `seed.forget->reserve`. Description: `hfs_description_prepare` charges `close_reserve` and `release_reserve`, and the description keeps them. Process: `hfs_capture_owned` charges `candidate->exit_reserve` before taking `processes_lock` |
| **return unused** | the grant was refused or failed, the reply was uncertain, NotFound, the capture race was lost, or the object is discarded without its cleanup | `hfs_cleanup_reserve_put` after the lock is dropped |
| **use** | the cleanup request is numbered | in `hfs_call_number_locked`, under `session->lock`: `request->reservation = unit->reservation`, `request->completion = unit->completion`, then `*slot = NULL` |
| **return used** | `hfs_retire` frees the cleanup request, or `hfs_session_free` does | existing `hfs_completion_close` and `unreserve`, unchanged |

The cleanup call is passed the object's unit slot
(`hfs_call_cleanup(session, opcode, args, cred, &obj->unit, &out)`). It does
not take the unit until it numbers the request.

- Any failure before numbering leaves the unit where it was: an x84 wait or
  retry, a `-ENOMEM` in prepare, an admission refusal or a fatal signal. So
  there is nothing to undo.
- This reverses one x84 detail on purpose. Today an x84 retry drops its fresh
  reservation, because "the credit may be what the fence owner's exchange
  needs". A unit is of no use to anyone else, so it stays.

### 5.2 Events

| Event | What happens to the units |
|---|---|
| **refused grant** (local ENOSPC, admission refusal, host REJECTED or a non-OK code) | the caller puts the units it charged; no object exists |
| **unclear grant reply** (LOOKUP or OPEN uncertain, the session blocks) | the caller puts the units. The guest never parsed the capability, so it can never send a cleanup for it; no controlled path adopts an ordinary result later (614's continuation is for cleanup claims only). The host grant stays until session retirement, as today |
| **cancelled call** (a fatal signal in the x84 wait) | always before numbering: the caller puts the units (grant side), or the object keeps them (cleanup side) |
| **unclear cleanup reply** | the unit is already in the request, which is retained with its whole package. The object holds no unit. A retry is the same claim (G10). Returned at retirement or session free |
| **duplicate or late reply** | replies never move units; only the caller's return path does, once per call. An exact duplicate TERMINAL is revalidated and dropped (`hfs_request_run`'s existing snapshot rule) |
| **reconnect** | the 9p transport has no reconnect. `transport_failed` stops the session, and cleanups fail (4.4). A view REOPEN or recall does not touch units |
| **process exit** | PROCESS_EXIT uses the process's unit. The final `fput`s use the descriptions' RELEASE units. The last exiting thread skips `hfs_flush` (existing), and the unused CLOSE unit returns at discard. Evictions use the token units |
| **close of a dup'd fd** | the first `hfs_flush` takes `close_reserve`. Later flushes find it NULL and fall back to a fresh charge in the cleanup profile. On a full lane, `close(2)` gets ENOSPC and the session does **not** block (D3) |
| **CREATE with PATH and DESCRIPTION** | 1 token unit and 2 description units, all charged before the CREATE is numbered |
| **ETARGET_MOVED re-issued LOOKUP (ie4)** | `hfs_inode_get_fail` links the first issue's forget record, which keeps its unit. The re-issue charges its own unit (one unit per issue) |
| **session teardown** (`hfs_session_free`) | puts every unit still on a description (`hfs_description_discard`), a forget record or a process record, and frees requests as today |
| **retained session** (failed mount, kill_sb retain) | nothing is returned, by the existing rule ("retention never authorizes a blanket ledger reset") |

### 5.3 Lock order and concurrency ([C])

**Lock order, unchanged:** `session->retirement` → `session->lock` →
`hfs_controlled_lock` (the provider lock, a leaf).

- `hfs_retire` already closes packages and unreserves under `session->lock`.
- Unit slots are read and moved only under `session->lock`. That includes
  `process->exit_reserve`, which is written before the process is published
  and then moved only under `session->lock`, never under the
  `processes_lock` spinlock.
- `put` (which takes the provider lock) is never called under a spinlock:
  not `processes_lock`, not `inode->i_lock`.
- Borrowing from the overflow pool takes only `hfs_controlled_lock`, one
  package after another, never nested.

**What can run at the same time, and why it is safe:**

| Concurrent paths | Why it is safe |
|---|---|
| two `hfs_flush` calls on dup'd fds | both prepare; the first to number takes `close_reserve`, and the second finds NULL and charges fresh |
| `hfs_capture_owned` racing for one new process | both candidates charge a unit; the loser puts its own after unlocking (the existing pattern for `candidate->reservation`) |
| FORGET or PROCESS_EXIT work vs teardown | `destroy_workqueue` flushes the work before the free |
| a pressure round on mount A retiring mount B's cleanup requests while B runs another cleanup | retirement frees only numbered requests; B's running cleanup uses its own unit (G3) |
| a late borrower on a retired cleanup package | 8r4's existing `closed` and detach rule |
| several borrowers on the overflow pool | `hfs_completion_reserve` under `hfs_controlled_lock`; exhaustion returns `-ENOSPC` (6) |

## 6. The per-mount reserve

**With a unit on every object, it has no part in the normal path** (G4, G5).
Its remaining jobs, all beyond the normal path:

1. **Gap resolution after a REJECTED cleanup.** This matters most for
   DESCRIPTION_CLOSE, whose refusal does not block the session. The extra
   need is one child, one Received slot and at most 715,098 bytes.
   `hfs_retire` resolves gaps one by one, under the retirement mutex, so a
   mount has at most one gap borrower from retirement at a time.
2. **A second uncertain exchange** on the same cleanup. The session is
   already blocked by then.
3. **`hfs_received_copy`'s fallback** for a cleanup package. Today that
   fallback goes to the fresh lane. Under et4 it tries the pool first, then
   the lane.

**How it is used.** It is created at `hfs_controlled_bind_super`, next to the
progress lanes, as an idle package. A cleanup package whose
`hfs_completion_reserve` fails with `-ENOSPC` retries on
`session->cleanup_overflow`. The borrowed credit records its own completion,
so release goes back to the pool. It is closed only at `hfs_session_free`.

**What if it is already in use or exhausted?** It holds 16 children,
3 Received and 32.4 MB, so it serves at least 3 borrowers at once. If it
still runs out:

- a gap resolution fails that round. `hfs_retire` stops the prefix at that
  request and retries next round, after the earlier borrower's request
  retires. There is no block;
- an extra uncertain retry fails with ENOSPC on a session that is already
  blocked.

No healthy-path cleanup waits for it. That is the difference from option A:
there, the next cleanup *depended* on the reserve's return, which only a
RETIRE could give.

**Could it be dropped?** Only by sizing every unit for the gap row (10 slots,
3 Received, 4.09 MB per unit). Section 7 shows that this costs more: r28's
T6 state would no longer fit. So it stays as the overflow pool. D2 asks
whether to shrink it to its package part, which saves 1 slot and 4 MiB per
mount, because the 4 MiB request part has no job.

## 7. Capacity cost

### 7.1 Per-object cost on the ordinary lane

All values are on top of the per-mount reserves. Their sum over both mounts
is 36 slots, 6 Received and 69.7 MiB.

| Object | Before et4 (with 8r4) | et4 adds | After |
|---|---|---|---|
| held PATH token (LOOKUP, CREATE, MKDIR, SYMLINK) | 4 slots, 1 Received, 270,928 B [M] (8r4 review: one held LOOKUP 12→16 slots, 3→4 Received, 860,335→1,131,263 B) | 1 unit | 11, 3, 3.36 MB |
| held description | about 4, 1, 0.27 MB [C/A]: record, package parent, Received owner, capability copy | 2 units | 18, 5, 6.44 MB |
| open file (path token + description) | 8, 2, 0.54 MB | 3 units | 29, 8, 9.80 MB |
| live process record | ordinary: 1 family slot [A]; control: 1 credit | 1 unit | 8, 2, 3.10 MB |
| exited process record | as above | 0 (its unit sits in its PROCESS_EXIT request until retired) | unchanged |
| view family | 1 ordinary + 1 control | 0 | unchanged |
| view tickets (acquire 18 ordinary; release on control, prepaid by gn4) | unchanged | 0 | unchanged |

**Without 8r4, a held token would cost 17 + 7 = 24 slots and 5 Received.**
et4 therefore depends on 8r4's partial fix, which should merge first.

### 7.2 What fits, on r28's budget (both mounts share 512 slots, 128 Received, 512 MiB)

There are two baselines ([M]): the 8r4 review's measured lane maxima with the
fix.

- **Clean:** 85 slots and 19 Received at T6's peak.
- **With r28's leftovers:** 178 slots and 29 Received. Bytes are taken as
  r28's 36.85 MB.

Both already include T6's own tokens and descriptions. Neither models
processes or credential sets (8r4's "Not modelled"), so the real headroom is
somewhat lower [A].

Each cell gives the additional objects that fit, and the limit that binds:

| Additional objects | Before (8r4 only) | et4 mix (recommended) | et4 + D4 | full-lifecycle unit, no per-mount reserve |
|---|---|---|---|---|
| **clean:** path tokens | 106 (slots) | 34 (Received) | 35 (slots) | 27 (Received) |
| **clean:** open files | 53 (slots) | 12 (Received) | 13 (slots) | 9 (Received) |
| **clean:** open files, no CLOSE unit (D3) | 53 | 17 (slots) | 17 | 13 |
| **clean:** live processes | 427 | 48 | 48 | 36 |
| **leftovers:** path tokens | 83 | 27 | 27 | 23 |
| **leftovers:** open files | 41 | 10 | 10 | 8 |
| **leftovers:** live processes | 334 | 37 | 37 | 30 |

**r28's own T6 state with units.** At the failure it held:

- 5 descriptions on m0;
- 20 path tokens: 10 on m0 and 6 on m1 [M, ledger], plus the 4 likely
  dentry tokens [8r4: likely];
- about 6 live process records [A].

That is 5 × 2 + 20 + 6 = 36 units:

| Baseline | et4 mix | full-lifecycle |
|---|---|---|
| clean | 373/512 slots, 97/128 Received, 185 MiB: **fits** | 445, 127, 150 MiB: fits with 1 Received spare |
| leftovers | **466/512, 107/128, 211 MiB: fits**, 46 slots and 21 Received spare (about 4 to 6 more objects) | **538/512, 137/128: does not fit** |

**The worst case** (the lane full of units only): 61 units, bound by
Received (3.4).

### 7.3 What fails earlier, and how

Every new refusal is a **grant-time ENOSPC**. Each one:

- comes after at most one pressure round, whose wait is bounded by its
  exchanges (km4, 9n4, gn4);
- leaves no claim, no cell and no native bytes;
- logs the existing gn4 line `charge still failed after the retry`;
- never blocks the session.

| Syscall | Fails when |
|---|---|
| `open` or `creat` | the lane cannot take 2 description units (+1 token unit for CREATE) |
| any path walk (LOOKUP), `mkdir`, `symlink` | the lane cannot take 1 unit |
| a new process's first operation on the mount | it cannot take its PROCESS_EXIT unit. If that first operation is `close(2)` of an inherited fd, close returns ENOSPC |
| a second `close(2)` of a dup'd description | a full lane refuses it, as today; still no block |
| `mount` | the bind cannot take the per-mount reserve, or the provision is below the new floor (3.4). It fails clearly at bind or provision time |

**The run sheets' rule changes.** They call any `charge still failed after
the retry` line a finding. Under et4 such a line at a grant is expected only
under a deliberate fill. In a normal case it is still a finding (r29
evidence, 9.5).

### 7.4 The growth tasks at4 to ct4

- **at4 (a token per repeated lookup) gets worse.** Each token now costs 11
  slots and 3 Received, not 4 and 1. A file held open and stat'ed fills the
  lane after about 34 lookups, not about 122. The refusal is now a clean
  ENOSPC on `stat` and never a block. **at4's bound should be the next task
  after et4.**
- **bt4 (cached and negative dentries) is unchanged.** A negative dentry
  keeps only its capability copy (8r4's 4 slots). The inode was evicted and
  its FORGET used its unit, which returns when that FORGET retires.
- **ct4 (families and process records until teardown) is barely changed.**
  An exited process's unit is used by PROCESS_EXIT and returns at retirement.
  Only live processes hold a unit. Families hold none.

## 8. Spec, test and compatibility changes

### 8.1 Specs and docs

- **`docs/spec/Retained-9p-guest-admission.md`, C7:**
  - "Admission precharges16 reservation slots and3 Received slots for each
    request/ticket package. Controlled originals use4MiB request …" gains a
    cleanup profile: 5 child slots, 2 Received, a 128 KiB request allowance
    and the caps in 3.3, prepaid by the object at grant time.
  - "Other QUERY/view data retain their full profile" gains an exception:
    the four cleanup QUERY replies are closed, at most context + claim cap +
    4,096 bytes.
  - "The independent cleanup identity gate allows exact existing owners to
    consume preowned ordinary capacity while closing or globally saturated"
    is made concrete: a per-object unit, rules G1 to G10, and the per-mount
    overflow pool.
- **`docs/spec/Retained-9p-protocol.md`: no wire change.** Optionally, one
  sentence that the host's results for these four opcodes have the closed
  shape (attributes, capacity null; count 0; data, capabilities and entries
  empty), because the guest will check it (D8).
- **`tools/integration/linux9p/README.md`:**
  - **w54:** the floor table and the line "reservations ≥ 2 × 2 × 95 = 380,
    received ≥ 60" become 512 and 100 (3.4).
  - **614:** "cleanup admission slots … spending ordinary bytes for their
    full normal response profiles" becomes the cleanup profile.
  - **x84:** "The CALLERS_UNFUNDED/ENOSPC behaviour is unchanged: reservation
    failures are not fence waits." Prepaid cleanups no longer reserve at call
    time, and the refusal moves to the grant.
  - **8r4:** the "Cleanup still needs fresh ordinary capacity" bullet is
    resolved.
  - **A new et4 section.**
- **`tests/controlled_received/README.md`:** the task 814 paragraph
  ("ordinary exhaustion refuses before claim/cell/native send and retains
  failed callers' owners") describes grant-time refusal instead.
- **`hfs_controlled_internal.h`:** the floor comment, `HFS_FLOOR_ORDINARY`
  and `HFS_FLOOR_ORDINARY_RECEIVED`. The `_Static_assert`s in
  `hfs_completion.inc` tie the floor to the cleanup constants.

### 8.2 Tests that change

| Test | Today it requires | Under et4 |
|---|---|---|
| `TestControlledReceivedActualCleanupByteFunding` (scenario `cleanup`, task 814; host_test.go.txt:2162) | under ordinary `BYTE_PRESSURE`, every `CLEANUP_REQUEST` gives -28 with no native bytes. `CALLERS_UNFUNDED`: `hfs_flush` gives ENOSPC; `hfs_release` gives ENOSPC and blocks; `hfs_forget_work` and `hfs_process_exit_work` block | under full ordinary pressure (bytes, slots and Received, each separately), the **prepaid** production callers all succeed, the session stays unblocked, and the host sees exactly one CALL each. A second `hfs_flush` with no unit gives -ENOSPC with no block and no native bytes. A new `GRANT_UNFUNDED` step: CREATE, OPEN and LOOKUP under pressure give -28 with no claim, cell or bytes. `CLEANUP_REQUEST` asserts `hfs_completion_body(...) == HFS_CLEANUP_BODY_MAX` (today `HFS_BODY_MAX`) |
| consumer.c `CALLERS_UNFUNDED`, `CLEANUP_OWNERS`, `CLEANUP_REQUEST` | `CLEANUP_OWNERS` creates a forget record with `kzalloc` and no unit | `CLEANUP_OWNERS` charges the token unit (descriptions get theirs from `hfs_description_prepare`). `CALLERS_UNFUNDED` becomes `CALLERS_PREPAID` |
| x84 (`x84_test.inc`, `CLEANUP_CALLER` in the cleanup scenario) | `hfs_release` fixtures; an x84 retry drops and retakes its reservation | the fixtures carry units. On a retry the unit stays (checked by counters). "An injected allocation failure ends it locally" still blocks, and the unit sits in the numbered request |
| `TestControlledReceivedActualExitThenCleanup` | passes with fresh charges | passes with prepaid units; also assert no fresh charge |
| 614 terminal tests (`TerminalDirtyActor`, `TerminalClean` and others) | count slots and bytes per mount | add the per-mount reserve and units to any exact count; behaviour is unchanged |
| 8r4's `ClosedPackageSlots`, `LockProbeSlots` | one held LOOKUP 4 slots and 1 Received; peak 160 slots with leftovers | 11 slots and 3 Received per held token, with the new peak recorded. The "one slot short refuses -28" case stays for GETATTR |
| `provision-slot-floor` (startup), runtimeprep `guestfloor_test.go` | floor 380 and 60; 121 MiB ordinary | 512 and 100; 171 MiB. Oracle: floor − 1 refused, floor accepted |
| shims (`requests`, `controlled`, `capture`, `view --pressure`) | none | compat bodies for `hfs_cleanup_reserve_new/put` and `hfs_call_cleanup` |

### 8.3 What the host and daemon accept ([C], checked)

**Nothing the guest sends changes.** These all stay byte for byte the same:
the cleanup payloads, `argKeys` in `guestbridge/schema.go`, the
ALLOCATE → CALL → QUERY order, the claims, the credentials (including the
exited-issuer rule of task 194) and 614's QUERY continuation
(`controlledvalidation/query_continuation.go`).

**The guest is stricter about two things the host already does:**

- the reply cap of 12,288 bytes, against the host's maximum of 9,699;
- the closed result shape (D8).

**Host grant limits** (`MaxCapabilities`, default 4,096) are untouched.

**What must be rebuilt for the next candidate:**

| Component | Rebuilt? |
|---|---|
| guest kernel (patches 0003 and 0005; 0002 only if the D8 check sits in the codec policy) | yes |
| `hfs-runtime-prep` (its floor) | yes |
| daemon | no |
| exporter | no |
| window | no |

A Go test should pin the host side: for each of the four opcodes,
`encodeResult` gives the closed shape, and the full QUERY reply is at most
9,699 bytes. That is a test only, not a daemon change.

## 9. How to check it

### 9.1 Red-first tests (guest harness `controlled_received`, both feature sets)

- **T1 `FullLaneCleanup`.** Create a description, a token and a process, then
  fill the ordinary lane: slots only, then Received only, then bytes only.
  Run `hfs_flush`, `hfs_release`, `hfs_forget_work` and
  `hfs_process_exit_work`.
  - **Red today:** -28 and a block.
  - **Green:** all succeed, with no block and one CALL each. After RETIRE the
    counters are back at the exact baseline (slots, Received, bytes).
- **T2 `GrantUnfunded`.** The lane is one unit short. OPEN, CREATE and LOOKUP
  give -28 with no claim, cell or native bytes, and no unit is left charged.
  - **Red today:** the OPEN succeeds, and its RELEASE later fails.
- **T3 `BlockedRetirementCleanup`.** The test host answers every RETIRE
  BLOCKED. Release N objects one after another.
  - Every cleanup succeeds. New grants fail with ENOSPC once the lane is
    full of used units.
  - After the host unblocks, every unit returns, and the counters are exact.
  - **Red today:** the cleanup after the lane fills blocks.
- **T4 `ManyAtOnce`.** An inode with N = 30 tokens is evicted. N FORGETs run
  concurrently through the real workqueue, together with a PROCESS_EXIT and
  a final `fput`. All succeed. Record the x84 queue wait for each call.
- **T5 `UnclearCleanup`.** Drop the cleanup's QUERY reply.
  - The session blocks. The request keeps the unit (uncertain package), and
    the object holds none.
  - An exact retry or a continuation succeeds without any new charge.
  - At teardown each unit is returned exactly once (ASan and counters).
- **T6 `RejectedCloseGap`.** The host REJECTS a DESCRIPTION_CLOSE.
  - `close(2)` errors and the session does not block.
  - RETIRE resolves the gap through the overflow pool. The pool is idle
    again after retirement.
- **T7 `CleanupReplyCap`.** A test host sends a cleanup QUERY body of 12,289
  bytes: EPROTO before any allocation. 12,288 bytes are accepted. A
  non-empty `data` field gives EPROTO (D8).
- **T8 `CloseUnitOnce`.** Two flushes on dup'd fds, under pressure. The first
  uses the unit. The second gives -ENOSPC with no block.
- **T9 `ExitRace`** (x84 and task 194). The exit work and the final RELEASE run
  at once. Both are prepaid, and both pass.
- **T10 floor oracles** (guest and runtimeprep).
- **T11** 8r4's `LockProbeSlots` replay with r28's leftovers plus units: no
  failure, and the peak is reported.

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

### 9.3 Mutations (each must be killed)

| # | Mutation |
|---|---|
| M1 | no prepay for LOOKUP |
| M2 | a unit put twice |
| M3 | a unit not put on a refused grant |
| M4 | a prepaid cleanup charges fresh anyway |
| M5 | the unit is not cleared from the object at numbering |
| M6 | the cleanup package uses `HFS_BODY_MAX` |
| M7 | `HFS_CLEANUP_SLOTS` = 4 |
| M8 | `HFS_CLEANUP_RECEIVED` = 1 without D4 |
| M9 | the normal path draws from the overflow pool (assert the pool is idle after T1) |
| M10 | retirement frees idle units |
| M11 | no closed-shape check |
| M12 | a second close uses the overflow pool |
| M13 | the per-mount reserve is not charged at bind |

### 9.4 Memory-capped harness plan

- Run the `controlled_received` scenarios `slots`, `cleanup`, `exit-cleanup`,
  `package`, `interleaving` and `terminal-smoke`, plus T1 to T11, **one
  harness at a time**.
- Use r28's guest budget (1,024 reservations, 256 Received, 512 MiB per
  lane), not the harness default of 8,192.
- Wrap each run in `systemd-run --user --scope --quiet -p MemoryMax=2G -p
  MemorySwapMax=0 timeout -k 5 <s> nice -n 10 …`, with `-j2`. Check that
  `MemAvailable` is at least 8 GiB first.
- Then: a fresh `prepare.py` tree with zero fuzz; `build.py --module-objects`
  in both passes; `go test ./internal/runtimeprep/... ./internal/guestbridge/...`.

### 9.5 Evidence r29 should collect

- **Per mount, at the end of every case and at the block or stop:**
  - lane usage: slots, Received (dt4's field) and bytes;
  - unit counters: charged, held, used, returned and outstanding;
  - overflow-pool borrows and peak.

  This needs a new debug line at unmount and at each pressure line, for
  example `cleanup units: charged N held H used U returned R; overflow peak
  P`. Any **cleanup-unit WARN** must be 0.
- **Every grant-time ENOSPC**, with its opcode. Any such line outside a
  deliberate fill is a finding.
- **Zero block lines before T9.** In particular: no `DESCRIPTION_RELEASE
  failure`, `FORGET failure` or `process-exit failure`.
- **The host ledgers at each OBSERVE.** Live grants and descriptions should
  match the guest objects. Also record BLOCKED RETIRE counts and the live
  process count, which 7.2 only assumes.
- **The x84 fence-wait maximum** for cleanup calls, and the cell-exhaustion
  count, both from the probes in T4.

## 10. Alternatives and open decisions

### 10.1 Alternatives

| Option | Cost | Guarantee |
|---|---|---|
| **A**: one full reserve per mount, used one call at a time | 18 slots, 3 Received, 34.9 MiB per mount | **no**: the reserve returns only when its cleanup retires, so a BLOCKED RETIRE leaves the next cleanup without one, and concurrent cleanups compete |
| **B**: a full reserve per grant | 18, 3, 34.9 MiB per object: about 13 to 14 objects for both mounts | yes, but unusable: r28 alone had 36 units' worth of objects |
| **C**: keep today's rule, with 8r4's fix | none | **no**: a full lane still blocks a mount at cleanup |
| **Mix, full-lifecycle unit** (gap row prepaid, no per-mount reserve) | 10, 3, 4.09 MB per unit | yes, but r28's T6 state with its leftovers does not fit (538/512 slots) |
| **Mix, lean unit + per-mount overflow pool** (this design) | 7, 2, 3.09 MB per unit + 18, 3, 34.9 MiB per mount | **yes**, for every capacity refusal; r28's T6 state fits |

### 10.2 Decisions for Paul

| # | Question | Recommendation |
|---|---|---|
| D1 | The unit profile | **The lean unit (7, 2, 3.09 MB) plus the per-mount overflow pool**, as specified here |
| D2 | The per-mount reserve: the full request charge Paul named (18, 3, 34.9 MiB), or its package only (17, 3, 30.9 MiB) | **Package only.** The 4 MiB request part has no job in this design. Small either way |
| D3 | A CLOSE unit for each description | **Yes**, as the brief lists DESCRIPTION_CLOSE. Dropping it is the first lever if capacity is short: an open file goes from 29 slots and 8 Received to 22 and 6. A refused close only fails `close(2)` |
| D4 | Free the never-read ALLOCATE receipt (`request->allocation_receipt`) right after it is validated, for cleanup requests | **Yes, after a spec check.** The guest only stores and frees it. It saves 1 Received and about 1 MB per unit (7, 1, 2.07 MB), which roughly halves the Received pressure. Needs a line in C7 ("retained ALLOCATE" in the package bound) |
| D5 | Fold the request record into the package (−1 slot per unit) | **Not now.** `hfs_completion_find` matches on `request->reservation`, so the gain is small for the code it touches |
| D6 | Raise the lab's provisioned budgets (for example received 256 → 512) | **Not for r29.** r28's T6 state fits; measure the headroom first. The C7 rule "signed budgets are not increased to make a package fit" argues against raising them to hide a cost |
| D7 | Order of work | **Merge 8r4's partial fix first**, because et4's sizing assumes it. Then et4. Then **at4** (token bound), which et4 makes more urgent. bt4 and ct4 keep their priority |
| D8 | The guest checks the closed cleanup result shape, plus a host Go test pins it | **Yes.** No wire change and no daemon change |
| D9 | The x84 fence deadline for prepaid cleanups | **Keep 30 s** (bounded waits). Measure it in T4 and r29 before considering more |
| D10 | Process records from kill_sb's terminal capture: no unit, since closing refuses PROCESS_EXIT anyway | **No unit** |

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

**The cleanup unit:** reservation 131,072, capacity
`rcap(37,888, 9,216) + rcap(9,216, 12,288) + 2*rcopy(12,288)
+ 2*carrier(37,888, 12,288) + 5*48` = 2,954,184, k = 5 → 3,085,789.
