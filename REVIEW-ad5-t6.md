# Review of ad5, T6: the stopped session, the takeover session, what a node says of its frames

> **What:** independent safety review of steps 3 (rest), 4 and 5 and slices 6a to 6c of T6 and of the cut of step 6, with verdicts, conditions and findings 31 to 41.
> **When:** before a slice of step 6 or T9 is built, or when a condition from C26 on is closed.
> **Sections:** the two tables; Part 1 (94e5e859); Part 2 (1745852b); Part 3 (b0813386); Part 4 (e98db69f and the cut); Part 5 (8711c30b); Part 6 (3c0592a7); Part 7 (5377c4ac); Do the attacks notice anything?; What ran; Not checked.

Independent safety review of 2026-12-25. It continues `REVIEW-ad5-t5-2.md`, which is full;
findings go on from 31 and conditions from C31. Report only: no product code or text changed.
Tests: branch `ad5-review-t6-tests`, `review_t6_4_test.go` and `review_t6_4_off_test.go` in
`internal/transport`, `review_t6_4_test.go` in `internal/normalnode`. A test with "Shows" in its
name passes while its finding is open. Part 3: branch `ad5-review-t6-5-tests`, `review_t6_5_test.go`
and `review_t6_5_off_test.go` in `internal/normalnode`. Part 4: branch `ad5-review-t6-6a-tests`,
`review_t6_6a_test.go` in `internal/daemoncli`, `internal/normalnode` and `internal/recovery/participant`. Parts 5 and 6: branch `ad5-review-t6-6b-tests`,
`review_t6_6b_test.go` in `internal/daemoncli` and `internal/normalnode`. Part 7: branch `ad5-review-t6-6c-tests`,
`review_t6_6c_test.go` in `internal/journal/record`, `internal/recovery/participant` and `internal/normalnode`.

| Part | What | Verdict |
|---|---|---|
| 1 | `ad5-t6-3`, 94e5e859 against e3fae822 | **PASS** |
| 2 | `ad5-t6-4`, 1745852b, step 4 | **PASS with one condition**, C31, due with step 6 |
| 3 | `ad5-t6-5`, b0813386 against 137d4859, step 5 | **PASS with one condition**, C32, due with T9 |
| 4 | `ad5-t6-6a`, e98db69f against cadde787, slice 6a | **BLOCK**: finding 35; lifted by part 5 |
| 4 | the cut of step 6 into 6a to 6j | **PASS with conditions**, C33 to C37 |
| 5 | `ad5-t6-6a`, 8711c30b, slice 6a again | **PASS** |
| 6 | `ad5-t6-6b`, 3c0592a7 against 8711c30b, slice 6b | **PASS with conditions**, C38 to C41 |
| 7 | `ad5-t6-6c`, 5377c4ac against 4fb4cbd1, slice 6c and C38 | **PASS with conditions**, C42 to C44 |

| Condition | Due | State |
|---|---|---|
| C26, the floor of every volume | before step 4 | **met** |
| C27, another install error reaches the status; the flaky test | before step 4 | **met** |
| C28, C29 | 6b, 6a | **met** |
| C30 | 6h | open; it stands in part 12 |
| **C31**, an emergency shuts out the takeover session too | 6b | **met** for what the gate knows; the rest is C40 |
| **C32**, the last frame and *there is none* of a `C2` are no frontier and no proof of absence | **T9, before anything uses them** | open; it stands in part 12 |
| **C33**, no build before 6a after a `D3` | before 6i | open; it stands in part 12 |
| **C34**, the way out of an unreadable answer | before 6i | open; it stands in part 12 |
| **C35**, one list of what 6i needs | before 6b | **met** |
| **C36**, B's paths and the transaction service in the list of rights | 6f | open; it stands in part 12 |
| **C37**, no reads after `D3`, with its limits | 6f | open; it stands in part 12 |
| C16, C23, C24, the refusals of the registry revision | 6c | **met**; the words of the way out are C44 |
| **C38**, no steps beside an authority | before 6i | **met** |
| **C39**, an install that waits goes first | 6i | open; it stands in part 13 |
| **C40**, an emergency that begins while the daemon runs | text before 6i, code before 6j | the text stands; the code is open |
| **C41**, a stop without an answer has its own words | 6h | open; it stands in part 13 |
| **C42**, without the right, only the look at etcd decides what is said | 6d | new |
| **C43**, a refusal for the revision does not hide a worse one | 6h | new |
| **C44**, the way out says all that part 12 says | 6h | new |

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

## Part 3: b0813386, what a node says of its frames

The ledger said nothing false that costs a frame today: nobody reads an ask, and a `C2` that says
*there is none* does not complete. The condition is about whoever reads the answer later.

### Finding 33: the last frame can be the wrong journal's, and the reader is not told

- **Steps.** Launch 1 writes one frame in journal `…90`. Launch 2 writes five in journal `…60`, and B
  and C acknowledge them. Launch 3 is asked: it names frame 1 of `…90`, as the bytes of the name
  decide. `TestReviewT65ShowsAnOlderJournalNamed`; it writes the journals, B and C are not in it.
- **Part 12 says so** ("not the newest, no frontier"). The places that a reader of the answer looks at
  say the opposite: the `C2` row in part 6 ("the participant's last old-authority frame ref", as
  evidence of class 1), part 7 ("names the node's last frame"), and the comments of
  `participant.Ledger.Last` and `Result.Last` ("the last durable frame of the node's own stream").
- **What it could cost.** A T9 that takes it as "this node has nothing above" would leave out four
  acknowledged frames. `S1` has them, if every journal is in its report.

### Finding 34: "there is none" is also said over frames that were set aside or lost

- **Steps, 1.** A journal of two durable frames is moved as a whole to `divergent-evidence`
  (`segment.QuarantineOriginSuffix` from frame 1). The journal is then as new, and the answer is
  *there is none*. Part 12 says that is said "only if no journal … ever had a frame".
  No daemon calls that function yet; the rejoin (RC15) will.
- **Steps, 2.** The journal root is there and `origin-v3` is not: the same answer. The node cannot
  know better, but the reader should. `TestReviewT65ShowsNoneOverFramesSetAside`, both.
- **A torn first frame** that the operator set aside gives it too, and there it is right: the frame
  was never durable, and at most its bytes had gone out.

### C32, due with T9, before anything uses the last frame or the *none* of a `C2`

1. The last frame proves that this frame is there. It is no frontier and no upper bound, for no
   journal. What a node has comes from `S1`, for every journal of the node.
2. *There is none* completes nothing by itself. It means: no journal that is in place has or had one.
3. The `C2` row of part 6, part 7 and the two comments say what part 12 says. This part is only text
   and can be done at once.

### The questions

- **"There is none" over data.** Attack: 300 random disks with two volumes, up to three earlier
  journals in each, whole, empty, trimmed, torn or with one changed byte, and own ones, beside
  journals of another epoch, configuration, generation and node. A model kept beside the disk gives
  the expected answer; the ledger gave it each time. Damage and an unreadable directory are errors,
  and only trimmed journals too. Journals of an **older authority** are left out on purpose: the
  question names one predecessor, and each has its own ledger.
- **Is nothing ever pending?** I read every writer of an own stream: grant, selection and
  acceptance, fragment, choice and result, barrier, snapshot records, receiver checkpoints, and the
  release with the seal before it. All append and sync in one call and speak after it. Attack: one
  write through all roles, 24 runs; in eight an append of A or C was refused for want of room, at
  least once for each of the six kinds and three times for an acceptance.
  Everything that a node sends is compared with its journal at that moment: 23 grants, 18 selections,
  59 DURABLE, 48 publications. **An acceptance without room was told to nobody.** Only the bytes of
  a fragment go out earlier, as part 12 says.
- **An answer from before a frame, sent after it.** Possible for writers without a right (checkpoint,
  release): the named frame is still there, but no longer the last. That is C32, 1. With three askers
  beside a writer of 120 frames over many rolls, no answer was older than what had returned before
  the question. For grants, choices and acceptances the right is closed first; the paths that serve
  are step 6.
- **An uncertain write and a second start.** The first frame of C fails at each of its syncs. That
  launch gives an error at `D4` and at `C2`. The next one, with and without a power cut between,
  names the frame or says none, and further power cuts did not change it. It does forget that there
  *was* an uncertain write. That is right for acknowledged frames, as no DURABLE had gone out; A can hold
  the bytes of a fragment all the same, so *none* here says nothing about A.
  *Not covered:* a disk that fails a sync, keeps the bytes in memory only and calls the next sync good.
  Every start of a journal has that risk; it is not new.
- **`LastFrame` against real journals.** The daemon's own trim with releases, seals and anchors, of
  the running stream and of an earlier one: before and after each, for every journal, it names what
  a scan of the files finds last. A trim that runs in between gives an error or the frame, never another.
  (The last sentence is from reading.)
- **Key off.** 566 calls on the disk of `SharedJournals`, `Earlier`, `Torn` and one write in all roles
  have the same digest on 137d4859 and b0813386: names, order and sizes, and the bytes where they hold no
  time of day. Two starts of the daemon with the other keys on, three runs each side: the same 716
  file calls below the control directory. In two runs one line of the trace is one place off;
  these are two threads, and the third run is equal to the old ones.
  From reading: the ledger is only made behind the key.

## Part 4: e98db69f, slice 6a, and the cut of step 6

Compared with 4d6caa3e, where the branch leaves `main`. The merge with cadde787 is clean and builds; the
findings are the same there.

**Verdict on the slice: BLOCK**, for finding 35. The rule itself is right, and nothing that should be held got through.
**Verdict on the cut: PASS with conditions** C33 to C37.

### Finding 35 (blocks): the daemon's own admin socket holds every healthy node

- **What.** The look lists the whole control directory to find `participant-v<number>`. The listing of
  `internal/vfs` gives an error for every entry that is no plain file and no directory. The daemon puts
  `replication-admin.sock` into that directory. So the look ends with an error, and an error holds every authority.
- **Who.** Every all-origin daemon with `all_origin_admin` and without `all_origin_takeover` whose authority
  comes while it runs. That is each first formation, because an authority names launches that already run.
- **Steps.** Three new daemons, `all_origin_admin` on, no answer store anywhere. Install the authority as
  always. No daemon ever installs it; each try says
  `this authority is not installed after an answer to a takeover: fstatat replication-admin.sock: invalid argument`.
  `TestReviewT66aShowsTheAdminSocketHoldsEveryNode`.
- **It breaks tests that exist.** `TestPlacementExchangeBetweenDaemons` fails and `TestRetentionServeMixedKeys`
  hangs, on e98db69f and on the merge with cadde787. On 4d6caa3e both pass. In a scratch copy in which only the
  listing steps over such entries, they pass again, so this is the only cause.
- **Why nobody saw it.** The quick set takes from `daemoncli` only changed and a few fixed tests. It says PASS.
- **Also held:** a pipe or a symbolic link of any name, and the socket that a killed daemon leaves, if the next start
  has the admin key off. `TestReviewT66aShowsASpecialFileHolds`. With `all_origin_takeover` the store is opened
  before the socket is made, so that way is free; `openTakeoverGrants` already names the same trap.

### Finding 36: a file that goes away during the look holds a healthy node for one try

The listing reads the names first and then asks for each file. If one is gone by then, the whole look fails. The
installer's temporary files in the same directory come and go like that. Under constant churn 399 of 3,000 looks
held the node, and 2,347 with the race detector. The next try is good, so alone it would not block.
`TestReviewT66aShowsAFileThatGoesAwayHolds`.

**What lifts the block.** The look judges the entries of the control root by their **names** alone; what is no
`participant-v<number>` cannot hold a node, whatever it is. An entry **with** such a name holds the node also if it is a
link, a pipe or a socket: whoever only skips the listing's errors would let that through. With it a test of real
daemons with the admin key, whose authority comes while they run, and a run of the two tests above.

### A healthy node that is held

| Attack | Result |
|---|---|
| empty store, cluster or attempt directory; empty and full `.tmp`; 3,000 files; odd names; a closed directory beside the store | installs, and the store is as before |
| `participant-v`, `-vx`, `-v1.bak`, `-v2.old`, `-v-2`, capitals | installs |
| admin socket, pipe, link; a file that goes away | **held**: findings 35, 36 |
| `participant-v02`, `-v3` as a file, a link or a file in place of the store, another cluster, a strange file in it | held, as the rule says; nobody can judge them |
| answer of another node; store, directory or file without the right to read (run without root) | held; readable again, the next try knows better |
| a full disk | without the key the look adds no write, sync, lock or new name, so a full disk changes nothing. With it the start needs a directory, as before the slice. From the traces and from reading |

### A node that should be held and is not: none found

- **Damage.** One answer of 217 bytes with each single bit changed, cut at each length, with a byte more, and under
  nine other step numbers, one before `D3` among them: 1,963 cases. Each holds the named authority **and** any
  other, and none is taken for a good answer.
- **Two answers,** one whole and one damaged: the first names its authority, the second holds all others.
- **A transition** installs through the same function (`Replication.Install`), and is refused. All five callers were read.
- **Many installs at once,** by both ways, 20 starts: none got through.
- **An answer stored in the middle of an install** still gets through with the key. That is C28, due in 6b, and today
  no daemon stores one. Without the key nobody writes, so a look that read everything stays true for the process.
- **A crash between the write and its sync.** The name may be lost, but that answer was never given. If the name
  stays, it holds. From reading; the author's power cuts cover each operation and I did not repeat them.

### An older build

It installs. A build of 4d6caa3e, started on the control root of a node that answered a `D3`, has its authority and
all rights again, with the key and without. No code can cure that, and no text says it. That is **C33**.

### A person and a node with an unreadable answer

The default is right: it stays held. Today the person can only put the file back from a copy. To remove it opens the
gates, and nothing says so where the person looks. The text under *Open* leaves the way out to T12 or T9, and that is
**after** 6i. That is **C34**.

### A daemon that is not all-origin

It is as before. It never starts the node of `normalnode`; the slice changes no other product file. A node with
replication off makes the same calls on 4d6caa3e and e98db69f, but for the order of two threads. An all-origin start without the key
adds, once per look: two opens of the control directory, its listing, one `fstatat` per entry, and one for
`participant-v1`. No write, sync or lock.

### The cut

**Is there an order in which a `D3` can be stored while a serving path hangs on nothing? By the text, yes, in two ways.**

1. **Two lists for 6i.** The row says *not before 6a, 6b, 6e and 6f*; the line below the table says *6a to 6g*. By the
   first one 6i may come before 6g, and then `D4` and `C2` of a serving node answer with a frontier of 0. It may also
   come before 6d, and then the door does not ask who may ask. That is **C35**.
2. **Paths that no row names.** 6e has every origin, 6f has A. Missing are:
   - B's answer to A's snapshot record asks (`openAuthority`): it looks at the installed rights and the promise floor,
     so between `D3` and `C1` B goes on storing for the old A. I found no lost write by it, because the
     survey comes after `C1`; but it is work under the old authority that nothing stops or lists;
   - what `main` has since cadde787: B's kept memory roles, and at A the transaction service with its phase slots. 6f says that
     B's memory role *is not built*. It is, though only tests switch it on. The step has a right for it (`PartnerMemory`), and nothing
     hangs on that right. If the daemon switches it on after 6f, nobody is told to come back.

   That is **C36**.

Otherwise the order holds: until 6j no daemon hands an ask to anything, 6b gives a serving node no steps, and only 6i does.

**No reads at the old A after `D3`: it fits.** Part 6 wants all destinations *non-serving* at `SEQUENCER` and `COLD`,
and part 12 speaks of *healthy nodes that serve nothing*. It also makes a running node equal to a restarted one, which 6a
holds without reads. Its price is no reads after an attempt that goes no further. Row 6f still leaves the question open.
Three things belong to the decision, or it will be read too widely. That is **C37**:

- it does not hold for `PARTNER`, where A's view is carried on and reads continue (part 6);
- it closes no view domain. Cached reads of clients and mounts go on, a reply may be on its way, and `C3` stays the only proof;
- it says what a waiting read gets, and that B's and C's reads, which go to A, end in the same way.

### Conditions

| | What | Due |
|---|---|---|
| **C33** | Part 12 and `Configuration.md` say that no build before 6a may start on a control root after a `D3`, and the upgrade order asks for 6a on every node before the first ask | before 6i is merged |
| **C34** | The way out of an unreadable answer: what a person may do, what must be proved first (a successor, or this launch closed by exclusion), and that removing the file opens the gates. Row 6i names it as needed | before 6i is merged |
| **C35** | One list of what 6i needs: 6a to 6g | with the next change of part 12, before 6b is merged |
| **C36** | The list of 6f covers B: snapshot record asks, kept memory roles; and at A the transaction service. For each: which right it holds, or why none. The stale sentence goes. Whoever switches runs on in the daemon joins them to the rights first, if 6i is there | in 6f; the last sentence with whichever of the two comes second |
| **C37** | The decision about reads, with its three limits, in row 6f and in the text of `D3` | in 6f |

C29 stays open until finding 35 is cured.

## Part 5: 8711c30b, slice 6a after the block

**Verdict: PASS.** Findings 35 and 36 are cured, and C29 is met. No condition of its own; C33 and C34 stand in part 12.

- **The cure is the asked one.** The control root is listed by names only, by the look and by the store with the key. An entry
  `participant-v<number>` holds, whatever it is; every other entry holds nobody. A file that goes away meanwhile changes nothing.
- **Real daemons in the lab's forms.** Three daemons with the admin socket and the promise floor, retention on all, on A only, and on B and
  C only; an authority that comes while they run; then a restart of all three. In each control directory: a pipe, a dangling
  link `participant-v1.old`, the socket of a dead program, and an attempt with half an answer in a `.tmp`. All became READY,
  A took writes, and no log has a line about a held node, before or after the restart. `TestReviewT66bDaemonsBesideJunk`.
- **The tests that broke** (`TestPlacementExchangeBetweenDaemons`, `TestRetentionServeMixedKeys`) pass, with the
  restart and readiness tests of the daemon: 15 in 15 s, on the tree of 6b, which contains 6a.
- **A transition** beside a socket installs its successor, with the key and without. `TestReviewT66bTransition`.
- **What still holds a healthy node** is on purpose and written: a strange name *inside* `participant-v1`, another cluster there, a
  directory of a later version, a disk error, and for one try a process without free file descriptors (from reading).
- **The gap in the quick set is closed:** it always forms a cluster of running daemons now.

## Part 6: 3c0592a7, slice 6b, the one door

**Verdict: PASS with conditions** C38 to C41. None is due before the merge, because no product code asks the door
anything: `Door.Ask` has one caller outside of tests, the simulator. C31 and C28 are met for this slice.

### Finding 37: steps beside an authority (not blocking today)

- **What.** `InstallAuthority` asks once, at its beginning, whether an authority is installed. A transition does not take its lock.
  If its own install then fails, it calls `knowClosure`, which opens the door again.
- **Steps.** A held node waits for etcd in `InstallAuthority`. A transition installs a successor; the door says
  `ErrNoSteps`, as it should. The read fails. Now the door has steps, and the node, with an authority, answers a `D3` and
  stores it. `TestReviewT66bShowsStepsBesideAnAuthority`.
- **Weight.** Part 12 says that such a node has no steps until 6i. The answer was about the old authority, which this launch never had, so
  I found no false answer here. No daemon runs transitions yet.
- **Beside it, from reading:** `known` is set after `Open` and not together with it. An install in between leaves `known` set and the door empty. If that authority
  is lost again, the node has no steps until its next start.

### Finding 38: whoever asks without a pause keeps every install out

- **What.** An install only tries the door and never waits, and asks share it. Eight askers that repeat **one request that was
  answered long ago** kept a successor out at 50 of 50 tries in a second, one try each 20 ms.
  `TestReviewT66bShowsRepeatsKeepASuccessorOut`.
- **Which installs?** All, also of an authority that no answer is about: the successor of `I3` too.
- **For how long?** One ask at most until its end, 13.3 s by default once 6i sets the limit; today `Ask` has only the
  context of its caller. With overlapping asks: without end. An ask that waits behind another holds the door as well.
- **Already today? No.** Nobody can send an ask to a daemon.
- **`I3` loses the name.** `InstallLocal` puts the error in as text, so its caller sees *local installation refused* and
  cannot tell `ErrAsked`, which passes by itself, from a refusal. The installed authority stays, and the same `I3` goes through afterwards.

### The attacks

| Attack | Result |
|---|---|
| Another package | cannot make or ask the steps: neither constructor nor method is exported. The author's list names each user of a door |
| A copied door | goes round the lock, but `go vet`, so the quick set, refuses the copy, and the list names the package |
| A door made without `NewDoor` | ends the process at the first ask; it answers nothing |
| A door kept over an install | the same door without steps: `ErrNoSteps`. But see finding 37 |
| A door kept over an emergency | the gate is asked at each ask, not at the opening |
| A stored answer while the gate turns | the second question comes after the bytes are ready and right before they are given. What the gate does after that no code here can know; the session must end then |
| Asks and installs at the same moment, 60 launches, by both ways | 5 answered, 55 installed (another split at each run), **never both**, and nobody waited |
| The order of locks | no circle found. An install holds the lease, then **tries** the door, then the store's lock for the look, then its own. An ask tries the door, then takes its place and the store's lock. Neither waits for the door. A promise only interrupts the retention pass and does not wait |
| A disk that hangs during an ask | the door stays held, as no context ends a sync. An install would hang on the same disk |
| Reason 13 at a peer of before | 8711c30b decodes the body and reads `PERSON`, 13, *not known*, with the text. So it holds for a person, as it should |

*A gap in the author's list, for information:* it does not see `n.repl.Authorizer().Install(a)`, which puts rights in place without
`installChanging`. I added such a function to a copy, and the list stayed silent. Nobody does it today. It belongs into the list with C38.

### An ask that stopped rights and got no answer

It holds its launch, and the next launch knows nothing of it. That is right and on purpose: part 12 says so, the controller
has nothing in its hand, and a promise that was already kept closes by the floor. **For a person it is not right yet.** Status
and log say `GATES_STOPPED`; the configuration page explains that as *the node answered a takeover step*, and
part 12 says that only a successor helps. In this case a restart helps. That is **C41**.

### The boot gate

- **A gate that cannot tell its mode** refuses the start with the key, before anything listens, and closes what was open. The daemon's
  gate always tells it, and one that has no policy yet bars. Without the key such a gate starts as before. The text of the error,
  *needs a normal endpoint and a complete decision*, does not say what is missing; only a programmer can meet it.
- **An emergency that begins while the daemon runs is not seen.** In the daemon the gate gets its policy once, at the start.
  The package that would change it later (`emergency/admit`) is used by no product code. So the door of a running daemon stays open in an emergency until
  its next start. The author's test turns the real gate by hand. For normal frames it is the same and not new, but part 12
  reads as if the door knew. That is **C40**.

### The key off

As before, but for 6a's look. A start with replication and one without make the same calls on 8711c30b and 3c0592a7 (98 and
98, 75 and 76); the one difference is a call that the trace shows in two halves. From reading: without the key no door is made, and `beforeInstall` is only the look.

### Is the list of C35 complete?

For the slices, yes: *6a to 6g, all of them*, the two texts C33 and C34 in the row of 6i, and 6h through 6j. C36 and C37 are in 6f as asked.
**Add C38 and C39 to the row of 6i, C40 to that of 6j and C41 to that of 6h.**

### Conditions

| | What | Due |
|---|---|---|
| **C38** | The door gets steps only if, under its lock, no authority is installed, and `known` changes together with it. The list of the door also sees an install at the Authorizer itself | before 6i is merged, and before a daemon runs a transition |
| **C39** | An install that waits goes first: from then on new asks are `BUSY` until it has had its turn, and the running one has the limit. `I3` keeps the name of `ErrAsked` | in 6i |
| **C40** | The door of a running daemon learns of an emergency that begins after its start; until it does, part 12 says that it does not | the sentence before 6i is merged, the code before 6j is |
| **C41** | The status tells a gate that stopped **with** a stored answer (a successor) from one that stopped **without** (a restart), and the configuration page says both | in 6h |

## Part 7: 5377c4ac, slice 6c, the refusals by name, and C38

**PASS with three conditions.** Nothing sends a refusal yet, and none of the findings is a wrong yes, a wrong wait or a lost
promise. They are about what an operator and an asker are told, and must be cured before somebody is told it.

### Finding 39: the refusal without the right follows the wrong error

Part 12 says that an asker whose right could not be looked up, as etcd is away, is told `NOT_YET(not-shown)`. `Refused.Reply` decides
by `Err`, "of the Door". Steps: etcd is away; the true controller asks the launch that was there before a restart. The door
says `ErrOtherLaunch`, and the reply is `PERSON(refused)`. So the controller holds for a person, where it has only to wait.
The other way round, anybody can tell from the two replies what the door found: with 20 asks my test gets
the node's registry revision, and it sees if a launch is the living one. **That is little today:** a takeover session exists only
between equal registry revisions, and the greeting names the launch. But the same difference is there for a predecessor that is
not known, a key that was answered for other bytes and a promise that is gone, which the text promises to tell nobody.
Test: `TestReviewT66cShowsTheBareRefusalTellsMore`.

### Finding 40: the first predecessor hides a worse refusal of the second

Steps: a node keeps for X a promise with revision 9; the floor of Y is at 2^64 - 1. An attempt over both with revision 4 gets
`NEVER(registry-revision)`, `Kept` 9, and the way out: stop all guests, raise the registry everywhere, start all daemons. The next
attempt has revision 9 and gets `NEVER(counters-exhausted)`, which it would have got before too. The whole outage was for nothing.
Inside one predecessor the promise store takes care of just this: "a floor that explains the refusal comes before a registry revision".
It costs availability, no safety. A closure of several predecessors is outside the first version. Test: `TestReviewT66cShowsAHiddenEnd`.

### Finding 41: what the operator is told leaves out four things

`participant.WayOut` is what whoever shows the refusal has to tell. Against the text of part 12:

1. **The promise is wrong, not the node** (`revision-ahead`). A session exists only between equal revisions, so the controller's node has the
   same registry as this one, and a promise above both is a fault of the controller. That is the likely case, and `WayOut` has no word for it.
   All that it names is raising the registry, "if the node is behind". Whoever does it makes the node take the wrong promise, and it then keeps
   the wrong revision for good. That is the one dangerous step that I found.
2. **`Kept` at every node first, and the highest of them.** Without it each node with a higher one costs one more stop of all guests.
3. **At 2^64 - 1** this works once, and the registry can never change again. `WayOut` tells it like any other number.
4. **The order.** It begins with "Raise the registry", and says two sentences later that the guests are stopped first. In an outage the first sentence is done first.

Test: `TestReviewT66cShowsTheWayOutLeavesOut`. **"Restart" against "install a successor" is right:** it says that the restart ends every launch, that each of them
then needs its exclusion, and that only a `COLD` attempt goes on. No step in it opens a stopped gate or touches the promise file.

### The attacks

| Question | Result |
|---|---|
| A refusal read as an answer, a wait or a yes | **No.** All 256 verdicts with 70 reasons each, as fields and through the codec: a wait only for `BUSY` and the five known reasons of `NOT_YET`, another launch only for `OTHER_LAUNCH` without a reason. An unknown reason is `PERSON`, or stays `NEVER`. A reason with the wrong verdict is refused by the codec, or read as `PERSON` |
| Cut or changed | Every change of one byte is an error by the checksum. With a checksum that fits again, 517,000 changed bodies: an error or a refusal, never an answer or an ask. A body cut at any place in a whole frame, as kind 49, 50 or 51: always an error |
| An older reader | It would take `NOT_YET(not-shown)` for a wait, which it is, and `PERSON(refused)` for an unknown `PERSON`. No older build asks |
| A promise above the node's revision | **No effect:** no write, no floor, no right stopped, no note of a stop, no call of the ledger, over two predecessors, at `C1` and `C2`, three times. The same request is taken once the registry rose. The node's revision is read at each ask, so a new registry counts at once |
| `Kept` too low or too high | **Exact** in 60 random histories over three predecessors: one less is refused again with the same number, and exactly `Kept` is taken by all. One floor that cannot be read gives that error and no number. So nobody gives up a right takeover for it, but for finding 40 |
| The bit without the right | It is one of two bodies, equal but for the ask's own names, whatever the error has in it. What the bit says is finding 39 |
| A refusal that ends the session | Only for a request that no controller sends, seen before anything of the node. The node's own failure to encode is `PERSON(other)` |
| C38, finding 37 | **Cured.** The test of finding 37, turned round by the author, is still the same attack, and the door has no steps. Then 80 rounds in which the steps are made anew, a successor is installed, an install fails and `InstallAuthority` runs, all at once, with the race detector: never steps beside an authority, and `known` always says what is behind the door |
| C38, waiting for each other | From reading: the door's lock is only tried, never waited for, by `Open`, `Ask` and `Shut`. Under it the locks of the node's state and of the replication are taken, and nobody takes them the other way round |

**The older review tests that the author changed** still attack the same thing; those of cured findings are turned round and none is weaker.

### Parts 12 and 13: was a rule lost?

I compared both texts line by line, the split alone (5ef632e6) and then the change. **The split lost and changed nothing** but the summary and
where links lead. The change replaced one rule: "a new reason never gets a verdict that is milder than the old reader's" is gone,
and rightly, as an old reader now takes every unknown reason for `PERSON`. `not-the-controller` and `attempt-unknown` are not
sent any more, and their numbers stay taken. *A note, no finding:* the table says that `Detail` of `BUSY` names the attempt and step that the node is at. The
error of today does not have them; 6i, which builds the place, has to add them.

### Conditions

- **C42, due in 6d:** what an asker without the right is told follows only from the look at etcd: no reply from etcd, or no look, is `NOT_YET(not-shown)`,
  whatever the door says; all else `PERSON(refused)`. A test asks with etcd away for another launch, an unknown predecessor and an answered key.
- **C43, due in 6h, before anybody is shown a way out:** a refusal for the registry revision is given only if no other predecessor of the
  request refuses for good; else that one is told.
- **C44, due in 6h, before `WayOut` has a caller:** the four points of finding 41. At `revision-ahead` the text first says to compare the registries of
  both nodes, and not to raise anything if they are equal.

## Do the attacks notice anything?

I broke a copy of 1745852b in seven ways. Six are noticed: live connections of an old session go on; a
late end takes the new session; no duplicate check at the install; no bound for unidentified
connections; a takeover session without a place; 18 taken with the key off. The seventh, no look at
the revocation at the install, is not noticed, because the revocation also closes the socket: there
are two guards, and one was left.

Part 3: nine changes in a copy of b0813386, all noticed: no error for trimmed journals; an empty one
counted as trimmed; the uncertain write ignored; a damaged earlier journal ignored; any listing error taken as absence;
another frame than the last; own journals before the earlier ones; only the first volume; an
acceptance sent before its install.

Part 4: seven changes in a copy of e98db69f. My tests notice four: damage holds nothing; damage holds only named
authorities; no look for other versions; an error of the look installs. Two are noticed only by the author's tests: only `D3` holds; an
unread answer is remembered for good. One is noticed by nobody: an error at the entry `participant-v1` itself counts as
no store. Today the listing fails before it. **After the cure of finding 35 it is the only guard there,** and
`TestReviewT66aStrangeStores` (a link in place of the store) then tests it.

Part 6: eight changes in a copy of 3c0592a7, all noticed. By my tests: an install that does not shut the door; steps that stay after an install.
Only by the author's: no second look at the emergency; no note of a stop without an answer; a look before the door is shut; a
refused install that leaves the door shut; an ask that waits; no look after the door.

Part 7: twelve changes in a copy of 5377c4ac, all noticed by my tests: an unknown reason keeps its verdict; a reason with the wrong verdict is known;
no look at the node's revision; that look after the note of a stop; refused at the same revision too; `Kept` of the first predecessor only, of the last,
and one too high; the last word outside the door's lock; no look for an authority; `known` set although the door refused; the node's own fault ends the session.

## What ran

- My tests, also with the race detector in `transport`: pass.
- Quick set of the tests branch against e3fae822: **PASS**, 501 s. It is over the five minutes, because that
  range also has a merge of `main` with changes in other packages. Its two notes on removed tests are
  about a change that came with that merge (3c2521f4).
- Part 3: my tests, also three times with the race detector: pass. Quick set of its tests branch against
  137d4859: **PASS**, 172 s.
- Part 4: my tests, also with the race detector, and one without root: pass. Quick set of the tests branch against
  4d6caa3e: **PASS**, 210 s; it does not see finding 35. Chosen daemon tests: pass on 4d6caa3e and in the copy with the
  tolerant listing, fail on e98db69f and on its merge with cadde787.
- Parts 5 and 6: my tests, three times with the race detector: pass. Quick set of the tests branch against 8711c30b: **PASS**, 204 s. Its
  note on a removed test is about mine for finding 26, which the author turned round as the finding is cured.

- Part 7: **`internal/normalnode` and `internal/daemoncli` whole on 5377c4ac,** in four parts beside each other: 940 and 634 tests, each ran,
  **none failed**; 831 s for the longest part, without the race detector. 22 are skipped: helpers that run only as a child, the lab, ZFS and FUSE tests, one of
  17 minutes, one that asks for a figure, one that needs a user who is not root. My tests with the race detector: pass. Quick set of the tests branch
  against 4fb4cbd1: **PASS**, 223 s. Its note on a removed test is about mine for finding 11, turned round as it is cured.

## Not checked

- The merge of `main` inside `ad5-t6-3`: only its own two commits were reviewed.
- FreeBSD, the lab, the full suite, and a real daemon in an emergency with the key.
- Part 3: a node that serves (step 6), the report of `S1` (T8), the reader (T9), FreeBSD and the lab.
- Part 4: a really full disk, FreeBSD and the lab; the other `daemoncli` tests on e98db69f.
- Parts 5 and 6: a transition between real daemons, as none runs one; an emergency at a real daemon with a session; FreeBSD and the lab.
- Part 7: the look at etcd (6d), a caller of the refusals (6i, 6j), the asker (step 7); the skipped tests named above; FreeBSD and the lab.
- Slices 6d to 6j, steps 7 and 8. Finding 31 was shown with the gate's pin, not with a gate that runs.
