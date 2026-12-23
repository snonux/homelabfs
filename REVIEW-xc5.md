# Review of xc5: reading a volume whose history is full

> **What:** independent durability review, round 1, of
> `origin/xc5-read-when-full` at `5659ca80` against `origin/main` at `89e0a144`.
> Report only, no code changed. **When:** before xc5 is merged.
> **Sections:** Verdict; Findings; The questions; The measurement; Mutants;
> The larger step; Checks run; Not checked.

## Verdict

**PASS.** I found no way to make a reader without a pin see wrong bytes, to have
a start or a trim delete what somebody still needs, or to lose count of a pin.
Every file of a full volume can be read, also after two restarts, and the 256
removes still pass.

## Findings

Blocking: none.

Non-blocking:

- **N1. The owed reclaim is 99 bytes short after a late pin.** Steps: open a file
  for reading without a pin, unlink it (its reclaim is owed now, 1,586 bytes),
  let room come back, open the file once more by its ID. That open journals a
  pin, and the reclaim must then cite its release too: it took 1,685 bytes.
  `s.orphans` keeps the old size. If removes use the byte limit up to the last
  byte meanwhile, the last release answers `NO_SPACE` and the file keeps its
  space until a later sweep. I forced that by setting the limit to exactly
  used plus owed. No data is at risk, and room comes back only with Trim on or
  at `Limits.Pins`, so no NFS volume of today gets there. Fix: `referenced` adds
  the size of one citation when it pins an object that is in `s.orphans`.
- **N2. One rule has no test.** `reads := !lookup && ...`: without `!lookup` all
  tests pass. It matters for a non-exclusive create, opened for reading only, of
  a file that exists: it takes a lookup reference, which must not go without a
  pin. The code is right.
- **N3. The comment on `referenced` gives the wrong reason.** It says only a
  reclaim policy makes a reader without a pin safe. Without a policy nothing is
  ever reclaimed, so it would be safe there as well. The rule keeps the
  controlled views as they were; the comment should say that.
- **N4. The text of `ec5` becomes untrue.** Its paragraph and alerts say to copy
  at 80 %, without a restart, or files are lost to reading. The two branches
  merge without a conflict; whichever comes second must change that text.

## The questions

1. **A file unlinked, renamed over or truncated under a reader without a pin.**
   Right bytes in every case. I wrote a random model: 24 volumes, about 700
   commands each, files with bytes of their own, room for pins that comes and
   goes, kills with everything open, Trim off, on, and turned on later. After
   each command it compares the counters, the pins in the store and the number
   of live objects; every read is compared with the expected bytes. In one run:
   568 opens without a pin, 50 reads of a file without a name, 327 trims.
2. **A later start or trim.** A start reclaims a file that only readers without
   a pin had open and that had no name (20 cases in that run); nobody can reach
   it any more. Files with a name were all there after every kill.
3. **With and without a pin on one file, a reader that becomes a writer, a lookup
   that outlives the open.** A file has one lifetime: the first reference that
   gets a pin pins it for all. A writer and a lookup are refused without room
   and leave the reader as it was. The pin stays until the last of them ends.
4. **A handle after a restart.** `STALE` and no bytes, with the old and with the
   new generation (12,710 tries).
5. **Accounting.** After every command the pins counted equal the pins held and
   the active pins in the store. No release without its pin, nothing left
   counted. N1 is the one gap, in bytes only. On the merge with `ec5` its
   reported use also equals what admission counts, through the same model.
6. **The 256 removes.** Hold: exactly 256 at 95 % and at 100 %, after three
   complete reads and two restarts.
7. **The same journal with room.** Yes. The same 900 random commands, 6 seeds,
   Trim off and on, with and without a policy: every journal frame and every
   answer is byte for byte the same on main and on the branch.
8. **No NFS handle to an unlinked file works after a crash.** True. READ,
   GETATTR, SETATTR, WRITE, LINK and ACCESS all answer `STALE`, for a file read
   with a pin and for one without, while serving and on a copy of the volume
   taken without a stop.
9. **9p bridge and controlled views.** As before: they run without a policy, and
   a controlled cut refuses a service that has one. Only the NFS volumes set a
   policy. Without one a reader on a full volume is still refused (tested), so a
   volume served without NFS has the old fault; the design says so.

## The measurement

Over NFS with the daemon's own limits (64 MiB budget, 16,384 operations), files
of 8 bytes with different contents, on the merge of xc5 and `ec5`:

| Filled to | Files | First copy | After 1 restart | After 2 restarts | Then removes |
|---|---|---|---|---|---|
| 95 % | 2,270 | all | all | all | 256 |
| 100 % | 2,389 | all | all | all | 256 |

All contents were right. In the review of `ec5` the same 95 % volume refused 120
files, 1,144 after one restart, and then every one. The use stops at 15,872, the
pin share, and later reads do not move it.

## Mutants

18 mutants of `execute.go`, `lifetimes.go` and `journal_budget.go`: the branch's
own tests kill 17. The survivor is N2. My model alone kills 12, so it is not
blind to these faults: among them are a reap that ignores a reader without a
pin, a release for a pin that never was, and references lost when a pin comes
late.

## The larger step

1. I am for it: the design's table is right, no NFS read needs a durable pin, and today a copy or a `grep` still uses up the history that writes need.
2. Tie it to an explicit setting of the NFS front end, not to the reclaim policy: a live handover, or a second node that serves reads, will need the pin back.
3. The count in memory is then the only guard for every reader, not just on full volumes: do it as its own change, with a random model like mine in the suite, and fix N1 first.

## Checks run

- On the branch: `fsservice` (all, 218 s, and the random small volumes),
  `nfsfront`, `daemoncli`, `nfsbudget`, `storage`: ok.
- `-race`: the branch's new tests and my model: ok.
- `go vet` of `fsservice` and `nfsfront`, for Linux and FreeBSD: ok.
- Trial merges with `origin/main` at `1e83284e` and with `ec5` at `404f5f32`: no
  conflict.

## Not checked

FreeBSD and ZFS runs, the lab, a real Linux NFS client, a power cut under NFS
(the crash there was a copy of the volume directory; the model cuts the power on
its simulated disks with Trim off), `crap-check.sh` (not available here).
