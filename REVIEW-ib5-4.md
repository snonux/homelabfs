# Review of ib5 slice 2, round 4

Head: `d169a9f2` (own commit; `5585c895` merges main and was not reviewed).
Report only, no code changed. Host: `vm`, no lab host used.

**Verdict: BLOCKED by B2.** B1 and N2 of round 3 are fixed and N1 is a fair
stated limit. But the room is now counted per origin instead of per stream, and
that brings back a stream that is never trimmed again.

## Blocking

### B2. An origin with 4 earlier journals stops a full stream for good

`checkpointRoom` holds 4 places per **origin**
(`internal/journal/segment/origin_source_ckroom.go:12`: "an origin writes to one
stream at a time"). That is true for writing, not for pinning. The receiver
rewrites, and `ownEvidencePins` pins, the latest checkpoint of every **stream**,
also of an origin's earlier journals in the same epoch. The daemon's serve path
takes a fresh journal ID per lifetime and preserves the earlier streams
(`internal/daemoncli/replserve.go`, `serveRoles`, `openJournalRoot`). So each
restart of a peer can leave one more pinned stream.

When those checkpoints lie in the oldest instance of a full stream, all of them
must be written again before the first trim. With 4 earlier journals and the
current one that is 5, and there is room for 4. No trim, so no new room.

One peer has k earlier journals; one round; then streams fill; 40 rounds
without new work; 5 and 16 instances give the same:

| k | `d5b273ab`, 1 or 3 full | `d169a9f2`, 1 full | `d169a9f2`, 3 full |
| --- | --- | --- | --- |
| 0 to 3 | freed | freed | freed |
| 4, 5, 6, 8 | freed | **node 2 stuck, 0 trims** | **all stuck, 0 trims** |

- It is a regression: the same probe never sticks on `d5b273ab`.
- **One** full node is enough. B1 needed two. No restart of the full node and
  no absent node is needed.
- A restart of all nodes does not free node 2.
- Nothing names it: `Full` is true, but `Short`, `Spent` and `NoCheckpoints`
  are all false. The document says such a state ends by a trim.
- The way out is a higher bound: 7 instances instead of 5, and a restart.
- Not every run hits it. With a round every 8 frames, up to 10 journals were
  fine, also with the third node away. It needs a burst between two rounds, as
  B1 did. The layout is natural: a node that begins a new own stream writes all
  its first checkpoints into its first instance.

The document has the line "An origin that begins a new journal shares the 4
between its streams", but not what follows from it. The argument "Why no set of
full streams blocks itself" silently assumes one stream per origin.

**A fix that worked in a trial:** 4 places per covered stream, as in round 3,
plus 4 for each peer that has no checkpoint here yet. It freed every case above
and every B1 case, and the author's `TestFullStream*`, `TestSmallLimits*` and
`TestRestartsOfFullNodes` pass. The room then grows with the number of retained
journals. So say how an old journal ever stops to count, or that
`NoCheckpoints` is the end of that road. Please add a test with several journals
of one origin.

## Not blocking

- **N7. No authority: right at a first start, but it can block a join.** The
  first formation writes nothing to the own stream, and the daemon retries the
  install, so there the state ends by itself. A placement or transition
  participant is different: it appends its promise, readiness and manifest to
  its own stream **before** the install
  (`internal/recovery/placement/participant.go`, `apply`). These kinds are new
  work for `classify`. On a node with retention on and no authority they get
  `ErrNoRoom`, so the install that would end the state never comes. By reading;
  I ran only the first frame of an empty stream, which is refused. No production
  `Local` exists yet, so nothing can hit it today. State it as a limit, or let
  these kinds through.
- **N8. A real node is never refused for its peers.** `startRetention` calls
  `ReserveRelease(ctx, nil)`, so `ErrLimit` covers zero peers only. With 3
  frames per instance and two peers, 3 and 4 instances start and then take no
  new work (`NoCheckpoints`, `Full`). That fails closed and is visible. But the
  comment in `retention.go` and the document read as if the start were refused.
- **N1, stated limit.** The text is fair: how it shows, the way out, prevention.
  My threshold is 10 restarts fine, 12 stuck. The document says 9 and 10; the
  two models differ by one earlier trim.
- N3 and N5 of round 2 stay open and documented.

## The attack points

| Point | Result |
| --- | --- |
| Join: 1 to 3 nodes at once, old streams full, new ones full or empty | all freed. In the 1-join case the peer set was already 2 |
| Leave: 5 nodes down to 2, all full at each step | all freed; the leaver counts as `Unlisted` and keeps its room |
| A removed peer whose room was used | the count stays with the origin, never negative; full room after the next trim |
| A node that returns, S changing at random while streams fill | 0 of 24 walks stuck, 5 nodes. No trims while a node was out, so no resync |
| A node that returns with a new journal | **B2** |
| Change while a stream is full | the new set holds at once and new work waits; owed frames and checkpoints go on |
| Order of two installs, locks | `peersMu` makes the last read win; no lock cycle found by reading; race run clean |
| Failed install, failed read source | both lead to unknown peers; both mutants are killed |
| Extended model, peers changing at random, unknown included | 500 seeds, no failure |

**The carried count.** Measured again with the exact count, not one read back
from the stream: stuck after 4 restarts each instead of 12, with 5 and with 16
instances. With all three full it is also 4. The author is right.

**The changed older tests.** None lost its main point:

| Test | Still fails without what it guards? |
| --- | --- |
| `TestRetentionTrimsFullStream`, 4 to 7 instances | yes: stops at 13, not 11, with one release frame held |
| `TestRetentionRemnantCountsAgainstInstanceBound`, 4 to 7, no second trim | yes: frame 13 is taken when the remnant's seal does not count |
| `TestRetentionChoiceResolvesGrantInsideReserve`, 20 to 26 frames | yes: the choice is refused when it counts as new work |
| `TestReserveReleaseCountsBytes` | yes: fails when release bytes do not count |

The remnant test no longer shows a second trim after the repaired remnant. That
is a small loss; a trim there would be cheap to keep.

## B1 repeated: streams full before they hold a checkpoint of each other

3 nodes, 16 frames per instance, 30 rounds without new work.

| instances | full first | round 3 | now | trims now |
| --- | --- | --- | --- | --- |
| 5, 8, 16 | 1 node | freed | freed | 1 0 0 |
| 5, 8, 16 | 2 nodes | **stuck, 0 trims** | freed | 1 1 0 |
| 5, 8, 16 | 3 nodes | **stuck, 0 trims** | freed | 1 1 1 |
| 5 | two nodes cut off from each other | **stuck** | freed | 1 1 0 |
| 5 | zero checkpoints first, then full | freed | freed | 1 1 1 |

## N1 repeated: restarts of two full nodes while the third is away

| restarts each | 5 instances | 16 instances |
| --- | --- | --- |
| 0 to 8, 10 | freed | freed |
| 12 | nodes 2 and 3 stuck for good, `Spent` and `Full` on node 2 | the same |
| then two more instances | freed | freed |

All three full before any round: 1 to 8 restarts are fine, 12 and 16 are not.
Random walks with restarts, holder changes and both: 0 of 144 drains stuck.

## N2 repeated: smallest limits

| frames x instances | round 3 | now, source alone |
| --- | --- | --- |
| 7x3, 8x3, 24x2 | stuck | refused, `ErrLimit` (but see N8) |
| 9x3, 12x3, 25x2, 8x4, 24x3 | trimmed on | trimmed on, 8 trims, 1 or 3 busy nodes |

## Mutants

20 for the new code, all killed: unknown peers, too small limits, first
checkpoint of a peer, sealing frame, install hook, hook after a failed install,
hook after a failed read source, replicas only, unlisted origins (2), new
unnamed origin, used room (2), release frame, owed room, renewal, forgetting,
unknown set ignored, sets only growing, self as peer. 5 more for the changed
older tests: 4 killed. The fifth, a choice not taken from its slot's room, was
run on the grant test only and survives there: the choice also fits as a
finishing frame.

## Default path

Without the reserve `ExpectPeers` returns at once, and an install walks an empty
list. No daemon configuration turns retention on.

## Checks

All on `d169a9f2`, all pass: build for Linux and FreeBSD, vet, gofmt,
golangci-lint, the four docs checks. Race runs of segment, retention,
normalnode, origin, sequencer, receiver and delivery. Plain tests of
`internal/replication/...`, `internal/recovery/...` and `internal/daemoncli/...`.

## Not checked

The merged main content, a returning node that needs a resync, joins with
limits near the minimum, real disks, the lab.

**BLOCKED** (B2).
