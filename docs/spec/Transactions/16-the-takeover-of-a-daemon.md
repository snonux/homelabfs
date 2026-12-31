# Cross-volume transactions, part 16: the takeover of an authority with transactions (r15 slice 7)

> **What:** how the controller of a takeover ([`ad5`](../Takeover/19-the-successor.md)) ends an authority that ran transactions, and
> what both nodes of the pair begin the next one with.
> **When:** before changing the report, the choice or the start of a successor for `runs`, or the record `PartnerKept` (kind 34).

Status: 2026-12-31. Design; the steps in item 8 say what is built. Until all are, a node with `runs` refuses a takeover (`serve-not-built`).
*Decided under the owner's delegation; the owner may override.*

1. **Two readers of one history.** `ad5` selects each slot of the pair's survey and repeats the ordinary writes from slot 1. It knows no transaction, and
   refuses one by name. `origintxn.Recover` reads both kinds in their one order, but no daemon hands it anything. *Decided:* the controller, its steps, asks and
   digests stay as they are. Under an authority with transactions a node makes its choice with `origintxn.Recover` alone. So one reader decides, and never two that
   have to come to the same.

2. **The authority says it.** `ManifestSHA256` gets one more fixed value: with transactions (and so without `all_origin_nameless_end`, which
   transactions refuse). A node whose own setting is another one refuses the takeover before anything is closed. No authority that exists changes.

3. **What only B's memory has.** A answers for its own work, and each transaction is that, once B accepted it. B keeps what it accepted in RAM, so without A's disk nobody else has it.
   So a B that lives writes it into its own journal *before* its report (`S1`): each frame of its seal (`KeptPartners.Seal`) in one record of kind 34 (`record.PartnerKept`), in the order of their digests, and
   behind them a closing record without a frame. Each names the authority, its place, how many there are and the digest of all (`survey.Kept` reads them). *Instead of* a file and a message of its own: a record in B's journal
   is synced, copied to C by `S2`, named by the digest of `S5`, and read again at each step, as every other one. It counts as work there, so the report has to cover it.
   - B's roles are sealed before the first record is written, and each frame is let go once it is. So a repeat, also for another attempt, finds the same set and writes only what is missing. A set without its closing record is none.
   - It holds only what lies above the last agreed start ([part 15](15-memory-below-a-start.md), item 6). What does not fit a report ends the attempt by name. The plan has to count it before anything is closed (7c).
   - **With the whole set, B's RAM is not lost**, and its report says so; without any, also if it kept nothing, the closing record is missing and the report calls the RAM lost. A B that was started again wrote its report before that, or its RAM is lost:
     then `S4` waits for A's disk (`own-writes`), as today.
   - The report says of each of these frames that A had it on its disk: A sends B none before its choice is synced, and B's seal has no slot without a choice. An A with less was set back.

4. **A sequencer whose disk never comes back.** `Recovered.Unledgered` makes a recovery wait, since a journal of C or B could have lost its end and only A's grants would show it. `S4` already has a rule for that
   ([without the disk of A](../Takeover/19-the-successor.md#without-the-disk-of-a)): an origin answers only behind its own sync, so whole reports of all other nodes prove that a grant
   which no disk has was never chosen. *Decided:* the same rule here, and only behind that proof. The recovery gets the launches that `S4` gave up, wants B's whole set for A's own work, and takes
   a grant without a choice at an origin with a whole report as one without effect. Without the proof it waits as before.

5. **One word about a cut end** (finding 12 of the [review of T15](../../reviews/REVIEW-ad5-t15.md)). A report names each cut end of an own journal that its node accepted, held against all witnesses.
   The recovery takes these ends from the reports and looks for none itself. So the takeover and the recovery cannot say two things of one journal.

6. **The evidence is one set, made twice.** Each node of the pair makes it from its own disk behind `S2`:
   - what the old authority began with: the evidence that its own takeover kept (part 12, item 11), or the first baseline;
   - the last agreed start that a report names, if there is one. Each node that proves starts keeps it, also one that did not hear yet that all agree;
   - the journals and copies of the pair, both reports as witnesses, and B's set.

   At `L1` both answer with digests, the one of the evidence among them (in the place of the ledger's). At `M2` and `M3` each keeps the evidence in its own store, durably, before it
   writes the `NormalRecovery`. At `M4` and `V1` each makes the history from what it kept. So behind `V1` both have what the third node needs.

7. **The third node** gets the evidence and one start as a file (`keepstore.Give`, part 14): a command writes it at A or B, a person copies it, and
   the node takes it before it starts, as [the base](../Takeover/21-a-node-that-comes-back.md#the-base) without transactions.

8. **Steps.** Each is off, reviewed by itself, and refuses what the later ones bring.

   | Step | What | Built |
   | --- | --- | --- |
   | 7a | kind 34, B's set before its report, and what `LostRAM` says then | 2026-12-31 (`run_partner_journal.go`); no daemon has the roles |
   | 7b | the evidence from the survey of the pair; the rule for a lost A; cut ends from the reports; journals that a trim cut below the start | |
   | 7c | the setting in the authority; `L1` to `M4` with it; the store at both nodes | |
   | 7d | `V1`: the roles of the successor with `runs`, over three nodes with real cuts | |
   | 7e | the command for the third node | |

9. **Not here:** the key that lets a daemon run transactions. It also needs a capacity policy in a daemon, so that B's pin can end (part 9), and the resync on request beside transactions.
