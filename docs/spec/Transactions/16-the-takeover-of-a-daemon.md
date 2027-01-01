# Cross-volume transactions, part 16: the takeover of an authority with transactions (r15 slice 7)

> **What:** how the controller of a takeover ([`ad5`](../Takeover/19-the-successor.md)) ends an authority that ran transactions, and
> what both nodes of the pair begin the next one with.
> **When:** before changing the report, the choice or the start of a successor for `runs`, or the record `PartnerKept` (kind 34).

Status: 2026-12-31. Built (item 9), off by default: `all_origin_takeover` beside `all_origin_transactions` ([part 17](17-the-key.md)). Three real daemons and etcd take over with it (item 10). The plan refuses only what no successor could be made of (`TRANSACTION`, item 7).
*Decided under the owner's delegation; the owner may override.*

1. **Two readers of one history.** `ad5` selects each slot of the pair's survey and repeats the ordinary writes from slot 1. It knows no transaction, and
   refuses one by name. `origintxn.Recover` reads both kinds in their one order, but no daemon hands it anything. *Decided:* the controller, its steps, asks and
   digests stay as they are. Under an authority with transactions a node makes its choice with `origintxn.Recover` alone. So one reader decides, and never two that
   have to come to the same.

2. **The authority says it.** `ManifestSHA256` gets one more fixed value: with transactions and without `all_origin_nameless_end`; since 2027-01-01
   a second one with both ([part 22](22-removed-files.md)). A node whose own setting is another one refuses the takeover before anything is closed. No authority that exists changes.

3. **What only B's memory has.** A answers for its own work, and each transaction is that, once B accepted it. B keeps what it accepted in RAM, so without A's disk nobody else has it.
   So a B that lives writes it into its own journal *before* its report (`S1`): each frame of its seal (`KeptPartners.Seal`) in one record of kind 34 (`record.PartnerKept`), in the order of their digests, and
   behind them a closing record without a frame. Each names the authority, its place, how many there are and the digest of all (`survey.Kept` reads them). *Instead of* a file and a message of its own: a record in B's journal
   is synced, copied to C by `S2`, named by the digest of `S5`, and read again at each step, as every other one. It counts as work there, so the report has to cover it.
   - B's roles are sealed before the first record is written, and each frame is let go once it is. So a repeat, also for another attempt, finds the same set and writes only what is missing. A set without its closing record is none.
   - It holds only what lies above the last start that A and B keep ([part 18](18-one-node-away.md)). What B forgot below that is in its copy of A's journal, which each report has.
   - The records stay for good and count for each later report. So a set that a report has no room for is not begun: this launch of B refuses by name, and one that is started again makes its report without the memory.
     The plan counts what B holds, at B and at C, which gets the set at `S2` (a set that just fits at B can be too much for both together), before anything is closed (item 7).
   - **The report still says that B's RAM is lost if there ever was anything in it**, also if B let it go since. `S4` reads the other word as one that B accepted no step of A's own work (`survey.LostSequencer`), and behind a set with a frame that is false. Who knows better reads the set (item 4).
   - The report says of each of these frames that A had it on its disk: A sends B none before its choice is synced, and B's seal has no slot without a choice. An A with less was set back.

4. **A sequencer whose disk never comes back.** `Recovered.Unledgered` makes a recovery wait, since a journal of C or B could have lost its end and only A's grants would show it. `S4` already has a rule for that
   ([without the disk of A](../Takeover/19-the-successor.md#without-the-disk-of-a)): an origin answers only behind its own sync, so whole reports of all other nodes prove that a grant
   which no disk has was never chosen. *Decided:* the same rule here, and only behind that proof:
   - **`S4` gets a word of its own for A's own work, "kept".** It is said from the set in the journals of the pair, never from a report: a whole set, whatever the report says of B's RAM. A set that was whole before B was started again is as good. Without a whole set it waits (`own-writes`).
     A set with a frame also denies that A had no work of its own (`NoOwnWrites`), whatever launch reports. The launch of B that the authority names, if it lives and never had its roles, accepted nothing, and writes an empty set (7c). No other launch ever writes one, nor a role that lost its memory.
   - *A grant to C or B* without a choice in the journal of its origin, whose report is whole, has no effect.
   - *A grant to A itself, so each phase of a transaction:* a choice in B's set counts, and so does one in a copy of A's journal, which A had synced. Both nodes have both behind `S2`. A grant without either has no effect, and it can only be the last slot: at any other place above the start of the evidence it is a contradiction. Below that B has forgotten, and nobody asks.
   - The record of a takeover names the authorities whose A was lost (`Takeover.Lost`), so each later recovery applies the rule to the same ones. A disk or a journal of such an A under that authority in the evidence is a contradiction. The node may come back and serve later authorities.
   - The reader of ordinary writes alone (`survey.Decide`) does not know what is in the set, and waits for the slots of A's own.
   - Without the proof the recovery waits as before.

5. **One word about a cut end** (finding 12 of the [review of T15](../../reviews/REVIEW-ad5-t15.md)). A report names each cut end of an own journal that its node accepted. It held that end against its own disk alone, so the recovery holds each one against what both disks say, as `selection` does today.
   It takes the ends from the reports and looks for none itself: the takeover and the recovery cannot say two things of one journal.
   The beginning of a frame in a *copy* says that its origin had it on its disk. `S2` holds that against the report of an origin that lives (`ReportHoldings.Began`). Of a lost A it can be a choice, and what B accepted is in B's set: one that is not there was never answered.

6. **The evidence is one set, made twice.** Each node of the pair makes it from its own disk behind `S2`:
   - what the old authority began with: the evidence that its own takeover kept (part 12, item 11), or the first baseline;
   - the later one of the two last agreed starts of this authority that B and C have noted ([below](#behind-a-start));
   - the journals and copies of the pair, both reports as witnesses, and B's set.

   At `L1` both answer with digests, the one of the evidence among them (in the place of the ledger's). At `M2` and `M3` each makes the evidence durable before it
   writes the `NormalRecovery`, *beside the seals of the attempt* (`successor.evidence`) and not in its store of takeovers: an attempt can be given up behind `M2`, and that store takes
   only authorities of one line, so what it left would keep the next successor out for good. It goes into the store once etcd has the successor: at `V1`, or when the node starts again. `I3` only wants it there. A store that is full or broken keeps nobody from serving, as the file stays; the node tries again and says why, and until then it can be of no next pair. The file ends with its own SHA-256, as a node that starts again has no other word about it.
   `M4` holds that file against the digest. `V1` makes the history from the disk once more, and wants the same digest and the file. So behind `V1` both have what the third node needs.
   An authority behind a takeover finds what it began with itself in the store. A node without that ends the attempt by name (`no-base`).

   <a id="behind-a-start"></a>**Behind a start** (`survey.Start`, `takeover_starts.go`). Each node trims below the start that it noted itself, and what B forgot above its own is whole in its copy ([part 18](18-one-node-away.md)). So above the later one both have everything, and never less: whoever notes a start knows that every node keeps it.
   - *The word.* At `S5` each node says its last agreed start of this authority (`ReportHoldings.Start`). The controller tells both the later one (`ReportSaid.Start`), and each keeps it on its disk with the rest of `S5`, so from there on it stays for the attempt, also if a node notes a later one. A repeat of `S5` itself behind a later one is another survey, and ends by name. The digest of the survey names it. Two starts at one slot are a history that parted: `QUARANTINED(conflict:starts)`.
   - *The cut.* Each node takes the source cuts from its own store of starts, and leaves out every frame before the one at the cut, whether it still has it or not. That one stays at each trim: a journal without it, or with another one there, ends the attempt. So nodes that trimmed at different places make one survey.
   - *The reports* were sealed when more was there. What one says of slots and grants below the start stands as it is; all else has to be what the disk gives now, byte for byte.
   - *The evidence* has the digest of the start, the whole line of authorities, and the journals of this authority alone: what it began from itself is in the start. Without a start of this authority it is as before, and goes on with the start of an authority before, if there was one.
   - A certificate that `D1` found can lie below the start. The recovery record names it, and it need not be on a disk any more. At the cut only that very frame is taken.

7. **What the plan asks before anything is closed** (`takeover_plan_runs.go`), at `D1` and `D5`. Behind `C1` each of these would keep the volume closed.
   - *The size.* A successor's evidence is held against the limit of a report (256 MiB, and what is left of the margin): the work on both disks, what the authority itself began from, and each frame in B's memory twice (in B's journal, and for the journal of A).
     Both nodes give the last two one name in their lists, so what both have counts once. A witness in the evidence has each statement of its disk once: with all repeats they were larger than the frames.
   - *That what the authority began from can be read.* A look reads all of it from the store of takeovers and holds it against its digest, goes on where the last look had no more time, and takes the result for an hour, as with a checkpoint. `L1` would wait for it without an end.
   - *The room.* 640 MiB in the control directory: the evidence has at most 320, beside the seals and in the store of takeovers, and no node knows alone how much the other one brings. What given-up attempts left there is no free space any more. B's set counts in the directory of the journals, at both.
   - *`TRANSACTION`* refuses: a node with the other setting; a journal of this authority that begins behind its first frame, if no agreed start in this node's store covers what is gone; a node that cannot begin at the start, as below (also one with a new disk, part 14, item 5);
     and the node of B, if no launch has B's memory any more and its journal does not have the end of the set. That is so behind most cold starts. Only the disk of the lost node has it then, and the plan names the command that reads it ([part 19](19-the-disk-of-the-lost-node.md)).
   - *That both nodes can begin at the start.* Each says its last agreed start, and each one from there on at which it can begin (`TakeoverFacts.Starts`): all its files were read, for an hour as above, and the journals here have the frame at each of its cuts. The controller, and a plan with the answer of the other node, take the later agreed one and refuse (`TRANSACTION`) if one of the two cannot begin there.
     As long as neither node noted one of this authority, each needs the one that the evidence of the authority names. A start that is damaged and not asked for refuses nothing. A copy that was set back below the cut refuses also where `S2` could fill it again: only a disk that lost what it had synced is in that state.
   - A store of takeovers that is full is no refusal: the pair serves, and can be of no next pair until there is room.

8. **The third node** gets the evidence and one start as a file (`keepstore.Give`, part 14), with the name, the place and the command of [the base](../Takeover/21-a-node-that-comes-back.md#the-base) without transactions:
   `takeover-base` at A or B writes it beside the authority file from the stores of the running daemon, a person copies it, and the node takes it into its own stores, at its start or up to a minute after the file came (`successor_runs_base.go`).
   - Until then the node keeps copies, and a plan there says `NO_BASE`. A file that is cut, damaged, of another authority or not private is refused by name and stays, and nothing of it is kept.
   - Neither the command nor the node has the evidence in memory (part 14, item 2), and a node that starts again brings it from beside the seals into its store in the same way. `L1` and `V1` do have it whole.
   - Behind that the node needs the file no more, and can be of the next pair. If it began from other evidence, `L1` of the next takeover finds another digest than at the other node.
   - A node that has the evidence, but neither the start that it names nor an agreed one of the authority, as its store of starts alone is gone, lacks its base too: the plan says `NO_BASE`, and the node looks for the file. With the start it never reads the file, so a damaged one costs it nothing.

9. **Steps.** Each is off, reviewed by itself, and refuses what the later ones bring.

   | Step | What | Built |
   | --- | --- | --- |
   | 7a | kind 34, B's set before its report, and its reader | 2026-12-31 (`run_partner_journal.go`); no daemon has the roles |
   | 7b, first half | the evidence from the survey of the pair, whole journals only (until the second half); the rule for a lost A (`RecoverInput.Lost`, `selection.OwnKept`); cut ends from the reports | 2026-12-31 (`run_pair_evidence.go`) |
   | 7b, second half | the agreed start beside the reports, and `AsksLast` raised; journals that a trim cut below it | 2026-12-31 (`takeover_starts.go`, `survey/start.go`) |
   | 7c | the setting in the authority; `S4` always reads the set, as each node does at `S5`; `L1` to `M4` with it | 2026-12-31 (`takeover_choice_runs.go`) |
   | 7d, first half | `I3` and `V1`: the roles of the successor with `runs` at both nodes, the store of takeovers, and a node of the pair that starts again | 2026-12-31 (`successor_runs.go`) |
   | 7d, second half | the plan (item 7), and no refusal of every authority with transactions any more | 2026-12-31 (`takeover_plan_runs.go`) |
   | 7e | the base for the third node, by the command that is there | 2026-12-31 (`successor_runs_base.go`) |

10. **With real daemons** (`daemoncli/takeovertransactions_linux_test.go`; three daemons, etcd, a broker over pretended guests). One command brings the volume
    back, the successor answers a repeated transaction as before and decides new ones; six that were under way as A was lost each get one final answer, and the files are where it says.
    The lost node comes back with `takeover-base`, also without its journals and starts; the nodes agree on starts again, and a second takeover has it as a member of the pair.
    `HFS_TAKEOVER_TRANSACTIONS=1` runs the older tests of a takeover with the key. Those of a cold start and of a B that started again fail then, as they bring no file:
    - **No cold start without the disk of the lost node.** Once B was started again, its memory of A's own work is gone, and the plan refuses (`TRANSACTION`) before anything is closed (`TestAColdStartWithTransactionsIsRefused`).
      `takeover-journals` at the lost node writes the file that B needs then, also behind a power cut of all nodes ([part 19](19-the-disk-of-the-lost-node.md)).
      **A restart of B's daemon alone does the same**, while A runs and also within a takeover until `S1` is over, so during the whole wait for a person at `C3`
      (`TestReviewTxOnlyB`, `TestReviewTxBAgain`): B writes its set at `S1`. The same file helps.
    - *Behind a takeover the volume goes on without the lost node*, up to the bound of [part 18](18-one-node-away.md), item 5. Until 2026-12-31 it took about 60 changes.
      The node is back only with what `takeover-base` wrote (item 8): with the authority file alone it follows and keeps copies, but makes no start (`TestReviewTxNoBase`).
11. **The mount at C goes on** (`all_origin_nfs_lab_takeover`, off by default; [what clients see](../../design/Lab-mount.md#over-a-takeover)). C is the same launch and becomes the partner. For each call that was in doubt as A was lost it finds out what
    became of it (`LabMount.earlier`), and tells its client. Three sources, in this order:
    - *The history that the successor began with* has each slot behind the later agreed start of the two nodes, with its result or its refusal (`inheritedRuns.answer`, `origintxn.OwnWrite.Value`).
    - *C's own result on its disk* (`Origin.OwnResult`), for a call below that start. The word that it was published never came, so before the takeover C may tell nobody. Behind it C may: no start covers a slot of C without C's result, and
      each history behind that start has the slot. It is rare: C has to agree on a start above its own call and lose A before the answer comes.
    - *Neither:* it was never done and never will be, and the client asks again (`JUKEBOX`). That holds only if the takeover came directly behind the authority of the call. If another one came between and C did not hear of it, nobody knows: `NFS3ERR_IO`.

    An `NFS3ERR_IO` of such a call ends the mount for all its clients. *A lost B* is another case: writing stops until it is back
    ([part 18](18-one-node-away.md), item 7) or C is the partner ([Takeover part 23](../Takeover/23-a-new-partner.md#with-transactions)), and the mount goes on behind that too. *A B whose daemon started again* is no member any more ([part 17](17-the-key.md), item 6), so the mount waits until A is
    stopped and a takeover is done with A's file ([part 19](19-the-disk-of-the-lost-node.md)). *A C that started again* serves behind the next takeover.

    The history stays in memory as long as the authority lasts. Checked with three real daemons, two clients at C and transactions between them, with more changes behind the takeover than a view has room for (`TestAMountWithTransactionsGoesOnOverATakeover`; A falls silent in one direction or the other);
    a change of C behind which A and B went on over several starts (`TestAnAnswerFromTheHistoryBehindATakeover`); and each source by itself (`TestWhatACallInDoubtIsToldBehindATakeoverWithTransactions`).
