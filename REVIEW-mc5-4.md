# Fourth review of mc5: the cure of the alarm, and the run on a pair of VMs

> **What:** independent review, report only. Part 1 is `b8b70dfe`, the cures of C1 and C2 of review 3; part 2
> is the run on two VMs, at `ad19bf3f`. **When:** before the merge, before the run, and before the key is set.
> **Sections:** part 1, part 2, what ran.

## Part 1: PASS

**C1 and C2 are met, and I found nothing new that is unsafe.** No condition is left for the merge or for the key in a VM.

| Attack | Result |
|---|---|
| C1: SIGHUP after an unstage (`TestReviewSighupWithoutStage`, red before) | The alarm ends at the first answer |
| Does that allow too much? (`TestReviewUnstageArmsOneOnly`) | One restart, no more: the next stage's first kill is followed by a restart, its second by IO, also under a new supervisor |
| A stage that is recorded and not served, because its claim was lost (`TestReviewLostClaimDoesNotArm`) | Nothing is allowed, the alarm stays 1, and the next kill gives IO |
| Records that are damaged, then readable again (`TestReviewUnreadableRecordsThenGone`) | Nothing is allowed until they can be read and hold no stage |
| C2: one bad look, and `nfs_csi` unusable at the start (red before) | The series is 1, and the later `refused` keeps `spent` |
| Supervisor killed 0 to 200 ms after its daemon | The series says what the file says, 10 of 10 |
| N1, the data race | Gone: look 1 is green with `-race` |
| The key off, compared with what I saw in review 3 | The same |

Two small things, both without a condition and by reading:

- **"A good answer" without a stage can come from a daemon that is blocked for good.** The answer is `refusing` in both
  cases, so SIGHUP ends the alarm then too. It is not unsafe: such a daemon tells `no_restart`, so no restart follows its kill.
- **`settled` reads the records in the supervisor's loop.** If their disk hangs, signals wait up to 10 s, once. The
  look before it, for SIGTERM, always did the same.
