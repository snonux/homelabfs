# Review of the design "Takeover in the real daemon" (ad5, 13254b7c)

> **What:** independent safety review of `docs/design/Takeover-in-the-daemon.md`. **When:** before T2 or any slice starts.
> **Sections:** Verdict; Findings; Sentences that must change; The seven questions; The 14 defaults; What was run.

## Verdict: PASS with conditions

The order of the steps is right. I found no way through it to two authorities or to a stale read, and none
to a lost acknowledged write as long as every disk still holds what it synced. F1 is the case where one
does not: there the design's rule would answer "no effect" for an acknowledged write.

Conditions:

1. The sentences below change before a slice relies on them.
2. F1 is a condition of T4: it is not done while a report may end below what another node knows.
3. F2 to F5 and F7 are in the slices by name. Today each would be found only at T10 or T12.

Nothing here stops T1, T3, or the parts of T4, T5 and T7 that need no new rule.

## Findings

"Test" means a throwaway test against the real package showed it. "Read" means code or spec was read only.

### Safety

**F1. O's seal alone does not prove "no effect" (test).** The design says that `Select` gives "no effect" only
where O itself sealed that there is none. Steps:

1. C as O syncs its COMMIT at position 12 of its stream. The client gets its answer.
2. C's pool is set back, or loses its synced end. A's guest was stopped before its selection certificate reached A's disk.
3. C's new launch reads up to 10 and seals that, in good faith.
4. `selection.Select` answers `NO_EFFECT` for the slot and is `Ready`.

It gave the same answer when the input also held a source saying that another node has C's stream **up to
12**, and when it held a result frame for the slot. Only A's selection certificate stopped it. So `Select` does not look
for this contradiction; the adapter (T4) or `Select` must. The seal of O must not end below any durable statement about
O's stream held elsewhere: receiver checkpoints, copies, `DurableThrough` in choices and results, A's released slots.
If it does, or the answer is "unknown" or LOST: wait. If every such trace is gone as well, nobody can notice; the design should say so.

**F2. The bytes of P must be on disk before they are sent (test).** Default 3 puts the last selected certificate
into `Exclusions`. If B restarts after sending P and builds it again with a newer certificate, the counters are
equal and the bytes differ: `promise.Store` answers `CONFLICT`, and the attempt goes to `QUARANTINED`. Closed, but for good.

### Would block the first takeover

**F3. The first authority is not in etcd (test).** `authority-install` writes a file. No daemon or command writes
a policy, grant or activation for it. So in step 1 "authority file, etcd's grant and activation agree" is never true for
the first takeover. The reserved epoch also comes from etcd alone: with policy epoch 1 and an authority file at epoch 7,
`Reserve` gave epoch 2, and `Promise` refused it ("epoch 2 does not exceed predecessor epoch 7"). In the design that is `C1`,
after the reservation and after B and C were gated.

**F4. The stop names another incarnation than the authority (read).** The verifier compares the incarnation in
the proof with the one in the close record's launch (`codec/verifier.go:137`). `hfs-fence launch` takes a random or typed
incarnation and only prints it (`launchguard/guard.go:194`); the daemon draws its own at each start (`cluster/lifetime.go:95`).
`Fence-store.md` says that nothing tells the daemon. So a real proof does not cover the authority's A unless a person
typed the right UUID at the enrolment. A rule is needed that joins a guest launch to all daemon lifetimes inside it.

**F5. The nonce does not fit (read).** The transition log takes FENCE evidence only with a **16-byte** nonce
(`transition/codec.go`, `locatorShape`); the broker's nonce is a **32-byte** hash (`fencebroker/codec/types.go:133`). `C3` cannot be completed with it.

**F6. `UNKNOWN` is final for one nonce (existing test).** `TestTimeoutIsUnknown` shows it: the identical request
gets `UNKNOWN` for ever, a fresh one starts a new bounded stop. A guest that needs 130 s to stop would hold the attempt
for good, since the nonce is fixed in the INTENT.

**F7. No slice puts the successor authority on disk (read).** `InstallAuthorityFile` is for a first install only and
refuses to replace. After a takeover each restart would read the old authority. The promise floor refuses that, so it is
safe, but no node would serve again. The order must be stated: durable at `I3`, valid only once `I4` names it.

**F8. A synced P is not a close by the next launch (test).** B or C syncs P and dies before its `CLOSED(P)`
arrives. The closer refuses the next launch's answer: "no inventory domain". The old launch then needs its own exclusion.

### Text and scope

**F9. An unwatched guest crash has no proof.** Row 4 says so, but the short version promises to survive "a crash of A's guest".
The broker watches a guest only during one operation, so `guard-recorded-stop` exists only for a stop that it made.
Way out today: a restart of the host (`COLD`).

**F10. Rows 10 and 11 do not agree.** After `I4`, B's launch is the sequencer. If B dies then, that is a new loss
of A, including a proof for B's guest. Row 10 calls it "go on to 11 in a new attempt". A second takeover is T14, so until then
such a crash leaves the volume waiting.

**F11. P7 cannot reopen without a controller.** Its condition 3 wants the controller to record the withdrawal.
In normal operation there is none, and no slice names one. After T13 a short etcd outage would close the volume for good.

**F12. Etcd restored from an old copy is not covered.** Then an attempt may get counters that were used before. By reading,
`CONFLICT` at the promise or the compare in `Activate` stops it. It needs a row, and a test in T9.

## Sentences that must change

| Line | Now | Must say |
|---|---|---|
| 21 | "So the first version survives a crash of A's daemon or guest, not the loss of A's disk." | "So the first version survives a crash of A's daemon, and a crash of A's guest only if the guard or the broker recorded that the guest ended. Otherwise it waits, as it does when A's disk is lost." |
| 49-51 | "Part 09 says: …" and "Alone this loses nothing, since no second authority can exist" | Name P7 as the rule in force: a node gates "at once" on a failed read. Add: "This is a known deviation from P7. It is allowed only until a daemon can reserve an attempt (T9)." |
| 72 | "B: authority file, etcd's grant and activation agree; no other live attempt" | Add: "If etcd has neither grant nor activation, the authority must be the first one, and the policy must be there. The epoch that will be reserved must be above the installed one; else refuse, before `D2`." |
| 74 | "the promise P synced at each node, …" | Put first: "the exact bytes of P in B's log, before the first send; a repeat sends those bytes". |
| 75 | "request with fixed nonce in the INTENT" | Add: "One nonce is one operation. After `UNKNOWN` the same attempt may record a new request with a new nonce, then send it." |
| 80 | "authority and P at every node of S, A's new launch included" | Add: "on disk, beside the old authority; a restart uses it only if etcd's activation names it". |
| 89 | "an O that sealed without one means it did not" | "an O that sealed without one means it did not, **if** the seal ends at or above everything that any other node durably knows of O's stream. Otherwise the step waits." |
| 108 | "one wins, the other has sent nothing and ends" | Add: "C may supersede B's attempt only if the operator names that attempt and says that B is gone; an attempt is never replaced silently." |
| 112 | "absent means repeat the same transaction" | Add: "and after a conflict read the attempt again: each `Reserve` makes fresh configuration UUIDs". |
| 114 | "After it: P holds for the next launch too" | "After it: P binds the next launch too, but is no close of the old one. If its `CLOSED(P)` did not reach B's log, the old launch needs its own proof." |
| 115 | "B: the same nonce asks for the same operation" and "Asked again by nonce." | "The same nonce only asks for the state of that operation. `UNKNOWN` stays `UNKNOWN`; a new nonce is a new stop." |
| 121 | "Ours: go on to 11 in a new attempt whose predecessor is this authority" | "Ours: B's old launch was the sequencer, so this is row 11: a new loss of A, with a proof for B's guest. Until T14 it waits." |
| 130-132 | "so it sees every COMMIT that there will ever be. `Select` … gives "no effect" only where O itself sealed that there is none." | Add the condition of line 89, and: "A synced frame that its own disk lost is noticed only if another node still holds a trace of it." |
| 167 | "`lifetime-exclusion` needs a revocation by the sequencer, which is A" | "the promises of B and C may serve as that revocation; until T2 has settled it, the stop is needed". |
| 188 | the list of refusals | Add: "What only A's journals show (a transaction, too many slots) is found at `S1`, when the volume is already closed. Then it waits for good. So everything that B and C can know, the broker and the guard included, is checked before `C1`." |
| 205, 224 | "the seven points"; the section's list | Ten points. Add: P7's "at once" against default 6; the guard's incarnation against the daemon's (F4); the length of the nonce (F5). |
| 216 | T13 "with T12" | "before a daemon that can reserve an attempt runs outside a test". |
| 234-235 | "So for a lost A the first sentence has no way today." | "The first sentence is conditional; the proof of A's issued grants that it asks for does not exist for a lost A today." |
| 255 | "gate after 10 s without a good read" | "gate at the first failed or timed-out read, as P7 says. A delay needs a change of P7 in T2." |
| 258 | "needs a new proof for reads that A had granted, and a changed format" | "without mounts neither seems needed (review, question 7); with mounts both are". The default stays "no" until reviewed. |

Slices: T2 also gets F4, F5 and the rules of F2 and F6; T3 the check of F3; T4 the check of F1; T9 F12; T12 F7; T13 the
controller of F11. A new small slice, before T9, records the first authority in etcd.

## The seven questions

1. **Crashes, messages, etcd, broker, two operators.** Order and rules hold, with F6, F8, F10 and F12. Two operators:
   `D2` decides; what is missing is when C may take over from a dead B.
2. **Reservation first; what the old A may still do; the 54 writes.** Reserving first is right. Until C has synced P, A and
   C can still complete and acknowledge writes. That is safe: O is C, so each COMMIT is on C's disk before its seal. After
   both promises only reads at A remain, until its guest ended, and nobody else serves then. **The 54 writes are a fault by P7,
   but no danger to data**: without etcd there is no reservation, so no second authority. Acceptable until T9 is used, not after.
3. **"Every synced COMMIT is kept".** The evidence is O's sealed report, and that is not enough (F1). *A's disk gone*:
   the takeover waits; right. *Healed lost book*: that book holds snapshot records, not client writes; LOST must still
   wait, and refusing a snapshot holder covers the first version. *Open r15 transaction*: refused, but A's part shows only at `S1`.
4. **The seven places.** 1, 2, 5, 6 and 7 are real. 3 is real as wording: `C4`'s reading is the right one, a node closed by its answer needs no
   attestation. 4 is no contradiction, only a condition that nobody can meet today. In all of them waiting is the right side. Three are missing (table).
5. **The defaults:** next section.
6. **The slices.** T1 and T3 are independent. T7 is, as a library. T5's store is, but its promise content waits for T2. T4 is not
   wholly: the torn or lost end belongs to `hb5`, and F1 to T2. Found only at T12 today: F3, F7, F10; at T10: F4, F5, F6.
7. **A cheaper safe route.** For **A's daemon alone, without mounts**, there seems to be one. The new lifetime holds the exclusive lock on
   `node.json`, which is opened close-on-exec, so the old process is gone, and with it its RAM and its right to serve. The promises of B and C close
   the old authority, and their own closes end the reads that A had granted to them. That also gives the one revocation that the format wants. The same
   would serve "all three daemons, guests run on". It does not hold with a FUSE or NFS mount, with a copied control directory, or if the lock file was replaced.
   Part 01 must change for it, so it belongs in T2 with its own review. Gain: a restart of the daemon alone needs no `mb5`. For a crash of A's guest I found no such route.

## The 14 defaults

| # | Judgment |
|---|---|
| 1, 4, 5, 8, 10, 12 | Safest; keep. For 4, the price is a wait whenever A's launch dies before `I3` |
| 2 | Keep. "Until reviewed: wait" is the part that matters |
| 3 | Keep, with F2: one set of bytes per predecessor, stored before sending |
| 6 | **Not the safest.** P7 says at once |
| 7 | Keep until T9 is used, and name F11 |
| 9 | Safest; keep for now. The cost named for the other choice is too high (question 7) |
| 11 | Keep, but count the slots that B and C know before `C1` |
| 13 | Keep. B's launch in it must still be the living one at `C3` |
| 14 | Keep. It works only for a stop that the broker itself saw (F9) |

## What was run

Throwaway tests, not committed, on this branch: `coord.Memory` with `promise.Store` (F3), `promise.Store` alone (F2), `fence.Closer` (F8),
`selection.Select` (F1). All four showed what is written above. Existing `TestTimeoutIsUnknown` and `TestRejoinInhibition`: pass.

Not checked: the author's two runs (54 writes, `I3` over data) were not repeated; no simulation, TLA model, real etcd, FreeBSD or lab;
question 7 was only read, not modelled. Open branches of `mb5`, `hb5` and `r15` were not read. The documentation check wants an index line for each new
Markdown file; like the earlier review files, this one has none.
