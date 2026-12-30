# Ownership, fencing and takeover, part 19: what a successor begins with

> **What:** what the authority after a takeover begins with (task `ad5`), split from [part 18](18-building-the-controller.md) on 2026-12-30: T7, the view that is built from the survey, and the setting that an authority carries. The steps `S1` to `S5` that find it. A library; no daemon calls it.
> **When:** before building or reviewing T7, T8b, T11 or T12.
> **Sections:** The survey; T7, the view of a successor; The setting in the authority. This summary is not normative; the text below decides.

## The survey

`S1` to `S5` of the controller, **built** 2026-12-30 (T8b: `internal/recovery/takeover/survey*.go`, `report_ask.go`) behind the option `CloseConfig.Survey`, which no daemon sets: without it an attempt ends behind `C4` as before. *Decided under the owner's delegation; the owner may override.*

- **`S1`, each node of the pair:** its report, over the [messages](13-building-the-messages.md#the-messages-of-s1-and-s2). **`S2`, each:** it keeps the report of the other one, and has every frame that the other has: the journals of that node up to its report, and each copy of anybody else's. So both have the longest copy of A's journal. The evidence is the frames themselves.
- **`S3`:** every launch that a report tells of is closed by `C4`. A fence stands for no report.
- **`S4`:** each old launch without a report needs an equivalent, which an interface proves. **Nothing proves one today,** so without A's report the attempt waits.
- **`S5`:** `S4` once more, and both reports are where `S2` put them. Behind it the attempt ends: `WAITING(selection-not-built)`.
- **Repeat and crash:** every step can be done again and writes nothing twice. A failed write of the controller goes on with the same attempt. A controller or a node that is started again ends it, and the next attempt seals both disks anew.

| End or wait | Why |
| --- | --- |
| `NEEDS_OPERATOR(other-launch:<node>)` | the node was started again: a new attempt |
| `NEEDS_OPERATOR(report-unknown:<node>)` | its disk has a mark, so it can have lost a write |
| `NEEDS_OPERATOR(report-too-large:<launch>)`, `(report-invalid:<node>)`, `(refused-by:<node>)` | what the node said |
| `QUARANTINED(conflict:<journal>)` | the two nodes have different last frames of one journal; a difference found while frames move is `refused-by` |
| `WAITING(report:<launch>)` | no report and no equivalent, or the node cannot say it now |
| `WAITING(frames:<node>)`, `(exclusion:<launch>)`, `(discovery)`, no answer | goes on by itself once that is there |

**What each node has then:** `survey.Pair` makes the disks of both nodes out of the disk of either. It seals both reports again, so a copy that is not what the other node reported is an error and never a shorter history. T7 begins with it.

**Open, before `T11`, and for the owner and a model (T3 or T9 style):**

- **What stands for the report of a lost A.** The candidate, in tests only (`lostA`): A is excluded, B is the partner launch of the authority and kept its RAM, both reports are whole and without a mark, and the highest grant on the two disks is the last one. This contradicts "without A's disk there is never a view" below. For it: A takes no calls of its own clients yet, and each grant that a client was told of is in the fragment of B or C. Once A takes calls (O = A) that is no longer so.
- **A grant without a choice.** The selection takes a choice for absent only beside the disks of all three nodes. Without A's disk one call that was open at `C2` therefore blocks the cut for good (`unknown-choice`), which happened in about one of six runs over real daemons. The whole report of its origin could prove the absence; that rule is not made.
- **What a checkpoint says** at the other node reaches the controller (ask 3) but is not kept at this one. `survey.Pair` wants it handed in.

## T7, the view of a successor

A library that no daemon calls (`internal/recovery/nextview`, `logicalview.Fold` and `Succeed`), built 2026-12-29. *Decided under the owner's delegation, the safest default each time; the owner may override.*

- **In:** the old authority, the survey of the sealed disks, the exact grants (also those inside fragments), and either the empty volume or a verified checkpoint with ranges. It selects the cut itself, so nobody can hand in one whose blocks they did not look at. With any block there is no view, nor from a survey that names another authority: over the same disks that one looks like an empty history.
- **Each grant** has to be of this authority and slot, on the same baseline, and behind the certificate that the slot before it has. Only the last slot can be without one. A checkpoint has to know the ID and the objects of each grant up to it that a disk still has.
- **A checkpoint saves no journal:** each has to be there from its first frame. And without A's disk there is never a view, as only the report of A's node shows the last grant.
- **A `DECLINE` by the next launch of an origin that came back** counts if A's `LifetimeSeal` leaves that grant to it and its report is before it ([R02](02-r17-streams-reconciliation.md)). Else it is a contradiction.
- **Out:** the files, all IDs (every one retired) and objects, the receipt floor at the last slot, and the answer of each earlier call. The floor goes up with each repeated slot. One version is in memory, whatever the number of slots.
- **The digest** has two parts. One names the old authority, the last slot with its grant (which binds all before it) and outcome, the setting and the files: the same from slot 1 and from a checkpoint. The other names the ledger. If only that differs (A's checkpoint also has the IDs of writes that A dropped before it granted them), both nodes take the union, which is always safe; an object with two makers is refused.
- **The next view** begins at slot 1 of its authority, in a later epoch. The sequence of the files goes on. Its verifier is asked about the whole of it; that of the daemon refuses this until T12.
- **It needs a permanent ledger,** so `all_origin_retirement` at B and C. A plan does not name that yet: due before T11.
- **Not in it:** a third authority from the view of the second (T14); a client that asks for an earlier answer, and whether it is the same request, which only the grant's bytes show (T12); bringing a base to both nodes (T11).

### The setting in the authority

`all_origin_nameless_end` stands in `NormalAuthority.ManifestSHA256`, which was zero: one fixed digest for off, one for on (`record.SettingsManifest`). No byte of an authority that exists changes, and every slot binds it. Any other value, also zero or the digest of an emergency exit, is *not known*, never "off".

- **Who writes it:** `authority-first`, from the key that all three nodes have; [identity files](../Static-cluster.md#the-first-authority-of-an-ordered-formation) carry it. Whoever makes an authority in another way has to put it in, or its takeover needs a checkpoint.
- **Who checks it:** `authority-install`, `-register` and `-replace` against the key of the node; A before it makes its view, so what the authority says is what A does; a stored or replaced successor, which has to keep it. An older build at A does not look.
- **With a checkpoint** both have to say the same. Either is enough alone, but a checkpoint that is there and cannot be read blocks.
