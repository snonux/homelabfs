# Review batch 3: 0b5, s15, t15, 5b5, 6b5

> **What:** independent review of closed tasks, report only. **When:** before
> follow-up work on them; drop this file at merge. **Sections:** Checks run;
> BLOCKING; NON-BLOCKING; What holds; Verdict.

```text
Review round 1 for 0b5, s15, t15, 5b5, 6b5
Checks run: see below; no failure in the reviewed code
BLOCKING: 5b5, internal/nodemount/unmount.go:48, an Unmount that times out
  behind a running mount child leaves no trace, and Stage then succeeds
NON-BLOCKING: 9 items for 5b5, 1 for 6b5, 2 for the batch
Verdict: BLOCKED (5b5 only; 0b5, s15, t15 and 6b5 PASS)
```

Base: `origin/main` `701c9780`. No code was changed and no lab host was
contacted. "Seen" means that I ran it, "read" that I only read the code. Probes and
mutants ran through `go test -overlay`.

## Checks run

| Check | Result |
|---|---|
| `go test -race -count=1` of `nodemount`, `nfsfront`, `snapshot/...`, `fencebroker/...`, `admin/...` | pass (`nfsfront` 219 s) |
| `replication/simtest` without `-race`; `TestS01` and `TestS02` with `-race` | pass (95 s; 33 s) |
| `replication/simtest` in full with `-race` | **no result**: hit Go's 10 min limit on this 4-CPU machine beside other tests. Test-automation.md asks for the run without `-race` before a merge |
| `go vet` of the touched packages; `GOOS=freebsd go build ./...` | clean |
| `golangci-lint` of the touched packages | 7 old `errcheck` reports in `nfsfront/budget_exhaustion_test.go` and `deadline_test.go`, not touched here |
| README size, doc size (`--base b85afb6c`), index, links `--live`, `tools/docs` tests | pass on `701c9780`. On this branch the index check fails for this file alone |
| Merges `aa90f233`, `4273ae08`, `783178a5`, `9b0caf29`, `a1701b95`, `701c9780` | each tree equals git's own merge of its parents: no conflict, no hand edit |
| `crap-check.sh` | **not run**: not installed here |
| `TestRealNFSMount` | **not run**: no NFS client here. The requester's two passes are not checked |

## BLOCKING

**5b5, item 5: `Stage` can still undo an unfinished `Unmount`**
(`internal/nodemount/unmount.go:48-52`, `record.go:131`).

`Unmount` joins a running mount child first and returns if that child does not
end. `Retiring` is set only after the join. So this `Unmount` leaves nothing in the
record.

How to see it, with the fake guest:

1. The mount child takes 40 s. `Stage(1)` answers `mount-running`.
2. `Unmount(1)` answers `DEADLINE_EXCEEDED`, `mount-running`. The record says phase
   `mounting`, `Retiring` false.
3. A minute later `Stage(1)` succeeds: phase `mounted`, one mount in the table.

This contradicts the task ("Stage must not undo an unfinished Unmount"), the
commit message, the comment on `Retiring` ("Unmount was called for this
generation") and the comment on `TestStageDoesNotUndoAnUnfinishedUnmount`. That test covers
the refused mount only.

The impact is low: the mount passed its identity check, a repeated `Unmount` still
removes it, and nothing imports the library. I block because the card makes an unmet
criterion blocking. Either of these resolves it:

- set `Retiring` before the join and let `admit` refuse on it in every phase, with a
  test; or
- decide that such an `Unmount` does not count as begun, and correct the comments.

## NON-BLOCKING

### 5b5

1. **A driver crash can cause a false G8 failure after a clean stop.** Older than 5b5.
   `Attempts` is counted before the child exists. If the driver dies in between, the
   next one makes the real first attempt as number 2. Seen: one real umount, it works
   at once, the record says `Attempts:2 Defect:umount-retry-after-clean-stop`.
   A failed start of the child counts too (read).
2. **Driver downtime counts as an overrun.** Seen: busy umount, driver down for 20 s,
   the next attempt works. `Overrun` is true and `UpperBound` false, so it looks
   proven. This fits the definition, but it says nothing about the kernel. For G8 the
   reader needs to know that no driver ran.
3. **A real overrun is not reported while the superblock lives.** Seen: umount ends
   after 18 s, superblock stays. The record is right, but there is no log line and no
   `Observe` call, and `Abnormal()` is empty. After a guest reboot there never is one.
   Rule 7 of CSI.md asks for the record, the log and the metric.
4. **`Abnormal()` can name the wrong cause.** Seen: gave up busy, the next umount works,
   superblock alive. It still says `umount-busy` although the target is free.
5. **A removed directory is not recognised.** If the local directory below the vanished
   stage is deleted, `mountinfo` shows its root with `//deleted`. The bind is then
   `unknown-mount` and stays, as before 5b5. Fails closed.
6. **Records of the older version.** They load. Two effects, both seen: a wait pending on
   the superblock gets `Done` = the time of the next call (28 s), with `Overrun` and
   `UpperBound` set; and a refused mount with an unfinished `Unmount` has no
   `Retiring`, so `Stage` takes it back once more. An older driver refuses the new
   records as a whole (read: unknown fields), although the format number is still 1.
   No such records should exist, because nothing uses the library.
7. **Mutants that survive.**
   - `>=` to `>` in `isDirectoryBelow` (stacked parent mounts);
   - the `/` in `within`: the sibling `/kub` in `TestDirectoryBelow` is shorter than
     `/kubelet`, so it is never chosen;
   - `Gone` set for a publication.
8. **`UpperBound` is set for an adopted child too**, although the driver then saw the end.
   The comment says "no driver saw the umount end". Conservative, older than 5b5.
9. **No `Red first:` annotation** in the task record, which step 5 of the card asks for.
   The mutants below show the same thing. Suggested text: item 1
   `TestLatePageIsNotAnOverrun`, 2 `TestSecondMountOfAViewOrExportIsRefused`,
   3 `TestBindOfTheLocalDirectoryIsUnmounted`, 4 `TestExitStatus16IsNotBusy`,
   5 `TestStageDoesNotUndoAnUnfinishedUnmount`.

### 6b5

1. **An inside handle can answer JUKEBOX repeatedly too.** CSI.md says that an answer for a
   handle inside the view "rests only on the directories of its own path". That holds
   for the proof. But if the edge is not remembered, for example after a restart, the
   search also reads other directories and starts again when one of them vanishes.
   Seen: a sibling directory is replaced just before each read, and 5 of 5 calls for an
   inside file answer JUKEBOX; once quiet, OK. It needs exact timing, so it should pass
   by itself in practice. Say "once its path is known".

### Batch

1. **0b5:** `Canary-patterns.md` has a few lines longer than their neighbours after the
   edit. Cosmetic.
2. **t15:** findings R2 to R4 of `t15-review-2` are still open, as that review allowed.
   They belong to the wiring slice.

## What holds

**0b5.** Every changed statement agrees with CSI.md D1, D3, D7 and D8, with
Volumes.md and with Canary-volumes.md. The refusal of RO and subtree views matches the
code: no command builds a `ViewSet`. No fixed-owner rule is left in the four
documents; what remains is history, evidence fields or the preference.

**s15.** The note after the merge is right against the helper:

- `processes` matches the guest's name as a word, so an open `vm console` keeps
  `no_domain=no` and the result UNKNOWN. `hfs-fence -target hfs-test0` on f3 itself does
  the same.
- A word `rocky` makes `rocky_state` answer `running`, and `live` refuses.
- `arm` calls `vm list` four times: twice in its own `live`, twice in the
  supervisor's. The second pair must fit into 40 waits of 0.1 s, hence about 2 s each.

**t15.** The last commit is right.

- With 20 ms pauses before and after `Gate.Open` in the driver, the barrier package
  (3 runs) and `TestS01`/`TestS02` pass under `-race`.
- The single check of the pins after the gate opens is safe: in the cases with pins they
  are installed before the hold and only replaced by the same ones.
- The new sentence in the spec matches `serviceGate.Open`: the end is published, then
  the gate opens, and a failed open is retried.

**5b5.**

- **Crash at every record write.** 252 crash points: at each sync of a record file and of
  the directory, through stage, publish, unpublish and unstage, with a busy umount or a
  clean stop, a superblock that lives 20 s, and 0, 2 or 20 s without a driver. Always: no
  mount left, never two children, record `unmounted`, `Done` before `Gone`. No overrun
  unless the driver was down for 20 s (item 2).
- **A wrong mount taken for our own.** None found. Device, source, filesystem type and
  place must all match, only before the mount was observed, and only for a
  publication. A foreign bind of that same directory, made after the check that the
  target is free, cannot be told apart; unmounting it loses nothing.
- **Mutants.** 28 code changes: 24 killed, 3 survive (item 7), 1 has no effect.
  Killed are, among others: the view and volume in `conflicts`, each field of
  `isDirectoryBelow` and the check as a whole, exit status 16, both halves of
  `Retiring`, `Done` taken late, both syncs.

**6b5.**

- **Named mutants, all killed.** The lock taken after `confine`, or RMDIR left out of the
  lock, fails `TestViewSetHoldsMovesBack`; a refused `..` without its release fails
  `TestSubtreeRaceDotDot`. So do no lock at all, the lock held for the check only,
  RENAME or REMOVE left out, and a double release. The lock-order mutant
  failed in 4 of 4 repeats under `-race`.
- **Stable under load.** 10 race-built copies at once on 4 CPUs, 8 rounds each, beside
  two copies of the `nodemount` tests: no failure. On correct code the 300 ms wait can
  only pass, so load cannot make it fail; it could at most hide a mutant.
- The comments in `authority.go`, `viewset.go` and `confine.go`, the four searches, and the
  NFS6 wording (`timeout 20`, `umount.err`) match the code and scripts. The 235 ms and
  16 ms are the numbers of batch review 2; I did not measure them again.

## Verdict

| Task | Verdict |
|---|---|
| 0b5 | PASS |
| s15 | PASS (merge and note only) |
| t15 | PASS (merge and `03212feb` only) |
| 5b5 | **BLOCKED** on item 5; small fix, low impact. Decide items 1 to 3 before a G8 run |
| 6b5 | PASS |
