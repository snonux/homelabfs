# Review of q15, second part, round 3

Review round 3 for q15: `776fcf8`, `a453d91`, `ee26942` and the merges
`18d86b2`, `d95fb2e`; head `a453d91`, last reviewed head `a381ceb3`
([round 1 report](https://github.com/snonux/homelabfs/blob/q15-review-2/REVIEW-q15-2.md)).
Trial merge with `origin/bb5-fix` at `0aab09b`. Nothing of the change was
edited. My tests, mutants and the trial merge are in a temporary clone and are
not committed.

## Checks

| Check | Result |
|---|---|
| My steps for B1 and B2 (below), `-race` | both fixed |
| `go build ./...`, linux and `GOOS=freebsd CGO_ENABLED=0` | ok |
| `go vet` and `gofmt -l` of the changed packages; `golangci-lint run` on them | clean, 0 issues |
| `go test -race`: normalnode, daemoncli, admin/..., journal/record, authz, placement/..., transport | ok |
| `go test ./...` without `-race` | ok, every package |
| Each fix removed on its own, 40 mutants, against the change's own tests | 39 killed (two by a hang), 1 survives and changes nothing (N5) |
| Three nodes, a clock each, random steps, lost ticks, new sessions, installs, replays; `-race`, 8 seeds, 644 rounds | 216 complete, each with exact counts and none over a step |
| One reporter with an A that takes summaries, one with the key off and one of older software; random stalls, lost, doubled and late messages, new sessions, installs; 18 runs of about 7 simulated hours, then 63 minutes without faults | ok (below) |
| A send blocked behind a stalled A on real sockets, then an install, then `Close`; `-race` | the send ends within 1 ms in both cases |
| README size, doc size (`--base 2979fa3`), links of the 4 docs q15 changed | ok; the index check names only this report |
| Trial merge with bb5, then main: build (linux, freebsd), vet, doc checks; tests of record, authz, placement, admin, snapshot/..., normalnode, daemoncli | ok, once the text conflicts are resolved by keeping both sides |

`crap-check.sh` is not installed here and was not run. The other importers were
not repeated under `-race`: outside the changed packages this round only adds
one control kind and a size bound.

## BLOCKING

None.

**B1 is fixed.** Same steps: real sockets, 30 s transport timeout, A stops
reading for 8 s under live traffic, C's exchange ticks into a new minute. The
session stays READY on both sides, 101 live messages sent, 0 failed (without a
summary: 103 and 0). The author's test fails with the 5 s bound put back.

**B2 is fixed.** Same steps, 30 simulated minutes, key on at C only:

| A | First summary | Sessions lost | C's view |
|---|---|---|---|
| this version, key off | with or without a 6 s stall | 0 | `refused`, `refusals` 2 |
| older software | with or without a 6 s stall | 2 | `refused`, `refusals` 2 |

The author's tests fail when survival counts as acceptance again.

## NON-BLOCKING

- **N1. Control kind 23 is documented as free.** `Normal-format/01` (line 154)
  and `/03` (line 87) still say that `HFSNCTL` 23 "is kept free for `lz3`" and
  that 1-10 are in use. The code now uses 20 and 23. Record 23 as
  `PlacementAck` there, or the next `lz3` task may take it again.
- **N2. Lost acknowledgements can still stop a reporter for an hour.** Two
  acknowledgements in a row that are lost or refused by a full queue, before
  the first that arrives, stop it although A takes summaries. It heals with the
  hourly try. This happened in 1 of my 6 runs with a taking A, for 215 steps of
  5 s (about 18 minutes). Rounds stay incomplete meanwhile, and the view says
  `refused`. Acceptable.
- **N3. The READY race is less likely, not gone.** The doc says so. Acceptable.
- **N4. "The exchange is the first service to stop" is no longer true** (wiring
  doc, "Shutdown", and the comment at `placement_exchange.go:111`).
  `Node.Close` closes the endpoint first, and since 9b5 the snapshot service is
  attached later and stops before the exchange. No failure follows; only the
  text is wrong.
- **N5. The surviving mutant** removes `s.tried != 0` in `acknowledged`. Without
  it, an acknowledgement would need the all-zero hash to match, so it is
  harmless.

### Round 1 points

| Point | Answer |
|---|---|
| N1 key-off node closes the session | done: it drops the summary; tested in both directions |
| N2 false refusal | done: my steps no longer stop C (last window sent 111, was 101); hourly try |
| N3 surviving mutants | (a) and (b) are now killed; (c) was harmless |
| N4 READY race | reduced: four ticks of READY |
| N5 size cap in `record` | done: 16 KiB, both directions |
| N6 admin reply for a large S | done: cut and marked `truncated`; the node's own view is not changed |

## Merge with bb5

**Text conflicts:** `docs/spec/Transport.md`, `record/normal_types.go`,
`normalnode/carrier_recv.go`, `authz/authz.go`, `authz/rules.go`. Keep both
sides in each. In `rules.go` the one `view{...}` literal needs `snapshots`,
`placement` and `incoming`. In `normal_types.go` the two snapshot kinds must
follow `ControlFormationVoteKind` directly, before the kinds with a fixed
number, so that they are 12 and 13.

**Semantic clashes**, none of which git reports:

1. **bb5's ask brings B1 back on the A-B session.** `SnapshotLink.Ask`
   (`normalnode/snapshot_partner.go`) sends with a 5 s context
   (`snapshotAskTimeout`). If B stalls longer while the ask is queued, the
   transport closes the session with everything on it, B's summaries and A's
   acknowledgements included. Shown on the merged tree with real sockets, a
   100 KiB ask and 4 KiB socket buffers: without a stall it is answered after
   0.7 s and the session stays; with an 8 s stall the session is gone at both
   ends after 5 s. It needs only bb5's key and is bb5's to fix: let the send
   wait as q15 now does, and bound only the wait for the answer.
2. **The rollout orders contradict each other.** `Configuration.md` will say
   "set it on the sequencer's node first" for `all_origin_placement` and
   "restart with the sequencer A last" for `all_origin_snapshot_holder`. For
   both keys in one round, A last is right: a key-off A of this version only
   drops summaries, and A's restart brings a new install, which resets every
   reporter.
3. **`TestNeighbourControlKindsStayUnknown`** (`placement/count`) lists kind 12
   as unknown. After the merge it is `SnapshotAsk`. The test still passes, but
   only because a summary's bytes are no valid ask. Use 14 instead.

No clash in kind numbers: bb5 has control kinds 12 and 13 and record kinds 24
to 26, q15 has control kinds 20 and 23. Three daemons with both keys on work
together: A admits, B and C are acknowledged, no session is lost.

`origin/main` has moved on to `67795a0`. It merges without a conflict.

## What holds

- **New states and timers.** With a taking A, every run ended accepted, with a
  complete newest round and no acknowledgement left open. An A that never
  answers was never taken as accepting. An older A never closed more than two
  sessions per install plus one per hour (plus one for the part of an hour).
- **Restart and install.** The reporter's state is replaced as a whole. The
  result of a send that outlives its install is dropped, and so is a late
  acknowledgement for another summary, session or sender.
- **Doubled and late messages.** A repeated summary is only rejected and
  answered again; a repeated acknowledgement changes nothing.
- **Acknowledgements at A.** At most one is in flight per host, outside the
  carrier's worker, and `Close` ends and awaits it. A blocked one ends with its
  session.
- **Ownership of a closure.** The change gives nobody ownership and takes it
  from nobody. Only the admin view reads a proposal, and neither new message
  touches an authority, a promise or a gate. The merge does not change that.
- **Default path.** Without the key a node sends neither kind and refuses an
  acknowledgement. The one difference is documented: it drops an incoming
  summary that keeps the session rules instead of closing the session.
- **The other commits.** `ee26942` only rewraps a paragraph of
  `Administration.md`, with the same content. The two merges keep both sides;
  the rest since `a381ceb3` came through main under other tasks (9b5, va5,
  kb5, rb5, wa5, lb5). I did not review it for itself, only its contact with q15.

## Verdict

PASS
