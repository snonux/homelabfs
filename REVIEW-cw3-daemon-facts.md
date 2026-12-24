# Review of cw3-daemon-facts: `6e68b342`

> **What:** independent review of the used bytes, disk bytes and host facts in `nfs-status` and
> `metrics`, and of the smoke adapter's key `live.daemon_facts` (off). **When to read:** before a plan
> for a real host sets that key, and before the next change of `selfreport.go` or `daemonfacts.go`.
> **Sections:** verdict, findings, attacks, tests, not checked; then the
> second look at the cures, `84ad665f`, with a verdict of its own.

Tests: branch `cw3-review-facts-tests`, on top of `6e68b342`. "Tried" is on Linux; "read" is from the code only.

## Verdict: PASS with conditions

| Condition | Due |
|---|---|
| S1: a clean L10 keeps the volume if a probe's recorded end is a failure | before a plan for a real host sets `daemon_facts` |
| S2: a file system without free space is not healthy | the same |

The daemon's side has no condition: `used_bytes` was right on every path that I tried. Both conditions
are about the adapter with the key on, so the merge can go ahead.

## Findings

**S1. With the key, a clean L10 removes the volume of a run whose probe failed (medium, condition; red test).** The
adapter has it on record that L03 ended with 10, and removes everything all the same, with
success, if the request says that the run was clean. The runner does not ask for that by itself: a failed step means
preservation. But a person who reconciles an ambiguous step as "passed", or a request made by
hand, is enough. Until now the missing health was a second bar on every real host, and this key takes it away. What
would go is the evidence of a failure. Cure: the clean L10 refuses if any probe that was sent has an end other than done;
the ledger is read there already.

**S2. "Healthy" with 0 bytes free (medium, condition; red test).** Only the difference is judged. With a budget of 1 GiB and 1 GiB
free after `create`, which preflight nearly allows, a file system with nothing left has lost "at most
the budget": `health-unchanged` is proven and the volume removed. Cure: also ask for some free space at the end.

**S3. An answer can be compared with itself (low; red test).** An answer of the file system may be 60 s old. If the disk
hangs right after `create` and L10 comes within that time, the daemon gives the same answer again, and it passes for a
look at the present. Cure: refuse if the age is not below the growth of the daemon's uptime.

**S4. The used bytes of a blocked daemon are taken as proven (low; red test).** If an earlier L10 unmounted and stopped there,
the next one asks for the used bytes without asking if the daemon serves. A blocked volume keeps its last number, and
that need not be what the kept volume has after its next start. L10 fails in that case for two other reasons, but the inventory
is in the receipt. Cure: `daemon.ready` and `daemon.mine` in `lastUsed`.

**S5. A long look at the directories ages the file system's answer (low; red test).** One goroutine asks both, so
while the look runs nobody asks the file system. The document says "every 10 s", and that a grown age means a disk that hangs.
On a large volume it can also mean a long look, and past 60 s the adapter refuses a healthy host. A related limit, by reading: a look that takes over
1.8 s is followed by a pause of over 180 s, so `bounded-resources` then fails now and then by the age alone. Both only
refuse. Cure: a goroutine for each, or a word in the document.

**Note.** That a hanging disk lets the age grow is not sure for ZFS: a suspended pool may answer `statfs`
and `stat` from memory. I did not try it. The evidence names the pool's health as not known, which is right; the sentence "if the disk hangs" promises more.

## The attacks asked for

- **`used_bytes`.** Tried with sizes counted by hand: a write inside and behind a hole, longer and shorter truncates, a second
  name, a rename over an open file, a write to the file that lost its name so, its reclaim, a write and a truncate over
  the limit, and the removal of the last name while open. All exact. Then against STATFS after each command of four random small
  volumes, with a disk that refuses, with cuts also inside a commit, and after each start: equal. Then
  one failed step at each of the 20 points of a create and a write: the number is always the one before or the one after.
- **The look at the disk.** Tried: a stop in the middle of a look at 30,000 files ends it at once, and answers meanwhile come at
  once. A question that wakes up after the volume was closed gets an error, not another directory's answer. The sum equals that of `du`.
  A directory is read whole before its first name is looked at, so one with millions of names costs memory (read); the stop
  still waits for a second at most.
- **Old readers.** By reading: the client of `nfs-status` ignores members that it does not know, and prints its own. The
  answer stays far below the frame's 16 KiB. The metrics bridge takes families that it does not know and refuses only its own. The lab's
  scripts take single members by name; no new name repeats an old one. The adapter reads an older daemon as "says nothing of its host".
- **What a clean L10 may remove now.** The same as in the tests of A3, by the same scripts with the same looks. New is that it
  happens: S1.
- **A number that makes something healthy that is not.** S2, S3 and S4. What I could not get through: another boot, another
  start of the daemon, a missing number, an old answer beyond the limits. Space that others freed can hide what
  the run used; the evidence says so.
- **The two goroutine tests.** Right, both. There is one goroutine more, `askDisk`, once with `nfs-serve` and once with `metrics`, and
  none without them. The CSI test also wants the number from before the start back after the stop, so a leak would show. The demand
  is still for an exact number; nothing was weakened.

## Tests

- `used_bytes_attack_test.go` and `selfreport_attack_test.go`: green.
- `daemonfacts_red_test.go` (S1 to S4) and `selfreport_red_test.go` (S5), in the last commit, alone: **red on purpose**.
- `python3 tools/quickset.py origin/main` with lint passed on `605c9db5`, the commit before the red one: 339 s in all, so
  over the 5 minutes of the rule. The red commit, `81175df6`, passed vet and lint only.

## Not checked

- FreeBSD and ZFS: `kern.boot_id`, `statfs`, block counts, a suspended pool. A run of an older program against the new daemon.
- That the cures turn the red tests green: I did not write them.
- The full suite, the race detector, the lab.

Host: `vm`.

# Second look: the cures, `84ad665f`

Tests: branch `cw3-review-facts2-tests`, on top of `84ad665f`.

## Verdict: PASS with conditions

S1 to S5 are cured. The merge with the key off is right. Before a plan sets the key:

| Condition | Due |
|---|---|
| N1: a clean L10 refuses if the runner's journal is not there | before a plan for a real host sets `daemon_facts` |
| N2: the schedule leaves L10 an attempt for preservation | before a plan for a real host sets `daemon_facts` or `failed_run` |

**N1. Without the runner's journal a failed step passes for a clean run (medium; red test).** The ledger knows only how
commands ended. If the probe does its work and the owner kept other bytes, the step fails, but the end on record is 0. Only
`journal.json` says that it failed, and a missing one is taken for "no failure". Tried: L03 fails with wrong bytes on the owner, a clean L10
follows, and the volume is removed: the evidence of the worst fault that these tests look for. The runner always has a journal, so this
takes a request made by hand, or a journal that was lost or moved. Cure: a missing journal refuses, as an unreadable one does already.

**N2. After a refused clean L10 nobody asks for preservation (medium; red test).** `SmokeSteps` gives every step
`max_attempts` 1, and the runner counts the clean L10 as that one. A second start with cleanup then ends with
"approved attempt limit exhausted". The documents say that the runner then asks for preservation. A plan may give cleanup steps
up to 3, but no document says that it must. This is older than the cure, but the cure makes more of it: the clean L10 now
refuses before the unmount, so without a second attempt the mount stays in the guest too, not just the daemon. Nothing is lost; a person has to end both.
Cure: 2 as the schedule's own value for L10, or a refusal of such a plan if one of the two keys is set.

## The attacks asked for

- **The exceptions of S1.** Tried, each keeps volume, daemon and mount and sends nothing: a probe recorded as busy, as killed and busy, as not sent, with half
  a record; a busy command of `create`; a stop that ran too long; a removal that was cut; an unmount without an end. "Busy" and "not sent" excuse only
  L10's own commands, or a later attempt that was done. A step that a person reconciled as passed counts so only if the ledger
  has no failure either, so it takes two wrong records, one of them with evidence and a name. That is a person's decision, and I would leave it.
  A step that never ran is no failure: a journal with a pending step passes (read). The runner does not send a clean L10 then.
- **The margin of 2 s.** Right. By calculation the same look can seem at most one second younger than the time between the answers, and it is
  refused up to there. Tried with 200,000 random times: the look of `create` never passed, and one that began 3 s after the
  answer always did. The daemon takes the uptime before the age, so a delay between them refuses in the later answer; in the
  earlier one it would have to be longer than a second, and a look begin in it.
- **Preservation after a refusal before the unmount.** It finds everything. Tried after a failed L03: the clean L10 sends nothing, and the
  preserving one unmounts, stops, keeps, knows the used bytes and proves all checks. But see N2.
- **`live.min_free_bytes`.** Left out or 0: no health, the reason names the key. Negative: the plan is refused. Huge: never healthy, also at the
  highest number, without an overflow. Preservation does its work in all these cases and leaves only the health open.
  A floor that the host cannot meet shows only at L10, after the whole run; preflight could compare it with the free space that it reads anyway.
- The free space may still be 60 s old at the end, so a file system that filled up in the last minute can pass (read). The evidence has the age.

## Tests of the second look

- `facts_look2_test.go`: green. `facts_look2_red_test.go` (N1) and `labrunner/preservation_red_test.go` (N2), in the last commit, alone: **red on purpose**.
- `python3 tools/quickset.py origin/main` with lint passed on `f34290ab`, the commit before the red one: 338 s in all, over
  the 5 minutes of the rule. The red commit, `0417a041`, passed vet and lint only.
- Not checked: FreeBSD, the change of `selfreport.go` beyond reading, the cures of N1 and N2, the full suite, the race detector, the lab. Host: `vm`.
