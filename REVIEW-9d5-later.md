# Review of 9d5-later-answer

Commit `cc75b00f`, against main `6354a660`. My tests: branch `9d5-review-later-tests`, commit `284b0cae`.
Report only. Drop this file at the merge.

**Verdict: PASS with conditions.** The condition is L1, one sentence in a document. The fix is
right: the slot's age is now read under the stream lock, and no write that A had granted
can get `UNAVAILABLE` from it.

## Findings

**L1 (condition, document only). A write can wait twice as long as the document says.**
`docs/design/Core-client-io.md:594` says "A write waits at most about 5.5 s behind another
node's slot". That no longer holds when A's grant hangs in the holder's connection:

1. A grants C's slot. The Send of the grant hangs and holds the stream lock for the whole
   `slotHolderWait`; then C's session ends. B sends a write.
2. A's look gets the lock after that. It sees the slot for the first time and counts from there.
3. B is denied after a second whole `slotHolderWait`.

Measured with a wait of 1 s: 2.06 to 2.09 s after the grant, and 1.09 to 1.19 s with the old
tick time put back. With the real 5 s that is about 10.5 s. Nothing false is said and nothing is lost: B
hears it later, and the status `WAITING(slot-holder)` comes later too. Lines 120 to 122 ("after
`slotHolderWait` with the same slot open") need the same words: the time counts from A's first
look at the slot, and a look can wait for a step that hangs. Noting the time at the grant itself
would keep the old bound, but it is not needed for this merge.
Test: `TestR9d5LaterGrantHangs`; it logs the time and does not require the longer one.

**L2 (note, older than this branch). No test in `internal/transport` covers the limit on silence.**
With the read deadline taken out of `Conn.readFrame`, all tests of that package still pass.
The catch-up tests now run on a network without that limit (`silentNetwork`), so they
cannot notice its loss either. `TestR9d5LaterSilentConnectionEnds` closes this: it passes
here and fails without the deadline. Please take it in.

## Answers

**(1) Can `UNAVAILABLE` hit a write that A had granted, or that can still take effect? No, neither now nor before.**
- `DenyQueued` answers only requests in the queue. The slot's own request is not in it, from
  the moment A plans it. A denied request is deleted from the queue before its answer is sent.
- `refuseBehind` denies a new request before it is submitted, and lets one through that A already has.
- The origin turns a denial into `UNAVAILABLE` only if it has no grant.
- So the old fault denied too early, but never falsely: it hit only writes that were not granted.
- `TestR9d5LaterModel`: 20 random runs with slots, waiting writes and looks at chosen times. Every
  denied write is missing in A's ledger; every other one is there once and in order.

**(2) Is the slot's age right in every path?**
- *A slot that opens while the look waits:* yes. Its time starts at that look, never earlier.
  It is denied up to a tenth late, or later as in L1, never early.
- *The same serial again:* a serial comes back only if it was never granted, and then no look has
  noted it. A request without room waited for six limits and was taken back; B then got the
  same serial and a whole limit (`TestR9d5LaterSameSerialAgain`). A new authority has a new closure
  with its own note.
- *A clock that jumps:* both times come from `time.Now` and stay in memory. Nothing strips the
  monotonic part, and `Sub` uses it (`TestR9d5LaterMonotonicClock`). Setting the clock changes nothing.
- *A long pause of the process:* the monotonic clock may run on, so a slot that was seen before the
  pause can be late at the first look after it. Its holder keeps the slot; only waiting writes
  are denied, without effect. That is acceptable.
- *Unreported for ever:* I found no way. Three goroutines that take the stream lock without a pause do not
  keep the look out (`TestR9d5LaterLookGetsItsTurn`), and a Send that hangs is bounded. A request
  that waits for room is still not reported; that is the known gap of item 8, not new.
- After a late slot has ended, the status can name it until the next look, up to a tenth of the wait. No write is
  denied for it. This is as before.

**(3) Q1 of 6c7: no call asks for an operation after `Client.forget`.** `client_calls.go` and the
product code of the origin are the same as in the reviewed 6c7 commit. `run` is one goroutine: it runs the call, forgets, then
gives the answer. Nothing between them asks again, and reads never ask. Q1 is answered.

**(4) The tests and helpers check what they did, and a hang is still found.**

| Test | Fault that I put in | Result |
|---|---|---|
| `TestClientBehindASlotWaitsTheWholeBound` | the old tick time | fails: denied after 60 ms, not 1 s |
| the same | `DenyQueued` is never called | fails after 122 s |
| `TestClientBehindARequestWithoutRoom` | the look no longer pumps | fails after 121 s |
| `TestTrimPassesSnapshotRecordsInTheBook` | the record book is ignored | both cases fail after 120 s each, and name the pin |

- `TestClientBehindARequestWithoutRoom` is stricter: an answer without room was only logged and now
  fails. The slow holder that it no longer covers is in the new test.
- `TestTrimFailedStepEachKind`: by reading only. The steps, the least number reached and the final checks are
  the same; only the time limits grew. A trim that is stuck still ends in a failure after `gcWait`.
- The price: a hang costs 2 minutes instead of 10 to 20 s, per test. Several at once in one package can
  reach the time limit of `go test`, which then shows stacks instead of the test's own message.
- `CatchUpOptions.pass` and `ClientOptions.now`: production cannot set them. Both are private, no product
  code in the package sets them, and `daemoncli` cannot. That a pass is cut is still tested in
  `delivery_test.go`, with its own limits.

## What I ran

- My five tests in `normalnode` and one in `transport`, also with `-race`: pass.
- My model test also fails if a new slot inherits the age of the one before it.
- The two `TestClientBehind...` tests on the branch as it is: pass.
- `python3 tools/quickset.py cc75b00f` on the tests branch: PASS, lint included.

Not done: the full suite, the author's load runs, the lab, a real pause of the process or the machine, a fault put into
`TestTrimFailedStepEachKind`.
