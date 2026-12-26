# The 24-hour canary: run sheet

> **What:** how one person or agent runs the first canary on f3 and Rocky (task `yk5`, CN10), from the first check to
> the last cleanup: each command, what it must answer, what to do otherwise, how long, what may be repeated, the way back.
> **When:** on the days of the canary, and in its rehearsal ([Canary-rehearsal](Canary-rehearsal.md)).
> **Sections:** the hard limits; how to read this sheet; the way in commands; the times; 1 before the start; 2 plan and
> check; 3 prepare; 4 smoke; 5 watch; 6 load; 7 watching; 8 the planned failures; 9 the good end;
> 10 cleanup and verdict; 11 nothing is left; 12 the bad cases.
> Not normative: the [canary plan](../design/Canary-plan.md) decides, and the scripts' own checks decide before both.

**Nothing of this has run on f3 or Rocky** (2026-12-25). It is followed first in the rehearsal.

**f3 is not free now.** Since 2026-12-25 it carries the production node `r2` (12 GiB of 16). This sheet is for the day
when it is free. Until then: [24 hours on the laptop pair](../design/Canary-plan/09-laptop-pair.md), which is no canary on f3.

## The hard limits

- No production data, PV, consumer or production NFS. The canary's data are generated.
- **Rocky is never killed by force**, and never stopped while a mount of the canary is on it.
- The three lab guests never run beside Rocky. No tool here starts them; do not start them by hand.
- The received sink on f2 and everything named `iormesh` are not touched.
- Keys and tokens: **their names only, never their content.** `da0` on f3 is a stick with keys: never listed or read.
- What failed stays as it is until a person has looked. No `zfs destroy`, `rm -r`, `umount -f` or `umount -l` by hand.
- Only the reviewed copies run (`plan` makes them). Nothing in the checkout is edited or pulled between `plan` and the end.

No step waits for an approval. After section 6 nobody has to be there.

## How to read this sheet

- One checkout, one terminal in `tmux`, `bash`, at the root of the repository. In **each new shell** first the block
  `name` with this run's values: it also loads the few reads that are not the driver's
  ([canary-hand.sh](../../tools/lab/canary-hand.sh): `client status`, `load status`, `left_f3`, `left_rocky`).
- Each block's first line in the source says its status and how its last line begins. `test_canary_run_sheet.py`
  holds them against the scripts, and `canary-rehearse.sh` runs exactly these blocks.
- **Go on only with the answer in the table.** Any other end is a STOP, also a prompt without a last line. What to do
  then stands beside the step; if nothing stands there: `cleanup-dry`, then `cleanup` (section 10).
- The driver's status: 0 done, 1 not true or STOP, 2 refused (nothing began), 3 dry run or a mount is left, 4 **not
  known**: the call's end was lost. After a 4 nothing is typed again but the command that the last line names.
- Every read (`check`, `status`, `look` without `--apply`, every dry run) may be repeated at any time.

## The way in commands

Every change on a host is one action of `tools/lab/canary-window.sh` ([part 4](../design/Canary-plan/04-driver.md),
[7](../design/Canary-plan/07-failures.md), [8](../design/Canary-plan/08-load.md)); nothing is mounted, started or
stopped by hand. **Each needs the one before it to have ended with `RESULT PASS`:**

`plan`, `check`, `prepare`, `smoke`, `watch`, `load`, `fail F1`, `fail F2`, `fail F3`, `unload`, `unwatch`, `cleanup`,
`verdict`; and `look` at any time after `watch`.

**The way back is one command from every point: `cleanup`** (section 10), then `verdict`. A volume that served goes only
with a verdict of `PASS`. In every other case it stays, `cleanup` ends with `RESULT KEPT cleanup`, and a person closes
the run with `kept`.

## The times

T0 is the moment of `RESULT PASS watch`. The watcher ends the volume at T0 + 25 h, whatever happens; the workload ends
by itself half an hour before.

| When | What | Takes |
|---|---|---|
| a day or more before | section 1; `plan`, `check`, the first `state` | 1 h of work, and the full suite |
| T0 - 11 h at most | Rocky's clean restart: B10 wants its bhyve at most 12 h old at `check`, `prepare`, `smoke` **and** `watch` | 10 min |
| T0 - 50 min | `check`, `prepare` (it waits 11 min for the snapshot job) | 20 min |
| T0 - 25 min | `smoke` | 10 to 20 min |
| **T0** | `watch` | 2 min |
| **at once, at the latest 780 s after `watch` began** | `load` | 3 min |
| T0 + 1 h to T0 + 21 h | a `look` when you like, at least three | 1 min each |

| Failure | Planned | Not before | The driver refuses after | In practice not after | Takes |
|---|---|---|---|---|---|
| F1 | T0 + 21:00 | T0 + 20:00 (the plan's last hours) | T0 + 24:45 (900 s left) | T0 + 22:00 | 5 min |
| F2 | T0 + 21:30 | 900 s after F1's end | T0 + 24:45 (900 s left) | T0 + 22:30 | 5 min |
| F3 | T0 + 22:00 | 900 s after F2's end | T0 + 24:15 (2700 s left) | T0 + 23:00 | 10 to 45 min |

"In practice": a failure needs the workload's rounds before and after it.
The end: `unload` **not before T0 + 24:00** (the driver refuses it), begun by T0 + 24:10. Section 10: 20 min more.

## 1. Before the start

**First of all: the owner has given this day for f3, and no VM but Rocky runs there.** `r2` is never stopped for a
canary, by nobody here. Without both, not even `plan`. **While `r2` or another VM that is not the lab's is configured on f3, even
stopped, F3 is refused, and the best verdict is `INCONCLUSIVE`** (section 8). `vm list` is read before every section that changes f3.
```bash step=name on=both rc=0
RUN=canary-20270101-r1        # the day of the plan; the same for the whole run, also after midnight
BIN=/tmp/canary-build/homelabfs
SUITE=/tmp/canary-build/full-suite.txt
. tools/lab/canary-hand.sh
```
### 1.1 The commit, the program and the suite (B4 to B6)

One commit of `main`, reviewed. **The program, the suite and the guest gate all belong to exactly this commit.** The
suite runs not on the laptop, and takes hours; its command is the one of [Test-automation](../Test-automation.md).
```bash step=build on=lab rc=0 why="the program is given by --bin"
git status --short && git log -1 --format=%H
mkdir -p "$(dirname "$BIN")"
GOTOOLCHAIN=go1.27.4 GOEXPERIMENT=nodwarf5 CGO_ENABLED=0 GOOS=freebsd GOARCH=amd64 go build -trimpath -o "$BIN" ./cmd/homelabfs
sha256sum "$BIN"
go version -m "$BIN" | grep vcs
```
| Must say | Else |
|---|---|
| `git status` prints nothing; the hash is the reviewer's; `vcs.modified=false` and the reviewed `vcs.revision` | Build again from a clean checkout of the commit. Another hash twice: STOP, ask the reviewer's Go version |
```bash step=suite on=lab rc=0 why="the rehearsal plants a record of its own and says so"
HFS_ALL_KILLS=1 go test -race -timeout 55m ./... && printf 'commit: %s\ncommand: %s\nresult: PASS\n' "$(git rev-parse HEAD)" 'HFS_ALL_KILLS=1 go test -race -timeout 55m ./...' >"$SUITE"
```
A red suite: no canary; the fix is a new commit, and everything of 1.1 begins again. The tool tests belong to it too:
`python3 -B -m unittest discover -s tools/lab -p 'test_*.py'`.

Then the four values that are `null` in [canary-values.json](canary-values.json), in one reviewed change:
`HOMELABFS_COMMIT`, `HOMELABFS_SHA256`, `FULL_SUITE_COMMAND` (letter by letter as in the record) and `SMOKE_GATE`, the
folder of a [guest gate](Guest-gate-run.md) with **this** program in which G1, G3 and G8 passed. The gate is a lab run
of its own, on another day. That change is a commit after the program's; the program is not built again for it.

### 1.2 The hosts
```bash step=hosts on=lab rc=0 why="read by the script's own look at the two VMs"
ssh -o BatchMode=yes f3 'uptime; sysctl kern.boottime vfs.zfs.arc.max kstat.zfs.misc.arcstats.size; swapinfo -k; doas -n vm list'
rocky 'uptime; uname -r; who; getenforce'
```
| Must say | Else |
|---|---|
| Both answer without a question | The operator's key is not loaded. Its name is enough to find it: `ssh-add -l`; never print a key |
| `vfs.zfs.arc.max: 1610612736` | Not there: block `arc`, below |
| Swap `Used` is 0 | Block `rocky-stop` and what follows it |
| `rocky` is `Running`, every other VM `Stopped` | Another VM runs (`r2` is production): **not this day**; it is not stopped. Rocky does not run: 12.4 |
| Nobody is logged in on Rocky; SELinux is `Enforcing` | Ask them; F3 refuses while somebody is |

Note `kern.boottime`. **Another start time later means that f3 was restarted**: 12.3.

**The ZFS cache limit.** `vfs.zfs.arc.max=1610612736` on f3 must hold before the start. Without it the cache grows
into the memory of Rocky and the daemon and f3 begins to swap; B10 and F3 want swap 0, and swap that is in use does
not go back by itself. **Every start of f3 loses it, and no tool sets it: set it again after each one.** It is read
again right before `prepare`. The last line must be the number:
```bash step=arc on=lab rc=0 why="the memory of f3 cannot be shown on a VM"
ssh -o BatchMode=yes f3 'doas -n sysctl vfs.zfs.arc.max=1610612736; sysctl -n vfs.zfs.arc.max'
```
```bash step=replication on=lab rc=0 why="there is no zrepl on the VM"
ssh -o BatchMode=yes f3 'doas -n zrepl status --mode dump'
ssh -o BatchMode=yes f3 'doas -n grep -n hfs-canary /usr/local/etc/zrepl/zrepl.yml'
```
Healthy is: each job `DONE`, both prunings complete, the newest snapshot at most 10 minutes old
([Lab-replication](../Lab-replication.md)). The second command must print `"zroot/hfs-canary<": false`, once in every
job that covers `zroot`. It is put there by the configuration tool, never by hand, and zrepl is restarted after it
([part 1, L1](../design/Canary-plan/01-dataset-tool.md)). Without it B11 stays not true. A job that fails: no canary. That is also
`planning-error`, the target is gone (f2 is out since 2026-12-25): the driver does not wait for it, but there is no second copy.

**Rocky's clean restart**, on the day itself, if its bhyve is older than 12 h at the planned T0 or swap is in use.
Rocky is down for 2 to 12 minutes, with everything that runs on it. First the four reads; all four must be good:
```bash step=rocky-reads on=lab rc=0 why="the rehearsal restarts Rocky only in F3, by the driver"
rocky "bash -s -- pin-check --run $RUN" <tools/lab/nfs7-rocky.sh
rocky 'bash -s' <tools/lab/rocky-iormesh-check.sh
rocky who
bash tools/lab/fence-window.sh owed
```
| Must say | Else |
|---|---|
| `RESULT NOT PINNED` | A mount is left: **Rocky is not stopped.** Whose is it? [Guest-gate-run](Guest-gate-run.md#unmount-by-hand) |
| `iormesh-check: clean` | A series runs: wait for its end |
| nobody | Ask them |
| `none of the N runs in ... owes a finish` | It names a run and one command: that run ends first |
```bash step=rocky-stop on=lab rc=0 why="as rocky-reads"
tools/lab/vms.sh --approved-action stop-rocky
```
About 2 minutes. `Timed out stopping`: it is still going down; look with `vm list`, never by force. Then read
swap and memory, and start it only with swap 0 and 13 GiB available, that is
(free + inactive pages) x page size at least 13958643712:
```bash step=rocky-start on=lab rc=0 why="as rocky-reads"
ssh -o BatchMode=yes f3 'swapinfo -k; sysctl hw.pagesize vm.stats.vm.v_free_count vm.stats.vm.v_inactive_count'
tools/lab/vms.sh --approved-action start-rocky
```
Too little: wait, and read again; f3 gives memory back over minutes ([Power-cut](Power-cut.md), r5).

## 2. Plan and check

### 2.1 plan
```bash step=owed on=both rc=0,1
bash tools/lab/fence-window.sh owed
```
`none of the N runs in ... owes a finish` goes on. `NO RECORD of a driver` means that `~/.hfs-fence.lock` is missing:
B8 is then not true. Only on the workstation that ran the earlier windows, and only after a look that nothing runs, a
person writes `no run yet` into it. `OWES ...` or `A DRIVER LIVES`: that run first.
```bash step=plan-dry on=both rc=3 last="RESULT DRY RUN plan: nothing was written"
bash tools/lab/canary-window.sh plan --run "$RUN" --bin "$BIN" --suite "$SUITE"
```
```bash step=plan on=both rc=0 last="every later action runs from"
bash tools/lab/canary-window.sh plan --run "$RUN" --bin "$BIN" --suite "$SUITE" --apply
```
Seconds. It writes only `$E` on this machine. The reviewer compares the printed `sha256` of `plan.json`. A run has one
plan: after a mistake take the next `rN`; no number is used twice. Way back: nothing to undo.

### 2.2 The reads

All of them only read. One after the other; keep every answer.
```bash step=check on=both rc=0 last="PASS check: B1 to B13 are true; nothing was changed"
bash tools/lab/canary-window.sh check --run "$RUN"
```
2 to 10 minutes. `STOP check:` names each point that is not true with its reason:

| Not true | What to do |
|---|---|
| B1 to B3, B7 | The evidence in the checkout is not the planned one: a wrong checkout. New checkout, next `rN` |
| B4 to B6 | 1.1; then the next `rN`, for `plan` holds the values |
| B8 | The run it names ends first |
| B9 | 1.2: another VM, or iormesh. Not this day |
| B10 | Swap, the age of Rocky's bhyve, memory: 1.2, Rocky's restart |
| B11 | zrepl's line, or less than 20% of the pool free after 4 GiB more. Nothing is deleted for it by hand |
| B12 | The switch, the card, `nfs-utils` or a tool that a step uses is gone (the line names it): the window's work, not the canary's |
| B13 | Something is left of an earlier run: its cleanup, or 12.7 |
```bash step=state on=both rc=0 last="RESULT FIRST state"
bash tools/lab/canary-window.sh state --run "$RUN"
```
```bash step=state-again on=both rc=0 last="RESULT SAME state"
bash tools/lab/canary-window.sh state --run "$RUN"
```
The second one a day later, in a normal hour. `RESULT DIFFERS state` (1) prints what moves on a quiet host: `cleanup`
would stop at it too. Find out what it is before `prepare`. `RESULT STOP state`: a host was not read; again.
```bash step=texts on=both rc=0 last="RESULT READ texts"
bash tools/lab/canary-window.sh texts --run "$RUN"
```
```bash step=dry-dataset on=both rc=0 last="RESULT PASS dry-dataset"
bash tools/lab/canary-window.sh dry-dataset --run "$RUN"
```
```bash step=dry-net on=both rc=0 last="RESULT PASS dry-net"
bash tools/lab/canary-window.sh dry-net --run "$RUN"
```
`RESULT STOP texts`, `RESULT STOP dry-dataset`, `RESULT STOP dry-net` (1): the reason is above the line. No `prepare`.

## 3. prepare

From here on the workstation has power and network, and its sleep and automatic updates are off. Block `hosts` once
more: the cache limit is there and swap is 0.
```bash step=prepare-dry on=both rc=3 last="RESULT DRY RUN prepare: nothing was changed"
bash tools/lab/canary-window.sh prepare --run "$RUN"
```
The same line with status 1 means that `check`, which it runs again, stopped: section 2.2.
```bash step=prepare on=both rc=0 last="RESULT PASS prepare"
bash tools/lab/canary-window.sh prepare --run "$RUN" --apply
```
20 minutes, 11 of them a wait. It makes the dataset, stages the tools, makes jail, network and volume. No daemon, no
mount. **From now on the run owes its cleanup.** It runs once.

| Last line | Do |
|---|---|
| `RESULT PASS prepare` | Section 4 |
| `RESULT STOP prepare: a point is not true` (1) | Nothing was changed. Make it true, `prepare` again |
| `RESULT STOP prepare: nothing more was started` (1) | `cleanup-dry`, `cleanup`; then the next `rN` |
| `RESULT NOT KNOWN prepare at NAME` (4) | The same, once that call has ended: `cleanup` waits for it and says so |

Way back: `cleanup-dry`, `cleanup`. No daemon ever ran, so it ends with `RESULT PASS cleanup` and nothing is left.

## 4. smoke

Rocky mounts the volume, nine short programs write and read, the daemon is restarted cleanly under the mounts, all is
read again, and everything is taken down. **From its start to its end Rocky must not be restarted or stopped.** The driver itself
keeps the daemon alive: **the workstation stays awake and in the network**, or the dead-man ends the volume after 120 s.
```bash step=smoke-dry on=both rc=3 last="RESULT DRY RUN smoke: nothing was changed"
bash tools/lab/canary-window.sh smoke --run "$RUN"
```
```bash step=smoke on=both rc=0 last="RESULT PASS smoke RUN"
bash tools/lab/canary-window.sh smoke --run "$RUN" --apply
```
10 to 20 minutes. It runs once.

| Last line | Do |
|---|---|
| `RESULT STOP smoke: a point is not true` (1) | B9 or B10 is no longer true. No daemon was started: make it true, `smoke` again; else `cleanup` |
| `RESULT FAILED smoke` (1) | A program failed, or it took more than 2,000 operations of the history. **No canary.** `$E/smoke/NAME.out` says which. `cleanup` |
| `RESULT NOT KNOWN smoke at NAME` (4) | Wait 3 minutes, for the dead-man. `cleanup` |

Way back from here on: `cleanup-dry`, `cleanup`. A daemon ran, so it ends with `RESULT KEPT cleanup`: section 10.

## 5. watch

**Read section 6 first:** `load` must follow at once. With the time in hand:
```bash step=watch-dry on=both rc=3 last="RESULT DRY RUN watch: nothing was changed"
bash tools/lab/canary-window.sh watch --run "$RUN"
```
A line `NOTE this run has no smoke` means STOP: section 4 is missing.
```bash step=watch on=both rc=0 last="RESULT PASS watch RUN"
bash tools/lab/canary-window.sh watch --run "$RUN" --apply
```
2 minutes. The daemon, then at once its watcher. **Write T0 down.** It runs once.

| Last line | Do |
|---|---|
| `RESULT STOP watch: a point is not true` (1) | No daemon was started: make it true, `watch` again; else `cleanup` |
| `RESULT STOP watch: no canary serves` (1) | `cleanup-dry`, `cleanup` |
| `RESULT NOT KNOWN watch at NAME` (4) | The lines above say who guards the volume. `cleanup` |

## 6. load

The mount, and the workload's start: a round every 300 s, which ends by itself. The first one within 780 s after `watch` began, or
the evidence has a hole and the driver refuses.
```bash step=load-dry on=both rc=3 last="RESULT DRY RUN load: nothing was changed"
bash tools/lab/canary-window.sh load --run "$RUN"
```
```bash step=load on=both rc=0 last="RESULT PASS load RUN" wait=780 again="^RESULT (STOP|NOT KNOWN) load"
bash tools/lab/canary-window.sh load --run "$RUN" --apply
```
1 to 4 minutes. **From now on Rocky must not be restarted or stopped**, but by F3.

| Last line | Do |
|---|---|
| `RESULT STOP load` (1), `RESULT NOT KNOWN load at NAME` (4) | `load` again, as often as its time allows: it takes up what is there and never starts a second workload. Then `cleanup` |
| refused (2): `this canary cannot pass any more` | Too late. `cleanup`, and the next `rN` |

Then once, and whenever you like:
```bash step=round on=both rc=0 last="LOAD END" wants="^ENDED [1-9]"
load status
```
Good: `UNIT active`, `ENDED 1` or more, `ERRORS 0`. `ERRORS` above 0 or another `UNIT`: 12.2.

## 7. Watching
```bash step=look on=both rc=0 last="RESULT GOOD look"
bash tools/lab/canary-window.sh look --run "$RUN"
```
A minute; at T0 + 1 h, once in the evening, before F1, and whenever you like. Nobody has to: the watcher ends the volume
at every limit, and the dead-man behind it ends it when the watcher is silent for 120 s.

| Last line or line | Do |
|---|---|
| `RESULT GOOD look` | Nothing |
| `SWAP WARNING on f3` | f3's swap is over 50%. F3 will be refused; look every hour. At 75% the watcher ends the volume |
| `READ ONLY:` | The history is over 80%: `look-apply`, now; it tells the workload to read only. No failure is made any more; section 9 at its time |
| `RESULT NOT KNOWN look` (4) | Look again. "No dead-man was read as running": at once |
| `RESULT END IT look` (1 or, dry, with the reason) | The same command with `--apply`: block `look-apply` |
| `RESULT DEAD look`, `RESULT ENDED look` (1) | The canary is over: `cleanup`. "cleanup AT ONCE" means it: only that frees f3's memory |
| `RESULT NOT ENDED look` (1) | It says who does what; a person looks at f3 now |
```bash step=look-apply on=bad rc=0,1
bash tools/lab/canary-window.sh look --run "$RUN" --apply
```
## 8. The planned failures

Times: the second table above. Each once, in this order, 900 s apart. **The first one that does not pass ends the
canary; the others are not made.** F1 wants a whole round and a `look` that is `GOOD`.

The dry run reads every condition and may be repeated. Its status decides: **3, and `--apply` may follow; 1, a line
`NOT TRUE ...` says what is missing.** With `--apply` F1 and F2 wait up to one round for the right moment.
```bash step=F1-dry on=both rc=3 last="RESULT DRY RUN fail F1: nothing was changed" wait=1200
bash tools/lab/canary-window.sh fail F1 --run "$RUN"
```
```bash step=F1 on=both rc=0 last="RESULT PASS fail F1 RUN"
bash tools/lab/canary-window.sh fail F1 --run "$RUN" --apply
```
```bash step=F2-dry on=both rc=3 last="RESULT DRY RUN fail F2: nothing was changed" wait=1200
bash tools/lab/canary-window.sh fail F2 --run "$RUN"
```
```bash step=F2 on=both rc=0 last="RESULT PASS fail F2 RUN"
bash tools/lab/canary-window.sh fail F2 --run "$RUN" --apply
```
**F3 stops Rocky**, for 2 to 12 minutes, longer while it waits for memory. Everything that runs on it is down.
Stay until its last line. Its dry run also wants: nobody logged in, iormesh clean, no replication at work, swap 0,
13 GiB with Rocky stopped, and **no VM on f3 that is not the lab's, also none that is stopped** (D80).
```bash step=F3-dry on=both rc=3 last="RESULT DRY RUN fail F3: nothing was changed" wait=1200
bash tools/lab/canary-window.sh fail F3 --run "$RUN"
```
```bash step=F3 on=both rc=0 last="RESULT PASS fail F3 RUN"
bash tools/lab/canary-window.sh fail F3 --run "$RUN" --apply
```
| Last line | Do |
|---|---|
| `NOT TRUE 900 s of good watching since F1 ended` | Wait the seconds that it names, dry run again |
| `NOT TRUE no VM that is not the lab's is on f3` | `r2`, `iom1` to `iom3` or another is configured there. Nobody removes it for F3: go on without, the canary is `INCONCLUSIVE`. **Known before the start** by `vm list`: then choose another day |
| `NOT TRUE Rocky could be started again:` f3 swaps, or its cache has no limit | F3 is refused (D77). **Do not restart Rocky by hand for it.** Try again until T0 + 23:00, then go on without F3: the canary is `INCONCLUSIVE` |
| `RESULT STOP fail F1: a condition is not true (above); F1 was not begun and may be tried again` (1) | As the `NOT TRUE` line says |
| `RESULT FAILED fail F1` (1), `RESULT NOT KNOWN fail F1 at NAME` (4), the same for F2 and F3 | No other failure. The command of the line: `cleanup`. For F3 it may first be the next block |

**Rocky is down or was not seen to start** (the last line names `fail F3` first): the same command again. It repeats
no failure: it only brings Rocky back, by the memory rule, and never by force.
```bash step=rocky-back on=bad rc=1 last="RESULT ROCKY IS BACK fail F3 RUN"
bash tools/lab/canary-window.sh fail F3 --run "$RUN" --apply
```
Up to 25 minutes. Status 1 is right: the canary is over. `RESULT STOP fail F3: Rocky is not back`: 12.4, then the same
again. After it `cleanup`.

## 9. The good end

**Not before T0 + 24:00**, and quickly: the workload ends by itself at T0 + 24:30, the watcher ends the volume at T0 + 25 h.

### 9.1 unload

The workload ends after its round, its log comes home, the volume is mounted anew, **every acknowledged entry is
checked**, and the mount goes.
```bash step=unload-dry on=both rc=3 last="RESULT DRY RUN unload: nothing was changed" wait=5400
bash tools/lab/canary-window.sh unload --run "$RUN"
```
Refused (2) with `are over in N s`: wait so long. A line `NOTE F3 was not made` means that the verdict will not be `PASS`.
```bash step=unload on=both rc=0 last="RESULT PASS unload RUN"
bash tools/lab/canary-window.sh unload --run "$RUN" --apply
```
5 to 10 minutes. It may be repeated: a part that has its result is not done again.

| Last line | Do |
|---|---|
| `RESULT FAILED unload` (1): an acknowledged entry or file is missing or changed | **The finding of the canary.** Nothing is repeated or repaired. Go on with `unwatch`, `cleanup`: the volume is kept |
| `RESULT STOP unload` (1), `RESULT NOT KNOWN unload at NAME` (4) | `look`; if it is `GOOD`, `unload` again. An unmount that hangs: never `-f`, never `-l`. Twice the same reason: `cleanup` |

### 9.2 unwatch
```bash step=unwatch-dry on=both rc=3 last="RESULT DRY RUN unwatch: nothing was changed"
bash tools/lab/canary-window.sh unwatch --run "$RUN"
```
```bash step=unwatch on=both rc=0 last="RESULT PASS unwatch RUN"
bash tools/lab/canary-window.sh unwatch --run "$RUN" --apply
```
5 minutes. It ends watcher and daemon and takes their files. **It comes before `cleanup`:** without it no verdict is `PASS`.

| Last line | Do |
|---|---|
| `RESULT PINNED unwatch` (3) | A mount is left: `unload` again. Nothing was changed |
| `RESULT NOT KNOWN unwatch at NAME` (4), `RESULT STOP unwatch` (1) | `unwatch` again; if it stops twice: `cleanup` |

## 10. Cleanup and verdict
```bash step=cleanup-dry on=both rc=3 last="RESULT DRY RUN cleanup: nothing was changed"
bash tools/lab/canary-window.sh cleanup --run "$RUN"
```
```bash step=cleanup on=both rc=0 last="RESULT PASS cleanup"
bash tools/lab/canary-window.sh cleanup --run "$RUN" --apply
```
10 minutes. It may be repeated from every point. It ends a workload and unmounts by itself if they are still there.

| Last line | Do |
|---|---|
| `RESULT PASS cleanup` (0) | The evidence was judged `PASS`, or no daemon ever ran. Both hosts are as before; no `kept` |
| `RESULT KEPT cleanup` (1) | The canary served and its evidence is not `PASS`: the line says why. Network and jail are gone, the volume and its dataset stay. Look at them if there was a finding; then `kept` |
| `RESULT PINNED cleanup` (3) | A mount is left on Rocky, or Rocky was not read: `client status`, then again |
| `RESULT NOTHING TO UNDO cleanup` (0) | `prepare` began nothing, so there is nothing to take back. No `kept`, no verdict; go on with section 11 |
| `RESULT STOP cleanup: the hosts are not as before prepare` (1) | All of the run is gone, but the lines above show a difference (`<` before, `>` after). Is it this run's: take it back, then again. Is it not: a person closes the run with `kept` |
| `RESULT STOP cleanup: the workload, its mount or its namespace` | No daemon answers yet: 3 minutes later again; the dead-man's refuse-all lets the unmount end |
| `RESULT NOT KNOWN cleanup at NAME` (4) | The same command, once that call has ended |
| `RESULT STOP cleanup` (1) | The reason is in the line. Again; the same reason twice: the table "A STOP that repeats" in [part 4](../design/Canary-plan/04-driver.md) |

`kept` only after `RESULT KEPT cleanup` or `the hosts are not as before prepare`. It writes what stays into `KEPT.md` and closes the run. It needs a terminal, and the
run's name is typed there. It removes nothing.
```bash step=kept on=bad rc=0 last="RESULT KEPT CLOSED RUN" tty=1
bash tools/lab/canary-window.sh kept --run "$RUN" --apply
```
Then, after `cleanup` or `kept`, without a call to a host:
```bash step=verdict-dry on=both rc=3 last="RESULT DRY RUN verdict: nothing was written"
bash tools/lab/canary-window.sh verdict --run "$RUN"
```
```bash step=verdict on=both rc=0 last="RESULT VERDICT PASS RUN"
bash tools/lab/canary-window.sh verdict --run "$RUN" --apply
```
Seconds. It makes `$E/evidence` with its `SHA256SUMS` once, and `$E/verdict.txt`. Typed again it judges the same files.

| Last line | It means |
|---|---|
| `RESULT VERDICT PASS` (0) | Every rule of the plan holds: 24 h, `min_rounds` rounds, all three failures, no loss |
| `RESULT VERDICT INCONCLUSIVE` (1) | No loss is shown, but something is missing; `verdict.txt` names each gap. A new day is needed for a `PASS` |
| `RESULT VERDICT FAIL` (1) | A loss or a broken limit is shown. The volume stays; a person looks before anything else runs |
| `RESULT NO VERDICT` (1) | The evidence could not be put together, or the evaluator failed. The reason stands above |

Then the folder's `README.md`, beside `evidence` and never in it: T0, the times, the verdict, every gap with its reason,
every answer that was not the table's. The evidence is committed **without `homelabfs.bin`**: `git status` must not list
a `*.bin` for the commit, and `.gitignore` does not yet name a canary's. Look through the files for anything that looks
like a key or an address of a person; do not print it. The repository is public.

## 11. Nothing is left
```bash step=owed-after on=both rc=0 last="none of the"
bash tools/lab/fence-window.sh owed
```
```bash step=state-after on=both rc=0,1 last="RESULT " wants="RESULT (DIFFERS|SAME) state"
bash tools/lab/canary-window.sh state --run "$RUN"
```
```bash step=left-f3 on=both rc=0 last="LEFT f3 end"
left_f3
```
```bash step=left-rocky on=both rc=0 last="RESULT NOT PINNED"
left_rocky
```
| Thing | After `RESULT KEPT CLOSED` | After `RESULT PASS cleanup` |
|---|---|---|
| The run in `owed` | not named | not named |
| Rocky: mount, holder, unit `hfs-RUN.service`, connection `hfsnfs`, table `hfsnfs7`, `/var/tmp/hfs-nfs7-RUN` | none | none |
| f3: jail `hfsnfs7`, `hfsnfs7h`, `epairNa`, a listener on 32049, a daemon, a watcher | none | none |
| f3: `zroot/hfs-canary/RUN`, `/var/tmp/hfs-nfs7-RUN`, `/var/tmp/hfs-nfs7-keep/RUN` | **they stay**, and `KEPT.md` names them | none |
| `state` | `RESULT DIFFERS state`: only the lines of the row above | `RESULT SAME state` |
| f3's `vm-hfsnfs`, Rocky's second card, `if_epair` loaded | stay: the window's | stay |

After a `PASS` nothing of the canary is on either host. Kept things block the next NFS window until a person removes them, when the finding is written. That is not a part
of this run. Last: the workstation may sleep again.

## 12. The bad cases

In every one: **first a read, then the one command that the read names.** `status` and `look` change nothing.
```bash step=status on=both rc=0
bash tools/lab/canary-window.sh status --run "$RUN"
```
### 12.1 The watcher is silent

`look` says who guards. The dead-man fails the volume 120 s after the last heartbeat, without anybody. Then the
workload gets errors or waits; that is right. `look`; `look-apply` if it says `END IT`; then `cleanup`. A watcher is
never started again by hand. "Nobody guards": `look-apply` at once.

### 12.2 The workload has an error or does not run

`load status`, and the newest `workload/paced-NN.out` on Rocky. It is not started again by hand, except by F3. `look`;
then `cleanup`, whatever the time: `unload` is refused before T0 + 24:00. The verdict is then `FAIL` or `INCONCLUSIVE`.

### 12.3 f3 was restarted

It took Rocky, jail, daemon and watcher with it. The canary is over. **Since 2026-12-25 f3 starts `r2` by itself, and
Rocky not:** Rocky may then not be started beside it (`vms.sh` refuses), and `cleanup` waits until the owner has decided.

1. `hosts`: f3 answers, another `kern.boottime`. Then `arc`, at once: the limit is gone.
2. `vm list` may show Rocky as `Locked`: a person makes sure that no bhyve of it runs and clears the lock. Then
   `rocky-start`, only if every other VM is `Stopped`. Rocky answers, and it is a new boot. A guest does not start by itself; if one runs, it is somebody else's.
3. `look` (it reads `RESULT DEAD look` or `RESULT ENDED look`), then `cleanup-dry`, `cleanup`, `kept`, `verdict`.

Not tried anywhere: a `cleanup` after a restart of f3. If it stops, keep everything and read the reason.

### 12.4 Rocky is gone

Outside F3 nothing of the canary stops Rocky. The daemon goes on alone, and the watcher ends it at the latest at T0 + 25 h.

1. `hosts`. Is `rocky` `Running`? Then wait 5 minutes; look at its console if it does not answer. Never by force.
2. `Stopped` in an open F3: `rocky-back`, and nothing else.
3. `Stopped` and no F3 is open: f3 killed its bhyve, or it was shut down. Read swap and memory; with swap 0 and 13 GiB
   `rocky-start`. Too little: wait for it. The daemon's 512 MiB count too, and it can only be ended after Rocky is back.
4. After it, always: `cleanup-dry`, `cleanup`. The canary is over; Rocky's boot ended mount and workload.

Rocky itself harms another VM on f3: that is the owner's decision. Only on their word
`vms.sh --approved-action stop-rocky-stay-down`, a clean stop with no start after it. The canary is then over.

### 12.5 The workstation slept, or lost its network

From `load`'s end on the canary needs neither. In section 7: `look`, and go on. **`smoke` needs both.** Inside a step: the new shell, `owed`, then `status`.

| The step was | Then |
|---|---|
| a read or a dry run | again |
| `prepare`, `watch` | `cleanup` |
| `smoke` | 3 minutes later `cleanup`: without the driver's heartbeat the dead-man ends the volume |
| `load`, `unload` | the same command again, at once; `load` only while its 780 s last |
| `fail F1`, `fail F2` | `cleanup`. F2's link comes back by itself, after 60 s |
| `fail F3` | `rocky-back` if `status` or `cleanup` says that this run stopped Rocky; then `cleanup` |
| `unwatch`, `cleanup`, `verdict` | the same command again |

`A DRIVER LIVES`: the old one still runs. Wait for its last line in `$E/driver.log`.

### 12.6 ssh is lost, or a disk is full

- **One host does not answer:** wait; the driver tried three times already. Nothing on the hosts needs the workstation.
  `RESULT NOT KNOWN ...`: only its own command, once ssh is back.
- **The workstation's disk:** the driver stops where it cannot write its journal. Make room outside `docs/lab/results`,
  then `status`. What was not taken is still on f3.
- **The canary's dataset or volume:** at 2.5 GiB the watcher ends the volume; the workload gets `ENOSPC` before if the
  volume's 64 MiB are full. Nothing is deleted: `look`, then `cleanup`.
- **f3's pool:** somebody else fills it. `look`; if it is not `GOOD`, `cleanup`; tell the operator. No dataset is removed for it.

### 12.7 Something is left of an earlier canary

`check` names it at B13. A kept one that was closed with `kept` is passed over. For any other: `owed` names its command.
Nothing in `/var/tmp` of a host is removed by hand before that run's folder was read.
