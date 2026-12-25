# Review of ad5, T6: the stopped session and the takeover session

Independent safety review of 2026-12-25. It continues `REVIEW-ad5-t5-2.md`, which is full;
findings go on from 31 and conditions from C31. Report only: no product code or text changed.
Tests: branch `ad5-review-t6-tests`, `review_t6_4_test.go` and `review_t6_4_off_test.go` in
`internal/transport`, `review_t6_4_test.go` in `internal/normalnode`. A test with "Shows" in its
name passes while its finding is open.

| Part | What | Verdict |
|---|---|---|
| 1 | `ad5-t6-3`, 94e5e859 against e3fae822 | **PASS** |
| 2 | `ad5-t6-4`, 1745852b, step 4 | **PASS with one condition**, C31, due with step 6 |

| Condition | Due | State |
|---|---|---|
| C26, the floor of every volume | before step 4 | **met** |
| C27, another install error reaches the status; the flaky test | before step 4 | **met** |
| C28, C29, C30 | step 6 (C29 with the change that first stores a `D3`) | open; they stand in part 12 |
| **C31**, an emergency shuts out the takeover session too | **step 6, before a daemon answers any ask** | new |

## Part 1: 94e5e859, runs in every daemon

**Can two live control sessions exist? No.** There is one entry per peer, and both the greeting
check and the install refuse while its control connection lives. The new code removes the entry
only if that connection has stopped; stopping is final and closes the socket. Removing the entry
and stopping its live and bulk connections happen under one lock.
Attack: both sides dial, stop and dial again without pause for three seconds, with slow writers,
takeover sessions and new pins in between, while the whole table is checked under the lock again
and again. Four runs with the race detector, 893 control sessions in the one that I counted:
never two, and never a connection without its session. Afterwards a new session came up and stayed.

**Can the end of an old one take the new one with it? No.** The late end compares the connection,
not the peer. The end of a session stops only connections with that session's ID, and dials of
live and bulk connections; the dial of the next control session is spared. A live connection of
the old session that is still in its handshake is no longer stopped at once, but its install
compares the session ID and refuses. A revocation, a new pin and a new registry still end
everything, also a control dial.

**Can a frame of the old one be taken for the new one's? No.** Attack: a frame is read from the
socket and waits for its reader; its session stops, the next one is installed, and only then
somebody reads. The old connection gave nothing in 50 tries and sent nothing; the new one gave
its own frame only. The same if the peer gives both sessions the same ID.

**C26.** Attack: three volumes, and each read of a grant is answered by chance: away, denied,
damaged, no grant, a grant that does not close the authority, one far above it. 40 runs: 18 installed, 22 closed
and complete. A node installed only in a pass in which all three volumes were answered, never
after a grant above its authority, and `COMPLETE` was only said when each floor was known. From
reading: every error of `Startup` that is dropped here is either kept by the store, which then
refuses, or is that of the read, which is kept.

**C27.** Such an error is told as `OTHER` with its text. My test of finding 28 is in the branch,
turned round. I did not repeat the author's 1,000 runs of the flaky test.

*Not new, for information:* a session's binding at the Authorizer happens outside the transport's
lock. If the handshake of a session that has just stopped is held up exactly there, its late
binding can drop that of the next session. That one is then refused and dialled again; it gives no
right. It was so before this change. From reading, not run.

## Part 2: 1745852b, the takeover session, key off

### Finding 31: the emergency's exclusion of a peer does not hold here

- **What.** The emergency gate shuts a peer out by a **pin** that no launch has
  (`gate.BarredIncarnation`, set through `ExpectIncarnation`). It uses `Revoke` only if that
  fails. The takeover session looks at no pin and is not ended by a new one.
- **Steps.** Node 3 has the key. Its gate bars node 2. Node 2's normal greeting is refused. Its
  takeover session of before goes on and carries asks, and a new one opens.
  `TestReviewT64ShowsABarredPeerGetsIn`.
- **What it costs today: nothing.** No daemon reads an ask, and the session gives no right.
- **What the text misses.** Part 12 says for step 6 that the gate sits in the Authorizer and does
  not see this session. That is only half: the gate's second means, the pin, is skipped too.
  Whoever reads the note may think that a barred peer at least cannot connect.
- **C31, due with step 6, before a daemon answers any ask:** a node in an active emergency, or whose
  gate denies all, answers no step and says so by a name; for all four steps, for a session that was
  there before, and for stored answers too, or the text says why those may go out. Part 12 names the
  pin beside the Authorizer. A test uses the real gate, not only a pin set by hand.

### Finding 32, a note: an older greeting can replace a newer session

A greeting whose confirmation is read late takes the place of the session that was opened after
it, also if it is that of an older launch at the same address
(`TestReviewT64ShowsAnOlderGreetingReplacesTheNewer`). The good session ends, and the asker opens
a new one. It costs a repeat and no safety, and the rule "it replaces when its handshake is
complete" allows it. It needs a dial that was given up in its last step. **No condition.** For step 7:
a session that ends just after it was opened is an ordinary case. If it is to go away: replace
only a session whose connection was accepted earlier.

### The questions

- **Places (`placeLocked`).** An address that belongs to no admitted node is closed at once and never
  becomes a connection of the endpoint. There is no certificate in this protocol: the address in
  the registry is what admits, as before. Attack: one admitted node opens silent connections and
  takeover sessions without end while a stranger dials too. Node 2 got its control, live and bulk
  connection, which was the whole limit of three, and takeover sessions in both directions. Unidentified
  connections: four, all of the flooding node. That node can only take its **own** four, as it could
  take its own three before.
- **`closePeerLocked`, `endSessionLocked`, `detach`.** Neither kind ends the other; `Revoke`, a new
  registry and `Close` end both. The table check of part 1 ran with both kinds at once.
- **Round an exclusion?** By local revocation or the registry: no. A peer that was revoked, left out
  of a newer registry, or both in turn, between its greeting and its confirmation, got nothing. By
  the emergency's pin: yes, finding 31.
- **An old launch as the new one?** Not as a normal session: its greeting goes on being refused, no
  pin moves, and nothing joins a takeover session. On a takeover session the launch is what the
  greeting **claims**; nothing proves it, and the text says so. An old launch that tells the truth is
  told apart by its incarnation. So step 6 must check each request by launch, which is C19.
- **An accepted session that nobody reads.** Attack: 60 sessions with an ask each, nobody reads, and
  room for two in the queue. One connection was left; a reader that came later got exactly the last session
  and its ask, and no dead one; the normal places were free. An unread ask holds one message and
  ends at the read timeout.
- **Key off.** One digest over the answers to 408 first frames (protocol 1.0 and 3.0 endpoints, `features` 0
  to 33, three classes, two message limits), over the number of silent connections that are kept at
  limits 1 to 4, and over the refusal of a dial at the limit. The same function on 94e5e859 and on 1745852b
  gives the same digest. From reading: every other branch asks for the key or for a place that only
  the key gives.

## Do the attacks notice anything?

I broke a copy of 1745852b in seven ways. Six are noticed: live connections of an old session go on; a
late end takes the new session; no duplicate check at the install; no bound for unidentified
connections; a takeover session without a place; 18 taken with the key off. The seventh, no look at
the revocation at the install, is not noticed, because the revocation also closes the socket: there
are two guards, and one was left.

## What ran

- My tests, also with the race detector in `transport`: pass.
- Quick set of the tests branch against e3fae822: **PASS**, 501 s. It is over the five minutes, because that
  range also has a merge of `main` with changes in other packages. Its two notes on removed tests are
  about a change that came with that merge (3c2521f4).

## Not checked

- The merge of `main` inside `ad5-t6-3`: only its own two commits were reviewed.
- FreeBSD, the lab, the full suite, and a real daemon in an emergency with the key.
- Steps 5 to 8. Finding 31 was shown with the gate's pin, not with a gate that runs.
