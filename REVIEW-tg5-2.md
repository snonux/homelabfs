# PASS with one condition: durability review of tg5, slice 2

> **What:** independent review of `tg5-names` at `92548c7d`: UNLINK, RMDIR and RENAME from an origin that is not A, and
> the cures of findings 2 and 3 of `REVIEW-tg5-1.md`. **When:** before the merge, and before a front end uses the
> path. **Sections:** Verdict, The points, Findings, MaxClaimBytes: now or later, Mutants, Not checked, Tests.

## Verdict

**PASS** for the code. No request that ended with "not done" or an errno had an effect afterwards. No call in
doubt was repeated. No acknowledged write was lost.

**The condition is text only (finding 1):** ordinary use fills a volume for good, no operator document says so, and the
one sentence in the design promises more than a TRUNCATE gives. Before a front end uses this path, the space itself
needs a cure.

A is the sequencer, O the origin of a request, B and C the two nodes that write.

## The points

### 1. Can the first request still be done after O asked again?

No. O asks again only after `Unavailable`, and each way to that code is final:

| Way | Why nothing comes later |
|---|---|
| it was never sent | the origin did not register it, or took it back because it surely did not leave |
| A denied it | A takes it out of its queue before it answers, and nothing of it is on a disk |
| withdrawn by CANCEL | A says that it has no grant for it; should one come, O declines it |

- **Random runs:** 24 seeds, two nodes, about 1150 calls on a few names. In half of them C's session breaks and comes
  back. For each call I noted every operation ID that it sent, and compared them at the end with A's ledger: only the last ID ever had an
  effect, and only if the call said OK or IO. Up to three requests were sent by one call.
- **An old message:** C's first request is denied, then the name gets its first object back, so that the old request
  fits again. The same bytes sent to A without a session and on the next session are refused, and no slot is used.
  On the *same* session it would be granted; no node sends a REQUEST twice, and a connection does not repeat one.
- **Restart or takeover:** A keeps a denial nowhere, and a request names its authority and session. By reading: a
  new authority refuses the old header. I ran no takeover.
- **A clean stop of O** between its look and its request: the stop waits until the running call has ended and asks
  the origin again each time, so no slot is left open. By reading.

### 2. A call in doubt is never repeated

Right. `IO` leaves the loop at once. The random runs would show a request after a doubt, and the mutant that
repeats after `IO` is caught.

### 3. RENAME over a file that another node writes, with a crash of each node

- **B or C lost at each message**, coming back or not, 84 runs. Every acknowledged byte is still in the old
  file, read by its ID. The name has what C was told. If the lost node held the slot and does not come back (20
  runs), the other one hears `Unavailable`, and A's status names the slot. That is the known rule, not new here.
- **A lost for good** at each message of the RENAME, 18 runs: no success that A had not published, no "not done"
  for one that it had. Afterwards every UNLINK and RENAME is `Unavailable`; nobody hears `NotFound` without A.

### 4. An errno from a stale view

None found. `NotFound`, `Exists` and `NotEmpty` were each compared with A's history: the answer was true at a
cut between the begin and the end of the call. `NotFound` comes from O's look, the other two only from A's plan.
`Invalid` for ".", ".." and "" needs no view.

### 5. The space of files without a name

See finding 1.

### 6. A full volume

UNLINK worked on every full volume that I made, so names can always be removed. RENAME may be `NoSpace`, truthfully.
Removing all names does not make the volume usable again, see finding 1.

### 7. The changed holder wait in the tests

It hides no fault. The new tests use the daemon's 5 s instead of 60 ms, so they do not see the case where A turns
a request away behind a slow slot. I ran the same kind of random calls with 3 ms, 60 ms and 5 s. With 3 ms many more calls
hear `Unavailable`, and each of these was really not done. With 5 s and no lost session no call heard it without a reason.
It would be good to keep one author's test with a short wait; mine does that now.

### 8. The cures of findings 2 and 3

Both are right. A compares before it reserves the ID, so 300 denials in a row leave room without the permanent ledger
too. An intent without a canonical form is `Invalid`. An ID that the ledger knows still gets `Stale` before anything else.

## Findings

1. **Medium. Condition: the text now. Before a front end: the cure. Ordinary use fills a volume for good.**
   *Steps* (`TestRtg5bSavesUntilFull`): one document of 1 KiB on an empty volume of 64 KiB, with checkpoints and retirement
   running, saved again and again:

   | What a program does each time | Times until `NoSpace` |
   |---|---|
   | write a temporary file, rename it over the document | 29 |
   | the same with a new temporary name each time | 27 |
   | make and remove an empty lock file | 65 |
   | rename one file to a new short name | 327 |

   After that I removed every file name. A new file of 1 KiB was still `NoSpace`. Nothing is lost and the answer is
   true, but only a new, empty volume helps.

   - **"A TRUNCATE to 0 first frees it" is only half right.** It frees the bytes. The record of the file, almost 1 KiB,
     stays: 65 *empty* files are enough. A client that saves by rename does not know the replaced file's ID
     either, so it cannot truncate it afterwards.
   - **Removed names stay too**, also without any file that lost its name. This is not written in that place at all.
   - **Where it is written:** only under "Defaults taken" in `Core-client-io.md`. `Configuration.md`, which an
     operator reads for the key, does not say it, and `replication-lag` shows the ledger but not the volume's bytes.

   *Condition:* correct that sentence, and say in `Configuration.md` at `all_origin_client_io` that replaced and removed files and names
   keep their space for good, with the numbers above. *Before a front end:* slice 5 must give back
   files that nobody has open, and removed names, or the lab test with a real editor ends after some 30 saves.
2. **Note: one call can take long.** Each of the 8 tries has up to two reads of 5 s and a wait of about 5.5 s behind a
   slot, and the node's other mutations wait for it. The text says "a write waits at most about 5.5 s". It takes
   a name that changes each time *and* a slow slot each time, so it is unlikely. One sentence is enough.
3. **Note: links and RENAME.** At 121 names of one file, the most that A takes, a RENAME of or over one of them is `NoSpace`.
   With one name fewer it works. UNLINK always worked. This adds nothing to finding 1 of the first review.

## MaxClaimBytes 96 KiB: now or later?

**Later, in a change of its own, before a front end uses the path.** Reasons:

- Today nothing in the daemon calls the path, so nobody meets the limit. The answer is a true `NoSpace`, no data is at risk.
- It cannot be taken back over data that needed it: older software refuses such a checkpoint. A step like that should not travel
  with a slice about names.
- Better in two steps: first a version that *reads* claims up to 96 KiB and still writes at most 64 KiB, then one that
  writes them. Then one version back always works.
- The 64 KiB for the whole volume are the tighter limit, as finding 1 shows. If they grow, the claim, the pools and
  a limit on links should be decided together.

## Mutants

Three, against my tests, all caught: a repeat after `IO`; A does not compare an UNLINK (the slot stays open);
a wrong `Exists` from O's second look (only after I made the test judge `Exists`).

## Not checked

- A real takeover, a real restart with its files, real sockets and real power loss: my runs use the simulated carriers.
- An NFS client or a real editor: none can call this path. The saves are the calls such a program would cause.
- Not run, by the test rule: the full suite, and the author's runs as such, except those that the quick set takes.

## Tests

Branch `tg5-review-2-tests`: `92548c7d` merged with `main` at `0cd7dd01`, and `internal/normalnode/rtg5b_test.go`.
The merge had one conflict, in the table of denials in `Checkpoints-W3-daemon-wiring.md`; the branch keeps what both
sides say. `python3 tools/quickset.py origin/main` at `be54554a`: PASS, 179 s.
