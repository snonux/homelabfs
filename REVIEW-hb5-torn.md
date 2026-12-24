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
