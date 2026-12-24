# Review of hb5-torn-earlier: a way out for a torn earlier journal

Reviewed: 7439188e against 54901b8b, with the merge of `origin/main` in it.
Tests: branch `hb5-review-torn-tests`, `TestReviewHb5*`, on top of 7439188e. No lab, no real host.
"Tried" = a test of mine shows it. "Read" = from the code only.

## Verdict: BLOCKED

The move itself is sound: I found no way to lose or change a byte. The decision before it is not
closed. In two cases that I tried end to end (F1, F2) the command sets frame n aside while another
node has it whole. F1 contradicts the spec's own limit. Both cures are small. F3 to F5 are gaps of
the same kind and belong in the same change; F6 to F9 can follow.

All of these need the cut frame to be more than a cut write: a disk that lost synced bytes, which
the spec names as the reason to ask the others. After a plain kill, nobody else has the frame.

## Findings

| | Severity | Finding | Known by |
|---|---|---|---|
| F1 | high | A node that was replaced in the cluster file is not asked | tried, 6 of 6 |
| F2 | high | A stale witness is accepted; nothing binds it to a time or a state (claim e) | tried, 11 of 11 |
| F3 | medium | The promise store is outside the scan and has references to frames | tried |
| F4 | medium | `CURRENT` names a manifest that is gone, and the answer is clear | tried |
| F5 | medium | A witness that has less than that node confirmed is accepted | tried, 6 of 6 |
| F6 | low | An anchor past the cut frame is no finding (claim a) | tried |
| F7 | low | Cut records pass without a word (claims b, c, d) | tried |
| F8 | low | A journal can be repaired only once | tried |
| F9 | low | Text of the plan and of the spec | read |

**F1. The replaced node.** `readPeers` takes the cluster file and the installed authority. The
documented steps for a node that is gone (`Core-client-io.md`) put a new node into the cluster file
and move the authority away. `LoadAuthorityFile` gives no error for a file that is not there. So
only the new, empty node is asked. In the test the old node has frame 6 whole, and the repair says
`done`. The spec says the opposite: "A node that is gone for good cannot answer, so the torn journals
of the others stay refused". The origin's own disk still has a journal of the old node.
*Cure:* add to the peers every origin whose stream lies on the own disk, in any tree or manifest.
Say in the output when no authority is installed.

**F2. The stale witness.** A `Witness` has the node, the question and the counts. The question is
stream and sequence only. In the test both witnesses are made, the origin's frame 6 is whole again,
replication runs, both others get frame 6 by normal delivery, and the frame is cut again. The old
files are accepted and frame 6 is set aside. The route in the test is artificial in one point: the
frame has to be whole again on the origin. A witness that was made before the frame was cut does the same, and
`journal-witness` answers for a frame that nobody has cut. The plan shows no date.
*Cure:* put the length and hash of the cut end and the origin's latest incarnation into the
question; then a file from before the last run of the origin, or about another end, is refused. Put the peer's latest
incarnation and the time into the witness and print them. A peer that alone ran after its witness
stays unseen; it can get the frame only from a node that has it, and that node's witness finds it if
it is on the disk. The spec should name this rest.

**F3. The promise store.** `promise-v1/` lies in `control_dir` beside the journal root. A
`TransitionPromise` has `Exclusions`, and `recovery/placement` and `emergency/exit` fill it with
certificates of selected slots, which are frames of the sequencer's journal. I stored such a promise
with the real store on another node: its witness is clear. If the sequencer's journal is the torn
one, this can be the durable proof that the frame was used. *Cure:* scan `promise-v1` as well.
A list of what `control_dir` may hold, with a refusal of any other name, closes this for good, as
`trees` does for the journal root.

**F4. The current manifest.** The scan reads the manifests that are there. It does not ask whether
the one that `CURRENT` names is among them, or whether `CURRENT` is missing beside other files (the
second read only). `closurestore.ReadCurrent` reports the first as damage, and branch 9d5-6c5b-6
refuses in both cases. *Cure:* call `ReadCurrent` for each store directory; an error is `ErrUnread`.

**F5. The emptied disk.** The origin has a copy of the peer's journal, in which the peer confirmed
frame 5. The peer's disk is emptied, and its witness says "up to frame 0". The plan is made. The spec
names this as a limit and leaves it to the reader, but here the origin's disk contradicts the witness.
*Cure:* refuse if a witness's `Held` is lower than what the own disk shows that node to have
confirmed, unless its copy was trimmed (then its anchor says so).

**F6. The anchor.** `beside` looks only at the frame that the anchor refers to, which is in another
journal. An anchor with `First` > n says that this node had frame n. In practice the release or
policy frame is normally found too, or the scan refuses because that journal was trimmed without an
archive (read). *Cure:* one line: `anchor.First > n` in the question's stream is a finding.

**F7. Cut records.** See the claims below. I found no acknowledged write behind one: an acceptance is
synced on the sequencer's stream before it is sent, a coverage rests on a synced copy, and a manifest
in the spool was never published (read). Refusing all of them would lock two torn nodes against each other.
*Cure:* list each cut last frame with journal, sequence and record kind in the witness and the plan.
In `opaque`, treat a cut spool file with a `SourceCut` as unknown: the number behind the stream is
its `Anchor`, not `Through`.

**F8. The second repair.** The note of the first repair has the journal's name as text, so the own
scan counts it as a finding, also for a later frame. That journal then stops every trim again. It is
a refusal too many, so safe. *Cure:* skip notes in the own `torn-evidence` whose sequence is below n.

**F9. Text.** The plan prints "record kind 2", which tells an operator nothing; name the kind and
whether a client write can depend on it. The spec should say that a witness is refused on every node
whose copies were trimmed and that has no archives; once trims run, that can be most nodes.

## The claims of the earlier reviewer

| | Result | Weight |
|---|---|---|
| a. anchor | confirmed, release and resync anchors | low (F6) |
| b. cut coverage | confirmed: 286 of 318 lengths that still show the record kind | low (F7) |
| c. cut manifest | confirmed only for a file in the spool: 105 lengths show `Through` = n and are clear. Under its final name a manifest cut in half is refused | low (F7) |
| d. cut acceptance | confirmed: 536 of 941 lengths; it was sent to nobody | low (F7) |
| e. stale witness | confirmed with real delivery between three daemons | high (F2) |

## The questions

1. **Scan.** Missed: F1, F3, F4, F6, F7. The `positions` table has the right fields for the types it
   lists (read). `opaque` errs to the safe side except for a `SourceCut` and, read only, a cut
   `SourceCoverage` whose holder is the origin. "A cut last frame is no error" is right, but it must
   be told (F7).
2. **A second way?** Rejected as a contradiction, with one exception (read). The command refuses
   whatever `ReleaseOriginTornTail` would refuse for a durable assertion that the scan sees, and more:
   a sealed `TornTail` counts as a name. Both use the same evidence path, so either accepts what the other
   moved. The exception is F4: there the cut rule for copies refuses and the command does not. The
   changed sentence in `Core-client-release.md` is right once F4 is cured.
3. **Stop all nodes.** Only an instruction, see F2. A witness of another journal, volume, cluster,
   generation or sequence is refused, since the whole stream is compared (read). A witness of an older install or an older
   question about the same frame is accepted.
4. **Acknowledged from memory.** The warning is there and correct, but the last of six points and
   without the meaning of the kind (F9). On the path through the sequencer the origin syncs its choice, and the
   sequencer syncs its acceptance, before the answer goes out. So an acknowledged frame can be the cut
   one only if a disk lost synced bytes, and then the sequencer's disk names it (read). The operation number and serial
   are not used again: a restart is a new launch, and a slot includes the launch (read). The *frame*
   number is used again, by a trim's release frame. That is intended, and harmful only after a wrong repair.
5. **The move.** Sound. Tried: a failed call at every step without a crash, as on a full disk, with
   none, half or all of a write done; the second run always ends right. Other evidence under the same name is not
   replaced. A shorter end, a second hard link and a symlink in place of the evidence tree each
   refuse. The power loss at each step is the author's sweep, which I read and did not repeat.
6. **After the repair.** Tried: the node starts, the journal takes a new frame 6, both others take
   it, also after one more restart. After a *wrong* repair both others refuse the new frame 6 and log
   "frame 6 not taken after 6". So it is not silent and nothing is overwritten, but the origin itself
   logs nothing. Trims, releases and resync: read only, no daemon has a lease holder yet.
7. **Nodes that never run it.** No change of behaviour found (read): `openCutSeal` was split into a
   look and a move with the same checks in the same order; one error text now has the seal's file name.
   The package tests of `journal/segment` pass.

## Tests

Red until cured: `StaleWitness`, `ReplacedNodeIsAsked`, `PromiseNamesTheFrame`,
`WitnessOfAnEmptiedDisk`, `CurrentManifestGone`, `AnchorPastTheCutFrame`,
`CutRecordSaysThatItWasCut`, `CutManifest`, `SecondRepairOfAJournal`. The two on cut records ask for
a finding; if the cure only lists them, change what they ask.
Green: `MoveFailsAtEachStep`, `EvidenceIsNotReplaced`, `ChangedBetweenPlanAndConfirm`,
`NextFrameIsAccepted`, `AfterAWrongRepair`. The last one is skipped once F2 refuses its witnesses.

`quickset.py 7439188e` on the tests branch: builds, vet and lint for the new lines pass, the fixed
tests pass; its result is FAIL because of the red tests above. The full suite was not run.

# Second look: 4272ac32

Reviewed: `4272ac32` against F1 to F9 above. Tests: branch `hb5-review-torn-tests2` on top of it,
`review2_hb5_torn_test.go` in `internal/daemoncli` and `internal/recovery/tornwitness`. No lab, no real host.

## Verdict: PASS with conditions

Both blockers are cured. One condition, before the merge:

- **N1:** a witness is accepted although the origin's own disk shows that the witness's disk lost data. The cure
  is small, and I tried it.

N2 to N6 are no condition: they cost a look or a refusal too many, or need a case that harms nobody. N5 must be
decided before `9d5-6c5b-45` is used with `all_origin_checkpoints`.

## F1 to F9

| | Result | |
|---|---|---|
| F1 replaced node | met | asked if the cluster file, the authority or any journal on any of the disks knows it. Rest: N2 |
| F2 stale witness | met | see "The two differences" |
| F3 promise store | met | read and checked file by file; an unknown name in `control_dir` refuses |
| F4 `CURRENT` | met | same function as the daemon (`ReadCurrent`) |
| F5 emptied disk | **in part** | only if a word of that node on *this* journal is on some disk: N1 |
| F6 anchor | met | |
| F7 cut records | met | listed. Rest: N3 |
| F8 second repair | met | also for two journals torn at once. Rest: N4, the same frame number |
| F9 text | met | kinds are named; the need for archives is in the spec |

## The two differences

**F2, number and hash of all incarnations: right, and better than what I asked for.** The files have no order, so
"the latest" could only come from their times. Each start adds a name and nothing removes one (read), so every start changes the
text. It proves more than it seems: the question is printed only while the origin's replication is stopped, so a witness
that has it was made after the origin's last run. What stays open is a *peer* that ran later; the spec says so.

**F7, listed instead of refused: right.** My first review said that this is the cure, and that the tests should then change. The
changed test still wants every length to refuse or to be listed with the right journal, frame and kind. Nothing is checked less.

## New findings

**N1, medium: a disk that was set back or emptied, and another disk shows it (tried).** `lost()` compares only what a
node *confirmed of the torn journal*. That word reaches other disks some time after the frame itself. But a daemon sends only
frames that are durable, so another disk with more of node P's *own* journal than P has is proof as well.
`TestReview2Hb5WitnessOfADiskThatWasSetBack`, two cases:

- *Set back:* P has its own journal up to 6, the origin has a copy up to 7. P's witness says "up to frame 5",
  "1 starts" and "18 frames", as a healthy one does. The plan is made. No line of it gives the operator a hint.
- *Emptied:* P has nothing, the origin has a journal of P. The plan is made; it shows "0 frames in 0 files".

If P had frame n, it is set aside although a node was told of it. *Reach:* two faults, as for F5: the origin's disk lost synced
bytes, and P's disk was set back to a snapshot or replaced under the same ID.
*Cure, tried on a copy:* the result has the last frame of each journal; `lost()` refuses if any other disk has more of a journal of P than
P's witness (about 12 lines). Both cases then refuse. The author's tests of both commands pass, and so do my older ones. In
a witness only P's own journals are needed, which keeps the file small.

**N2, low: the note knows a node that nobody asks (tried).** The note of an earlier repair has the witnesses of that time. If one of
these nodes was replaced since and left no journal on any disk, the next repair does not ask it. The spec's exception is for a node "of which no disk has anything", and
here a disk has something. It needs a node that never delivered a frame to the others.
`TestReview2Hb5NoteKnowsANode`. *Cure:* `note()` adds the nodes of the plan's witnesses to `nodes`.

**N3, low: a cut frame says less once it was set aside (tried).** In place it goes through `cutFrame` and is listed. In
`torn-evidence` it is read as "a file": it is no longer listed (all of 1314 lengths), and 256 lengths that
refuse in place are clear. These are a coverage whose holder is the origin. The start of a daemon with 6c5b sets the cut ends of *copies* aside by
itself, so the list of F7 will often be empty when it matters. No harm: such a frame was never durable.
`TestReview2Hb5SetAsideSaysTheSame`. *Cure, tried:* read `s*.partial` below `torn-evidence` as `cutFrame` and list it.

**N4, low: the same number cut twice is refused for good (tried).** After a repair the release of a trim takes the number n
again. If that write is cut too, the evidence of the first repair is "the beginning of frame n, set aside", and the
journal stops all trims again. Safe, but without a way out. `TestReview2Hb5SameNumberIsCutAgain`.
*Cure:* on the origin's own disk, evidence that has its own note beside it is settled, whatever its number.

**N5, low now, more with 9d5-6c5b-45: the repair and the copy wait for each other (tried).** A confirmed frame 5 and lost it; the
origin has 1 to 5 whole and half of 6. The repair refuses, since A has less than it confirmed. A could get frame 5 only from
the origin, and a torn journal is not opened, so it sends nothing. With a whole journal A has frame 5 again within the
test's time; with the torn one it does not. `TestReview2Hb5LostCopyOfATornJournal`; the same on a trial merge with 9d5-6c5b-45.
To refuse is right. *Cure:* let a start send the whole frames of a torn earlier journal, without writing to it; or say in the spec that
this pair has no way out.

**N6, low: eight lengths too many (tried).** A cut older frame of the torn journal, set aside from a copy, refuses if it
was cut within its own sequence number (128 to 135 bytes): "a way that this version does not know".
`TestReview2Hb5OlderEvidenceOfACopy`. *Cure:* the name of the evidence has the sequence; use it.

## The questions

1. **The name lists.** Nothing on them is passed unread that holds a frame reference (read): identities, launches, formation members,
   sockets, audit logs, and files that the configuration names. `volume_dir` is not read, and no code that writes there has such references.
   One place is neither read nor named: the four directories of the emergency binding lie outside
   `control_dir`, and their format can hold references. The daemon only reads them today. *Cure:* one line in the plan if
   `all_origin_emergency_control` is set.
2. **The note.** It hides no finding about a frame: what the scan needs is parsed, not skipped, and a note in another place or for
   another journal counts as text. It hides a node (N2). The block of two torn journals is cured:
   `TestReview2Hb5TwoTornJournalsOfOneNode` repairs both in either order with real daemons, and the next start knows both.
3. **`lost()`.** Yes, a node can have confirmed more than its witness holds with no *word* of it on any disk: between the sync of the
   frame and the delivery of its checkpoint. Often another disk shows it all the same: N1. If nothing was
   delivered since, no disk can show it, and only the operator's check is left.
   A checkpoint manifest on A's disk that covers more than A's copy is not used either (read). Normally A's own checkpoints say the same.
4. **A change before the confirmed command.** On the origin everything is read again, and the digest covers it. Tried: a book, half an
   installed authority, an unknown name, another node in the cluster file; all refuse and nothing moves
   (`TestReview2Hb5ConfirmSeesTheControlDirectory`). On a peer nothing is seen; that is the limit that the spec names. A frame n can
   get there only from a node that has it, and the witness of that node finds it.
5. **One rule or two.** For the cut end itself one: `surelyCutOff` and `findCutSeal` serve copies and own streams, a copy with its
   confirmed frames, an own stream with none, and then the scan decides. `CURRENT`: one, `ReadCurrent`. Two remain, both harmless today:
   `cut` in `scan.go` is a second text of `partialNormalFrame` (equal now; export one), and "a node lost something" counts the
   closure checkpoint in 6c5b-6 but not in `lost()` (question 3).

**What will clash in meaning with 9d5-6c5b-45** (it merges without a text conflict; build, the tests of `tornwitness` and `segment`, and those of
both commands pass on the trial merge):

- *The end of a loss.* Before it, the next checkpoint ended the loss of a copy. After it, the copy is LOST until the frame is back, and for a
  torn journal that is never (N5). On A no closure checkpoint is then published, and the volume stops taking writes once its
  view is full (finding F2 of that review; not run here in this combination). So this repair becomes the way back to writing, and it refuses.
- *A cut frame that stays in place.* A copy can now keep a cut, once confirmed frame behind its end. The scan lists it as cut and counts the copy up to the frame
  before. That is right, but "a last frame that is itself cut was never durable" in the spec is then no longer true for copies.
- *Its way to the evidence* leads through the same path, so N3 and N6 apply to it.
- *`Confirmed`* is a type in `segment`, a field of the scan and a function in the receiver, with three meanings. `ErrCutConfirmed` cannot arise for an own stream.

## What I ran

Red until cured: `WitnessOfADiskThatWasSetBack` (N1), `NoteKnowsANode` (N2), `SetAsideSaysTheSame` (N3), `SameNumberIsCutAgain`
(N4), `LostCopyOfATornJournal` (N5), `OlderEvidenceOfACopy` (N6). Green: `TwoTornJournalsOfOneNode`,
`ConfirmSeesTheControlDirectory`. If N5 is only written down, change what its test asks. The trial cures are not pushed.
`quickset.py 4272ac32` on the tests branch: builds, vet, lint and the fixed tests pass; its result is FAIL because of the six red tests alone.
Not run: the full suite, the lab, FreeBSD, a real power cut.
