**PASS with conditions for the merge** of `d41af642`: name L1 and L2 in the design, or
cure them. Neither is a wrong answer or a lost write, and everything is off by default.

# Review of 9d5, slice 2a, with 1d5 merged in

Independent review, report only. Drop this file at the merge. Reviewed:
`origin/main...origin/9d5-slot-loss` (base `fb2ed780`). No product code was changed. The
reviewer's tests are on `9d5-review-tests-2a`.

Roles: A sequencer, B owner partner, C the third node, O the origin of a write. The
**holder** is the origin of the one granted slot.

## Findings

None blocks this merge.

**L1. A request that waits for room in A's journal stops all writers without a bound.**
The design bounds the wait behind a *granted* slot. A request at the head that finds A's
journal full has no grant, so `Holder()` reports nothing, nobody is refused, and
`SlotWait` says nothing.

- *Reproduce:* `TestR9d5BehindARequestWithoutRoom`. A's journal refuses new work, C writes,
  B writes behind it. After 20 times `slotHolderWait` both calls still wait and A's
  status is empty. With room again both succeed by themselves.
- *How likely:* shown in the simulated network with a journal that says "no room", not in
  a daemon. The key needs retention, whose reserve refuses new work before the journal is
  full, and that may last while another node is away.
- *Condition:* add it to "Still open". A cure could deny what waits for room for longer
  than `slotHolderWait` as well: it was never granted either.

**L2. "Reads go on" is not true while a message of A hangs in a connection.** A has one
worker for all sessions. While its grant to C hangs, B's read waits too.

- *Reproduce:* `TestR9d5HungGrantMakesOthersWait`. B's read was answered after 1.00 times
  `slotHolderWait`, 3 of 3. In production that is 5 s, the same as the read limit, so
  the read can fail with `Unavailable`. B's write was refused after 1.07 to 1.17 times
  the wait, as the design says.
- It happens once per lost connection, and only when the socket's buffers are full.
- *Condition:* one sentence in the design. A send limit below the read limit would help.

**L3. A clean stop without a session leaves the slot open (by reading).** The table says
that after a clean stop the others go on. `drain` returns at once if the session with A
is away at that moment, and the dial loop has ended, so nobody brings it back. The
comment in `client.go` says so, the design does not. Worth half a sentence.

**L4. Rules that no author test holds:** see the mutants. The useful one is S6b, a repeated
COMMIT whose selection failed the first time: `TestR9d5AcceptedButNotSelected`.

## The questions

**1. Can a slot be freed while the COMMIT is or can become durable? No.** Nothing at A ends
a granted slot by itself. `DenyQueued`, `Withdraw` and `cancel` touch only requests
without a grant; the only way out is the holder's own choice and result.

| Case | Result |
|---|---|
| Late and repeated frames on a new session | the original acceptance and certificate; no second slot |
| REQUEST lost or queued | cancelled, never sent again; a grant that comes all the same is declined |
| A installs the same authority while the slot is open, at each of 13 messages | O returns, the slot ends, one effect at most |
| Holder restarted | another launch: no session, and the slot stays (named) |
| A restarted, or another authority (by reading) | hash or launch differ, so O stays gated and its old frames are refused |

No run showed two writers in a slot, a reordering, a lost acknowledged write or a stale
read. A write in doubt that took effect always lay before every write that was given
after its answer (checked for every pair).

**2. PUBLISHED that cannot be sent.** Freeing the slot is right: the view has changed and all
proofs were held before.

| | believes | after its restart |
|---|---|---|
| Holder O | in doubt; its caller has `IO`. It resends its result and gets PUBLISHED | new launch: its journal has COMMIT and result, no daemon shows them (named) |
| A | published; the slot is free. The kept message is in memory only | the message is gone, and O stays gated until a new authority |
| B | sees the write in reads and builds on it | nothing changes for the write |

Nobody is told anything false in any of these states.

**3. Are resent frames idempotent? Yes.** `TestR9d5EverythingAgain` sends all of C's frames
and DURABLEs again on a new session, after two more slots, so at another sequence of A:
no change, and the session lives. O resends from memory, not from its journal, so a
trim cannot take the frames away (by reading). Nothing is retired yet.

**4. Not behind the key.** `all_origin` is still off by default, and the default daemon
starts no replication loop, so it does not reach the changed code (by reading). With
`all_origin` alone:

- An origin with nothing in doubt goes on after its session; with something in doubt it
  stays gated, as before. The rules of the 1d5 review still hold.
- F3, F4, F5 and F6 are cured, by reading: a request that surely did not leave is taken
  back, the gate is read without the origin's lock, a denial gives its room back, and a
  REQUEST is not sent twice. `ErrNotSent` is given only when nothing was written.
- F1 stays without the key and is named.

**5. Liveness.** Not named: L1, L2, L3. The numbers are sensible: 5.5 s is well below the
30 s session timeout, so the others are answered long before A notices a dead holder.
An NFS client would see JUKEBOX for a refused write and try again. The holder's own
write ends as `IO` once its session has ended, up to 30 s for a dead peer; that is
named as open before slice 5.

**6. The removed "stays gated" tests.** They pinned a known gap, not a safety rule. What
mattered in them is still held: an origin in doubt stays gated until an install
(`TestSessionReturnInDoubt`), and a restart returns nothing. Mutant T3 (resume also
without the key) and T4 (lift any gate) are killed.

**7. Models.** No violation, all with `-race`:

- *Two losses at once, and losses during the return:* 600 seeds (`TestR9d5TwoLosses`,
  worlds 10000 to 10599). Even seeds lose both sessions of A. Each return is lost again
  1 to 3 times at a random message. 2710 lost sessions; 3664 writes done, 1382 in doubt
  (558 of them applied), 6019 calls refused, 9335 reads. It uses the author's judge plus
  the order check of question 1.
- *Every pair:* the first session lost at message 1 to 13, the return at message 1 to
  14: 182 cases, 154 applied once, 28 without effect.

## Real daemons over loopback

| Test | Slice 1 | Now |
|---|---|---|
| C stops while B and C write | B hangs in 4 of 12 | B goes on in 12 of 12 |
| C stops, B idle | B hangs in 12 of 12 | B goes on in 12 of 12 |
| Only C writes, then a pause | refused afterwards | goes on, 3 of 3 |
| 8 rounds of cuts under load | not run | one `IO` each, the longest call 65 ms, both go on |

## Mutants

35, through a build overlay. The author's tests kill 22, among them no kept PUBLISHED, no new
grant after CANCEL, GRANTED taken as withdrawn, no cut check and no answer resent. My tests
kill two more: S6b, and no dispatch while no slot is open (S8). These 11 survive:

| Survivor | By reading |
|---|---|
| a new request waits for the next look instead of being refused at once; a refusal also for the next slot, until the next look | up to 0.5 s of delay or of needless refusal |
| an error of the repeated step is ignored | the next message fails, or O asks again |
| resume before READY; `Away` first; the bound session; the hash | another check covers each |
| closed operations resent; WITHDRAWN beside a grant | no effect, or cannot happen in order |
| a DECLINE that had no room is not tried again | needs a full journal at O |
| `DenyQueued` stops at the first error | delays the others by one look. Worth a test |

## Not run

The full suites, the author's daemon tests, the lab, FreeBSD, SIGKILL and power loss, a
daemon with a full journal, and the real 30 s timeout. The author's tests of `origin` and
`sequencer` and the client, holder, role and carrier tests of `normalnode` ran only as the
baseline of the mutants, and passed.
