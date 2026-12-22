# Review batch 4: ra5, eb5, 105, jb5, 8b5

> **What:** independent review of closed tasks, report only. **When:** before
> b55's G8 run and follow-up work; drop this file at merge. **Sections:** Checks
> run; Merges; eb5; Other tasks; Not run; Verdict.

```text
Review round 1 for ra5, eb5, 105, jb5, 8b5
Checks run: see below; one test failed once under load (8b5, item 1)
BLOCKING: none
NON-BLOCKING: 8 items for eb5, 1 for jb5, 2 for 8b5
Verdict: PASS
```

Base: `origin/main` `6540ad9d`. `uname -n`: `vm`. No code was changed and no lab
host was contacted. Main moved to `fc30ad6e` during the review; those five commits (v55, u55,
docs) are not covered. "Seen" means that I ran it, "read" that I only read the code.
Probes and mutants ran through `go test -overlay`.

## Checks run

| Check | Result |
|---|---|
| `go build ./...` and `go vet ./...`, linux and `GOOS=freebsd` | clean |
| `go test -race -count=1` of `nodemount`, `csirecord`, `csihostapi`, `retention`, `normalnode`, `journal/segment`, `fencebroker/filestore` | ok, longest 90 s |
| The same without `-race`, as an extra: `fencebroker/...`, `emergency/launchverify`, `runtimeprep`, `secevent`, `replication/delivery`, `replication/receiver`, `daemoncli` | ok, except one failure in `fencebroker/sshexec` (8b5, item 1) |
| `golangci-lint` of the touched packages, `runtimeprep` included | 0 issues |
| README size, doc size (`--base 701c978`), index, links `--live`, 62 `tools/docs` tests | ok on `6540ad9d`. On this branch the index check fails for this file alone |
| `go list -deps ./cmd/homelabfs` | links none of `nodemount`, `csirecord`, `csihostapi`, `filestore`, `sshexec` |

## Merges

| Merge | Against git's own merge of its parents |
|---|---|
| `120b22a4` ra5, `cf7ea06c` eb5, `e62cbb55` 105 | same tree |
| `6540ad9d` 8b5 | same tree without `REPORT-8b5.md`, as the report and its review asked |

After the reviewed commits, only `ec4237a7` changed the code or tests of `csihostapi`,
`csirecord` and `secevent`, and nothing changed those of 105's packages, `fencebroker` or
`emergency`. (`replication/simtest` differs from 105's branch through t15, which
batch 3 reviewed.)

## eb5: PASS

### The items of batch review 3

| Item | State |
|---|---|
| Blocking: Unmount behind a running mount | **Resolved.** `Retiring` is durable before the join; `Stage` answers `unmounting` in every phase, also after a driver restart |
| 1 attempt without a child | Resolved: announced, then confirmed; otherwise counted in `Unconfirmed` |
| 2 driver downtime | Resolved, except for item 2 below |
| 3 overrun not reported | Resolved, except for a crash in a narrow gap (item 3 below) |
| 4 `Abnormal()` | Resolved |
| 5 removed directory | Resolved for the parser (tested on table data) |
| 6 older records | No code needed. The commit does not say so, as the task asked (item 7 below) |
| 7 three mutants | All three are killed now |
| 8 adopted child | Resolved |
| 6b5 item 1, CSI.md wording | Resolved |

### Crash at every record write

I killed the driver at each sync of a record file and of the directory, then
restarted it and repeated the call until it worked: 25,176 runs with one crash
and 2,350 with two. They cover:

- stage, publish, unpublish, unstage; and an Unmount behind a mount that takes 20 s
- clean and killed stops, with and without a new authority
- a umount that works at once, after 3 s or after 18 s, with 0, 1 or 4 busy
  answers before it, or one busy answer after 6 s
- 0, 2 or 20 s without a driver, and a superblock that lives on or not

Always: no mount left, never two children, record `unmounted`, no `Starting` left, `Done`
before `Gone`. Once `Retiring` was durable, `Stage` was refused every time.
`Attempts` was never above the real number of umounts, and `Attempts` plus
`Unconfirmed` never below it. No false defect, no missed defect without an
unconfirmed attempt, and no missed overrun. The only wrong claim is item 2 below.

### Mutants

58 changes to the new code: 47 killed, 11 survive (item 4). The unmutated control
passes.

### NON-BLOCKING

1. **A umount that ends inside the 15 s can be recorded as a proven overrun.** Fix this
   before b55's G8 run. Older than eb5, but eb5 now calls it proven
   (`unmount.go:321`, "at or after the end of the window").
   The driver gives up when the next retry would fall after 15 s, so up to 1 s early.
   Seen, killed server, each busy umount takes 10 ms:
   1. The first call gives up after 14.15 s and 15 attempts.
   2. The next call, 0.5 s later, works at once: `Done` 14.65 s.
   3. The record says `Overrun` true, `OverrunUnproven` false.

   G8 would fail although 14.65 s is allowed. I do not block: it needs a umount that
   stays busy for 14 s (3.4 s is the longest seen so far), it can only fail a good run, never
   pass a bad one, and `Done` shows the truth. Suggested: in `giveUp`, call it proven
   only from 15 s on.
2. **Downtime before the first real umount still gives a "proven" overrun.** Seen:
   1. The driver records the first attempt and dies before the child exists.
   2. It is down for 20 s. The first real umount is busy, so the driver gives up at once.
   3. One second later the umount works. Real time 1 s; the record says 21 s, `Overrun`, not
      unproven.

   `Unconfirmed` is 1, and CSI.md rule 7 calls such a wait inconclusive, so a reader
   who follows the rule is right. The two fields still contradict each other. The fix of
   item 1 could also ask for `Unconfirmed == 0`.
3. **A crash can lose the early report.** Seen: the driver dies after the record with
   the defect is written and before `report`. The next driver finds `Done` set and stays
   silent while the superblock lives; after a guest reboot nothing is ever reported.
   The record itself is right. A G8 script should read the records, not only the log.
4. **Surviving mutants.** One has no effect today (`admit` without its
   `PhaseUnmounting` case). For the other ten I found the code right, but no test fails:
   - `Last` not set when an attempt starts
   - an announcement not taken back when an earlier child still runs
   - `join` setting `Last` for a mount child too
   - a blocked umount without a window marked as overrun
   - a second pause replacing the first in `Unattended`
   - the pause limit at 5 s instead of 2 s
   - an unproven overrun not becoming proven when a later attempt is busy
   - the same one becoming proven on another error than busy
   - no report when an unproven overrun becomes proven at the end
   - a publication's fault reported twice
5. **Rule 6 of CSI.md says a little too much.** "An unmount that waits for a running
   `mount` is on record before it waits" holds once it has its turn. Seen: a `Stage`
   call still waits for the mount, an `Unmount` with a 5 s deadline ends with
   `call-running` and leaves no trace, and that `Stage` succeeds. The comment on
   `Retiring` says this correctly; the spec should too.
6. **`UpperBound` can be set although a driver saw the end.** Read: if reading the mount
   table fails just after the child was joined, the next call has no child any more.
   `Last` holds the real end and could be used. Conservative.
7. **Item 6 of batch 3 is not mentioned.** The task asked to say that no older records
   exist. Neither the commit nor CSI.md does.
8. **No `Red first:` annotation** in the task record, which step 5 of the card asks for. The
   mutants show that the tests fail without the fix. For the blocking item name
   `TestBlockedMountIsJoined`.

## Other tasks

**ra5: PASS** (merge and `ec4237a7`). The new wording is right against `csirecord`:
`Stage` answers `ErrEnding` before it compares the boot; an unfinished stage ends as
`abandoned`, without an unproven entry; and `EndBoot` answers `ErrEnding` for an
`Unstage` that was already recorded. It takes up T1 to T3 of round 3. The only code file
changed is `api.go`, comments only.

**105: PASS** (merge). Its packages are byte-identical to the reviewed commit, and
`-race` passes on today's main.

**jb5: PASS.** Build tags only, and both `go vet` runs are clean. Both tests need
`exampleSpec`, whose file is Linux only.

1. NON-BLOCKING: `runtimeprep` has no test on FreeBSD, although most of its code is
   built there. That was so before. This clone's history starts on 2026-12-18, so I can
   confirm "never compiled" only from then on.

**8b5: PASS** (merge).

1. NON-BLOCKING: a test in `fencebroker/sshexec` can fail under load. Seen once, beside
   my probes: `TestObserveIsNotPositiveWhenAmbiguous/signalled_but_hung`, `TempDir
   RemoveAll cleanup: directory not empty`. 20 repeats alone passed. The cleanup waits a
   fixed 60 ms for the detached supervisor (`host_test.go:123`), which can still be
   writing. The test and its wait come from s15; only the test's cleanup fails, not the fence.
2. NON-BLOCKING: the merge message does not mention that `REPORT-8b5.md` was dropped.

**Together.** The four merges touch different packages; they meet only in docs,
where the index, the links and CSI.md agree. After a guest reboot the two CSI libraries fit
(read): `nodemount` ends its record as `ended-with-reboot` and does not call it an unmount, and
the host refuses an `Unstage` from the new boot. The node service, not written yet, must not
take `nodemount`'s success for that record as proof for the host.

## Not run

- `TestRealNFSMount`: it skips here. The requester's pass is not checked.
- `crap-check.sh`: not installed here.
- `-race` of the packages in the third row above, and of my probes; the full
  `go test ./...`.
- Anything on FreeBSD beyond build and vet, and anything on the lab.
- The deep reviews of ra5, 105 and 8b5 were not repeated, as asked.

## Verdict

| Task | Verdict |
|---|---|
| ra5 | PASS |
| eb5 | PASS; fix item 1, and best also item 2, before b55's G8 run |
| 105 | PASS |
| jb5 | PASS |
| 8b5 | PASS |
