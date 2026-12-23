# Review of ib5 slice 2, round 5

Head: `39e65f34` (own commit; the merge `3b23772a` was not reviewed).
Report only, no code changed. Host: `vm`, no lab host used.

**Verdict: PASS, while the feature is off by default.** B1 and B2 are fixed. One
node that fails or loops alone never blocks a full stream. What is left stops
new work and trims; nothing is lost and nothing wrong is accepted. But the
document is wrong in three places (N9 to N11). Correct it with the merge. Fix N9
and N10, and add the warning of N12, before anyone turns retention on.

All sizes below are frames per instance x instances, with three nodes.

## Not blocking

### N9. Too many earlier journals: often not named

The document says that `NoCheckpoints` and `TooManyJournals` are then set. I let
one peer restart again and again, each time with a new journal. All nodes were
there, with four rounds after each restart and no burst. Then new work at
another node stops for good:

| limits | room for, by the code | stops after | named |
| --- | --- | --- | --- |
| 33x2 (the minimum) | 0 | 4 to 15 | **no** |
| 17x3 (the minimum) | 0 | 2 to 8 | **not always** |
| 16x5 | 7 | 8 | yes |
| 48x5 | 39 | 40, 41, 45 | **not always** (45: no) |
| 64x4 | 39 | 40, 41 | yes |
| 128x3 | 55 | 59, 76 | **no** |
| 8x16 | not measured | 12 | **no** |
| 16x16 | 51 | 28, 36 | **no** |
| 16x32 | not measured | 31 | **no** |
| 32x16 | not measured | 61 | **no** |
| 128x8 | not measured | not within 129 | |

There are two causes.

1. *At the capacity* (33x2, 17x3, 48x5, 128x3). A new stream that finds no room of its
   own takes the spare room. `checkpointRooms` does not count such a stream, so
   `NoCheckpoints` and `Earlier` stay as they were and new work goes on. After
   four of them the spare room is used up. Then their pins can never move and no
   trim comes. After a restart with the same journal the flags are right.
   **Trial fix that worked:** count streams that only have spare room in
   `closed`, `NoCheckpoints` and `Earlier`. New work then stops at the capacity,
   and it is named, in all six cases of 33x2, 17x3 and 128x3.
2. *Below the capacity* (8x16, 16x16, 16x32, 32x16). The two standing nodes stay
   full, though no pin lies in their oldest instances. It begins when the
   covered streams reach about twice the frames of an instance. Most likely each
   uses up its 4 checkpoints for the other's release, because the released
   prefix moves on in many small steps. The document's assumption 3 (an instance
   holds 4 checkpoints per stream) is broken there. But the text says only that
   breaking the 4th or the 5th makes the argument false, and no flag shows it.

In both, `Full` with `UsedUp` above 0 is all one sees. That is the sign the
document gives for another state, the unseen journals.

**How many restarts, then?** With the minimum limits **one** restart of a peer
is already more than there is room for. The default is 4096 x 1024. The code
allows more than 300,000 there. If cause 2 scales as measured, the real number is
about 8,000 restarts of one peer in one epoch. That is an estimate, not a
measurement. A crash loop with a restart every 10 seconds needs about a day.

### N10. A node with too many copies cannot begin a new journal

The comment at `closed` says the first frame of a stream is always taken. It is
not: `closed` lets it pass, but the room check still refuses it. With 16x5 and
14 earlier journals, `Flush` returns `ErrNoRoom` and the stream stays empty. The
daemon begins a new journal at every start, so this is the normal restart. The
node then writes no checkpoint, so the others are never trimmed. A busy third
node was full after 40 rounds with 0 trims, and none of its own flags said why.
The document says that checkpoints and releases go on. With 12 instances and a
restart all were free again.

### N11. Loops of all three nodes: one restart is not enough

See the next section. The document's way out, a restart of one node, holds for
two looping nodes. With three, two of them must restart.

### N12. No warning before new work stops

`Reserve.Earlier` grows, but nothing says how many more there is room for. No
metric or alert reads `Reserve`; only `RetentionObservation` has it. A field with
the streams that still fit, and an alert on it, would do.

## The stated limit: unseen journals of full nodes

| Who loops, unseen by the others | Then all fill before the next round | Without that burst |
| --- | --- | --- |
| one node, 1 to 8 restarts | freed | freed |
| two nodes, 3 or fewer | freed | freed |
| two nodes, 4 (5 if nobody was full before) or more | **both stay full** | freed |
| three nodes, the same numbers | **all stay full** | freed |

- **One ordinary fault or a crash loop of one peer: no.** It needs at least two
  looping nodes, 4 restarts each that the other has not seen, and then full
  streams before the first round.
- **One common cause can do it,** such as a power fault or a bad update, that
  makes several nodes loop. One frame per lifetime is enough; the earlier
  journals need not be full. The burst makes it unlikely.
- **It is named:** `Full` and `UsedUp` above 0 on each stuck node. But see N9.
- The way out for two nodes works with the same journal and with a new one.

## Which limits are acceptable while it is off

| Limit | Acceptable while off | Before it is turned on |
| --- | --- | --- |
| Unseen journals of full nodes | yes, stated | correct the way out (N11) |
| Restarts of full nodes while one is away (`Spent`) | yes, stated and named | nothing |
| Streams count until a new epoch | yes, stated; the numbers are too good | N9, N10, N12 |
| Frames before an install are not counted | yes, stated | count them with the wiring |
| Limits too small for the peers: starts, takes no work | yes, stated and named | nothing |

## The other attack points

- **Copies found at open:** they have room at once, before or after the reserve
  is turned on, and keep it over a trim. Not naming them breaks
  `TestFullStreamsWithEarlierJournals`. A copy that fails to load counts too, by
  reading; that only holds back more.
- **N7, frames before an install:** they never took owed room. In 400 random
  streams, 299 of them with open slots, 12,917 such frames of up to 35 KB were
  taken and 11,083 refused. After each one everything owed, the checkpoint room
  and one release still fitted. Behind a stream full of new work 15 small ones
  fit (7 with 8-frame instances), then `ErrNoRoom`. So a full stream can still
  refuse a promise, until a trim.
- **Raised limits in the older tests:** none lost its point. Each still fails
  without what it guards: one release frame held (12 becomes 14), the remnant's
  seal not counted, the choice taken as new work, release bytes not counted. The
  remnant test has its second trim again.
- **Joins, leaves, random changes of S,** 5 nodes: none stuck, 0 of 24 walks.
- **Random walks with new journals,** four small limits, 960 drains: 1 stuck
  without a name (8x9, with 9 earlier journals), 3 walks ended by
  `NoCheckpoints`.

## B1 repeated: full before they hold a checkpoint of each other

| instances of 16 frames | full first | now | trims |
| --- | --- | --- | --- |
| 5, 8, 16 | 1 node | freed | 1 0 0 |
| 5, 8, 16 | 2 nodes | freed | 1 1 0 |
| 5, 8, 16 | 3 nodes | freed | 1 1 1 |
| 5 | two nodes cut off from each other | freed | 1 1 0 |
| 5 | zero checkpoints first, then full | freed | 1 1 1 |

## B2 repeated: one peer with earlier journals, then full

| earlier journals | round 4 | now, 16x5 | now, 16x16 |
| --- | --- | --- | --- |
| 0 to 3 | freed | freed | freed |
| 4, 5, 6 | **stuck** | freed | freed |
| 8 | **stuck** | no new work, `TooManyJournals` | freed |

The same with 1 and with 3 full nodes.

## Restarts repeated: two full nodes while the third is away

| restarts each | 5 and 16 instances |
| --- | --- |
| 0 to 8, 10, 12, 14 | freed |
| 16 | nodes 2 and 3 stuck for good, `Spent` and `Full` |
| then two more instances | freed |

The document says 26 and 28. My nodes were trimmed once before, which it names
as a reason for a shift; still, 26 is the good case and not a safe number. All
three full, up to 16 restarts: freed. Random restarts and holder changes: 0 of
144 drains stuck.

## Mutants

18 run, 17 killed: room for copies, spare room, room for a first stream, the call
at open, copies kept over a trim, own room after a trim, spare room renewed and
counted, the first frame, `UsedUp`, `TooManyJournals`, two rooms per peer at the
start, the kinds before an install, and the four of the older tests. One
survives: a stream that keeps its spare mark after a checkpoint written as new
work. That needs room again without a trim, and it does no harm.

## Checks

All on `39e65f34`, all pass: build for Linux and FreeBSD, vet, gofmt,
golangci-lint, the four docs checks. Race runs of segment, normalnode, receiver,
origin and delivery. Plain tests of retention with my random model,
`internal/replication/...`, `internal/recovery/...`, `internal/daemoncli/...` and
`internal/metrics/...`.

Default path: no daemon code turns retention on or opens a `Receiver`. Without
the reserve `ExpectCopies` only remembers names.

## Not checked

The merged main content, thousands of streams at the default limits, a returning
node that needs a resync, real disks, the lab.

**PASS**
