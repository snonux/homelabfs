# Independent review: `hfs-fence grant` (task mb5)

2026-12-31, of `d1a170bd8` and `bd7a1ebb9`, against [part 11](../spec/Takeover/11-broker-process.md#grant-as-built), [Fence store](../spec/Fence-store.md#launch-guard), [a later start](../spec/Takeover/04-rc14-rc15-rc04-accept-loss.md#a-later-start-of-the-guest) and [runbook 06](../lab/Runbooks/06-takeover.md). My tests: `internal/fencebroker/grantrun/review_mb5_grant_test.go`.

**Verdict: PASS with conditions.** I found no approval that gives two launches, no start of a launch that nobody approved, and no guest that is wedged for good. But a grant for a guest that still runs makes the proof of its next stop worthless, and the text says otherwise (G1). The text of G1 and G5 is due before the merge, the rest before a real use.

## Findings

| # | Finding | Severity | Due |
| --- | --- | --- | --- |
| G1 | An approval for a launch that runs is taken. The next takeover stops that launch and gets no proof, not even the recorded stop; and the old grant still starts the guest behind that stop | medium | text before the merge, a look at the host before a real use |
| G2 | "It may start" beside an open stop of that guest, while the guard refuses it | low | before a real use |
| G3 | Behind a stop of a launch that never was, the approval is about that one, and nothing names the launch that ran and has no proof | low | before a real use |
| G4 | A proof that a killed run gave up lets another approval through that says `"without_proof":false` | low | before a real use |
| G5 | Runbook and part 11: four sentences | text | before the merge |

**Four tests were red,** one each for G1 to G4; green since the [cures](#cures).

## G1: a grant while the guest runs

`TestReviewAGrantWhileTheLaunchRuns`, **red**. The guest was fenced, granted and started once, and runs in launch B. A person signs that B is over, by mistake or to have the grant ready; the look prints that approval for a running guest too. The command grants C. Later a takeover stops B, and the stop is COMPLETED.

- The first look at the proof is refused, as the tombstone holds a grant. The recorded stop is refused too (*held a grant for a later launch*). So the takeover waits with the volume closed.
- The grant of C still stands. The guard starts the guest behind the stop under an approval of before it. Point 3 says that an approval of before a later stop is refused; that is so only for one that was not used yet.
- The way out is that very start: then B is over by a later start (`TestReviewTheStartUnderAnEarlyGrantIsTheProof`). So no data is at risk, only time.

Point 7 says "Earlier is safe for the data, but … has to ask for the recorded stop". That holds for a grant behind the stop (`TestReviewAGrantBehindTheStopLeavesTheRecordedOne`), not for one before it.

**Cure, before the merge:** say in points 3 and 7 what a grant for a running guest costs and how it ends, and in the runbook that no grant is given ahead. **Before a real use:** the command runs on the host as root, so it can ask the helper's `inspect` as the launch guard does, and refuse unless the guest is `Stopped`, with no process and no context.

## G2: it may start, and it may not

`TestReviewItMayStartBesideAnOpenStop`, **red** twice. A grant stands and was not started, and a stop of the guest is open, as after a kill of `broker-run`. `Show` and the same approval again both say *may start as launch …*. `PermitLaunch` refuses every launch until the operation ends. `at` returns before the look at open operations. The operator meets the refusal at the next command, so nothing is lost.

**Cure:** both say *once operation … is ended* if the guest has an open one.

## G3: the launch that is not named

`TestReviewAStopOfALaunchThatNeverWas`, **red**. A stop of A, which ran, ends `UNKNOWN`. A second request names X, which was never started (a launch file with a slip in it, from which the inventory has the launch too; else the inventory refuses X), and ends `UNKNOWN` too. Now `Newest` and `Revoked` are both X, though A was started last and X never was. The person signs that X does not run, and gives up the proof of X. The grant then takes A's proof away as well, and A is not in the output at all.

A launch that has a start record cannot come there: the broker refuses a stop of one behind which another was started. The guard still sees that the guest is down before it starts.

**Cure:** `Newest` is the launch of the last start record, unless the last revoked one may be newer without a record (an older guard); then name both. The output names each revoked launch without a proof, not only the last.

## G4: given up by somebody else

`TestReviewAProofThatAnotherApprovalGaveUp`, **red**. A run is killed between `GiveUpProof` and the grant. A second approval, by another person, with `"without_proof":false`, is granted. The look does say that the proof was given up, but the paper that counts says the opposite.

**Cure:** with `ProofGivenUp` the approval has to say `true` too, and the look prints it so.

## G5: text

1. **Runbook, step 4.** The file can only be put into a guest that runs, so its daemon must not start by itself (`homelabfs_enable=NO`). Say that before `hfs-fence launch`, and that the path is in the memory file system of section 2, step 5. Without a file the daemon refuses to start, so a slip costs nothing; with an old file on a disk the node names the wrong launch.
2. **Runbook, step 5.** The daemon starts behind the two files of `takeover-base` and without `--ordered-formation-dir`. It stands in the linked part, but here the order reads as if the daemon could come at any time.
3. **"Once more" is one launch, not one start.** In one boot of the host the guard takes the granted launch as often as it is given (`TestReviewOneLaunchStartsMoreThanOnce`), also after the command calls the approval used. Part 04 and the look say so; part 11, points 3 and 4, do not.
4. **Keep the approval.** The audit has only its digest, and no name. Who granted a start is known only as long as the file is there. The runbook says to keep the output, not the file.

## The seven questions

1. **Two starts, or one that nobody approved: no**, but for the same launch again (G5.3) and G1. `TestReviewNoApprovalGivesTwoLaunches` replays each approval over 300 histories (more than 300 starts), with other white space, kills, stops and guests that end by themselves. The digest is only a second lock: `over` alone refuses an old approval. Two runs at once give one launch, as the second look is under the lock. A file of another guest or node is refused. A store that is put back **together with its copy** to before the grant takes the approval again; nothing can see that, as [part 04](../spec/Takeover/04-rc14-rc15-rc04-accept-loss.md#a-later-start-of-the-guest) says of the guard.
2. **`NextStartOf`:** right for a guest that ended by itself, for a host that starts again before or behind the start, and for several stops of real launches. `Proof` is that of the broker's own check. Wrong only in G3. A start by an older guard without a record shows as *not started yet*; a start by the present one ends that.
3. **A proof destroyed against the text:** G1 and G3. `without_proof` otherwise does what point 5 says.
4. **Wedged for good: no.** A grant that was not started can always be started once no operation is open; its identities are new, so nothing else refuses them. If the start is recorded and the guest did not come up, the guard takes it again, and in another boot of the host a new approval is taken.
5. **The broker of `Idle` writes two records,** the tombstone and the audit, three with the proof given up. The drawn plan is only held against the allowlist. It could write an incident only if the records changed under the lock. It leaves open operations alone, as with one open it is never made.
6. **Misleading output:** G2. No control character comes through, neither from the approval nor from a JSON error. The printed line takes `-store` as it was typed, and the guard takes only the two installed paths, letter by letter: a slash too many is refused there, and nothing is lost.
7. **Runbook and spec:** G1 and G5. The order of the steps works if the daemon does not start by itself.

## Cures

By the author, all before the merge.

- **G1:** the command asks the helper's `inspect`, before and under the lock, and refuses unless the guest is down. While it holds the lock no guard starts one. `TestReviewAGrantWhileTheLaunchRuns` is turned round for that. The text says never to grant ahead.
- **G2:** with an open operation of the guest both forms name that, and nothing else.
- **G3:** `Newest` is the launch of the last recorded start; the one that was revoked last counts only if no start is recorded. The look names each started launch that was stopped without a proof.
- **G4:** a proof that was given up wants `"without_proof":true` too, and the look prints it so. **G5:** the four sentences are changed.

## Not checked

A real host, FreeBSD, `vm-bhyve`, a file store with a power cut (I used the store in RAM; the file store had its own reviews), the VM tests, which I only read, and the race detector.

## Second look

2026-12-31, by the same reviewer, of `badce18cc`, the cures alone. **Verdict: PASS.** All five cures hold, and I found nothing new that loses a proof, grants a second start or wedges a guest. One sentence is left (S1, text, at the next change of part 11).

- **G1, the host look.** The look under the store's lock decides: a guest that starts between the two looks is refused, and nothing is written (`TestReviewTheHostIsAskedUnderTheLock`). It reads the guest by the same function as the launch guard. A stopped guest passes; a start without a bhyve yet, a locked guest and other disks refuse, only as long as they last (`TestReviewDownIsWhatTheGuardAsks`).
  - **No deadlock with the guard.** It takes the helper's lock and then the store's, the grant the other way round. But the guard tries the store's lock once and gives up, and the helper waits 2 s for its own. So one or both refuse, and the next try goes through.
  - It also refuses where the guard's look would: Rocky runs, other memory, autostart. It does not ask for a closed configuration or a left permit; the guard does, before the start. A start by hand behind the look stays unseen, as before.
- **G2.** The open operation comes first in both forms, before *may start* and *was used*. It ends by the same commands as before, so nobody is held longer.
- **G3.** `Newest` is what ran last by the records. `Proof` is still about the launch that was revoked last, as the broker asks, and the others are named. A start by an older guard without a record is not seen, as before; its stop is, by `Proof`.
- **G4.** The same file goes through after a kill, as it says `true` already. Once a new stop is COMPLETED, `false` is wanted again.
- **The changed tests** are right. The one for G1 now shows that the grant is refused and the stop proven. `blind` stands for a start that the host does not show, and keeps the way out and G2 tested.
- **G5.** The sentences are right, and the order of the runbook works.

**S1, text, low.** Point 3 of part 11 says that an approval of before a later *stop* names an old launch. With the new `Newest` only a later *start* does that. If a granted launch is stopped before it ever started, an old approval is for the newest launch again, also a used one with other white space. It gives one launch more, but the one before is revoked and never ran, so it is still one start (`TestReviewAStopOfAGrantThatNeverStarted`). **Cure:** strike "or a later stop".

Not checked: as above; the takeovers in VMs run beside this.

## The launch that the guest is told

2026-12-31, by another reviewer, of `3a2ece940`. **Verdict: BLOCK, until L1 is cured** (a few lines). No fenced guest starts without its approval by this change. But L1 lets another machine take the launch of a guest, and then the proof of a stop can be wrong. That was not so before.

| | Severity | Due | Finding |
|---|---|---|---|
| L1 | high | before the merge | A clone of a guest is told the launch of the guest that it was cloned from |
| L2 | medium | before the merge | Without the tmpfs an old launch file on the disk stays, and the daemon believes it |
| L3 | low | before a real host | A FILE right in `/var/run` or `/var/db` hides that whole directory at boot |
| L4 | low | before the next VM run | The first launch in the VM tests is checked less than before |
| L5 | low, text | with L1 | Four sentences |

**L1.** `vm clone` of vm-bhyve keeps `bhyve_options`, so with it the permit of the *old* guest, and removes the UUID, so the clone gets a new one (`vm::generalise`). If somebody starts the clone while that permit is there (in each start by the guard for a moment, behind a killed guard for as long as it stays), bhyve gives the clone the serial number and the SKU of the other guest.
Its disk has the node's identity, so its daemon starts as node A in launch L. Then the permit goes, the broker stops the guest itself, and the helper looks for processes and contexts of that name only: it proves that L ended, while a daemon in L runs on in the clone and can serve what is stale. Before this change such a daemon found no launch file and did not start.
So points 4 (*a clone … does not carry the launch*) and 5 (*no proof is given meanwhile*) of part 11 are not true. The firmware says which machine it is: type 1 has the UUID of `-U`, and the old VM test compared just that; `system` in `smbios.go` reads over it.
**Cure:** take the UUID at offset 8 (the first three fields little endian), and refuse with `ErrNone` if it is not the VM of the SKU. A configuration that was copied by hand with its UUID stays open: say so in the limits.
Tests: `TestReviewTheTextIsForThisMachine` (was **red**), `TestReviewACloneIsNotSeenByTheProof` (the host's side as it is).

**L2.** If the mount fails, the service ends before the command. If the command refuses the directory, or cannot open `/dev/mem`, it leaves the file as well. A file that a person once put on the disk below, as the grant still prints it, is then there; the daemon looks at owner and mode only, not at the file system, and rc starts it in any case.
It joins with an earlier launch, whose end may be proven. Point 3 of part 11 promises that there is no file. **Cure:** the service removes FILE before it mounts, and again on each failure. Safer still: the daemon refuses a file for which `EmptiedByBoot` says no. Test: `TestReviewNoOldLaunchWithoutATmpfs` (was **red**).

**L3.** The service mounts over the directory of `homelabfs_launch_out`, whatever is in it. `/var/run/launch` hides the pid files and sockets of the boot, `/var/db/launch` the package database, `/etc/launch` all of `/etc`. **Cure:** mount only over an empty directory, else warn and fail. Test: `TestReviewNothingIsHiddenByTheTmpfs` (was **red**).

**L4.** `handsIn` writes the first launch from what the test knows, and `TestRealVM` looks at its first launch only for the refusal. Before, both compared the serial number, and `handsIn` the UUID, with what the machine says. **Cure:** compare `kenv smbios.system.serial` and `.uuid` there again; the missing node does not hinder that.

**L5.** (a) Runbook, section 2, step 5: `kenv | grep smbios` is empty on a guest of `bhyveload` even if all is well, as `smbios.go` itself says. Use `dd if=/dev/mem bs=4096 skip=241 count=2 | strings`. (b) The same step does not say that the service comes with the package, so a guest with a copied program has none. (c) It asks for 0600 for the daemon's user; the launch file is root's, 0444. (d) Part 11, points 3 to 5, as in L1 and L2.

**What held**

- **The permit.** It is written behind the record of the start, for the launch of that record. A half one names no launch, or makes bhyve end. The next start never carries the text of a killed guard, and a refused one leaves none (`TestReviewTheNextStartDoesNotCarryTheOldLaunch`).
- **A second run of the same guest by hand** with a permit that stayed. It is the same launch of the same VM, in the same boot of the host. `arm`, `stop`, `observe` and the look behind a later start all refuse beside the permit. Once it is gone they see the process, the context or `vm list`. A stop of L then ends that run too, and its join record names L. Apart from L1 I found no wrong proof.
- **A fenced launch** gets no permit: `RecordStart` refuses it before anything is written.
- **The tables.** I compiled `smbiostbl.c` of releng/15.1 with small stubs; the parser reads the launch from its real table. It lies at `0xF1000`, and bhyve makes it behind `bhyveload`, so the loader cannot spoil it. 5,000 damaged tables: no panic, no half answer.
- **bhyve's options.** The two values have no `%` and no `\`, and nothing in vm-bhyve sets the same names. vm-bhyve puts `-U` behind `-k`, which does not matter.
- **The boot.** `FILESYSTEMS` puts the service behind the ZFS mounts, `BEFORE` puts it ahead of `homelabfs`, and its failure does not stop the boot. By reading; there is no `rcorder` here.
- **The file** is replaced by a rename, so a daemon that reads sees the old or the new one, and within one boot both are the same.

**Not checked:** a real bhyve, FreeBSD, any VM, the whole packages, lint. I read vm-bhyve in its branch `master`, not in the 1.7.5 of a host, so look there too that `vm clone` removes the UUID.

**The author's cures.** L1: the command takes a launch only in the machine whose UUID stands in the same tables; part 11, points 3 to 6, says it, with what stays open. L2: the service removes the file before anything else, so each failure leaves none.
The daemon itself does not ask for a tmpfs: a file that a person writes by hand stays possible, and then that person answers for it. L3: only over an empty directory. L4: both compare the serial number and the UUID again. L5: the four sentences.

**Second look,** 2026-12-31, by the same reviewer, of `e536c4e16`. **Verdict: PASS;** the BLOCK is lifted. L1 is closed in the guest: a clone has another UUID and gets no launch. The host still does not see a clone, and needs not: without a launch file its daemon does not start. Points 3 to 6 of part 11 say what the code does, with the copy by hand as what stays open. L2 to L5 are cured.
The script brings nothing new that is wrong. Without a slash, right under `/`, or with a slash at the end it warns, writes no file and lets the boot go on; the first and the last can leave an empty tmpfs there. As it removes first, a FILE that names another file by mistake deletes that one: no condition, as it is root's own setting. By light tests and a run of the script with a false `mount`, no VM and no FreeBSD.
