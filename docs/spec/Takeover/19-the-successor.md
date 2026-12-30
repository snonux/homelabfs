# Ownership, fencing and takeover, part 19: what a successor begins with

> **What:** what the authority after a takeover begins with (task `ad5`), split from [part 18](18-building-the-controller.md) on 2026-12-30: the survey, the rule for a sequencer whose disk is lost, T7, which is the view that is built from the survey, and the setting that an authority carries. The steps `S1` to `S5` that find it. A library; no daemon calls it.
> **When:** before building or reviewing T7, T8b, T11 or T12.
> **Sections:** The survey, with one digest at `S5`; Without the disk of A; T7, the view of a successor; The setting in the authority. This summary is not normative; the text below decides.

## The survey

`S1` to `S5` of the controller, **built** 2026-12-30 (T8b: `internal/recovery/takeover/survey*.go`, `report_ask.go`) behind the option `CloseConfig.Survey`, which no daemon sets: without it an attempt ends behind `C4` as before. *Decided under the owner's delegation; the owner may override.*

- **`S1`, each node of the pair:** its report, over the [messages](13-building-the-messages.md#the-messages-of-s1-and-s2). **`S2`, each:** it keeps the report of the other one, and has every frame that the other has: the journals of that node up to its report, and each copy of anybody else's. So both have the longest copy of A's journal. The evidence is the frames themselves. Before a frame is brought it looks for two things: a copy or a checkpoint that has **more** of a journal than its own node reports is a conflict, since that node confirmed the frame once and its disk was set back; and what both nodes have together, of each journal the longer copy, has to fit a report, or no later attempt could report.
- **`S3`:** every launch that a report tells of is closed by `C4`. A fence stands for no report.
- **`S4`:** each old launch without a report needs an equivalent, which an interface proves. For a lost A the rule is [below](#without-the-disk-of-a) (`takeover.WithoutSequencer`). It has to be handed in; without it the attempt waits. The evidence is each launch that was given up, with the class of the word about its own clients.
- **`S5`:** `S4` once more, both reports are where `S2` put them, and **both nodes make the same survey**: each makes it from its own disk and answers with [one digest](#one-digest-at-s5). Behind it the attempt ends: `WAITING(selection-not-built)`.
- **An origin that came back** goes on in the journal of the launch before it ([Again](../../design/Lab-mount.md)). So one journal can have the work of several launches, each behind its report about the one right before it. The survey, the cut, both reports and T7 take that, also without A. A journal in which another launch goes on without that report, or an earlier one comes back, has two writers: no report is made of it and none with it, and the error names the journal and both launches. A person has to look.
- **Repeat and crash:** every step can be done again and writes nothing twice. A failed write of the controller goes on with the same attempt. A controller or a node that is started again ends it, and the next attempt seals both disks anew.

| End or wait | Why |
| --- | --- |
| `NEEDS_OPERATOR(other-launch:<node>)` | the node was started again: a new attempt |
| `NEEDS_OPERATOR(report-unknown:<node>)` | its disk has a mark, so it can have lost a write |
| `NEEDS_OPERATOR(report-too-large:<launch>)`, `(report-invalid:<node>)`, `(refused-by:<node>)` | what the node said; the first also if both nodes together have too much, and then nothing was brought |
| `NEEDS_OPERATOR(surveys-differ)` | the two disks do not make the same survey. Give the command again: the next attempt brings a frame of A that came late to one node. If it ends so again, a journal has two histories in the middle: keep both disks, a person has to look |
| `QUARANTINED(conflict:<journal>)` | the two nodes have different last frames of one journal, or one has more of it than its own node: that disk was set back, and a write that a client was told of can be missing there. Keep both disks. A difference found while frames move is `refused-by` |
| `QUARANTINED(own-writes:<launch>)` | A is said to have had no clients, and B, which lives, says that it accepted a write of one: the word is wrong |
| `WAITING(report:<launch>)` | no report and no equivalent, or the node cannot say it now |
| `WAITING(own-writes:<launch>)` | A is lost, and its own clients can have been told of a write that only its disk has |
| `WAITING(frames:<node>)`, `(exclusion:<launch>)`, `(discovery)`, no answer | goes on by itself once that is there |

**What each node has then:** `survey.Pair` makes the disks of both nodes out of the disk of either. It leaves out an empty copy of A's journals, which a node can have before any frame. It seals both reports again, so for the journals of B and C a copy that is not what the other node reported is an error and never a shorter history. T7 begins with it. **For A's journals that shows nothing:** no report has their ends, and none has a frame in the middle of any journal. For these there is the digest.

### One digest at `S5`

- **What it names** (`survey.Digest`): the authority; the launch, the lifetimes and the RAM of each node; the frames of both reports; what each node says beside its report: its checkpoint (the slot, and how far it covers which journal), and where its copies of the other one's journals end; what `S4` proved, which is the launches that are given up and the word about A's own clients; and of each journal in the survey every frame in its order. One that is kept by its name alone counts as if it were whole.
- **Ask 6** of the [messages](13-building-the-messages.md#the-messages-of-s1-and-s2) brings a node what the other one says beside its report, asked again behind `S2`, and what `S4` proved (`record.ReportSaid`). The node holds the second against the reports. Then it makes the survey, writes that word beside its seals (`<attempt>/<launch>.said`), and then answers with the digest. So a later launch comes to the same one. Another word for the same attempt is refused. Each ask has a new name (`Look`), so no node answers with what it had made for an earlier one.
- **The controller goes on only if both digests are there and equal.** It keeps the digest once, for both, in the evidence of `S5` (class `ACKNOWLEDGE`, with the first launch of the pair).
- **`Node.SurveyedPair` gives nothing without that digest,** and compares first (`ErrOtherSurvey`). `T11` hands it to both nodes. So a frame that comes in behind `S5` stops the node that got it, and the two never choose from two surveys.
- **Nobody decides by a word of his own:** `SurveyedPair` gives the basis of `S4` with the disks, and `survey.Both.Attempt` is what T7 and `T11` decide by. So one node cannot have a view while the other waits.
- **What it does not show:** that the survey is right. A frame that both nodes lack is in neither digest.

**Open, before `T11`:** `SurveyedPair` asks no door who wants it. `T11` puts it behind one; a test lists who calls it, which is nobody.

## Without the disk of A

To lose A for good is the main case of a takeover. **Built** 2026-12-30 as a library (`survey.LostSequencer`, `selection.FrontierLostSequencer`); no daemon calls it. *Decided under the owner's delegation; the owner may override.*

**The rule.** A's disk is not needed if all of this holds. The survey is then selected as always, and the highest grant on the disks that are there is the last one.

1. Every launch of A's node that has no report is excluded for good (`C3`, `S3`), and no disk of that node is in the survey.
2. Every other admitted node has a whole report without a mark, under this promise.
3. For A's own clients one of these: **B's launch in the authority still lives and says that it never accepted a step of a write of A's own**, or **it is proven that A never had clients of its own** under this authority (`Attempt.NoOwnWrites`, off by default): no client at A, and no transaction, whose phase slots have A as origin also if the client is elsewhere. A B that lives and says that it accepted one is stronger than that word: a contradiction.
4. **Neither node has more of the other's journal than that one reports.** Else that disk was set back, and a write that a client was told of can be missing there. In the pair of the node that lost it nothing else shows that. `S2` looks for it, and with the ends of the copies beside the reports each pair says it by itself. `S4` cannot know it. So **its yes counts only behind `S5`**, where *both* nodes have to give the digest: an error of one is never "no digest yet, go on with the other". T7 and `T11` compare the digest again before they use their pair.

**Why no acknowledged write is lost, for the clients of B and C.** Take a grant to origin O, which is not A.

- O tells its client only after its fragment, its `COMMIT` and its result are synced in O's own journal. The fragment has the exact grant in it. O's disk is in the survey, so the grant and the `COMMIT` are both there, and the write is adopted.
- A selects and publishes a slot only from O's durable choice. So whatever anybody read was on O's disk too.
- A grant that no disk has was therefore never staged by its origin, so never chosen, answered or read. Behind the promises it never will be. There is at most one, the last: each grant names the certificate of the slot before it. To leave it out is the same as `NO_EFFECT`, and a client that repeats its call gets it done once.
- **A grant that is there and has no choice** has no effect, by the whole report of its origin. A's disk could only have said that O once had a choice which O's disk lost. For that two things have to go wrong: A is lost, and O was set back with no trace on O, B or C. The same loss one frame earlier would hide the grant itself, and nobody can notice that either. *Before:* such a grant blocked the cut for good, in 5 of 28 real runs. For an equivalent of any other kind it still does.
- A gap below the last grant is `unknown-frontier`, and a slot that a disk names as selected without a choice is a contradiction, as before.

**The clients of A itself: not provable from the disks of B and C.** A answers one behind its own sync and B's two acceptances (`COMMIT_ACCEPT`, `RESULT_ACCEPT`), and those are in B's RAM only. C has nothing, and the copies of A's journal come later. So after a restart of B the disks look the same with and without an acknowledged write of A's own. While B lives, it knows whether it ever accepted one. If it did not, none was selected and none answered; an own grant of A that a disk has can only be the last slot, and has no effect. If it did, the attempt waits: what B keeps is not in its report.

| Case | End |
| --- | --- |
| A never had clients (today: its client path refuses every call) | a cut, also if B was started again |
| B lives and accepted no own write of A | a cut |
| B was started again, or accepted one, and nothing proves that A had no clients | `own-writes-unknown`: `WAITING(own-writes:<launch>)`. A's disk ends it, or a person by [accept-loss](04-rc14-rc15-rc04-accept-loss.md#accept-loss-command) |
| an own write of A against B's word or that proof, on a disk or in the word of a B that lives | `QUARANTINED`: the word is wrong, so another one can be missing |
| B accepted none, reported so, was started again, and the attempt is a new one | as *started again*: the word ends with its attempt. The report of the first attempt stays true and may count one day; today a node that was started again ends `D1` anyway |
| B or C has no whole report | as before: the attempt waits for it |
| A's disk is there, but with a mark | a mark stops the cut. Whoever leaves that disk out gives A up |

**A `DECLINE` by the next launch of an origin** counts here without A's `LifetimeSeal`, if that is on no disk: without a `COMMIT` on the whole disk of the origin the grant has no effect either way.

**What has to change before A takes its own clients** (`9d5`, not built, and the write path is as it was). One of these is enough:

- the report of a living B has the frames that its roles kept (`KeptPartners.Seal`). That covers the loss of A alone, not one with a restart of B;
- B syncs a short note before it accepts the first own write of A under an authority. No note on a disk without a mark then proves that there was none, also after a restart. It costs one sync for each authority, and helps only as long as A has no clients;
- B, or C, has fragment and choice **synced** before A answers. Then A is an origin like the others, and rule 3 goes. It costs one sync of another node for each own write;
- the authority itself says that A has no clients, and A holds itself to it.

**Whoever sets `NoOwnWrites`** (`T11`) may do it only as long as no build of A under that authority served a client. From the day that A's client path opens it has to come from the authority or from B's note.

**Shown by** a seeded model with A's disk gone behind each step of a write through each node, with and without a restart of B, against the list of what clients were told (`survey/lost_test.go`): with rule 3 no history loses an answered write, and none waits that the table does not name. A wrong word in rule 3 loses a write. The same over real frames and over real daemons without clients at A.

## T7, the view of a successor

A library that no daemon calls (`internal/recovery/nextview`, `logicalview.Fold` and `Succeed`), built 2026-12-29. *Decided under the owner's delegation, the safest default each time; the owner may override.*

- **In:** the old authority, the survey of the sealed disks, the exact grants (also those inside fragments), and either the empty volume or a verified checkpoint with ranges. It selects the cut itself, so nobody can hand in one whose blocks they did not look at. With any block there is no view, nor from a survey that names another authority: over the same disks that one looks like an empty history.
- **Each grant** has to be of this authority and slot, on the same baseline, and behind the certificate that the slot before it has. Only the last slot can be without one. A checkpoint has to know the ID and the objects of each grant up to it that a disk still has. If another launch of the origin's node vouches for one of its claims, a seal of A on these disks has to name that launch: the view itself takes any, and leaves the proof to its verifier.
- **A checkpoint saves no journal:** each has to be there from its first frame. Without A's disk there is a view only by the rule [above](#without-the-disk-of-a).
- **A `DECLINE` by the next launch of an origin that came back** counts if A's `LifetimeSeal` leaves that grant to it and its report is before it ([R02](02-r17-streams-reconciliation.md)). Else it is a contradiction.
- **Out:** the files, all IDs (every one retired) and objects, the receipt floor at the last slot, and the answer of each earlier call. The floor goes up with each repeated slot. One version is in memory, whatever the number of slots.
- **The digest** has two parts. One names the old authority, the last slot with its grant (which binds all before it) and outcome, the setting and the files: the same from slot 1 and from a checkpoint. The other names the ledger. If only that differs (A's checkpoint also has the IDs of writes that A dropped before it granted them), both nodes take the union, which is always safe; an object with two makers is refused.
- **The next view** begins at slot 1 of its authority, in a later epoch. The sequence of the files goes on. Its verifier is asked about the whole of it; that of the daemon refuses this until T12.
- **It needs a permanent ledger,** so `all_origin_retirement` at B and C. A node without it says so in its plan and in its facts for `D1` and `D5`: `MISSING(all_origin_retirement)`, before anything is closed.
- **Not in it:** a third authority from the view of the second (T14); a client that asks for an earlier answer, and whether it is the same request, which only the grant's bytes show (T12); bringing a base to both nodes (T11).

### The setting in the authority

`all_origin_nameless_end` stands in `NormalAuthority.ManifestSHA256`, which was zero: one fixed digest for off, one for on (`record.SettingsManifest`). No byte of an authority that exists changes, and every slot binds it. Any other value, also zero or the digest of an emergency exit, is *not known*, never "off".

- **Who writes it:** `authority-first`, from the key that all three nodes have; [identity files](../Static-cluster.md#the-first-authority-of-an-ordered-formation) carry it. Whoever makes an authority in another way has to put it in, or its takeover needs a checkpoint.
- **Who checks it:** `authority-install`, `-register` and `-replace` against the key of the node; A before it makes its view, so what the authority says is what A does; a stored or replaced successor, which has to keep it. An older build at A does not look.
- **With a checkpoint** both have to say the same. Either is enough alone, but a checkpoint that is there and cannot be read blocks.
