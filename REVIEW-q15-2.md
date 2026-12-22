# Review of q15, second part (placement exchange and proposal)

Review round 1 for q15: `41ddd94e`, `a3168f2c`, `4239ee85`, head `a381ceb3`
against merge base `2881f27c`. Nothing of the change was edited. My tests and
mutants ran in a clone in a temporary directory and are not committed.

## Checks

| Check | Result |
|---|---|
| `go build ./...`, linux and `GOOS=freebsd CGO_ENABLED=0` | ok |
| `go vet ./...` (linux); freebsd vet of the changed packages | ok |
| `gofmt -l` on the changed packages | clean |
| `go test -race`: placement/..., admin/..., journal/..., authz, transport, metrics, normalnode, daemoncli | ok |
| `go test -race`: the other 59 importers with tests | 58 ok, no race reported; `internal/controlledruntime` hit my 40 min limit in `TestZQ3T1ReplayDetectsNonCachelessGuest` (frozen 9p path). It passes without `-race` (306 s), and with `-race` minus the four `TestZQ3T1*` tests (554 s) |
| `golangci-lint run ./...` | 10 issues, all in files this change does not touch |
| README size, doc size (`--base 2881f27c`), links of the 6 changed docs, index | ok at `a381ceb3`; on this review branch the index check names only this file |
| `crap-check.sh` | not available here, not run |
| Old and new `count`: 1500 random runs of 400 steps (charge, bind, flag, advance, summary, continuation, small credits, unordered serials) | same outcomes, table sizes and frames, byte for byte |
| Three nodes, a clock each, random steps, lost ticks, new sessions, installs, replays; `-race`, 8 seeds, 645 rounds | 257 complete, each with the exact counts and none over a step |
| 29 guard mutants | 26 killed, 3 survive (N3) |

## BLOCKING

**B1. A summary closes the session of a peer that is only slow.**
`internal/normalnode/placement_exchange.go:146` (`placementSendTimeout`), with
`internal/transport/conn.go:166`.

The send gets a 5 s context. When a context ends while its frame is queued,
`Conn.sendFrame` stops the whole socket. The Live socket's reader then ends and
closes the session, with everything that replication had queued on it. Without
summaries the transport tolerates such a stall for its 30 s write timeout. So
the key cuts the tolerance from 30 s to 5 s, once a minute, for advisory data.

How to see it: real normal sockets, transport timeout 30 s, as in the daemon. C
sends live traffic (READ_REQUESTs) to A, A stops reading for 8 s, and C's
exchange ticks into a new minute 1 s after the stall began.

| Run | Session after the stall | Live messages |
|---|---|---|
| no summary | READY on both sides | 103 sent, 0 failed |
| with the summary | lost 5 s after the tick, `use of closed network connection` | 98 sent, 1 failed |
| with the summary, 5 s bound removed (mutant) | READY on both sides | 103 sent, 0 failed |

The test used 4 KiB socket buffers to fill them quickly. With default buffers
it needs more queued data, for example large fragments on a slow or stalled
link. An idle link does not show it, because the summary fits in the buffer.

Direction: do not end a queued send early. Leave it to the transport's own
write timeout, or skip the minute if the queue is not empty. Cancel only in
`Close`. The wiring doc says the send is "bounded by 5 s and holds no lock" and
does not say that this ends the session.

**B2. One stall makes a refusing sequencer cost a session every minute, without
end.** `internal/normalnode/placement_exchange.go:278-281`.

`accepted` is set when the session still stands 5 s after a summary, and is
then final for the install. But that does not show that A took the summary: it
may still be in a socket buffer, or A may be slow. If A refuses (key off, or
older software), the limit of two losses never applies again.

How to see it: `newExchangeWorld(t, 8, roleC)`, the key on at C only. Hold the
C-A link while C sends its first summary (minute 101), tick C again 6 s later,
release the link, then run to minute 130, reopening the session when A closes
it.

| First summary | Sessions lost in 30 minutes | C's view |
|---|---|---|
| no stall | 2 | `refused` true, `refusals` 2 |
| one 6 s stall | 30 | `refused` false, `refusals` 0 |

The operator's view shows nothing wrong either. This breaks the mixed-cluster
promise in the wiring doc and in `Configuration.md` ("the sender stops after two
such closes"). `sentAt` is also taken before the send, so a send that blocks for
5 s and then succeeds sets `accepted` at the next tick, without A having had any
time. Removing the bound for B1 alone makes that case more likely.

Direction: survival of a session is not evidence of acceptance. Either have
evidence from A, or keep counting quick losses after `accepted`.

## NON-BLOCKING

- **N1. Are two lost sessions acceptable?** As a bounded, documented cost of a
  wrong rollout order in an opt-in feature: yes, once B2 is fixed. The
  documented order (A first) avoids it. It is still per reporter and per
  install, and each loss drops what is in flight. Better: a node with this
  software but the key off could drop kind 20 without closing the session, so
  only older software would close it. Each refusal also raises an
  `AuthzFrameDenied` security event at A.
- **N2. False refusal.** Two sessions that end for another reason within 5 s of
  the first two summaries stop the reporter until the next install, although A
  takes summaries (reproduced: `rejected` 0 at A, C `refused`, last window sent
  101 of 111). The rounds stay incomplete, which is safe, and the view says
  `refused`. A retry after some time would heal it.
- **N3. Surviving mutants.** (a) `accepted` not reset on an install: untested,
  and it matters, because a new A may refuse. (b) No 5 s send bound: untested,
  see B1. (c) `behind` ignored in `reportLocked`: harmless, since
  `counters.summary` refuses by itself.
- **N4.** `summary` READY race: C sends one tick (1 s) after it saw READY. If
  A's worker is busy for longer than that, A's transport checks the summary
  before A processed C's READY, and closes the session. This is from reading,
  not reproduced; other Live traffic has the same race with no delay at all.
- **N5.** The record codec takes a kind 20 body up to the 8 MiB frame limit,
  while a valid summary is about 7 KiB at most. A cap there would be cheap.
- **N6.** The admin reply is bounded by 16 KiB and answers "exceeds admin bound"
  above it. That is no concern for three hosts, but a large S would lose the
  whole view.

## What holds

1. **Default path.** Without the key there is no goroutine, no admin operation
   (`placement` is denied and audited like an unknown name) and no message. The
   codec changes only add kind 20; other kinds take the same path as before. The
   Authorizer denies kind 20 in both directions unless the exchange was built. A
   key-off or older peer closes the session on it, as for any unknown kind,
   hence B2.
2. **With the key.** No lock is held over a send, and `Close` ends a hanging
   send and waits for the loop. A rejected summary keeps its session. The
   carrier's worker does only bounded in-memory work for one. State is bounded:
   two held frames per host, three closed rounds, one summary per window.
3. **Validity.** Authority, closure, launch, receiver, session, serial, window
   and deadline are each checked in the collector, and each mutant is killed. A
   new launch in the middle of a round makes it incomplete (own test). Clock
   steps both ways flag the right minutes. After a suspension, either the wall
   clock differs from the monotonic one (a step), or `Sent` is outside 5 s of
   A's clock (`clock`); this case is from reading.
4. **Proposal.** Only the admin view reads a decision. The five unknown facts
   have no setter outside tests (`prove` is nil in the daemon), and a mutant that
   sets them is killed. Tenure restarts in full after every restart and install,
   and covers the cooldown.
5. **Shorter lock.** Same results as before on random input; no race found.
6. **Admin operation.** Read level, control fields refused, one bounded frame,
   the audit path of the other reads.

## Verdict

BLOCKED: B1 and B2. Both are in the reporter half of `placement_exchange.go`
and need the key; the default path is not affected.
