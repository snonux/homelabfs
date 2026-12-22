# REPORT-bb5: fixes for the review of task bb5

> **What:** what the branch `bb5-fix` changes for the findings of
> `REVIEW-bb5.md`, with proof, decisions and open points. **When:** for the
> durability review before the merge. **Sections:** Result; What changed; Red
> first; Checks; Mutants; Decisions; Open.

## Result

Branch `bb5-fix`, code commits `b1c6cea` and `766686e`, on top of
`6dca320f` with `origin/main` merged (`fb1b551`). B1, B2, N1 and N4 are fixed in
code; N2, N3, N5 and N6 in the spec and key text. q15 is not merged here.
Everything stays behind `all_origin_snapshot_holder`, off by default. Nothing
ran on the lab. `uname -n`: `vm`.

## What changed

- **B1.** Every end of a set, `RELEASED` or `ABORTED`, is first a durable
  decision {epoch, authority, exact end} on B, then on A; only then A writes and
  reports it. The highest epoch counts, and the next sequencer decides it again
  in its own epoch. The argument, with an older permit, A dying between any two
  steps and each pair of three nodes, is
  [How a set ends](docs/spec/Backup-policy/04-how-a-set-ends.md).
- **B2.** `promise.Store.WhileOpen` is gone. B checks the authority and writes
  the decision in one step under the **book's** lock, which every read of a
  later sequencer takes too. An expired caller no longer fails the promise
  store, and a begun write runs to its end. The argument is in the same file.
- **N1.** A wrong length in a log entry refuses the open. A last entry with a
  damaged body or checksum still looks like a torn one and is dropped.
- **N4.** A test for each surviving guard; see Mutants.
- **N2, N3.** Part 3 of the Backup policy: the operator's way out after records
  are lost with a node, and what an install and a start cost.
- **N5, N6.** `docs/spec/Configuration.md`: order of turning the key on and
  off, and that a node cannot go back to an older version after it wrote kinds
  24 to 26.
- **Found on the way.** An uncertain write to A's own stream was taken for B's
  silence and reopened admission; it now stays closed until the next install
  (`barrier.ErrUncertain`).

## Red first

On the code before the fix:

```
TestSetEndsOneWay/RELEASED: set 5151… was reported ABORTED, install 3 reports RELEASED
TestSetsEndOneWayUnderFaults: seed 1307: set 5252… was reported ABORTED, install 2 reports RELEASED
TestExpiredCallerDoesNotFailTheStore: an expired caller: promise store failed: context canceled
TestWriteOutlivesItsCaller: UNKNOWN promise store failed: context canceled
promise behind a 3 s permit: UNKNOWN after 3s: promise store failed: context deadline exceeded
TestLogTellsDamageFromATornTail: bit 0 of byte 0 flipped: opened with 0 entries
```

- `TestSetEndsOneWay/RELEASED` is the reviewer's four steps on real books,
  streams and machines. Its `ABORTED` twin **passed** on the old code; it guards
  the fix only.
- The random test runs 1,600 seeds with lost asks, lost answers and crashes. On
  the old code it stopped at its first failure, seed 1307, by a second route: a
  replaced A that did not know it aborted alone.
- The line about the 3 s permit is from a temporary test of the removed
  `WhileOpen`. `TestSlowDecisionDelaysNoPromise` replaces it.
- `TestUncertainStreamKeepsThePause` fails when `ErrUncertain` counts as B's
  silence: `step-running … gate closed false`.

## Checks

All on `766686e`, all passed:

- `go test -race -count=1` over `internal/` `snapshot`, `journal`, `recovery`,
  `normalnode`, `daemoncli`, `controlledruntime`, `replication`, `admin` and
  `retention`, with their subpackages: exit 0. The slow ones: `book` 180 s,
  `simtest` 1,068 s, `controlledruntime` 1,853 s.
- `go test -count=1`, without `-race`, over all other packages: exit 0.
- `go build ./...` and `go vet` for linux and freebsd/amd64; `golangci-lint`
  on the changed packages: 0 issues.
- The documentation checks and their own tests. In `b1c6cea` alone
  `docs/Index.md` is stale; `766686e` fixes it.

## Mutants

32 mutants with `go test -overlay`, run on `766686e`: 31 are killed, among them
every guard that N4 names. The mutants of B1 and B2 include: no second decision
in the new epoch, A before B, A not at all, no highest-epoch rule, no epoch
fence, B takes a second end, B's check and write as two steps.

One survives: without the check of `st.terminal` a `CUT` after an end is still
accepted by that line. No input reaches it. Replay applies all `CUT` records
before the ends and refuses that order through `Previous`, and a running
barrier is gone once its set has ended.

## Decisions

Each is the fail-closed default; the owner may override.

- Neither end is reported while the other is possible. While B is away, status
  shows no outcome, and an abort is answered `step-running`.
- Admission does not wait for B: it reopens at once with a pending `ABORTED`,
  and at `hold_ms` with a pending `RELEASED`.
- If A lost its authority, only the next install ends the set.
- `PERMIT` of control kind 12 became `DECIDE` under the same number, and book
  item 2 changed its content. A book file written by the unmerged bb5 branch
  with a permit in it is refused.
- There is no supported way to turn the key on again for a closure whose
  records are lost. Moving the books away can leave a record whose
  predecessor is missing, and that refuses the service.

## Open

- The durability review before the merge.
- N2 has no tool, only the text. N3: no trimming and no batched fetch.
- With more than three nodes the argument needs each pair to keep a node of the
  last completed exchange, as the records did before.
- A promise still waits for another promise's own disk write.
- `internal/snapshot/book` takes about 3 minutes with `-race`, 25 s without and
  under 10 s with `-short`.
- `crap-check.sh` is not installed here and did not run.
- `ask` cannot run here: the task needs the annotation with these decisions.
