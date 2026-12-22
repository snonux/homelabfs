# Review round 1 for t15

> **What:** independent durability review of commit `fd6c9abd` (snapshot
> barrier admin operations, base `5a6e29a8`). **When:** before merging t15 or
> wiring `Config.Snapshot`. **Sections:** Checks run; BLOCKING; NON-BLOCKING;
> Decisions judged; Looked at and sound; Verdict. Drop this file at merge.

No code was changed and no lab host was contacted. The hook is off and no
daemon command builds a `Service`, so nothing below can happen in today's
daemon. The findings concern the contract that the next slice will wire.

## Checks run

| Check | Result |
| --- | --- |
| `go build ./...`, `go vet ./...` | clean |
| `go test -race` on `internal/admin/...`, `internal/snapshot/...`, `internal/daemoncli/...` | ok |
| `go test -race ./internal/replication/simtest -run 'S01\|S02' -v` | ok, 10 tests, 40.1 s |
| README size, doc size (`--base 5a6e29a8`), live links | ok |
| `doc_index.py check` and `unittest` in `tools/docs`, at `fd6c9abd` | ok, 62 tests |
| The same two on the branch head | fail only because `REPORT-t15.md` is not in the index; this file adds the same failure. Both go at merge |
| 41 own mutants of the stated guards | 26 killed by the admin and barrier unit tests, 15 not (N1) |
| Own probe tests on real directories | B1, B2, B3 and N2 below |

Not run: the full simtest package, FreeBSD vet, golangci-lint.

### S01/S02 after the refactoring

Not weaker. The failure calls (`Fatal`, `Fatalf`, `Error`, `Errorf`) in
`trace_s01_test.go` and `trace_s02_test.go` are the same set before and after
apart from the receiver (`t` or `s.t`), and both files keep their test count
(1 and 4). **Removed or changed assertions: none.** With `disks` and `set` nil,
the S02 helpers return the former constants (baseline, artifact, 2 excluded
slots), and `ApproveAction(OpAcceptLoss, ...)` is what `Approve` calls.

One limit of the new tests: `s01Admin.open` and `TestServiceCloseThenRestart`
replace the gate with a new, open one at each reopen. They cannot see B1.

## BLOCKING

### B1. A new service in the same process leaves admission closed

`Service.Close` opens no gate and forgets a pending reopen
(`service.go`, `Close`). The next `NewService` writes `ABORTED(restart)`, but
`Machine.recover` (`machine.go`) never calls `Gate.Open` and leaves `reopen`
false. The driver then has no work. If the gate object outlived the service,
admission stays closed until some later barrier happens to end.

Backup-policy part 2 ("Abort") says that every abort, `restart` included,
"then reopens admission"; the SN09 decisions repeat it for every `ABORTED`.
Decision 4 relies on the gate being lost with the process, but `Close` is an
in-process stop, and the report's own next slice is "a new service when the
authority changes".

How to see it, with the helpers of `service_test.go`:

```go
w := newServiceWorld(t)
w.open(nil)
w.start(id(0x51), long)
w.await(id(0x51), "HELD")
w.s.Close()
_ = w.log.Close()
w.open(nil) // same w.gate
w.await(id(0x51), "ABORTED")
time.Sleep(time.Second)
// w.gate.isClosed() is true
```

Variant: `failOpens = 1<<30`, run to `RELEASED`, close, set `failOpens = 0`,
open again. The set is `CAPTURED` and admission is still closed.

Fix: after the restart aborts are durable, open the gate when the log holds any
set, and leave a failure pending for the driver (wake it once at start).
Setting `m.reopen` and calling `reopenGate` in `recover` made both probes pass,
and the package's existing tests still passed.

### B2. A `Gate.Open` that needs more than 500 ms never succeeds

`serviceGate.Open` bounds every `Open` by `reopenTimeout` (500 ms), the
driver's retries included. A gate that honors its context and needs longer is
cut off at the same point on each retry, so admission stays closed for ever
after a normal release or abort. Before this commit the caller's context
decided. The real gate must reach every origin of the closure, and closing it
may take 30 s, so 500 ms is not a safe assumption. Neither the `Gate` contract
nor the spec states the bound.

How to see it: wrap `liveGate` so that `Open` waits 700 ms or for `ctx.Done()`,
and let a barrier end by `hold-timeout`. Admission is still closed 8 s later.
With 300 ms it reopens.

Fix: keep the short bound inside an admin call only, and give the driver's
retry a much longer one. State both in the `Gate` contract. Removing the bound
survives all tests, so add one for each side.

### B3. The short-over-long overwrite is not safe on reopen

The report says reopening "drops them as a torn tail or refuses the log". That
is accurate, but the refusal is easy to reach and permanent. One failed sync of
a hold-ack, then the hold deadline, then a **clean** stop is enough: `ABORTED`
(shorter) overwrites the kind 25 (longer), and the leftover bytes start with a
plausible length, so `damagedBeforeTail` refuses.

How to see it: complete one set. Start a second with `HoldMS: 150`. Make the
file's `Sync` fail for one hold-ack only, wait for `ABORTED`, close, and call
`OpenLog`. With the fixture allowlist:

| Failed ack | Result of reopening |
| --- | --- |
| each of the 3 `journal` entries | `barrier log: damaged entry 16 before the tail` |
| each of the 3 `data` and 3 `control` entries | tail dropped, log opens |

The service then cannot start over that log. The pins of the earlier
**complete** set are not reinstalled and no barrier can run until someone
repairs the file by hand. The log code is older than this commit, but the new
driver now writes that `ABORTED` without any client.

No case lost a valid entry or decoded leftover bytes as an entry: 94 pairs of
real entries gave 6 refusals and no false entry, and 199 sets with a failed
`RELEASED` followed by `ABORTED` all reopened.

Fix: after a failed write or sync, truncate the file to `size` before the next
append. Truncating before every append made all nine cases reopen. If this is
deferred instead, record it as a precondition of the wiring slice and do not
call the overwrite safe.

## NON-BLOCKING

- **N1. Guards without a test.** These mutants survive:
  - `HoldAck`, `Abort` and `Advance` following the caller's or the service's
    context (only `Request` is covered);
  - `acquire` not rechecking the stop, and `Close` not waiting for the last
    admin call, so a call could write to a closed log;
  - the driver, or a new step, ignoring a waiting abort;
  - a step's context not ending on `Close`;
  - the reopen bound (B2) and the deadline countdown in status;
  - the repeated-request shortcut accepting any digest: no barrier unit test
    fails, but `TestS01TempDirBarrierFaults` kills it;
  - no `control` lock around the two audit events;
  - no `Config.Snapshot == nil` check in `serveSnapshot`. `handle` hides it
    unless `Loss` or `Emergency` is set; then a snapshot name would call a nil
    service. Add a test with `Loss` set and `Snapshot` nil;
  - a frame limit above 512 KiB for the snapshot-only server.

  The fifteenth survivor, dropping the field count of a partial target, is
  equivalent: `validTarget` refuses the empty fields. All but three of the
  survivors (nil check, frame limit, partial target) also ran against the
  temp-dir S01 tests, and only the any-digest one was killed there.
- **N2. Failed pins wait for the next barrier.** The driver retries `failed`
  pins only while no barrier is active, and `Request` does not refuse while
  some are missing. With one failed install, a second barrier in `HELD` showed
  2 of 4 pins, for up to 180 s, while status said `pinned: true`. Only
  `INCOMPLETE` sets are affected, because a set cannot reach `HELD` without its
  pins. Retry them during a barrier too, or refuse the request.
- **N3. An applied abort can be audited as `rejected`.** When `ABORTED` is
  durable but the pin reinstall fails, `Abort` returns an error. The client gets
  an error and the event says `rejected`, reason `error`, though its `phase` is
  `ABORTED`. A refused hold-ack loses its `ack-refused` reason the same way.
- **N4. A log that cannot be written keeps admission closed.** `ABORTED` must be
  durable before the reopen, so a full disk holds the pause past every
  deadline. This follows the spec's order and fails closed. Say so beside the
  "deadline aborts without a client" text.
- **N5. `SetPins` has no context.** A pinner that blocks holds the machine, and
  neither an abort nor `Close` can end it. Name it next to `Close` and `Capture`
  in the contract that must return.
- **N6. Authority change.** `Config.Conflict` is read only at `B0` and the
  service has no `transition` abort, so a barrier in `HELD` could be released
  as `CAPTURED` after a promotion. The docs list the gap. It must be a hard
  precondition of any daemon key, not one slice among several.
- **N7. Small text errors.** The `Service.Close` comment says later calls are
  refused, but status and a repeated request are still answered. "Denied and
  audited" without the hook holds for bare names only: a request with document
  fields is `invalid request` with no event, as the test itself shows.

## Decisions judged

1. **No daemon key:** right. A key could only fail.
2. **512 KiB frames:** acceptable. The spec needs a 256 KiB allowlist in the
   request, and base64 plus the request document fits. A status with 256
   waiting entries fits even with worst-case escaping. The frame is read before
   authorization, but the socket is 0600 in a 0700 directory, there are 16
   slots, and each has a 2 s deadline: tens of MiB at worst, below the 6 MiB
   frames already accepted for loss.
3. **Release without `abort` only reports; `step-running`:** right, and it
   matches the command table. "Nothing changed" holds for records; a running
   gate close or capture may have been cut short and is retried.
4. **Close writes nothing:** right for the record, wrong for the gate (B1).
5. **Administration.md correction:** right. `level` makes an unhooked name
   Recovery, hence denied and audited (but see N7).

## Looked at and sound

- **Order.** Every reply and published state follows the synced record, and the
  gate reopens only after the terminal record. Reopening before `ABORTED` is
  killed by tests.
- **Consistency.** `RELEASED` needs every ack, under a gate that stayed closed.
  A new request is refused while a reopen is pending, so a late `Open` from the
  machine cannot open a gate that a newer barrier relies on.
- **The `gated` fix** is correct: an abort reopens once `Close` was tried, and
  not when it never was.
- **Races.** Abort, last ack and deadline are serialized by the machine lock;
  the loser sees the terminal state. Loss of the client changes nothing.
- **Authorization.** UID and policy apply to all four operations at the levels
  of the spec. Controls check the expected target when it is given. A failed
  intent record denies the control, and the completion record does not depend on
  the request's time.
- **Hook nil.** The dispatch path, frame bound and reply bytes are unchanged;
  the new reply and event fields are omitted when empty.

## Verdict

**BLOCKED** on B1, B2 and B3. Each fix is a few lines plus a test. The rest of
the change is sound, and S01/S02 are not weaker.
