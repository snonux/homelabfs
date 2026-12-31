# Review of cb5: an older disk is filled before its node comes back

2026-12-31, by one independent reviewer who changed no product code: a review of the refusal, of A's copy and of `disk-fill`, then a second look at all
cures. The design is [A node comes back on an older disk](../design/Fill-an-older-disk.md).

**Verdict: it may merge, off by default. No way is known in which a write that a client was told of is lost without a word, beyond the limit that the
design names** (a picture of A from before C's stop, no copy that goes further, and A lost for good before C is back). The second look was by reading alone.

| Finding | Cure | Shown by |
| --- | --- | --- |
| H1. The command took the roles from the installed authority file, which stays the one from before a takeover. It filled the partner of a successor as if it were the third node, and compared journals that were over | The newest kept activation that A's and B's disks both show | `TestAThirdNodeIsFilled`, `TestAPartnerIsNotFilled` |
| Beside it, older: `takeover-start` never asked the node that is given up, though it can be the only one that has a write | It is asked, 2 s behind the others; a hang is logged | `TestTheLostNodeKnowsMore`, `TestTheLostNodeHangs` |
| H2. C lost its power between A's certificate and its own end of a write. A never wrote that frame of C down, and the certificate refused C's disk for good | A writes down the choice of the slot under way too | `TestCIsGoneInTheMiddleOfAWrite` |
| M1. A second fill with older pictures passed | The marks of the first one say how far each journal of A and B goes | `TestAgainWithOlderPictures` |
| M2. A picture of A that was too old passed if nothing in it named the gap | A's journal has to end no lower than any copy of it, so B's picture comes first | `TestWhatIsNotFilled` |
| M3. Half a frame of C's last start refused the disk for good | It stays if nobody has more of it | `TestHalfAFrameOfTheLastStart` |
| Own: a write of B, certified between the two pictures, refused a good disk of C now and then | What A and B say of each other does not count. It is printed | `TestAWriteOfBBetweenThePictures` |
| Second look, M1. A disk from before two takeovers was filled, and can never start | Refused | `TestADiskFromBeforeTwoTakeovers` |
| Second look, M2. The text sent the operator back to the last disk, which behind one start on the older one is refused too | Another text. *Since then:* it comes back [behind a takeover without it](../design/Fill-an-older-disk.md#the-disk-of-the-partner-or-of-the-sequencer) | `TestAPartnerIsNotFilled` |
| Second look, L3. The last disk died within a fill, and its frames that nobody was told of were asked for ever after | No mark for C's own journals | `TestTheLastDiskDiesInTheFill` |

**Left as it is:** a promise of A or B to a takeover that C's disk does not know and that no answer followed. etcd has the reservation before any promise, and `D1` reads it.

## The partner and the sequencer

2026-12-31, the same way: one independent reviewer, by reading alone, and a second look at the cures. **No way was found in which a write that a client was told of is lost.** The first text of the steps was not complete.

| Finding | Cure | Shown by |
| --- | --- | --- |
| H1. A disk from before the last takeover never comes back behind the next one, and the text promised that it does | Step 4: it follows the authority of now first | `TestAPartnerOnADiskFromBeforeTheLastTakeover`; the refusal in `internal/normalnode/successor_activated_test.go` |
| H2. A disk with `replica-lost-v3` comes back and is refused in each later pair. The next loss closes the volume | Steps 3, 4 and 7 look for it | the VM test looks that the trace is not there |
| M. Keep the disks until the end; stop X first; what to do if A ended is about the partner only; the last disk back in its place is a restart like any other | The steps say so | text |
| L2, older. A did not write down the last frames of a node that was back at once in another launch until the next checkpoint | A looks whenever the launches change | `TestALookBehindANodeThatIsBackAtOnce` (the rule alone) |

**Left as it is:** for some seconds behind such a return A can log that a frame of the old launch is not in its memory.
