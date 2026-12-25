# Review of r15 slice 4d-4: the daemon's parts for runs of the one order

Subject: branch `r15-one-order-4d4`, commit 0858cadd (base on main: d490007b).
Independent durability review with my own attacks; no product code changed. Tests: branch
`r15-review-4d4-look-tests` (from 0858cadd). Earlier reviews of mine:
`REVIEW-r15-4d1-look.md`, `REVIEW-r15-4d2-look.md`, `REVIEW-r15-4d3-look.md`.

## Verdict

**PASS with conditions.** The parts are libraries: no daemon builds a gate, a kept partner
or a run. For a daemon with everything off I found no byte and no order that differs. I
found no way to make a full A refuse after its first grant, and no wrong answer for a
recovered session. All conditions are for 4d-4b, which builds these parts into the roles.

| | Finding | Due |
|---|---|---|
| G1 | While a decided first run waits at the gate, A says "the run is under way" and tells the operator to replace B. The gate's reason is only in `RunGate.Refused`, which nobody joins to the status. Who makes a cache domain clean without a write through A is not written down. | 4d-4b |
| G2 | No test runs a cache domain's word. The author's `TestTheGateRefusesBeforeAnyGrant` returns before its dirty case, because no view of the crash world has a domain. | 4d-4b, before a daemon builds a gate |
| K1 | `KeptPartners.For` uses `tell`, the streams and the limits of the first install only. A second install of the same authority must give something that outlives an install, else A never hears that B is lost, and B's ordinary role writes through a released stream. | 4d-4b |
| T1 | `CertificateStop` keeps the pin of a Machine that has ended (its own comment says so). Nothing clears it, so that stream is not trimmed past it for the life of the process. | 4d-4b, where the role is released |
| Z1 | The tail of zeros: keep it refused, and write down that it is no power cut on ZFS. See below. | docs with 4d-4b; a rule only if a file system other than ZFS is to be supported |

X1 to X4 of my last review are cured; I say below what I did about the changed test.

## The tail of zeros

**Is it a gap on the file systems we support? No, as far as reasoning goes.** I have no
ZFS here, so this is from the code and from how ZFS works, not measured.

- A frame is one file: `O_EXCL` create under the final name, one `WriteAt` of the whole
  frame at 0, fsync, fsync of the directory (`OriginSource.write`). Nothing extends,
  truncates or preallocates the file, and nothing writes at an offset.
- On ZFS the length of a file and its bytes are changed in the same transaction, and a
  transaction group is durable as a whole or not at all. A large write may be split over
  several groups, and an fsync that is cut off replays a prefix of the intent log. So a
  power cut leaves one of: no file, an empty file, a beginning of the frame, all of it.
- All four are handled today. `TestOwnCutEndAtEveryByte` has every length from 0 on. My
  `TestLook4d4WhatATailOfZerosIs` holds the other side: of 332 beginnings of a frame,
  followed by zeros up to its full length, none is taken and none opens.
- The repository says the same already: `Torn-tail-repair.md` ("zeros or a hole (not
  expected on ZFS)", "meant for ZFS only"), and `Checkpoints-W3-daemon-retention.md`
  relies on the ordering of ZFS. The lab is ZFS.
- Where the zeros come from in the tests: the simulator's `Tear` and `Random`, which model
  a disk that makes the length durable before the bytes. That is a CI host or a laptop,
  not the product's disk. So the author's finding is true of the harness and of other
  file systems, and it is not a hole of the lab.
- On ZFS a tail of zeros therefore means that the pool did not keep its word (a device
  that lies about a flush, a rewound import, a copy of a live dataset). Then other frames
  that were acknowledged may be gone too. To refuse the journal for good is the right
  answer there.

**The smallest safe rule, if one is wanted.** Not built, and my default is not to build it
before a second file system is supported.

1. *The rule:* the last file of the open instance, without the zeros at its end, is
   looked at as the cut frame is today. Nothing else changes: it must be the beginning of
   frame n by every header byte that is left, nothing lies behind it, this node's own
   checkpoints do not confirm it, and no file on any node's disk names frame n or a later
   one, with every node as a witness.
2. *Why it never takes a lost acknowledged frame for a torn one:* that is decided by the
   witnesses, not by the bytes. A frame that somebody was told of is named on another
   disk, and then the journal stays refused, whatever the file looks like. This is the
   rule of today: a short file with a whole header and zeros behind it is taken as a cut
   frame already (195 of 332 shapes in my test). The rule adds only the full length.
3. *Why the bytes still matter:* they say how sure it is a power cut and not damage. So:
   only zeros up to the end of the file, beginning at a multiple of 512 bytes or at 0; a
   zero in the middle with other bytes behind it stays refused; a whole frame is never
   looked at so.
4. *Only by the operator:* `journal-repair-tail` with a flag of its own, never the start.
   The command says that on ZFS this is no power cut, and that the logs of the pool
   come first. The whole file goes to the evidence, zeros included.

**The changed test.** The author made my red `TestLook4d3ATornFrameInARun` pass: the crash
world now opens a cut frame by the daemon's rule, and a disk with a tail of zeros is
left out of the takeover. It still catches what it was for (a run that goes on behind a
torn frame). The second half is weaker than it reads: after "refused for their zeros" the
next authority comes from the other disks, which is right, but the count of such disks
(up to half) says something about the simulator, not about a power cut on ZFS. A loss
mode that keeps a prefix only would make the sweep say what the lab does.

## What held

1. **The room in `origin_source_run.go`.**
   - With the tightest room that is true (Bytes the sum of the frames, Largest the largest,
     the largest frame anywhere), others taking all they may between any two frames, and a
     second run right behind the first: 157 runs wrote every frame, 71 were refused with
     the reserve unchanged, and the trim's release fit after each
     (`TestLook4d4TheTightestRoomOfARun`).
   - Over the real Machine, engine and gate: twelve runs of A's own in a row, one by one
     and two at a time, alone and with other work between any two steps. Each ended with
     12 slots or was refused with none, and after each nothing was open or owed in either
     stream of A (`TestLook4d4RunsInARow`).
   - By reading: only `Machine.place` writes a run's frames, and it holds each to the
     same Bytes and Largest that the source was asked for; one run has the room of a stream
     at a time; a refusal keeps nothing.
   - A run asks for much more than it writes (40 slots of 5 frames for a rename of 12), so
     a stream that nobody trims takes 8 renames where about 12 would fit. That is cost,
     not safety.
2. **`settleRefused` for recovered sessions.** After the first run was taken back, every
   question about the recovered session, twice and in any order (register, close, floor,
   status, the old request, a new one), got INDETERMINATE or PENDING, never REJECTED,
   CLOSED or READY. No slot was granted for them. A session that nobody protected was not
   called READY. The next authority had all of it (`TestLook4d4QuestionsAfter...`).
3. **`RunGate`.** A successor's first run gets through the daemon's gate at each step of a
   rename at which A died, on the same node and on B (47 steps each): what it adopts
   becomes work of A's own, so the gate's "no work of others" does not stop it
   (`TestLook4d4TheGateAndASuccessorsFirstRun`).
4. **`checkHolder` and `AnswerOverdue`.** A decided first run that the gate refuses for
   longer than HolderWait stays, nothing is granted past it, and when the gate opens it
   ends and A writes again (`TestLook4d4ADecidedFirstRunWaitsAtTheGate`). So a healthy A
   refuses reads only as long as B is missing (by design, the operator's case) or the gate
   says no; see G1 for the second.
5. **The trim's stop.** By reading: the stop only goes down while B lacks something, and
   up only with B's answer; a trim asks once before it decides, and what comes later is
   above all it knows. It cannot go too far. For ever: T1.
6. **B's roles.** One pair per authority, lost for good once lost, also for a third
   install (`TestLook4d4ASecondInstallDoesNotChangeWhereBTells`). K1 is about what the
   second install passes in.
7. **Everything off.** By reading each changed line of today's paths: `diskRoom.floor`,
   `kept` and `sparesTrim` add 0; `checkHolder` calls `AnswerOverdue`, which returns at
   once without runs; `SlotWait` and the read server ask `Unfinished`, which is nil; the
   trim adds no pin; `ReserveTransaction` is the same test in a function. One text differs:
   a read of a frame with another reference now says "another frame in this place" in
   its error, which still is `ErrCorrupt`. My byte tests of 4d-2 and 4d-3 pass on this
   commit: the 21 envelopes of an ordinary carrier run and the 16818 bytes of an ordinary
   recovery state are as before.

## Observations, no condition

- `KeepRun` on a stream without `ReserveRelease` says `ErrNeverFits`, and for a first run
  that is an error of `Step`. 4d-4b has to turn the reserve on before `allowRuns`.
- `phaseMemory` (64 MiB at B) and the checkpoint that refuses after a run mean that a
  closure takes some hundreds of transactions and then none until a new authority. The
  author says so; it ends with slice 5.
- A new transaction whose session can never have the affinity is now told "not now" each
  time, where it was rejected for good before X1's cure. I found no way to such a session.

## Not checked

- ZFS itself: no pool here. The statement about the tail of zeros is reasoning.
- The whole crash sweep (`HFS_CRASH_EVERY=1`); the author's tests were read, not run
  again, except by the quick set.
- A cache domain's word in a real view (G2), and the daemon's roles (4d-4b).
- Grants that are issued again after NO_EFFECT, and what they leave in a stream's count.
- `-race` for my new tests; two binaries; FreeBSD at run time; the lab; the full suite.

## Runs

- `python3 tools/quickset.py origin/main` on the tests branch against d490007b, twice,
  and I say why: the first run (d3b2abb8) stopped at lint after 90 s over a switch in one
  of my own tests, before any test ran. The second (18eacbdc, only that switch changed):
  **RESULT PASS, 324 s**. Build and vet for Linux and FreeBSD, lint, the doc checks,
  logicalview, segment, origintxn, sequencer, normalnode's changed tests, daemoncli,
  storagecrash, powercut, csidriver. None of my tests of this slice is red on purpose.
- 324 s is over the five minutes of the rule. The sequencer package alone takes 247 s;
  my tests of this slice add about 15 s to it.
- The quick set notes that code of `internal/fsservice` and `internal/origintxn` changed
  and no test of those packages did; their tests of this slice are in the sequencer
  package.
- Host: `vm` (`uname -n`), Linux, 4 cores. No lab, no other host. Logs in new
  `mktemp -d` directories.
