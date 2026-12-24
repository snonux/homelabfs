# Review of 9d5 slice 6c

- **Design 6c: not ready to build as written.** Five things change before code; 6c1 is not touched by them.
- **6c0: PASS, may be merged (off by default).** F4 is cured. F1, F2 and F3 each have a gap that must be closed
  before 6c5 retires anything; see "6c0" at the end.
- **6c1: PASS, may be merged (off by default)**, also after the second look at `a9785cda`. T4 is for 6c2.
- **R4 (`15b1a291`): PASS, may be merged.**
- **6c2 (`3d78f0ad`): PASS, may be merged (off by default).** U1 and U2 before 6c5 lets the frame store go; see "6c2".
- **6c3 (`1536c7db`): PASS, may be merged (off by default).** U2 is cured. V1 is a correction of the text for `ad5`, `6d` and `6e`; see "6c3".
- **6c3b (`f6ced16c`): PASS, may be merged.** V1, V2, V4 and V5 are closed.
- **U1 (`a7e9864d`): PASS, may be merged (it is on for every receiver).** W1 to W3 are for 6c5; see "U1".
- **U1b (`57a56cc2`): PASS, may be merged (it is on for every receiver).** X1 is one sentence to correct before 6c5; see "U1b".
- **6c4 (`fc93d4be`): PASS, may be merged (off by default).** X1 to X4 are closed. Y1 and Y2 before the key is used (6c5); see "6c4".
- **6c5 design (`859d05fa`): BUILD AFTER CHANGES.** Z1 before 6c5d, Z2 to Z4 in 6c5c, Z5 with 6c5d. 6c5b is not needed for 6c5; see "6c5 design".
- **6c4b (`18dfba63`): PASS, may be merged (off by default).** Y1 to Y4 are closed. No finding; one rule for 6c5c. See "6c4b".
- **6c5a (`3f228b1d`): PASS, may be merged (off by default).** Z1 to Z6 are in the design. V1 and V2 are small, V3 is text for 6c5d. See "6c5a".
- **6c5c (`3f61e786`): PASS, may be merged (off by default).** V1 to V3 are closed. B1 (a file that cannot be read is never healed, and ZFS shows damage only so) is to be decided before 6c5d. See "6c5c".
- **6c5c2 (`6132cadd`): PASS, may be merged.** B1 to B3 are closed; C1 and C2 are small. Without the key one thing changes, on purpose: a foreign pointer refuses a publication. See "6c5c2".
- **6c5d (`ea010159`): PASS, may be merged (off by default).** No acknowledged write was lost in any attack. S1 (the status is too good in two cases) and S2 (two tests are gone that should be there) are small. See "6c5d".
- **6c5e (`f1ff1dbc`): PASS, may be merged (off by default).** No frame goes that anything still needs. L1 (a full view can say "later" without an end, and the status is silent) is to be closed before a guest writes through this path. L2 is small. See "6c5e".
- **6c6 (`00bc1fdc`): PASS, may be merged (off by default).** No volume without the key changes, no operation has a second effect, and image and claims stay joined. L1, L2 and `refuseBehind` are cured. P1 (a long pass counts as late) and P2 (one sentence of the design) block nothing. See "6c6".

# Design 6c

Independent review of `docs/design/Core-client-retirement.md` at `13ebc79a` (first read
at `fd363c21`; the change between them concerns 6c0 only). Report only. Drop this file at
the merge. Everything in this section is by reading the design against the code; no test was run for it.

The base holds: own disk only, memory role before view, claims written once before anything
retires, a stop instead of forgetting. I found no path to a doubled write. I found one to
a slot that never ends (D1), one to a ledger that one client fills with requests that did nothing
(D2), and one to acknowledged data that a restore refuses (D3).

## What must change in the design before code

**D1 (before 6c2). The memory role may go only after PUBLISHED, not after the result was accepted.**
The table on retirement 1 says "the result of the slot is accepted, and A's own disk holds O's
stream through that frame". Accepted comes before published: `closure.accept` first lets the
recipient accept the result, then calls `Machine.Protect`, which can fail and be retried.
Steps:
1. O's result arrives. The recipient accepts it. `Protect` fails: a read stays open longer than
   the 5 s of `publishingView`, or the call's context ends. The slot stays *selected*.
2. O's frame reaches A's copy. Both conditions hold, so A releases the holding.
3. O repeats its result on the next session. The answers table has only published slots.
   `Recipient.Result` finds no holding and returns `ErrState`; `Protect` is not called again.

The slot never ends: every write of every client is refused from then on, and O's write stays in
doubt. *Change:* release only a slot that is in the answers table. Name the test, with a `Publish` that
fails once.

**D2 (before 6c3). A refused request must not cost a permanent entry.** `LogicalPlanner.plan` reserves
the ID and the object, and only then `Machine.issue` calls `View.Stage`, which finds the view or the
volume full. The denial gives neither back. Every call has a fresh ID, a repeated one too.
Steps: the volume is full; one client repeats a write or create that gets `NoSpace`. After at most 32,768
tries the ledger is full. Then *deletes* are refused as well, so the volume can no longer be
emptied, for every client and for ever. `Unavailable` avoids this only while a pass is under way;
after a failed pass the design keeps today's path.
*Change:* check the room of view, volume and ledger before the reservation. Do not free the entry
afterwards instead: that makes a refused ID new again.

**D3 (before 6c6, and its rule belongs in 6c4's format). A restore must use the receipt floor of the
checkpoint's own K.** Receipts count against the 64 KiB. The image *at* K still has the floor of
the retirement before; A raises the floor to K only for the next candidate, and clients then use the room.
Steps: checkpoint K; retirement; the floor rises; clients fill the volume; A dies before the next
checkpoint. A replay of the frames after K on the image at K carries more receipts than A did, so
`ProjectedBytes` goes over the limit and answers `NoSpace` for a write that was acknowledged.
*Change:* Restore drops the receipts up to K before it replays. K is proven, and A's own floor was never
higher, so the replayed image is never larger than A's.

**D4 (before 6c5). "Equal digest" does not compare the evidence.** `Claim.Digest` is `digestStage`: slot,
intent and redo. Evidence, result and sources are not in it. A checkpoint with the right stage and
another result or certificate would pass, and the view's copy is the last one in memory.
*Change:* compare the whole claim in its encoded form, and also the image at K with the view's version
at K, before `Retire`.

**D5 (before 6c4). The format must name the authority of each range.** "The ranges join from 1 to K" is
true for one authority. The next one starts again at slot 1, and 6e needs both in one chain. An
artifact entry with first and last slot only would need a version 3 at once.
*Change:* a range is (authority, first, last), and the rule is per authority. The IDs and
objects of the ledger go over to the next authority without a change.

**Wording that is wrong today**
- "A request with a known ID: refused before planning." The ledger is asked *inside* planning, after
  permissions and names. A repeated create of a file that exists gets `Exists`, a known failure for a
  write that succeeded. No client reaches it today, since each call has a new ID; it becomes a wrong answer
  with "Request IDs". Ask the ledger first (6c3).
- "`ErrUncertain`: nothing more is retired in this lifetime." The producer opens the store again in the same
  lifetime. That is safe, because `Open` syncs the directory before it reads the pointer. Say that.
- "Off means the behaviour of 6b", but 6c3 has no switch and raises 128 to 32,768 for everybody. Either tie
  the number to the key or list it.

## The questions

**1. Who can still ask?**

| Who | Gets | Right? |
|---|---|---|
| Repeated request ID | refused, no effect | yes; the code can be wrong, see above |
| Repeated result, DURABLE | the same answers | yes, once D1 holds |
| Repeated fragment or choice, late CANCEL | refused, UNKNOWN | yes; `checkOrder` refuses them without the holding too |
| A node that was away, same launch | as a repeated result | yes |
| A node with a **new launch** (6d) | its old frames are refused as another sender's | safe, but the table has no row for it. Add one: nobody answers for the old launch, its call ended in doubt |
| New holder | the visible cut, which is kept | yes |
| Reader with an old cut | served from the visible one | yes |
| A later checkpoint | earlier claims from artifacts | yes; see "One bad byte" |
| 6e | IDs, objects, claims | after D3 and D5 |

**2. By whose word?** A's own disk in both cases; no other node's assertion. *Stale:* the turn asks for the
same authority and a cut that the view keeps. *Another authority:* refused by the store's lineage and by
`Retire`. *Damaged:* read back in the same pass, which the machine's cache may answer (the design says so).
D4 is the gap.

**3. The ledger when it is full.** All mutations stop, deletes too; reads go on. It stays so:
- *One client can fill it.* With refused requests (D2), and also with 32,768 ordinary writes: at one
  write per second in about nine hours. No share per node changes that.
- *There is no way out.* `ad5` is none, since the entries go over to the next authority, and Restore
  refuses a ledger over its limit. The design should say so in "Limits that stay", report
  the fill level early, and name the floor per session as a condition for any use beyond tests.
- *An absent node* does not fill the ledger. It fills the *view*: without its last frames, or without any
  copy of its stream, nothing is retired and all writes stop at 63. The design says this for a lost
  origin. It should also say it for a node that never wrote anything: A granted it no slot, so its
  missing stream could be left out safely.

**4. Lost messages, kills, a full disk.** The table is right, apart from D1. A kill between any two
steps leaves the old or the new checkpoint and all frames.

*One bad byte.* After a retirement each old claim artifact is needed for ever. One damaged byte in the oldest
one stops the publishing, then all writes, and Restore refuses a volume whose image and ledger are whole.
That is fail closed and no loss. It gets likelier with every checkpoint, and no tool repairs it. Decide before
6c5 whether A may write such an artifact again from the frames in its journals.

**5. Order of the sub-slices.** Each is safe alone, off by default, if the next never comes:
6c1 changes no answer; 6c2 frees memory whose frames are on two disks, with D1; 6c3 with D2; 6c4 only writes;
6c5 stops at about 460 as 6b does at 63; 6c6 needs D3; 6c7 stands alone. The order is right.

## What the review of a sub-slice can settle

- 6c1: the acceptance cannot be read from A's journal. The session ends, O repeats, and it ends again: one bad
  sector keeps that node out. Keeping the acceptance frame in the table may be cheaper.
- 6c1: a frame of a slot that is refused must not stay in the `FrameStore`; `data` retains it first today.
- 6c2: a retention pass must not trim a copy that no checkpoint covers. After the release it is one of two.
- 6c3: the look under the stream lock now copies up to 65,536 entries. Measure it at a full ledger.
- 6c4: what a producer without the key does with a store that has version 2.
- 6c5: each pass reads every artifact back. Measure it at 1,000 mutations.

# 6c0

Branch `9d5-6c0`, `21240338`. **PASS: it may be merged, off by default.** It retires nothing, so no finding
here can lose data today, and none makes a client's call worse than on main. R1 and R2 block 6c5; R3 should
be closed with them. Tests: branch `9d5-review-6c-tests` (`TestR9d56c0...`), under the race detector. **Three
are red on purpose**, one for each finding; do not merge that branch before they are cured.

## Are F1 to F4 cured at their cause?

| | Cured? |
|---|---|
| F1, published is not readable | manifest and baseline yes; the pointer no (R1) |
| F2, the blind pause | yes, except for a view that is already full (R2). The lost origin is named and stays fail closed, as designed |
| F3, a silent hang | yes, unless the log has used up its lines (R3) |
| F4, the current checkpoint | yes: after an uncertain rename the observation names the store's |

**R1 (blocks 6c5). A checkpoint counts as proven although no later lifetime can open the store.** `readBack` reads
the manifest, its predecessor's and the baseline. It takes the digest from memory and never reads `CURRENT`.
Steps (`TestR9d56c0ProvenMeansReadable`): one byte of `CURRENT` changes after its rename. The pass ends without an
error, `ProvenCut` is 1, and the next `Open` answers `corrupt: the pointer is damaged`. The same change in the baseline
or the manifest is found. After a retirement by such a proof, the restart finds no checkpoint; the files are there, but
nothing names the newest. *Cure:* read the pointer back too and compare it with the digest. The next publication
writes it again, so "any new slot replaces it" already works.

**R2 (blocks 6c5). A full view gets no try of its own.** `roomLow` allows one try for each *new* slot. A full view
makes no new slots.
Steps (`TestR9d56c0FullViewWaitsForThePause`): the disk is broken while the view fills up to 63 slots; the try
for slot 63 fails too; the disk works again. Nothing happens in the next 5 s. The pause at that point is up to 64
minutes, and with 6c5 every write gets `NoSpace` until it ends. *Cure:* with a full view, or already from 32 slots on,
do not let the pause grow beyond one interval.

**R3 (close before 6c5). A hang may never reach the log.** The pass reports it once. The daemon's log takes four
failures of one operation in an hour, and the producer's texts name the slot, so each damaged checkpoint counts as
a new one.
Steps (`TestR9d56c0HangAfterFourFailures`): four such failures, then a hang: no line, and no second report,
however long it lasts. *Cure:* repeat the report while the pass hangs, or give the hang its own operation name.

**Nit.** A change of the authority during the proof ends the pass with "the current checkpoint cannot be read back ...
context canceled". Nothing is damaged. It can use up one of the four lines.

## The new risks

- *Time and memory of the read back:* 3.4 MB of baseline (61 slots, nearly all of 12 KiB) take about 40 ms, beside
  a pass of 150 ms; under the race detector 0.7 s and 1.8 s. It runs outside the stream lock. One proof holds the
  file and its decoded form in memory, as the encoding before it does. It keeps the authority lease longer by that time.
- *A disk that hangs in the read:* 20 writes of B and C beside it all succeed, in 0.17 s. One late report. `Close` waits
  and ends when the read does. This is a new place to hang, with the documented consequence.
- *A damaged checkpoint and its replacement:* it works. After a damaged manifest it takes two, as documented.
- *A store that never proves anything:* bounded. 12 slots and 72 passes gave 12 checkpoints and 1.4 MB. A try without
  a new slot writes nothing; it reads the baseline again once per interval. The view's limit bounds the slots.
- *Log lines:* bounded by the daemon's log, four failures an hour and the end of each. That bound is what R3 is about.
- *Close against the late report:* 100 times at the same moment. No deadlock, no report after `Close` returned.
- *Key off:* the new code runs only in the loop beside clients. The gated producer gets one flag that it never reads
  (by reading).

Not done: the author's tests, the full suite, a real disk that hangs, the lab. Of my 6b tests I ran the four that this
slice touches; they pass.

# Round 2

- **6c0 at `0acc087b`: PASS, it may go to main now (off by default).** R1, R2 and R3 are closed at their cause. One new
  finding, R4, must be closed before 6c5 or before the key stays on for long.
- **Design at `29bf5ccc`: D1 to D5 are settled. 6c2 and 6c3 can be built from it.** 6c4 needs one sentence first (D6),
  and 6c5 another cure for the damaged checkpoint at a full view (D7).

Tests: `9d5-review-6c-tests`, now on `0acc087b`. One is red on purpose (R4).

## 6c0

- **R1 closed.** `CURRENT` is read back last and compared with the checkpoint in memory. My test is green for all three files.
- **R2 closed.** Full at 63, the disk works again: proven at 63 within 5 s, without a new slot.
- **R3 closed.** A hang has its own line past the limit, and again every hour. Two missing nodes stay two causes: the
  pattern does not swallow a node's ID.
- **A client's write.** 40 writes of B and C beside a store disk that fails in every pass: median 66 ms, worst 80 ms;
  with a whole disk 65 and 95 ms. The tries do not touch a write, except through R4.

**R4 (does not block the merge). Each try whose rename fails leaves its spool file for ever.** `expose` does not remove
the file when the rename fails, and no `Open` removes `tmp-` files. That is older than 6c0. New is the rate: a
try every 2 s or a little more while the room is low, before that one per pause of up to 64 minutes.
Steps (`TestR9d56c0RetriesLeaveNoSpools`): three slots, one of them proven, then each rename fails. After 12 s without a
new slot there are 6 more files with 336 KB. The spool is the whole baseline: at 3.4 MB that is about 100 GB a day
(calculated), on the disk that A's journal needs. The files stay after the disk works again. "These tries do not pile
up files" in Core-client-io.md holds for manifests and baselines only.
*Cure:* remove the spool after a failed rename, and the `tmp-` files at `Open`, under the directory's lock.

## Design

| | Settled? |
|---|---|
| D1 | yes: only what is in the answers table is released, with the right test |
| D2 | yes: ledger, room, then reserve; see the note |
| D3 | yes: the receipts up to K go before the replay, and the floor is in the format from 6c4 on |
| D4 | yes: the whole encoded claim and the image at K |
| D5 | yes: (authority, first, last), joined for each authority |
| Full ledger | yes: said plainly in the summary, the ledger, the limits and the open items; the times are right |

**D6 (one sentence, before 6c4). A damaged claim artifact is not replaced by the next slot.** 6c0 promises that any new
slot replaces a damaged checkpoint. 6c4 writes "the claims after the predecessor's K" and takes earlier ones only from
artifacts it verified. Steps: the checkpoint at 16 is proven, the one at 32 has a damaged artifact for 17 to 32, slot
33 comes. The producer needs 17 to 32 from the damaged file and refuses, and so do all later ones, although the view still has
these claims. Writing the range 17 to 32 again does not help, see D7. *Change:* the new range starts after the K of
the last **proven** checkpoint, here 17 to 33. Other bytes, so another name.

**D7 (before 6c5). "A second checkpoint at the same cut, with a new ID, after the last proven one" does not work.** Two
reasons in today's store:
- The ID is only in the manifest. The baseline at the same cut has the same bytes and so the same name, and `Put` finds the
  damaged file there: `corrupt: ... holds other bytes than its name says` (`TestR9d56c5SameCutMeetsTheDamagedFile`). A
  claim artifact with the same range is the same case.
- `Publish` accepts only a successor of the *current* checkpoint, not of the last proven one.

It works as written only for a damaged `CURRENT`; after a damaged manifest it takes two. *Change:* the store may replace a file whose bytes do not
match its name, with the bytes that do, by spool and rename; the predecessor stays the current one. That is safe: the name
fixes the content, and nothing was retired by a checkpoint that is not proven.

**Note for the review of 6c3.** With D2 A no longer knows the ID of a request refused for room. If its frame came a second
time, it would be new, and its grant would go to an O that has forgotten the operation. By reading, that cannot happen
today: O sends a REQUEST once, on one session. The table "What a retired claim still answers" should say it, since the
clients' own request IDs will change it.

Not done: the author's tests, the full suite, 6c1, the lab. The design was checked by reading, except D7.

# 6c1

Branch `9d5-6c1`, `b83c4e19`, against main `6925d7e4`. **PASS: it may be merged, off by default.** No wrong, missing or
changed answer was found. Three small findings (T1 to T3), none blocks; T1 is one line and also reaches a node without the key,
so it is best cured before the merge. Tests: `9d5-review-6c1-tests`, three red on purpose, one for each finding.

## The questions

**1. The answers are those of before.** `TestR9d56c1SameAnswersAsBefore` uses nothing of the slice, so it ran on main and on 6c1. C loses
its session at envelope 1 to 14 of a create, or not at all, comes back and ends the slot (once as a slot without effect). Then A
gets every message of C again: in order, backwards, and with a DURABLE that claims more than before. All 45
transcripts (error, kind of each answer, and whether A had sent exactly that before) are equal on both commits. Every PUBLISHED and
acceptance is one that A had sent before, byte for byte.
- *The same authority installed again:* A keeps the table, and the answers on the new session are the first ones
  (`TestR9d56c1TheSameAuthorityAgain`).
- *Another authority:* the table belongs to its closure and goes with it. No session of the old authority is admitted. As before.
- *Changed on purpose:* a new fragment, choice or result for a published slot now gets `Stale` and is not kept. Before, it was
  kept and the memory role refused it later. The session ends either way.

**2. The rebuilt acceptance.** It cannot differ and pass: the whole reference is compared, with the SHA-256 over all bytes of the
frame, and A journals the same bytes that it retains. It cannot be refused when it is right: `finish` encodes it once
at the publication with the same function and only then marks the entry complete; after that it never changes. By
reading, every field that the entry leaves out follows from the checks of the memory role (origin, slot, recipient, the one dependency).

**3. Size.** Measured 375 bytes for each entry with both maps (the text says about 300). 63 entries today. At the 32,768 of
6c3 it is 12 MB, which no budget counts; the design's 2 MB are the ledger alone. Only a published slot makes an entry, so one
client grows it only with writes that the view takes. Refused, repeated and unfinished ones add nothing.

**4. The redundant guard.** The branch and its commit do not say which one it is, so I looked for it. Six guards can be
removed *together* and `TestAnswers`, the publishing tests and my transcript stay green:
- `repeated`: the slot is compared, not only its serial.
- `forget`: a complete entry stays.
- `finish`: a complete entry is not made again; the entry must give the exact bytes.
- `again`: the grant is compared.
- `Published`: the message is compared with the entry.

By reading each is implied by another rule: one grant for each serial and authority, and complete only after the view published. So
whichever it is, it is safe with and without. Keep them all: they cost nothing, and 6c2 takes away the memory role that backs them.
The exact-bytes check of `finish` deserves a test, since answer 2 rests on it.

**5. Key off.** The new checks in `data` and `durable`, and the drop, are behind `clients`; the table has the cuts alone. Everything is as before,
except T1.

## Findings

**T1. `Newest` can say that nothing is published.** It reads the newest serial under the lock, lets go, and looks the slot up under
the lock again. If a failing publication is forgotten in between, the look-up finds nothing, although older slots are there. On main it was one
step. Steps (`TestR9d56c1NewestBesideAFailingPublication`): slot 1 is published, slot 2 is recorded and forgotten; 891 of 300,000 calls
answered "none". In practice it needs a publication that failed behind a read of 5 s. Effect: a manifest without
the selected and visible cut, or one checkpoint pass that does nothing. The cuts themselves are taken under the stream lock and are safe.
*Cure:* one lock for both steps.

**T2. A fragment out of order is refused and still kept.** `dropRefused` names four errors of the memory role; `ErrOrder`, `ErrRole`,
`ErrAuthority`, `ErrDependency` and `ErrTransferred` are missing. Steps (`TestR9d56c1FragmentOutOfOrderIsNotKept`): a fragment
around a grant for slot 9 that A never gave: refused, and kept for the life of the authority. Main keeps it too, and
each costs its sender the session. But the text says "a frame that the memory role refuses is dropped". *Cure:* drop on these too.

**T3. "Without a complete entry the memory role answers, as before the table" is not true.** Steps
(`TestR9d56c1IncompleteEntry`): an entry of a published slot that is not complete, then O's repeat: `no outstanding slot: STALE`, no answer, and
the session ends, each time again. The old map had the PUBLISHED in any case. By reading no entry of the client path stays
incomplete, so this is a wrong comment today. *Cure:* say it, and report the error that `finished` throws away: it would be the only trace.

Not done: the author's tests on their own, the full suite, the lab.

# 6c1, second look, and R4

## 6c1 at `a9785cda`: PASS

T1, T2 and T3 are closed: their three tests are green, and the 45 transcripts are still those of main. By reading, on the wider drop:
- *A slot in work:* the memory role changes nothing before it refuses, and once it has accepted a frame, the same bytes get the same acceptance.
  Nothing else in the product returns its errors, so a step that took effect is never taken for a refusal.
- *A waiting DURABLE:* it is tied to its session, and the refusal ends that session. Nothing waits for a frame that is gone.
- *Two sessions at once:* one worker of A's carrier handles all of them in turn, so nothing comes between `held` and the drop.
- *Refused first, right later:* the origin sends the frame again, it is kept as new, and the memory role judges it afresh.

**T4 (for 6c2, does not block). `durable` drops without asking whether the frame was held before.** `data` has the guard
`held`, the other way has none: there the frame is always held. Steps (`TestR9d56c1HeldChoiceStays`, red on purpose, the state is forced as
in the author's `TestAnswersHeldFragmentStays`): the memory role no longer knows the slot, and O's DURABLE for its choice comes again.
`ErrState`, and the choice is forgotten, though the view's claim still names it. Today no code releases a slot of
the memory role, so it cannot happen. 6c2 does release them. *Cure in 6c2:* never drop a frame of a slot that the table or the view has.

A correction to my own test: the replay sometimes ran into its time limit (main 5 of 30 runs, `a9785cda` 2 of 7), because it could look for the lost
envelope before that was sent. It waits now; 8 of 8 runs pass with `-race`.

## R4 at `15b1a291`: PASS

- *Can it remove anything else?* No. After a failed rename it removes only the random name that this call made; if the rename did take
  effect, that name is gone and the target stays. `sweep` takes only `tmp-` and 32 lower-case hex digits, a regular file, mode
  0600, one link, in the store's own directory, under its lock, and after the store was verified. Only the producer opens the store.
- *Can it hide an error?* No. The caller gets the error of the rename, still as `ErrUncertain`. A failed removal is silent on purpose, and the
  next open tries again. A refused store keeps every file.
- My test of round 2 (`TestR9d56c0RetriesLeaveNoSpools`) is green, and so are the tests of the store's package.

It merges with `a9785cda` without a conflict. Not done: the full suite, the lab.

# 6c2

Branch `9d5-6c2`, `3d78f0ad`, against main `1d566165`. **PASS: it may be merged, off by default.** I found no way to release a frame
that is not synced on A's own disk, and no write that is lost because of a release. Three findings (U1 to U3), none blocks: with the key on, A's
frame store still has every frame in RAM until 6c5. U1 and U2 must be settled before 6c5 takes that away. Tests: `9d5-review-6c2-tests`; two are red on
purpose (U1, U2).

## The questions

**1. "On A's disk".** By reading, except where a test is named.
- *Synced:* the copy moves its end only after the file and its directory are synced. A failed sync ends the copy until it is opened again, and the open syncs
  the frames of the open instance anew. `Holds` also reads each file and compares the whole reference with the SHA-256.
- *Another lifetime or launch:* the stream names O's journal, and the reference names its creator. A copy of another journal is "not yet". A gated, lost,
  failed, full or conflicting copy refuses.
- *Rotation:* 43 slots released over two instances are all there after a power loss (`TestR9d56c2ReleaseAcrossARotation`).
- *Trim:* no daemon trims, as it has no lease holder. The design's `TestReleaseKeepsTheCopy` is not in the slice; it is needed before one gets it.
- *Torn tail:* the bytes stay, but the copy closes: U1.

**2. Losses after the release.** By reading, with the tests above for the disk.

| Lost | Left | Against before |
|---|---|---|
| O's disk | A's copy, and A's RAM until 6c5 | the same |
| A's process or power | O's disk and A's copy | the same: the role's memory was gone too |
| both processes, with power | both disks | the same |
| O's disk, then A's power | A's copy alone | the same; see U1 |

A checkpoint changes none of these rows, since nothing reads one yet. B is not asked and its absence does not matter. If O's disk is lost *before* the release, A releases all the
same, and then only node A has the data. That is no worse than A's RAM and disk, which are one node too, and it is open item 5 of the
design. After any restart, nothing yet serves the data (6e).

**3. Who asked the memory role.** Its only users in the product are `Prepare`, `Choose`, `Result` and the release.
- *Repeats:* the table answers first. C's result sent again while A reads the disk for that very slot, on the same and on a new session, gets the first bytes
  each time (`TestR9d56c2RepeatWithinARelease`).
- *The same authority again:* closure, table and released slots stay, and the next slot follows (`TestR9d56c2TheSameAuthorityAgain`). *Another authority:* a new
  closure, as before.
- *CANCEL, the holder's stop, the producer, transition:* they ask the Machine, the view and the journals, never the role. A slot with a grant but no result is
  not a candidate.
- *Close:* the end of a round waits for a running look at the disk; afterwards the answer is "not ready", and nothing is released.

**4. Order and locks.** The disk is read outside A's stream lock and the role's lock, and the role then checks that it still has the same holding. The new
locks are the round (shared) and then the receiver; nothing that holds those waits for the role, so I see no cycle. A publication
that fails late has no complete entry and is never released. But the worker of the sessions waits: U2.

**5. T4 is closed**, and the claim holds: `Forget` is called only by `dropRefused`, which has two callers, and both ask first. `isEvidence` says
yes whenever it cannot tell. A's own frames (grants, selections, acceptances) are never dropped.

**6. The key.** *Off:* no verifier, so the role refuses every release. What runs without the key is `isEvidence`, which only keeps more, and a status
line that is always empty. *On alone:* the configuration refuses it. *Taken away at a restart:* the role starts empty in any case, and the release
writes nothing to a disk, so nothing is left that would need the key.

## Findings

**U1 (before 6c5). A half-written later frame closes the whole copy, with all the released frames in it.** Steps
(`TestR9d56c2TornTailAfterARelease`): slot 1 is released; A is killed while its copy writes the next frame; A starts. The receiver does not open the
copy ("normal incomplete bounded frame"), so `Holds` refuses slot 1, and the copy takes no frame any more. The three frames are whole on the disk. The
read-only scan that the recovery uses finds them after the kill, and after a power loss that keeps only the name. It finds none if the power loss leaves the full length with
wrong bytes, which the simulator can do and ZFS is not expected to. The copy behaves like this without 6c2 as well, but until now it was a third place;
after 6c5 it is one of two. *Cure:* the frame at the copy's end that was never confirmed can be set aside at the open, since O
still has it, or the copy is written through the spool and a rename, as A's own stream can be. The author's kill test does not show it: its disk
loses every unsynced name.

**U2 (before the key is used). A slow file of A's copy holds up every node.** The text says "a slow disk holds up no other slot". But `data` looks at
the disk before each fragment, and it runs on the one worker that handles all sessions of A. Steps (`TestR9d56c2SlowCopyHoldsUpNobody`): the look takes 3 s;
C writes, and meanwhile B's getattr fails with `UNAVAILABLE` at its read limit of 1 s (5 s in the daemon). Without the key no write reads a copy. The look has no
time limit either. *Cure:* leave the call in `data` out. The catch-up makes the same look at each step, and until 6c5 the role
has room for every claim of the view. If 6c5 needs it, only when the role is short of room.

**U3 (for 6c5, by reading). A slot whose frames were trimmed from A's copy stays for ever.** `Holds` then gives a plain error, so the slot is held and
reported at each step. Nothing trims today, and holding is the safe side. Once trims run and the limits fall, such slots fill the role.
*Cure:* accept the checkpoint that covered the trim, or trim only after the release.

It merges with main without a conflict. My tests ran with `-race`; the author's release tests ran once and are green. Not done: the seeded model with other seeds, the full suite, the lab.

# 6c3

`9d5-6c3` at `1536c7db` against main `4ae66b9f`. Tests: branch `9d5-review-6c3-tests`.

**Verdict: PASS, may be merged (off by default).** I found no way to two effects of one ID, none to an effect whose ID the
ledger does not have, and no different decision with the key off. No blocker. V1 is wrong advice in the
document for later slices: correct it before `6d`, `6e` or `ad5` is built on it. V2 to V5 are notes.

## Findings

**V1. The sentence for `ad5`, `6d` and `6e` is not complete, and followed literally it blocks a recovery.** "Enter the ID and
the object of every grant after K found in the journals, undecided ones included, before the first new grant" leaves
out:

- *In which state.* A grant whose effect the recovery must still apply goes through `Stage`, and `Stage` refuses an ID in
  state 2 or 3 and an object that another operation, or none, owns. Steps: checkpoint at slot 1, publish slot 2, restore the
  checkpoint with slot 2's ID entered as state 3, stage slot 2's candidate: `Stale`. The same with state 1 and the object
  without its operation. With state 1 and the object under its own operation it is accepted
  (`TestR9d56c3EnteredGrantCanStillBeApplied`). It fails closed: no double effect, but the write cannot be replayed.
  Rule: decided without effect or not to be applied: state 3. Still to be applied: state 1 with its own operation, or enter
  it by its own replay.
- *Which journals.* Not A's stream alone, because it can be lost or its copy can be behind. Also the grants inside the
  origins' fragments (`GrantBytes`), in every copy, gated and quarantined ones included. If a stream cannot be read to its
  end, the ledger is not known to be complete, and no new grant may follow.
- *How it gets into another authority* (`ad5`). `Restore` wants the same authority hash, and `New` takes only what a
  baseline has. There is no function yet that hands a ledger over; `ad5` must build it.
- *Transactions.* Their claims are derived from the transaction ID and are not in a grant's operation. They exclude the
  client path today; the sentence should say so.

**V2. "The key must stay on for more than 128 entries" is too weak.** Without the key `Restore` refuses a checkpoint of any
size that carries a retired claim (state 3 with its claim). So the rule is: once on, on for ever for that volume.

**V3. The last slots before the stop get no checkpoint.** One is due after 16 new slots, and a full ledger gives no more
slots. Up to 15 published slots then stay out of the last checkpoint, and with them their IDs. They are in the journals, so
nothing is lost; but a volume that is `STOPPED(ledger-full)` is about to be copied away, so take a checkpoint at the stop. For `6c4`.

**V4. A read of A's copy that never returns is silent.** See question 6.

**V5. `ReserveTransaction` looks at the IDs only**, not at a full object part. It has no effect while transactions and clients
exclude each other.

## The six questions

1. **Between check and Stage: holds.** A has one outstanding slot, and check, Stage and the grant are under one stream lock. The
   same ID while it is queued or its slot is open: `Exists`, on another session too. After publication: `Stale`. The object of a
   published operation under a new ID: `Stale`. A plan that was refused, withdrawn or dropped leaves nothing and may come
   again; it then gets one entry and one effect (`TestR9d56c3OneIDOneEffect`). A kill between Stage and the grant: nobody
   has the grant, so no effect. A kill after a durable grant: only the journals know the ID, which is V1. The named price (a refused ID is not
   remembered) is harmless today: an origin sends a REQUEST once and refuses a grant for an operation that was denied.
2. **Key off: the same.** A seeded transcript of planner and view, with each answer and the whole state after each step: plans
   that are dropped, refused, declined and published, reservations, retirements, restores whole and broken, at limits of 24 to 35
   IDs. 12 seeds, about 1,000 steps: **byte for byte the same on main and here**; three seeds are kept as a test with main's
   digest. Transactions are not in it: those I read, and the package's transaction tests are green. By reading, only the order of two errors in
   a doubly broken restore can differ. New without the key: the answers table is counted (64 KiB).
3. **Full ledger: holds.** 12 creates at once from two nodes into room for 6: exactly 6 done, the rest `NoSpace`, the
   ledger exactly at its limit, reads go on (6 seeds). The slot with the last entry loses its session at each of its messages, with
   another create waiting: never both, never over the limit, and the next create is `NoSpace`. CREATE against ID: the root is an object too, so
   creates alone stop at limit - 1 IDs; the percentage is that of the fuller part. The restore of a full one in
   96 MiB I took from the author's test and arithmetic (73 MB); a second view beside it is refused before it takes memory. Without a catch-up
   round `replication-lag` answers an error, so it has no ledger state then either.
4. **D2: holds.** One entry for each granted slot, and refusals are free. A granted slot without effect comes only from a drain,
   a lost session or the holder limit. A client cannot cause it: cancelling its request changes nothing, and the origin asks its journal
   for room before it sends.
5. **Checkpoint and Restore** carry IDs with state, objects and their operations up to K. After K: V1.
6. **U2 is cured, and no write waits for a release.** With a read of A's copy that never returned, B and C went on for 42 writes until the view
   was full; when it returned, all slots were released (`TestR9d56c3HungCopyStopsNoWrite`). My test from 6c2 (slow copy) is green: a
   write takes 75 ms, a getattr 2 ms. What does wait for ever is A's catch-up goroutine itself: no more PROGRESS, no
   checkpoint, `CatchUp.Close` hangs, and nothing reports it, since the report comes after the return. That is so for every hung
   disk call in this loop, not new here. A line "release has been reading for N s" would do (V4).

It merges with main without a conflict. My tests ran with `-race`. Of the author's tests I ran only the transaction tests of
`logicalview`. Not done: the full suite, the lab, a ledger of 32,768 in a real daemon.

## 6c3b at `f6ced16c`: PASS

By reading against main at `dbe04ebb`; no test of mine was needed, and I ran none.

- **V1 closed.** The text names the state for each kind of grant, the journals (fragments too, and what follows if one cannot be read), the
  missing hand-over function and the transactions. It matches what `Stage`, `Restore` and `New` do.
- **V2 closed**, in the design and in `Configuration.md`: once on, on for good, however few entries.
- **V4 closed as a report, not as a bound.** A hung release is logged after 30 s, each hour and at its end, under a name of its own, so
  the log's limit for `memory role` cannot silence it. The catch-up and a stop still wait for the read; the text says so, and that
  its other disk calls can still hang unreported.
- **V5 closed.** With the key off nothing is decided differently: the new case needs `Limits.Ledger > 0` and comes after all the old ones, so
  no old answer changes either. With it on, a full object part gives `NoSpace`; a known claim stays `Stale`.
- V3 is written down as part of 6c4, with its test. It merges with main without a conflict.

# U1

**PASS: `9d5-u1` at `a7e9864d` may be merged.** With a disk that keeps what it synced, I found no way to move away a frame that anybody
relies on, and no place that counts the shorter copy for more than it holds. No finding blocks. But 6c5 needs more than this: W1 to W3.
Tests: `9d5-review-u1-tests` (`r9d5u1_test.go`, `r9d5u1_ends_test.go`), all green with `-race`.

## Findings

**W1 (before 6c5). A torn end of the node's own stream keeps every cut copy closed.** By reading; the refusal has the
author's test. Steps: A writes a checkpoint into its own stream and a frame into C's copy; the power goes; both ends are cut. At the
next start the own stream of that launch does not open, so `EarlierUnknown` is set, and no copy is repaired until somebody releases that
tail. Refusing is right. But A has these two writes at the same time in normal work, so after a power loss U1 may not help in
just the case it is for. The text names the rule, not that the two come together. 6c5 needs a way out, or must count such an A as having no copy.

**W2 (before 6c5). Two promises of the old text are gone without a word.** The design said that with a last frame of *full length and wrong
bytes*, and with damage in the middle, the whole frames before it are served. Now both refuse the copy, as before U1. That is the
safe side, and "refused as before" says it; "Still open" does not. If a disk sets the length before the data, most power losses end there: of
all block patterns of one frame, 127 had full length and wrong bytes, and all 127 were refused. List both under "Still open", beside the cut seal.

**W3 (before 6c5). A lost copy that is being filled again can be refused for good.** Steps
(`TestR9d5U1CutWhileALostCopyIsFilled`): launch 1 confirms 5; the disk loses 4 and 5; launch 2 reports the loss, confirms 3 and
gets 4 again; a kill cuts that write. Launch 3 takes the highest earlier checkpoint, 5, and says "this node confirmed it, up to
frame 5". Nothing is lost, and before U1 it was refused too. It is a loss and a kill together, so rare; the operator should know that O has the frame.

**W4. The limit "confirmed by a reply only" is wider than its text.** Only receiver checkpoints are asked. A closure checkpoint of
A and a release (6c2) also rest on frames of the copy, and neither waits for a receiver checkpoint. If a disk fault shortens
such a frame after its sync, it is set aside as a cut one. O still has it, and A has released it from its memory. No kill or power loss does
this. Name the two in "Limits". The log line "confirmed to nobody" says more than the node knows; "in no checkpoint of this node" is what it checked. For 6c5, `holdsConfirmed` could also ask the last closure checkpoint.

**W5. What was set aside is not compared with the frame that comes for its place.** Another valid frame with that sequence is taken
without a word; over a whole frame it is a conflict (`TestR9d5U1AnotherFrameForThePlace`). An honest O cannot send one: it sends only synced
frames, and each launch writes another stream. The bytes are kept, so a line in the log when they are no beginning of the new frame is cheap.

**W6. The report can be lost.** A kill after the move and before the log line: the next open finds a whole copy and says nothing
(`TestR9d5U1MovedButNeverTold`). The bytes are in `torn-evidence`. A count of that directory at the start would do.

## The six questions

1. **Holds, but for W4.** A reply, a checkpoint and `Holds` come after the sync of file and directory. A disk that writes the blocks of the
   last frame in any order, with zeros for the others: all 254 patterns of a frame in 64-byte blocks. Only the whole frame counts; 17 patterns, all
   shorter than the frame, are set aside; 236 are refused with not a byte changed. The cut frame fills its instance to the
   byte, is one byte too long for it, or is the first of the next: the same result. A trimmed copy with an anchor: the same.
2. **Holds.** The end comes from the frames that were read after the repair. The next checkpoint, of a new launch too, names that end and
   not the cut frame. By reading: a copy that is shorter than its last checkpoint is still reported as lost; a closure checkpoint waits until the copy
   has what the cut covers; CANCEL and the closing of a lifetime take the same end. A new authority (6a) still counts the files in
   `torn-evidence` as data and refuses.
3. **The same bytes, from an honest O** (W5). If O is gone, the copy ends one frame earlier, and that frame was never confirmed. If O lost its own
   end, that frame was not synced there, so it was never sent.
4. **Holds.** A full disk at each of the repair's changes, once or from there on: refused with "no space", the cut bytes there
   exactly once, and the next open with room repairs it. It is tried again only at the next install or start. Two copies cut at once, beside a
   damaged third: each for itself. Kills at each step and repeated cuts are in the author's sweep, which I read and did not repeat.
5. **Refused as before**, by reading and in the author's tests: the own stream, a sealed instance, a cut seal, frames behind or missing.
6. **Nothing changes.** A single-server volume uses neither the receiver nor these functions. In `newOriginSource` only the order of two
   configuration errors is new.

It merges with main without a conflict. Not done: the full suite, the lab, a real power cut on ZFS.

# U1b

**PASS: `9d5-u1b` at `57a56cc2` may be merged.** The seal that is written again is the same to the byte, no frame can lie in what is moved away,
and I found nothing that relied on a seal which a kill can cut. No finding blocks. Tests: `9d5-review-u1b-tests` (`r9d5u1b_test.go`), green with `-race`.

## Findings

**X1 (text, before 6c5). "Such an A counts as a node without a copy" is safe for A, not for those who ask A.** For what A does itself (retire,
release, serve) the rule is right. But a recovery or a new authority that asks how far the copies go must not read it as "A has nothing". Steps: A
released slot 7, so its bytes are at O and in A's copy; the power cuts A's own stream; O is lost; a transition asks A. If A
answers "no copy", slot 7 counts as never written and an acknowledged write is gone, although it is whole on A's disk. A has to answer
"unknown", and whoever asks waits. Say so in W1's condition, and let its test ask A in that state.

**X2 (text). W3's cure is safe as written, but not complete.** The frame from O, the confirmed hash and the beginning compared: nothing is lost that way.
Two things are missing. After frame 4 is there, the copy still ends before the confirmed 5: it must stay reported as lost, and count for no more than it has, until 5
has come with the confirmed hash. And the same refusal meets a cut *seal* (`TestR9d5U1bSealCutWhileALostCopyIsFilled`), where no
cut frame exists that O could send; there the condition is that O still has the frames behind the seal.

**X3. A whole copy is refused if its evidence cannot be listed.** `openCopy` lists `torn-evidence` after the copy is open, and an error there fails the
copy (`TestR9d5U1bEvidenceThatCannotBeListed`: `EIO`, two whole frames, no copy), also while an earlier journal is unknown. The list is only for a log line.
Report the error and keep the copy. Rare, and it fails closed.

**X4. "No frame lies behind it" is checked by the instance's limit alone.** With the limits under which the copy was written that is
exact: a frame behind did not fit, so the read ends with "segment limit", also when the instance is full by bytes with 0, 1 or 100
to spare. If the limits grow between two starts, and a fault of the disk shortens a seal that was whole, to 32 bytes or fewer, the frame behind
is taken into the instance and the copy opens with another seal (`TestR9d5U1bOtherLimits`). All frames are whole and served. The daemon uses the
hard maximum and has no key for it, so this cannot happen there. Worth a comment at `surelyCutSeal`.

## The seven questions

1. **The same seal.** It is computed from the index, the first and last sequence, the length and the SHA-256 of the frames on the disk; no time, launch or
   version is in it. No frame can come in between: the one that made the seal due comes again with the same bytes and does not fit again. A version
   from before U1b opens the repaired copy too: it is one whose last instance is full and not sealed yet.
2. **Nothing relied on it.** The seal is written after the frames' sync and before the next frame, so a checkpoint, a reply and `Holds` name frames, never
   a seal. What does name a seal's hash is an anchor and a `SourceRelease`; both come after the seal's sync. A last seal below an anchor
   is refused, as it is not that of the last instance. No instance is created without its first frame.
3. **Holds.** All 2,047 patterns of the seal in 8-byte blocks, at each length: 1 whole; 10 set aside, each an exact beginning, and the new seal is the same; 2,036
   refused with not a byte changed, every wrong seal of 80 bytes among them. Seal and last frame both cut: refused; a kill cannot leave that, since
   the frame is synced first.
4. **Holds.** A full disk at each change, once or from there on: "no space", the cut bytes there once, and the next open repairs it. The last frame of an
   instance cut and repaired, then its seal, then the next frame, with a power loss at every step of all of it: every open succeeds, and the seal is the same.
5. **As before.** The own v3 stream calls `sealOpen`, whose split changes no order and no byte, and never `OpenCutCopy`; a cut seal there is refused
   (`TestR9d5U1bOwnStream`). `ReleaseOriginTornTail` does the same steps with the same names. The journal of a single-server volume calls none of
   the changed functions.
6. **W1: X1. W3: X2.** W2, W4, W5 and W6 say what the code does. W6 is cured: each later start names the directory and the number.
7. **Nothing is lost.** The old test had 4 bytes of a due seal, which now open; its checks (same error, disk unchanged, no frame taken) are made for 19 kinds of
   damage. `cut_test.go` keeps its sweep in one instance and has a second one with a seal.

It merges with main without a conflict. Of the author's tests I ran `TestCatchUpCutSeal`, and two of mine from 6c2 again. Not done: the full suite, the lab, a real power cut on ZFS.

# 6c4

`fc93d4be` against main, with `55b81baf` (X1 to X4). Tests: branch `9d5-review-6c4-tests` (`6a3f9d5e`), `internal/normalnode/r9d56c4_test.go` and
`internal/daemoncli/r9d56c4_test.go`.

**Verdict: PASS, may be merged.** I found no way to a claim that is missing, wrong or from an unverified source, and none to a gap or an
overlap. The deviation from D6 is right. Y1 and Y2 are about memory and time; they must be cured before 6c5 makes the key useful. Y3 and Y4 are small.

## Findings

**Y1 (before the key is used). A pass takes more memory than it reserves.** The 25.4 MB are called what a pass "needs at most". They are not, for two
reasons:
- *The largest writes.* The author's measurement has writes of 12 KiB; a client may send 16 KiB. With those, 63 claims and a full
  ledger, one capture took 28.5 MB (`TestR9d56c4MemoryOfTheLargest`; with 12 KiB 20.5, as the author has it).
- *The history.* A capture holds every frame of all three streams since slot 1 (`readOwn`, `readCopyWhile`), and `passBytes` does not count
  them. Writes of 16 KiB, everything proven retired after each pass, a nearly empty ledger: 21.6 MB at slot 80, 32.7 at 160,
  43.0 at 240, 60.6 at 320 (`TestR9d56c4MemoryOverTheHistory`). The only bounds are 256 MiB for A's stream and 256 MiB for the copies.

The holding of the frames is from 6b; new is a reservation that says it covers the pass. Nothing is lost: A only uses memory that no
budget knows, on a guest with 2 GiB. Without 6c6 a volume ends at about 460 mutations, which keeps it below about 100 MB (my
estimate). After 6c6 nothing does. *Cure:* count the frames, or better do not hold them: the manifest needs their positions and hashes, not
their bytes. Raise the share of the claims for 16 KiB. The daemon's memory pool has little left for either: with view, answers, 63
large writes and a pass, 62.3 of 67.1 MB are taken. Until then, correct "at most" in `Core-client-ledger.md` and at `passBytes`.

**Y2 (before the key is used). Reading everything twice does not scale.** Measured here, in memory and without a disk: read and decoded 73 MB/s,
read and hashed 695 MB/s (`TestR9d56c4ReadingRate`). Near a full ledger 2 x 430 MB are then about 12 s of one core for each pass, and 860 MB
from the disk, on the lab's guests certainly more; from 30 s on each pass is reported as late. Clients are not held up
directly. But with 6c5 the view has room for 63 slots per pass: at 12 s that is about 5 writes a second, and a faster client waits or gets
`NoSpace`. With one write a second a pass comes every 32 slots and takes a third of a core. *Cure I would require:*
1. Decode and check each claim artifact in full once in the producer's lifetime: when it is written and read back, or when it is first met.
2. After that, in each pass only its hash, and once, not twice: what the pass read whole before it wrote need not be read again in the proof. The
   proof reads what is new: claim artifact, baseline, manifest, `CURRENT`. That is about 0.6 s instead of 12, plus the disk.
3. If the disk is still too slow: a few old artifacts per pass in turn. That weakens "proven", so it needs a sentence in the design. It is defensible:
   an old artifact was read whole before its claims were retired, and reading it again finds damage but cannot heal it.

Measure a pass at a full history on the lab before the key is offered.

**Y3 (text). The missing key is never named where it can go missing.** `Configuration.md` says: "the log names the key, and `ledger` says
`MISSING(all_origin_retirement)`". A daemon reads its keys at the start. A restarted A refuses its authority for the data on its disk, so the producer has
no authority, never opens the store and never comes to that check. Steps (`TestR9d56c4KeyGoneAfterARestart`): publish with the key, stop, remove it, start: no
byte changes, which is right, but log and status do not name the key. The author's test takes the key away from a running node. Say in the text
that this comes with `6d`/`6e`, or let the refusal at the start look.

**Y4 (for whoever gives out leases beside clients). `checkpointLease.VerifyArchive` takes a version 2 for whole without its claims.** It calls
`baseline.Decode` alone, and trimming rests on it. It cannot happen today: the producer with leases excludes the client path. When that changes
(`hb5`, 6e) it must read the claim artifacts too, else frames go whose claims are damaged. A comment there now is enough.

## The eight questions

1. **The deviation is right; do not go back to D6 as written.** What a base must give is the claims, and those are held to more than a manifest's proof
   would add: every byte to the hash that the baseline names, the baseline to the manifest, the manifest to its digest, each slot to the cut of the one before, the last to
   the cut. The first new claim must name the base's very cut, certificate included. So a gap, an overlap or another history does not pass.
   - *Authority:* the producer refuses a store whose current checkpoint is another authority's, so a chain has one. *Cluster and closure* are
     in each artifact's head and in each manifest. *Lifetime:* a new A does not get its authority over old data.
   - *A proven checkpoint that contains an unproven one:* its proof reads all of the old artifacts itself and does not rest on the base's. It is as good as any.
   - For 6c5: over a version 1 the producer compares the IDs of the claims that both have; over a version 2 it compares nothing but the joint. The
     comparison of whole claims before `Retire` (D4) is therefore needed, not a second safety.
2. **Holds.** 16 seeds of 34 commands: names that are not UTF-8, random bytes, refused creations and writes, full disks, power cuts, new producers, retirements. Each time the
   restored view and A's live one gave the same bytes in one comparison (files, IDs, objects, allocations, sources, frontiers), and every claim was
   byte for byte the one the view had when it was new. Artifacts exchanged, repeated, one too many or too few, or of another length: refused. The answers I
   checked by reading; the author's comparison is byte for byte.
3. **Holds.** A full disk from each step on, with and without a power cut, for the two hard passes: the first version 2 over a version 1 whose claims were retired, and one that
   goes back behind a damaged one. Every time the next pass was proven, had every claim and could be restored. One read that fails once, at each of the 10
   reads of a pass over retired claims: refused or passed over, and the next pass is proven. The sweep deletes only `tmp-` files, and nothing deletes an
   artifact that no manifest names.
4. **Clean, by reading.** The old `Decode` builds the header it expects with version 1, so a version 2 is `ErrInvalid` before any section is read. The old producer would call the
   current checkpoint damaged and write a version 1 over it, but only from a view that has every claim, else it refuses; and a restarted A
   publishes nothing. New code reads version 1 as before, and without the key refuses version 2 by name (but Y3).
5. **No: Y1.**
6. **Not near a full ledger: Y2.** Writes are not held up: with the read of an artifact hanging, 8 writes took 60 ms, and the view takes 63 of the largest writes
   beside a reserved pass as without one. A change of authority ends a pass between two artifacts.
7. **Closed, all four.** X1: A answers "unknown", never "none", and the asker waits. X2: the copy stays lost until the confirmed frame is back with its hash, and the cut
   seal has its condition. X3: the error is noted and the copy opens; my test was turned to check that. X4: the comment is there.
8. **Nothing changes, by reading.** Without the key `ranged()` is false: nothing is reserved, version 1 is encoded by the same code, no claim artifact is
   written, and the due rule is the old one. `Get` now marks an artifact as durable for every store; that is right, since the directory was synced at `Open`.

It merges with main without a conflict. My tests ran with `-race`, those of memory and rate without. Of the author's I ran `TestCheckpointMemory`.
Not done: the full suite, the lab, a pass over 430 MB on a real disk, old software run on a version 2.

# 6c5 design

`859d05fa`, `Core-client-retirement.md`, "The view retires (6c5)" and its slices, held against the code of main (`6274bf4f`).
Tests: branch `9d5-review-6c5-design-tests` (`0e0c9928`), `r9d56c5design_test.go`. They retire by hand, since nothing of 6c5 is built.

**Verdict: BUILD AFTER CHANGES.** I found no way to lose an acknowledged write by the plan. Z1 stops all writing for good and must change before
6c5d. The list:

| | Change | Before |
|---|---|---|
| Z1 | a turn takes all claims up to K or does nothing; claims left over make a pass due | 6c5d |
| Z2 | a damaged newest checkpoint is healed also after the store was opened again in the same lifetime | 6c5c |
| Z3 | the manifest *before* the current one is healed too | 6c5c |
| Z4 | the marks of the view do not go into a baseline of version 2 | 6c5c |
| Z5 | the status says when a retired slot has no second disk any more, as far as A can know | 6c5d |
| Z6 | corrections of the text | with the slices |
| cut | 6c5b, and conditions 2 and 3 of 6c5a, leave 6c5 | now |

## Findings

**Z1. Claims that a turn leaves over can stay for ever, and then all writes stop** (`TestR9D56C5LeftoverClaims`). The design says: "If the memory role had not
released a slot in 5, a later pass retires it without a new checkpoint". The code does not allow it. `Retire(K, ...)` drops the version at K as soon as a
newer one is visible, whatever claims it was given, also none. After that `MarkBacking(K)` and `Retire(K)` answer `Stale` (`retainedCut`). The rest waits
for a checkpoint at a higher K, and `due` wants 16 new slots for one.
*Steps, as the test runs them:* the delivery of the copies is behind for a while. 60 slots, the memory role has released 1 to 5. The checkpoint at 60 is proven,
and clients made 61 and 62 meanwhile. The turn retires 1 to 5. The role then releases all the others, and the next turn at 60 gets `Stale`. Seven more writes, then
`NoSpace` after slot 69, with 64 claims. No pass is due before slot 76, and `unproven` does not call the room low, since it counts from the proven cut. Nothing
changes until a restart, and a restarted A serves nothing.
*It is not far-fetched.* The capture goes on within 5 ms after a copy arrives, but the role releases only at the next step of the catch-up, up to a
second later. So a turn that comes before the release is the usual case. The stop needs about 48 claims left over: a delivery that was behind, or failed passes before.
*Cure:* a turn retires all claims at or below K or calls nothing, no mark either; then K's version stays. The pass runs the role's release itself right before
the turn. And a proven checkpoint with claims at or below its K still in the view makes a pass due, with or without new slots. The 16 slots alone must not decide any more.
*With it:* a claim left over from an earlier turn lies in an artifact that 6c4b no longer decodes. E5 then has nothing to compare with. The producer keeps the hash of
each whole claim that is not retired yet, taken when it decoded the artifact.

**Z2. The healing of the newest checkpoint works only until the store is opened again** (`TestR9D56C5DamagedStoreDoesNotReopen`). `Open` refuses a damaged current manifest, a damaged
`CURRENT` and an artifact of a wrong length. The design names this for `CURRENT` after a restart. But the same lifetime opens again too: after each `ErrUncertain`, and a
failed rename of the *healing itself* is one. *Steps:* full view, the manifest at 63 is damaged; `Publish` writes it again, and the rename fails once with an I/O error.
The next pass opens the store and gets `ErrCorrupt`, and so does every one after it, although the view has every claim and the disk works again. In the test new slots do not help either.
*Cure:* a rename that puts right bytes under their own name is not uncertain: the name has the damaged file or the right one, and both are allowed. It fails the pass and leaves
the store open. Only the rename to a *new* `CURRENT` stays uncertain. For that case the producer keeps the last known current checkpoint and gives it to the next `Open` of its lifetime.

**Z3. The manifest before the current one is part of the proof (E4), and nobody heals it** (`TestR9D56C5DamagedPredecessor`). *Steps:* full view at 63, the checkpoint at 63 is written, and the manifest
at 48 goes bad before the proof. `readBaseline` fails with "the one before it", so 63 is never proven, 49 to 63 are never retired, and no new slot can come.
D7 lists baseline, claim artifact, manifest and `CURRENT` of the current checkpoint only. *Cure:* the producer keeps the bytes of both manifests in memory, a few kB, and
puts each back under its name. Then the current manifest need not be made again either: the store has its bytes already (`Checkpoint.Object`).

**Z4. A baseline at the same cut does not have the same bytes after a mark** (`TestR9D56C5MarksChangeTheBaseline`). The JSON part of version 2 carries the view's frontiers, with `Installed` and `Durable`.
`MarkBacking(K)` changes them, so the baseline at K gets another name, and the healing "puts nothing back". The design names only a grown ledger as a cause. *When it hurts:* the marks
are made, `Retire` fails, the view stays full, and the baseline goes bad. After a full retirement the next slot heals it. *Cure:* `WithRanges` leaves the
two marks out, as it already evens out the states of the IDs. `TestCheckpointBytesAreTheSameAgain` must ask after a mark too. This changes bytes of version 2, so it comes before anybody uses the key.

**Z5. Nothing says when a retired slot has only one disk left.** See answer 3. *Cure:* the status of A gets one line: the last retired slot, and when a pass last read all copies whole up to it.
With a copy that is refused, failed or in conflict the line names the origin at once, also without a new slot. That O's disk is gone A cannot know, and the page should say so.

**Z6. The text.**
- Table 4 says that `Retire` keeps "K's version". It does so only while K is the visible cut.
- Condition 1 covers the node whose view published. After a transition *another* node becomes A: its role state never published, and 6a is not asked there, so it builds an empty view beside the data. That is so today,
  and no daemon wires it. If "the way over a transition" is to be refused, 6a's check belongs into `installChanging`.
- Kill table: a row for the healing is missing (temporary file, rename, sync: the damaged file or the right one, `CURRENT` unchanged).
- Condition 10: the list in memory needs the checkpoint's *cut* beside the ranges. `newClaims` holds the first new claim to it.
- Condition 7 names `StartCatchUp`. `ReplicationConfig.Retention` is a second way to a trim (`startRetention`) and needs the same refusal.

## The questions

1. **"Safe without 6d and 6e if condition 1 is built first": true, for the node that is A.** I looked at every use of the claims. `Close`, and through it `reset`, `build` and `Replication.Close`, is the only guard that rests on them.
   After a retirement the node closes cleanly and gives its lifetime back; the next one has a new launch, so it is not the sequencer, as after a kill. Not resting on the claims: fencing (its own flag, set before the view closes), CANCEL (queue and open slot
   only), repeated requests (the ledger has state 3), repeated results (the answers table), reads at an old cut (the published history), a late frame (`isEvidence` asks the table once the claim is gone). Lag and status
   use the ledger, not the claims. One more assumption of today does go: `due` and `unproven` take "proven" for "has room" (Z1).
2. **The order is right.** E1 is asked in the turn. E2 to E5 are read before it, and a disk that goes bad in between is no worse than one that goes bad right after. So "the turn reads no disk" is safe, and reading under
   the stream lock would hold up every client. *The cache:* the new artifact is read right after it was written, so that read practically always comes from memory and shows only that the
   right bytes were handed over. What counts for the disk is the sync. It matters little, since the frames of the slot are on two disks beside it; the page should not call E4 a proof about the platter.
3. **The loss table is right, two rows are missing.** *One file instead of a disk:* a bad frame in A's own stream. Today A's memory has it; afterwards the selection is still in the claim artifact (`Evidence.Proof`), but on the same disk.
   *A's disk fails while A runs:* today the memory of A still has everything; afterwards only O's disk has the slot. The row "A's disk" can say both. *Two disks:* true for each retired slot at the moment of the turn: O synced fragment, choice and result
   before its DURABLE, and A's copy was read. Grant and selection are on A's disk; O has the grant inside its fragment, and the selection nowhere unless its copy of A's stream has it.
   *Later nobody says it.* A bad copy at A is found only by the next pass that is due, so never on a volume without new writes. The loss of O's disk is told by nobody.
4. **Conditions 3 to 7: right, but not needed here,** see 7. If 6 is built one day: the store has one owner and `Open` takes a lock, makes directories and sweeps. A receiver that opens it beside the producer gets `ErrLocked`, and on B or C it would create one.
   It needs a read without all that, and "no store" is not "does not open". **8 holds within Z2 to Z4.** It does not collide with a sweep (only at `Open`), nor with a lease or a pass (one lock in the store, one owner of the authority lease).
   **10 holds:** the list is only a way to find the artifacts, each is still read, and it survives a new `Open`. 8 and 10 do not undo each other: 8 is for a view that still has the claims and no new slot, 10 for one with room.
5. **The hash proves that the bytes are those that were decoded before by this process, and so every check of the bytes alone.** It does not prove the place of the artifact among its neighbours or its IDs in *this* ledger; the design makes those checks again, and that list is complete
   against `EachClaim`. It also says nothing about a single claim, hence the hashes in Z1. What the producer keeps for it, up to 32,768 IDs, belongs into the reserved memory of condition 13.
6. **Order and stopping.** 6c5a alone: harmless, today `Busy` refuses the same. 6c5b alone: changes every node, also without a key. A copy that O can never fill again stays lost there, and `usable` refuses it to every reader and trim; today it goes on. 6c5c alone:
   good, and useful without the rest. 6c5d alone: safe with Z1. `FrameStore` then grows, but the volume ends at about 460 mutations; that bound falls with 6c6, so 6c5e must come before 6c6. 6c5e: fine. Claims need not go in the
   order of their slots: the next checkpoints are whole (`TestR9D56C5GapsBetweenRetired`).
7. **What can go.** *Conditions 2 to 6, so 6c5b and two thirds of 6c5a.* I asked for them in earlier reviews as conditions of 6c5; that was too early. A copy is opened once per install, in practice at the start of the daemon. A started A has a new launch and is
   not the sequencer, so it releases and retires nothing. A cut end, a lost copy and a cut own stream therefore never meet a retirement. What they protect is the answer to somebody who asks *later* how far
   a copy goes: that is 6e, 6d or `ad5`, and nobody asks today. Until then all of them fail closed and delete nothing. They become conditions of whichever comes first: 6e, a recovery that asks, or a trim.
   *Also:* making the current manifest again (Z3). *Not to cut:* the whole reading of old artifacts in each pass. It retires nothing by itself, but D6 rests on it; measure it first.

**Shorter order:** 6c4b, 6c5a (conditions 1 and 7), 6c5c, 6c5d, 6c5e.

All five tests are green with `-race`. Not done: the full suite, the lab, Z2's failed rename itself (the healing is not built; the test opens the store again as `open` does after it), 6c4b, 6c6 and 6c7.

# 6c4b

`18dfba63` against `6274bf4f`. Tests: branch `9d5-review-6c5a-tests` (`2f269c96`), `internal/normalnode/r9d56c4b_test.go`.

**Verdict: PASS, may be merged (off by default).** Y1 to Y4 are closed.

1. **The pass proves what it proved before, with one shorter look.** *Kept between passes:* for each claim artifact its range, cluster and closure, the cut before its first claim, its last cut
   and its IDs, by the hash of the bytes. No claim, no frame. *Thrown away:* with the producer, and when the store of another closure is opened. Not after `ErrUncertain`, a failed
   pass, another authority or a changed file, and that is right: the facts belong to bytes with that hash, wherever they lie. Range (with its authority), cluster and closure are
   compared before they are used, an artifact that did not decode leaves nothing, and every pass that uses an artifact reads and hashes it. What was *read* is forgotten at the start of each pass,
   and `prove` runs only inside a pass, so no proof rests on a read of an earlier one.
   *Shorter:* an old artifact that goes bad after its read, before the end of the same pass, was found by the second read; now the next pass that builds finds it. The spec says so. It matters
   little: what such a pass retires is as a rule in the new artifact, which is read after it was written.
   **For 6c5c:** a healed artifact must be announced with `Decoded.Written`, or the proof of the same pass does not read it. `putClaims` does; any other way to `Put` must too.
2. **25.4 MB holds for what a pass holds; garbage comes on top and can be several times that.**
   - *The history adds nothing.* With the store in a real directory: 6.3, 9.1 and 12.3 MB at slots 96, 192 and 288. But the measurement collects only at 5 % above what is live,
     and the world's own disks are live: up to 3.6, 7.1 and 10.6 MB of that is slack. What is left is 2 to 3 MB and does not grow.
     So the author's 17.0 and 19.6 MB are too high rather than too low.
   - *Largest claims:* a client can only create and write. The largest claim is 71 KB, for 16 KiB at any offset; the longest name gives 17 KB. Results are small, reads are no claims.
   - *Many streams:* the frames kept go by slot, at most those the view has claims for, not by stream. A stream adds one position.
   - *Garbage*, at a full ledger with 63 of the largest writes and Go's default collector: the pass allocates 490 to 700 MB in all, and the heap rose by 75 MB beside 58 MB of live test world, and by 112 beside 103.
     The rule behind it: the heap grows to about twice what is live. So in a daemon a pass costs its up to 20 MB twice, plus as much garbage as the rest of the daemon has live. No budget of A counts garbage, not only this one.
     For a guest of 2 GiB that is no danger; a memory limit for the daemon (`GOMEMLIMIT`) would bound it, and nobody sets one. A sentence in the spec would do.
3. **The same files.** 127 manifests of 12 random histories (refused commands, retirements, new producers, with and without the key) have the digest of a manifest made from whole streams, as
   6c4 made it. A run on main itself cannot be compared, since the test world draws random IDs. Claim artifacts: the same header and the same encoding, only the buffer is made in its full size; by reading. The baseline's code did not change.
4. **Yes.** An archive of version 1 is judged by the same check as before. One of version 2 needs all its claim artifacts, and a whole one has them: the rules are those of the proof. It costs one decoding of all claims for each lease,
   about 5 s near a full ledger, and that memory is not reserved. Nobody gets there: 6c5a refuses a trim beside a retirement. Whoever lifts that should reserve it.

*Y3:* right, and only a read. The status of a restarted A answers now where it gave an error; the reply says "no authority is installed".
*Without the keys:* with `all_origin_checkpoints` alone the streams are read the new way too, with the same manifests (4 of the 12 histories). Without that key none of it runs.

# 6c5a

`3f228b1d` against `18dfba63`, with the design. Tests: the same branch, `internal/daemoncli/r9d56c5a_test.go`.

**Verdict: PASS, may be merged (off by default).** Conditions 1 and 7 hold.

**His choice under Z6 is right.** Until 6e a new authority over data has only the empty view to offer, so to refuse it on every node is the only honest answer. It breaks nothing that a daemon does today:

| Case | Result |
|---|---|
| First install | passes. Until the first write the journal root has no file at all, on A, B and C; the promise store lies elsewhere |
| The same authority again, before the first write and after six, on A, B and C | passes, all three READY again, writes go on (`TestR9d56c5aTheSameAuthorityAgain`, three real daemons) |
| B or C restarted | as since 6a: the first look decides, and the second gives the same answer |
| Another authority in one lifetime | the daemon never does that; only a transition, which no daemon wires. A refused it already (`Busy`), B and C are new in it |
| Client path off | `earlier` is nil, no look |

**Condition 1.** The memory is set for every released view that published, closed or not, also after a failed install, and only `build` asks it, so the exit stays clean. Without a retirement nothing changes: a published view has claims and was held before.
**Condition 7.** Both ways to a trim are refused. The key `all_origin_retention` with `all_origin_retirement` still starts, since the daemon supplies no trim.

**V1 (small). The second look is not remembered.** `refuseEarlierData` keeps its finding, because a disk of another authority is read *whole*. The look in `installChanging` keeps nothing, so each repeat of a refused transition reads the whole
journal root again, inside the change of the authority lease, and keeps the producer out meanwhile. At a start the disk is looked at twice in a row, and if only the second look meets a read error, `installAtStart` returns it and the daemon does not start,
where the first look leaves it unready and tries again. *Cure:* one function for both, with the finding kept.

**V2 (small). A refused transition takes the running authority away.** The look comes first, but its refusal is carried out only after sessions, roles and authority are gone. So a transition that never had a chance ends A's view for this lifetime (`errHeld` or `errGone`),
and all writing until a restart, after which 6e is missing. B and C take the old authority from their file again at the next tick. It fails closed, and any failed install does the same. But this refusal is known before anything was touched: return it there and leave what runs.
Before a daemon wires a transition.

**V3 (text). The design, Z1 to Z6: all there.** Nothing was lost on the way: conditions 2 to 6 stand in `Core-client-release.md` with their cures, defaults and all six tests, and U3 with the wait of a trim. Three gaps:
- *Nobody is led there.* Whoever builds 6e starts at `Core-client-io.md`, and neither its row for 6e nor "For 6e" names the section. One link in each. The same note still says that the transition does not ask 6a; it does now.
- *A pass without a new checkpoint* (Z1: claims left over, no new slot) has no capture, and E2 and E3 name the capture as the reader. Say that such a pass reads the streams as well, or that the release's own read is enough.
- *All or none, and O = A.* The wrapper refuses claims of A's own calls. From slice 3 on one of them at or below K would stop every retirement. No case today; one sentence at "Slice 3" in "Still open".

*Without the keys nothing changes:* the look needs the client path, the refusals need `Retirement`, and `errGone` meets only what `errHeld` refused before.

The branch contains 6c4b and main as it is. My tests are green with `-race`; those of memory only mean something without it, and take most of the 2 minutes. Of the author's I ran `TestPassMemory`, two of the streams and `TestTransitionOverEarlierData`.
Not done: the full suite, the lab, a pass over 430 MB on a real disk, a transition through a daemon (V1 and V2 are from reading).

# 6c5c

`3f61e786` against main `97692a99`; the two merge without a conflict. Tests: branch `9d5-review-6c5c-tests` (`35548ce4`), `r9d56c5c_test.go` in `internal/normalnode` and `internal/checkpoint/closurestore`.

**Verdict: PASS, may be merged (off by default).** Nothing found that puts wrong bytes under a name or loses whole ones. **One decision before 6c5d: B1.** B2 and B3 are small.

**B1 (decide before 6c5d). On ZFS the healing does not start.** It wants bytes that were read and differ. ZFS checks each block and does not hand out a bad one: the read ends with an I/O error, every time. The lab's three guests are on ZFS.
*Steps* (`TestR9d56c5cReadErrorIsNeverHealed`): the view is full, its last checkpoint is published, its newest claim artifact or its baseline gives a read error. Five passes: each fails, nothing is written, the next write gets `NoSpace`. That is D7 again, and only a restart ends it, after which nothing is served before 6e.
No step backwards, main does the same; and with a newer slot the next checkpoint cures it. After a full retirement the list from memory helps here too, since it asks for no reason (`remembered`).
But 6c5d counts on "a damaged newest checkpoint is healed", and on this disk it is not. *Cure:* the reason "a read error is no proof" protects nothing where the name fixes the content. The right bytes under such a name are right whether the old ones were bad or not.
So for artifacts and manifests: if the same file fails to be read in, say, three passes in a row, write it again as for damage, with "nothing kept" in the log. Not for `CURRENT`, whose name fixes nothing. Or decide to leave it, and say in the spec that on ZFS the healing covers only what ZFS did not notice.

**B2 (small). The copies have no bound.** They are kept once for each *different* damage. If the path to the disk gives other bytes at each read, each pass finds a new damage in the same whole file: 20 passes, 20 copies of 820 KB (`TestR9d56c5cCopiesWithoutEnd`).
Such a pass does not count as one that wrote, so its pause does not double, and with a full view it runs every 2 s: about 1.5 GB an hour, on the disk that the journals share, and nothing removes them. *Cure:* at most a few copies for each name, or set `wrote` when something was healed; best both.

**B3 (text). A whole pointer of another cluster or closure is written over** (`TestR9d56c5cPointerOfAnotherClosure`), while the spec says that a whole one stays if it names a checkpoint that this lifetime does not know. No harm: the directory belongs to one closure and is locked, and the copy keeps it. One sentence.

**The questions**

1. *Whole bytes replaced, or wrong ones put in place?* No. What is written is hashed first: `Put` names it by its hash, `putAgain` wants the very artifact, manifests are bytes that were verified under that digest. A short read is an error and no damage.
   A read that lies once can replace whole bytes, but by the same ones. A file of another closure or authority under the name is damage like any other, since the name is the hash. Two stores: the directory's lock. Healed twice: the same. *Z4:* other bytes are refused before anything is written.
   `TestR9d56c5cRandomDamage`: 12 histories of 14 rounds, one to all files of the newest checkpoint damaged at once (a bit, cut off, longer, the whole bytes of another file), beside failed steps, uncertain renames, new slots and full retirements. 205 files healed; no file ever had bytes other than its first ones or the damage; each round ended proven, and a reader found it whole.
2. *Each step.* The author's `TestHealingFailureAtEveryStep` covers each step with failure and crash; mine adds failed steps with several files damaged. A full disk: the right bytes are spooled first, so it fails before the file is touched, and the copy may fail without harm. `sweep` takes only `tmp-`; a copy gets its name only when it is synced; another damage gets another copy.
   In the same lifetime the store opens after each, and `CURRENT` names what was proven, or the checkpoint before if nobody can tell. A crash ends the lifetime, see 4.
3. *The list from memory* cannot be stale: it is bound to the digest of the manifest, comes only from a baseline that was read and verified or from this producer's own publication, and goes with another closure. A new producer has none. Every artifact in it is read, held to its hash, to the chain, to the cut and to the IDs.
4. *Shut after a restart: is it said?* In the design and the spec, yes; to the operator, no. After a restart A refuses its authority for the data on its disk (6a), its producer never runs, and nobody opens the store, so neither log nor status says that it is damaged. For 6c5d it does not matter: a restarted A serves nothing.
   **For 6e it does:** there one bad bit in `CURRENT` or in the manifest keeps everything shut, though the manifests form a chain that could be followed. A line for 6e, and `ReadCurrent` could report it at the start.
5. *The changed tests.* Each change is the decided behaviour. `TestR9d56c4RestoreIsTheLiveView` leaves the marks out and wants none in the restored view (Z4). In `d42104e4`: `TestR9D56C5MarksChangeTheBaseline` is turned round (Z4); `TestR9D56C5DamagedStoreDoesNotReopen` and `TestClaimsBehindADamagedManifest` show the healing first and
   the old refusal after a restart. `TestTransitionOverEarlierData` wants the old authority to stay (V2). Nothing is unchecked now that was checked before.
6. *V1, V2.* Closed. A finding is kept whoever asked; a read error only in the second look leaves the daemon running and unready, at the start and at a later tick. A refusal comes before the lock and before anything changes: authority, sessions, view and readiness stay.
   That the old authority goes on after a refused I3 is right: what stops it is its promise, and I3 never was that fence. The three real daemons of `TestR9d56c5aTheSameAuthorityAgain` still pass.
7. *Without the key* nothing changes, by reading. `Open` has no healer: the same reads, in the same order, the same refusals; only the text for a wrong mode or size is split. `Put` and `Publish` compare and refuse as before. V1 and V2 work with the client path alone, as 6c5a did. With the key the bytes of version 2 are those of main, since nobody sets a mark yet.

**Is it a sound base for 6c5d?** Yes, with B1 decided first, either way. And three things that 6c5d must not take for granted:
- "Proven" is what an *earlier* pass found. `due` does not read a proven checkpoint again, so a pass that retires must read it itself (E4), also one without a new checkpoint.
- Once claims are retired, nobody can make their artifact again. A bad newest one then ends publishing, as a bad old one does. Decided, but from 6c5d on it is the common case.
- The healing wants the cut that the view still has. Heal before the turn, never after it.

Mine are green with `-race`; the branch has 4 of the 12 histories, to stay short. Not done: the full suite, the lab, a real ZFS error (B1 injects one), a transition through a daemon.

# 6c5c2

`6132cadd` against main `2a3dd6b6`. Tests: branch `9d5-review-6c5c2-tests` (`32f3cfa2`), `internal/checkpoint/closurestore/r9d56c5c2_test.go`.

**Verdict: PASS, may be merged.** B1 to B3 are closed, and nothing blocks. 6c5d can be built on it.

**C1 (small). A healed file inherits the count of the old one.** `mend` does not clear it after the rename. So one failed read of the *new* file, in the proof of the same pass or in the next, is `ErrUnreadable` at once, and it is written again without three passes (`TestR9d56c5c2HealedFileInheritsTheCount`).
The bytes are right each time and the copies are bounded, so nothing is lost. But on a disk that gives `EIO` for everything a full view then writes the file up to twice in a pass, every 2 s, instead of once in three passes. *Cure:* delete the count when the rename is done.

**C2 (text or one condition). A publication writes over an unknown pointer.** The spec says that a whole pointer which names a checkpoint that this lifetime does not know "stays and is refused, by a publication too". `Publish` asks only for another cluster or closure (`TestR9d56c5c2PublishOverAnUnknownPointer`).
Nobody can put one there while the store is locked, so the sentence is the easier cure.

1. *The errors.* Right. OpenZFS turns a bad checksum into `EIO` in `zfs_read` on both systems; `EBADE` (Linux) and `EINTEGRITY` (FreeBSD) are its own names for it and harmless extras. The value is compared, not the text. `EINTR`, a full table, a closed file, a canceled context and `ENXIO` (a device that is gone) do not count, nor does an open that fails.
   A sound file on a disk that fails for a while can give `EIO` too; then the right bytes replace the right bytes. The packages pass `go vet` for FreeBSD. *Limit, stated in the spec:* if ZFS cannot give the file's own metadata, the open fails and nothing is healed. ZFS keeps that twice, so it is rare.
2. *The count.* Three passes: many reads in one pass count once, a whole read ends it, each file has its own. It **does** go over to a store that is opened again in the same process. That is right: the open itself reads the manifest, and would never reach three otherwise. An open is one pass, not two.
   A new process and another closure start at zero. "In a row" means the passes that read the file; one that did not read it does not count either way.
3. *A read error in the check of the new bytes:* not proven, and healed again, see C1. Nothing rests on it.
4. *A kill at each step.* The author's test has all six steps, with loss of names; I read it and add nothing. A second link that a crash left is taken back at the next healing open, before anything is read.
   *For 6e:* `ReadCurrent` and a plain `Open` do not do that and refuse the file for its two links.
5. *Copies of an earlier lifetime* count, of both kinds, and none is deleted (`TestR9d56c5c2CopiesOfAnEarlierLifetime`). So four old ones mean that no new damage is kept, only logged, until somebody moves them away. The spec says so.
6. *Without the key* nothing is counted, healed or linked. **Not unchanged:** `Publish` now reads `CURRENT` first, and refuses if it is of another closure, where main wrote over it. That is B3 as decided; any other pointer, also one that cannot be read, is replaced as before.

Mine are green with `-race`. Not done: the full suite, the lab, a real ZFS error, a run on FreeBSD.

# 6c5d

`ea010159` against main `f9db7dc6`. Tests: branch `9d5-review-6c5d-tests` (`668158fd`): `internal/normalnode/r9d56c5d_test.go`, `r9d56c5d_after_test.go`, `internal/checkpoint/closurestore/r9d56c5d_test.go`.

**Verdict: PASS, may be merged, off by default.** I could not break "on O's and on A's disk at the moment the claim goes, and recoverable from the files afterwards". Two small findings, neither blocks.

**S1 (small). The status says `OK` in two cases in which A knows better** (`TestR9d56c5dStatusTooGood` holds what it says today).
- *No copy at all.* Slots 1 to 4 are retired. A new catch-up round (one begins with each install, also of the same authority) opens the copies from the disk and finds none. Each pass then fails in `gather`: "the inventory has no stream of admitted node …". But `complete()` comes before `copiesRead`, and `Refused` skips a stream without a source and without an error.
  The status stays `OK`, `through` 4, `refused` empty, while those slots are on the origins' disks alone. Only `copies_read` gets old. *Cure:* give the error of `gather`, for a stream that the checkpoint covers, to `copiesRead` too.
- *Damage beside a turn that goes through.* The release right before the turn finds a damaged frame of slot 5, the turn takes 1 to 4. `retire` looks at `err == nil` before `damage`, so the damage is dropped and the pass counts as good. No retired slot is touched: slot 5 keeps its claim and stays in the memory role, and the catch-up's own release logs it. *Cure:* note the damage in both cases.

**S2 (rule). Two tests are gone without a replacement.** `closurestore/r9d56c5c2_test.go` was deleted whole. Its first test showed C1 and had to go. The other two hold behaviour that nobody changed: a publication over an unknown pointer (now what the spec says), and the bound on copies of an earlier lifetime. I found no other test for either.
Both pass unchanged on `ea010159`; they are back on my branch under new names. "No test is deleted or weakened": please take them.

1. *The turn relies on nothing older than its pass.* By reading: `p.back` is emptied at the start of a pass and of each proof, and filled only by a whole read from the disk. The digest is compared again under A's stream lock, so a heal, a failed publication, a reopened store or another checkpoint in between keeps the claims. Another authority is stopped by the generation before the lock and by the fence inside it.
   Frames count only when the cursor over the files gave them in this pass; `Holds` reads files too. The frame store in memory gives only the *names* behind a choice, never the proof that a frame is there. Each pass has read A's own stream beyond every acceptance that it needs, so nothing waits for ever either.
2. *Every disk can fail.* `TestR9d56c5dEveryDiskAlone`: one counter over the steps of five disks (journals of A, O and B, A's copies, A's store); single failures, a full disk, failed syncs; the power goes everywhere at one step, in the middle of a pass or not, with random loss of data and names. Then each disk is read alone, file by file, without the code that wrote it, against what went over the wire.
   400 histories with `-race`: 5299 slots, 3165 retired, 109 power losses within a step, 227 disks with a failure. Every frame of every retired slot is on O's disk alone and on A's copy alone, A's own frames are on its journal, the claim is whole in the newest checkpoint, and each acknowledged write is there once and in order.
   *It can fail:* with a sync that lies it reports lost frames, with a turn that takes half of the claims it reports the hole. *What it does not reach:* a turn that is kept back by the memory role never came up (0 in 400). For that I rest on the author's tests, which I read.
3. *All or none.* Yes. `Store.Retire` checks everything before it changes anything. A turn stopped at each question for its context, also between its two marks and the retirement, left all four claims, and the next pass took them, at the same cut or a later one (`TestR9d56c5dStoppedInsideTheTurn`). The marks alone do no harm: no baseline has them.
   The version at K stays while a claim up to K does; the visible, the selected and the pinned ones stay always. A reader at an old cut is by reading and by the author's test.
4. *After it.* C's 22 messages again, and a CANCEL for each operation (`TestR9d56c5dEverythingAgain`): the same answers as to the same repeats before the retirement, three acceptances with PUBLISHED and three CANCEL replies. A repeated REQUEST, fragment or choice gets no answer, before and after. I repeated C's messages, not B's. No slot, claim, ledger entry or frame of A's comes of it.
   A view full to its last claim is emptied by one pass without a new slot, and both write on. A full ledger still refuses new writes, and all its claims retire. After the last claim A exits cleanly, a second view is refused (`errGone`; `errHeld` while a claim is left), and a producer that is still there changes no file.
5. *Nothing ordinary contradicts.* The claim's hash and the hash of the files are taken from the same encoding on both sides. Ten kinds of names (bytes that are no UTF-8, both forms of an accent, control characters, 255 bytes) and a file with all byte values and a hole go through, and the checkpoint has the exact name. A slot without effect goes through as well. In the 400 histories a contradiction ends the test; there was none.
6. *The status:* S1. The rest is true when it is said. Damage that nobody has read yet is not in it; the text says so.
7. *10 s against 50 ms: only slowness.* I ran `TestRetirementModel` with 50 ms and `-race`: 16 of 48 seeds failed, each only with "the durable copy of origin … ends at n, before m", which the model's list of known errors lacks. No judge complained, all 599 slots retired, and the next pass went through. The daemon waits 10 s as well. No order is assumed.
8. *C1 and C2 are closed.* The count ends when the rename is durable, before the new file is read, and `TestHealedFileIsCountedAnew` holds it for three kinds of files. The spec's sentence is now what `Publish` does.
9. *The key.* Off: no trust, no retirement, no mark, no status line, and every claim stays. Alone, without `all_origin_checkpoints`: the configuration is refused. Taken away over a store with claims that passes retired: no file changes, the error and the status name the key; given back, the next pass goes on where it was (`TestR9d56c5dKeyAwayAndBack`).
   In a real daemon that takes a restart, and then A refuses its authority over its data (6a) before any of this.
10. *Older tests:* S2. Every other change is the decided behaviour. The judges take the claims that the view once had, since it no longer has them, and `onTwoDisks` judges each frame instead of a count. The three daemons now write past 63. The checks of refused copies are stricter than before.

Mine are green with `-race`; the branch has 100 of the 400 histories, about 30 s. `go vet` is clean, for FreeBSD too. Not done: the full suite, the lab, a real power loss, a run on FreeBSD.

# 6c5e

`f1ff1dbc` (with S1, `befdb5fd`) against main `2dabd84a`. Tests: branch `9d5-review-6c5e-tests` (`b6a27ca2`): `internal/normalnode/r9d56c5e_test.go`.

**Verdict: PASS, may be merged (off by default).** No frame goes that anything still needs, and no operation is done twice. **L1 before a guest writes through this path** (no daemon connects the client path to the NFS front yet). L2 is small.

**L1. "Later" does not always become `NoSpace`, and nobody is told** (`TestR9d56c5eLaterWithoutEnd` holds what happens today).
A pass whose turn keeps the claims (`errKept`) counts as a good one: `failure()` is nil, and `looked` is not set. If the reason for keeping stays, so does the answer. Steps:

1. The view is full, and A's copy has every frame of its slots.
2. After them A's copy of B has a gap: a later frame came, the one before it did not. B does not come back.
3. Each pass reads the copy whole up to K and is good. The release takes no word of a copy with a gap (`ErrNotYet`), so the memory role keeps B's slot, and the turn takes nothing.

Ten passes in a row: `Unavailable` each time, no claim gone. `retirement` says `OK`, `last_pass` is empty, `refused` is empty, and the producer reports nothing. Only `obs.Kept` in memory knows ("the memory role still holds slot 2"). Once the missing frame came, one pass made room.
For an NFS client `Unavailable` is JUKEBOX: it tries again without end, so the guest hangs where it got "no space" before this slice.
It is rare: in order on one connection there is no gap, so A's copy must have lost frames that its checkpoint covers, and the origin must be gone as well. By reading, the catch-up then logs once that a frame was not taken; that line says nothing of the full view. The other lasting reasons for `errKept` (an answer that is not whole, a choice not at hand) I found only by injection.
*Cure:* bound it, for instance `NoSpace` once passes over the same newest slot kept the claims for a few intervals; and name the reason of the last kept turn in the status in any case.

**L2 (small). The six older checks should say which answer.** I ran all of them and printed the code: each gets `Unavailable`, every time, since a producer with the key is there and no pass has seen the full view. `Unavailable` is also what a lost session or a late slot holder gives, so `refusedAsFull` can take such a failure for a full view and measure or heal a view that is not full. *Cure:* want exactly `Unavailable` there, as `TestR9D56C5LeftoverClaims` does.

The questions:

1. *Can a needed frame go?* No. Only slots below K go, only after a turn that went through, only by the exact hash that this pass read. A slot in work or selected is above K; K's own frames stay; a pass that failed, was given up or kept its claims forgets nothing.
   His claim holds: I went through every use of the store. `Machine.Resend` has the bytes of the slot under way; delivery to B and C and the start read journals; `isEvidence` takes a missing frame for evidence. A repeat that puts a frame back during a pass is collected by the next one. Transition and transfer get `Unavailable`; no daemon wires them.
   A frame that is on no disk stays for ever. That is right, and there is little of it.
2. *The DURABLE that waits.* An honest origin does not get there. For a retired slot its result is on A's disk, so the origin is at "resulted" and sends only the result again, which the answers table serves. `TestR9d56c5eOriginReturnsAfterForgetting`: C loses its session at each of the 13 messages of its write, B goes on, a pass runs, C comes back three times. In three of the cuts C's slot was in doubt and its frames gone. The last session always lived, no DURABLE waited, the slot ended once, and C wrote on. More than 64 lone DURABLE end a session, as before; only an origin that breaks the rules sends them.
3. *His departure is right.* The ledger is asked first in the plan: a CREATE that was done hears `Stale` at a full view, before a pass, after a failed one and once its claim retired; a new ID hears `Exists`, `Unavailable` or `NoSpace` (`TestR9d56c5eRepeatedCreate`).
   Twice, or `NoSpace` for one that took effect: no. Both answers come before a grant, and a mutation in doubt gets `IO`. The client sends nothing a second time; a try after "later" is a new operation, and the first left nothing.
   One hole of the same kind is older: behind a slot that is open for too long, a finished operation sent again hears `Unavailable`, not `Stale` (`refuseBehind`, slice 2a; `TestR9d56c5eRepeatBehindALateHolder`). Nothing sends one twice today. Whoever adds that must change it.
4. *Each way a pass can end.* Failed, contradiction, key missing, closed, no producer: `NoSpace`. Hanging, also while it waits for the authority: `NoSpace` after 30 s. A good pass that made no room: `NoSpace`. Kept: "later" without a bound, L1.
   In between the client sees JUKEBOX, with the defaults for up to a minute after a kept pass, since the same newest slot presses only once. A pass that fails for a moment, such as a copy ten seconds behind, gives the guest a real "no space" until the next good one. That is as decided, but a program in the guest may give up on it.
5. *The older checks:* L2.
6. *S1 and `last_pass`.* Both cases of S1 now warn. `last_pass` stays during the next try, goes with a good pass, and says so when a pass is late or the producer closed. Not true enough in one case: a turn that keeps its claims is in no line (L1). While a new catch-up round still opens its copies the warning can come too early, which is the safe side. `ends` is in memory only, like the claims.
7. *Key off.* The same answers: C's messages again, in order, backwards and changed, after a loss at each of 14 messages, give the same 45 transcripts on main and here (kinds, errors, and whether the bytes were sent before; not the raw bytes). A full view is `NoSpace` at the same mutation. By reading, only two fields are kept in addition.

Mine are green with `-race`, about 50 s. `go vet` is clean, for FreeBSD too. Not done: the full suite, the lab, a run with a real NFS client, a run on FreeBSD.

# 6c6

`00bc1fdc` against `9d5-6c5e` (`f1ff1dbc`). Tests: branch `9d5-review-6c6-tests` (`cf4b79df`): `internal/normalnode/r9d56c6_test.go`.

**Verdict: PASS, may be merged (off by default).** I found no concrete failure. The cures of L1, L2 and `refuseBehind` hold. P1 and P2 block nothing.

**P1 (before the key is offered). A healthy pass over a long history can count as late.** A pass that runs for more than 30 s (`clientPassLimit`) is reported as late, and from then until it ends a full view answers `NoSpace`, though this very pass will make room (`tellLate`, `makesRoom`).
I measured 0.30 ms a slot (slots 400 to 1,200, small writes, disks in memory), so 10 s at 32,768: his number is right here. The margin is a factor of three. A slower machine or disk uses it up, and then every pass near the end of the ledger does this. Nothing is lost, and the answer ends with the pass.
*Cure:* measure it on the lab with the 440 GB that the design already names; if it is near 30 s, let the limit grow with the history, or count a pass as late only when it makes no progress.

**P2 (one sentence of the design).** "Neither publishes over it" is true of the older software, but not because it does not know version 3. I gave it (`f1ff1dbc`, without the key) a store of version 3 in a test where both have the same authority and the view has every claim from slot 1: it took the checkpoint for a damaged one and published version 1 over it. With the key it refused there.
No daemon gets into this state. An authority names the incarnation of its sequencer, so a later process has another one, and `gather` refuses the store by its lineage (by reading). *Cure:* name that reason in the sentence, since whoever lets a view continue an earlier lineage loses the protection.

The questions:

1. *Volumes without the key, and single-server ones.* The same. One history of 45 operations on a local store, in both checkouts: the same image and the same 8 files, byte for byte, and the same answers to six bad catalogs. Each software reads the other's stores of versions 1 and 2, with and without the key, with the same result; client IDs are random, so I did not compare those bytes.
   Shared functions: `uniqueJSON` now flattens embedded structs, and the only one is `flooredWire`. `catalogImage` now shows the floor of a trimmed local store, but `Export` refuses such a store before that, and the projection has the image's own floor. No decision differs.
2. *Who can ask for a receipt that is gone.*
   - A repeat, on the same session or a new one: every message that C ever sent, twice, and a CANCEL for each operation. A says word for word what it said before the retirement; no slot, no ledger entry, no byte changes.
   - `Restore`: each operation up to K and after it, at its own position and at the next one, gets `Stale`.
   - A restart of A starts empty under another authority, and no transition reads these images (by reading).
   - The storage core's own replay never meets a floor: `Open`, `Restore` and `EncodeImage` refuse one before they write.
   - The NFS client's retry becomes a new operation, as before; nothing here sends an old ID again. Not run with a real client.
3. *Image and claims.* Always joined. With a volume filled up into the room of the receipts, A was killed at every step of the next pass, and in a second run each step failed alone. In 60 histories in which every disk of the cluster fails, and in 12 with random restarts and failed passes, the checkpoint left on the disk was restored and every later write replayed; where A had no slot open, the files are A's. Without `ForgetReceipts` this fails with `NO_SPACE`, so the test sees D3.
   A checkpoint with a floor is healed to the same bytes. A slot without an effect has no position, and the check allows for it.
4. *Versions.* One store with 1, 2 and 3: each is read, 2 and 3 are restored and replayed. Without the key nothing is written over version 3, whole or damaged, and the claims stay. With the key back a whole one goes on. A damaged one stops a new producer for good, without a loss: only the lifetime that published knows its list, as in 6c5c. For older software see P2.
5. *The bounds.* At 63 claims "later", and one pass makes room, at three heights of the floor. At the last entry of the ledger `NoSpace`, also after a pass that retires everything: for good, and the checkpoint there can be restored. A volume with only the newest receipts in the way says `NoSpace`, and takes the write once they left. That is as he decided and wrote down.
6. *The cures.* **L1:** the fifth kept pass over one slot gives `NoSpace`. Failed passes in between neither reset nor hasten the count, and one good turn clears the answer and the status. The status warns from the first one. **L2:** the older checks want exactly `Unavailable`. **`refuseBehind`:** 20 repeats of a finished operation among 40 writes of B and C each hear `Stale`, take no place, and hold up nobody. Without the key the order is as before.
   *The two older tests:* the change is right in both. A turn that keeps claims is no longer `OK`; and in the model without copies the memory role always holds the slots, so `errKept` is the expected end there, and only that error is let through.
7. *The cost.* This slice adds nothing that I can measure (297 ms before, 302 now, at slot 320 with the largest writes). A pass holds up neither writes nor answers: with a pass slowed to 0.7 s, 88 writes beside it took 9 ms, at most 15, against 9 and 12 alone. What a client feels is only a full view that waits for the pass, and P1.

A correction to my 6c5d review: the simulated network drops a second REQUEST, so my repeats there never reached A with one. They do now, before and after the retirement, and the answers are the same.

Mine are green, with `-race` too; there the kills at every step take about two minutes, and one count that asked for too many checkpoints with a floor was lowered. `go vet` is clean, for FreeBSD too. Not done: the full suite, the lab, a history near the full ledger, a real disk under the cost, a real NFS client, a run on FreeBSD.
