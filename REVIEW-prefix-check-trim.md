# Review of `prefix-check-trim` at `9bed4c3f` (task 1m5)

**Verdict: PASS with conditions.** The cure is right, and it can merge. I found no way in which a file that is really gone or changed is forgiven, and no segment that a pass leaves out.
R1 is an older fault in the same function. My tests are on `prefix-check-trim-review-tests` (`c59aa93a`). No product code was changed.

| | What | Due |
|---|---|---|
| R1 | A pass can take 8.5 times as long as the spec promises, because the open segment grows during it | its own task, before `Storage.Trim` is on by default |
| R2 | Three sentences about the trim are no longer true | with the next change of these files |

## Can a file that is gone or changed be forgiven? No

A miss is forgiven only if the cursor, read under `sourceCut`, no longer names that file. So the question is who changes the name. I went through every rename, unlink and change of the cursor:

| Place | What the check sees |
|---|---|
| A trim that stops half way | `TrimClosed` returns what it unlinked, and the cursor then drops everything up to the floor, under the same hold. The files left behind are below the floor, so no start needs them. Tried at unlink 1 to 3 and at the directory sync after each |
| A trim whose first unlink works and still returns an error | Nothing counts as removed, the cursor keeps the name, and the volume stops. That is the safe side |
| A floor inside a segment | `TrimClosed` refuses it before the first unlink. `DropThrough` alone would keep that segment |
| A floor at or behind the last segment | `TrimClosed` wants a next segment, and `DropThrough` never drops the last one |
| A SEAL that renamed, in a commit that then failed | The cursor is invalid and the volume is blocked before the commit lets `sourceCut` go. The check says nothing, and nothing is served |
| A complete verification during a commit | It holds the tail's lock from `Invalidate` to the new cursor, so the check never sees the state between. If it fails, the volume is blocked |
| The undo of half a frame | It cuts only behind the last complete frame, and the cursor never pins more than that. A failed append blocks the volume |
| The torn tail repair and the start | They end before the check starts. The first trim of a start runs before it too, or takes `sourceCut` |

**The comment is right:** each of these holds the write side from the change on the disk to the change of the cursor. One place is outside it: `VerifyControlledSource` may run a complete verification under the *read* side, and that can rename. It
would need a SEAL under its open name, and a volume in that state is blocked already. It also refuses with the trim on.

**`ErrNotExist` from something else** (a directory gone, a dataset not mounted): the cursor still names the file, so the volume stops, after two opens at most. It also stops if a SEAL came just before. Any other error stops it at once.

**A file that really goes in the same moment as a trim** of other segments is found.

## `First`, the loop and the commits

- **`First` is unique and stays.** Each segment must begin right after the last frame of the one before, and each has at least its OPEN, also an empty one. So the numbers only rise, and the binary search is right. A rename does not touch the number.
- **The loop does not spin.** Another round needs another name, and a sealed name is final. In six passes with a SEAL or a trim inside them, no segment was opened more than twice.
- **It does not hold up a commit.** The check takes the read side for one look at the cursor and holds nothing else then. It may have to wait for a long trim itself, and `Close` then waits with it, as before.
- **With segments that fall away** a pass has fewer pieces and ends early; the next one still starts on time.

## R1: a pass can take many times its period

This is older than the branch, and the branch does not make it worse. But it breaks the promise that damage is found within two passes.

`prefixPass` divides the period by the pieces at its **start**. The open segment is pinned only when the pass comes to it, and by then it may have grown. All its new pieces are read at the old, slow interval.

**Steps:** the trim is on, and the first step of the history has sealed a small segment. A pass begins with that one and a new open one: 2 pieces, so one piece each 150 s. While the pass waits for the first piece, commits fill
the open segment to 1 MiB, the size that the daemon uses. The pass now reads 17 pieces, which takes **42 minutes instead of 5**. (If the sealed segment has two pieces, as after a step of 256 small frames, it is 18 pieces at 100 s, so 30 minutes.) Damage in the first segment that comes right after it was read stays unseen for that long,
and the spec promises 10 minutes. With the trim off it is much milder: the first sealed segment has 16 pieces, so a pass takes at most about twice its period.

**Cure, either is enough:** divide the time that is left by the pieces that are left, before each segment; or read each segment only up to the size and digest that it had when the pass began, under the name that it has now.

Test: `TestKnownGapAGrowingSegmentStretchesThePass`. It counts pieces, not time.

## R2: sentences that are no longer true

- `commit_tail.go:45` and line 56 of the spec part: *"the service has no trim"*. It has one.
- `trim.go:22`: *"no ... background recheck runs while segments go"*. It does run, and this branch is about exactly that.

## Is the fault really impossible with `Storage.Trim` off? Yes

- **The false stop** needs a second miss, and after a SEAL only an unlink can cause that. With the trim off nothing unlinks a verified segment: `TrimClosed` has one caller, the store calls it only with the trim on, and the trim at the start returns at once.
- **The one other unlink** in the journal takes away a file without a complete OPEN, which the cursor never had.
- **The segments left out** need `DropThrough`, which has the same single caller.

In my test with the trim off no segment changed its place, no name in the cursor was missing, and nothing called `Unlink`.

## Checks

- My ten tests pass with `-race`, nine of them five times and R1's three times. They depend on no speed.
- They catch a broken cure: without the read lock `TestPrefixCheckInsideATrim` fails, and with every miss forgiven the loop never ends.
- `python3 tools/quickset.py` on `c59aa93a`, which holds `9bed4c3f`, with golangci-lint 2.15.0 and shellcheck 0.11.0: PASS, 217 s.
- Not run: the author's 200 repeats and package runs, the full suite, anything on ZFS, FreeBSD or the lab.

# Second part: `prefix-check-pace` at `9400a49e` (R1 and R2, task 2m5)

**Verdict: PASS with one small condition.** R1 and R2 are cured, and the branch can merge. The author's long runs were still going, so this judges the code. My tests are on `prefix-check-pace-review-tests` (`9a7c5732`). No product code was changed.

| | What | Due |
|---|---|---|
| R3 | The spec's bound for a pass leaves out that each wait wakes up a little late, and that now adds up | one sentence, with the next change of that spec part |

## The attacks

| Attack | Result |
|---|---|
| A late pass reads the rest in one burst | No. Two reads are never closer than `min(BusyInterval, Pass / pieces)`, also on an idle volume, also when the process stood still for a day |
| The guaranteed share under load | Stays: one piece per `BusyInterval`, also with a period of one nanosecond |
| Nothing right after the open, the last piece by the end | Stays. The first piece comes one interval after the start, and the last one at the end if the time is enough |
| Segments that fall away, are added or grow, in every order | 1,000 random passes with load and pauses mixed in, and 18 passes on a real volume with SEALs and trims inside them, a third of them with the trim off. Each keeps the bound of the spec, and no segment that stays is left out |
| A segment that grows between the plan and the open | The pieces that were not planned come right after the end of the period, one `BusyInterval` apart. They are not spread over a new period |
| A period shorter than its pieces need | Idle, the pass takes its period; under load, one `BusyInterval` for each piece |
| A clock that jumps | Ahead, it is like a process that stood still. Back, the pass still ends at its end. A change of the wall clock does neither, because every time in a pass carries the monotonic reading |

The new count takes the tail's lock once for each segment that is left, so at the limit of 1,024 segments about half a million times in a pass, spread over the period. That does not hold up a commit.

**With the trim on and off** the text of the spec is what the code does, but for R3. Its numbers are right too: 1.6 s for a segment of 1 MiB, 26 s for one of 16 MiB, and 190 MiB for the largest journal that is read at `BusyInterval`. The three sentences of R2 are now true.

## R3: late wake-ups add up

Before, an idle pass was timed from its start, so a wait that ended late cost nothing. Now each wait counts from the last read. That is right, because it is what prevents the burst. But where `Pass / pieces` is at or below `BusyInterval`,
no slack is left to take the delay.

**Steps:** a journal of 190 MiB (3,000 pieces), idle, and each wait ends 1 ms late. The pass takes 303 s, and the spec says at most 300.1 s. With 100 pieces it is 300.001 s. At 1 GiB it is 316 s, far below the 27 minutes that the spec allows there.

It is one delay for each piece and no more, so it is harmless. The spec could say that each piece may also add the time by which its wait ends late. Under load it was like this before. Test: `TestPassPaceLateWakeUpsAddUpOnce`.

## Checks

- My six tests pass with `-race`, three to five times. All go by a clock of their own.
- A pace without the smallest distance and one without the guaranteed share both make them fail. A pace that plans only once does not: it still keeps the upper bound. By reading, the author's turned test of R1 catches that one, because it wants the exact period.
- `python3 tools/quickset.py` on `9a7c5732`, which holds `9400a49e`: not finished when this was pushed.
- Not run: the author's long runs, the full suite, anything on ZFS, FreeBSD or the lab.
