# Cross-volume transactions, part 14: a start for a node that lacks it (r15 slice 6e4)

> **What:** how a node gets the evidence of a takeover and a start that it did not prove: one that was not
> there, that has a new disk, or that lost its store.
> **When:** before changing `keepstore/handover.go`, `Starts.adopt` or the note where a store begins.

Status: 2026-12-30. Built, off by default, in Go only. A daemon gives and takes it as [the base of a successor](16-the-takeover-of-a-daemon.md) (item 8 there).
[Part 12](12-a-checkpoint-while-a-runs.md), items 11, 13 and 15, has what this rests on.

1. **Who needs it.** Each node of an authority proves each start, or no start is agreed and nobody trims. For
   that it needs what the authority began from: the evidence of the takeover, and the start that this names. Only A and B
   got the evidence at the takeover. The start is missing on a new disk. While such a node lacks one of
   them, both sides say `WAITING(start)`, and nobody makes a later start. If it lacked them since the authority began, no journal
   of this authority is trimmed. So its copies can still begin at the first frame, and it needs nothing else, but for what
   it wrote itself (item 5).

2. **The bytes** (`keepstore.Give`, `keepstore.Take`). A node that has both whole writes them as one file, in one form: the same on each node
   that has the same. In it is the evidence and one start with its table, images and payloads, and a SHA-256
   at the end. The start is the last agreed one of this authority if there is one, else the one that the evidence names. Of
   the first authority there is no evidence, and of a takeover from the first baseline no start.
   - *Read whole first.* Nothing counts before the sum, the authority, the authorities before, the start's own digest and each of its files
     were right, and the store of takeovers would take the evidence. What the form does not need is refused.
   - *A part at a time.* The evidence can have 256 MiB, and a node serves beside this. So it goes from disk to disk with a buffer of 1 MiB, and one frame at a time is checked. What comes waits
     in a file of its own beside the store (`arriving.tmp`), and a rename makes it a record. What a power cut leaves of it is never read, and goes at the next opening. A node looks at the sum of its base file before it writes any of it. The files of a start are in memory, as everywhere.
   - *The start, then the evidence.* So a store with the evidence has the start too. The same bytes again end what a power cut left.
   - *Agreed.* A start of this authority is noted as agreed, since nothing else is given. The one that the evidence
     names is noted by whoever proves the next one, as on each node (part 12, item 15). So the rule of
     [part 13](13-what-goes-behind-a-start.md), item 1, holds for this node too: it noted the base before it says that it has the next start.

3. **A store that begins at such a start.** The start names one before it, and that is not here. In an empty store it
   becomes record two, behind the note where the store begins (part 13, item 2). The note comes first, in a form
   that says "it is coming": a power cut before the record leaves an empty store and not a loss. Once the record is
   durable the note gets its usual form, and from then on its loss is one.
   - *A store with starts* takes it only if it goes on from the last one. Else it is refused (`ErrNotNext`), and nothing is replaced: a person sets that store aside first.

4. **What it is not.** No proof. The node trusts whoever gave the bytes, as each node trusts the A of a takeover for having
   read the disks as they were. The sum finds damage, not a lie. A wrong start is found when this node proves the next one: that one names
   it, and the digest is another than on the other nodes. Until then a wrong start of this authority counts as agreed here, so this node
   trims for it. `Give` takes only what all agreed on, so somebody would have to make such bytes.

5. **Limits.**
   - *A new disk of a node that wrote in this authority,* trimmed or not. A start needs what each node wrote, and each node sends only its own
     journals. So nobody brings the old one back, no start is agreed that takes in that node's first write, and the node says which kind of frame is missing. The next takeover waits
     too, by the name of that journal, unless it can begin at a later start.
   - *A new disk within an authority that trimmed already.* The start is given, but copies cannot begin in the middle of a journal. That is the work
     of a resync, and the one on request (`hb5`) excludes transactions. So it has no copies of those journals, and still no later start is agreed.
   - *A new disk, and the next takeover before the first agreed start.* That recovery begins at the older start and needs the
     journal that was on the old disk. It waits, by the name of the journal.
   - *How the file gets there.* In a daemon a command writes it beside the authority file and a person copies it,
     like [the base](../Takeover/21-a-node-that-comes-back.md#the-base) without transactions: `takeover-base` ([part 16](16-the-takeover-of-a-daemon.md), item 8). In the first authority, of which there is no base, nothing does it yet.

6. **The handoff behind a start stays refused** (`UNSUPPORTED`, part 12, item 12). *Decided 2026-12-30, the smallest scope:* only a
   planned move of the sequencer (`lz3`) would use it, which is not started, and no daemon calls `ExportTransfer`. Whoever builds it
   sends the start with these bytes. Until then such a move is a takeover.

Checked by `handover_test.go`: every byte changed or cut off, with a sum that fits too, bytes that do not belong together, and the power cut at each
step. Over three nodes with real trims: `TestANodeWithANewDiskTakesAStart` (C with a new disk, or without its stores alone; all agree again, trim, remove what is over, and the next
recovery is held against the full replay) and `TestANewDiskBeforeTheFirstStartHoldsATakeover`.
