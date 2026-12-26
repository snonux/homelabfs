# Review: the canary's workload, verdict, run sheet and rehearsal (3m5, yk5)

> **What:** the independent review of tasks `3m5` and `yk5`: `yk5-run-sheet` at `63489c9d`, looked at again at `4a38de64`
> (it holds `canary-load-steps` at `4171d580`), against `next-stack-4`;
> then the cures on `next-stack-8` (`77b04cfe`). **When:** before the rehearsal is started, and
> before the 24 hours. **Sections:** the third look (`next-stack-9`); the second look; the verdict; the conditions; what spoils tonight's rehearsal; before the 24 hours;
> smaller findings; what was attacked and held; the real run; what is not shown; for the next reviewer.

## The third look: `next-stack-9` at `479763e1` (2026-12-26)

**PASS WITH CONDITIONS: it may be frozen for the rehearsal that counts and, after Paul's word, for the 24 hours on the laptop pair.** Looked at: V2, R1, P3,
H3 and `d18b174d`, `071ac91f`, `4401f37c`, `c442c4b6`, `014ca424`; not vk5's own commits.

| | Condition | Due |
|---|---|---|
| Z1 | A whole rehearsal with F3 on exactly the frozen head. Runs 1 and 2 were on `d18b174d`: since then the program, the evaluator and the dead-man's `ps` have changed | it is the rehearsal that counts |
| Z2 | The full suite on exactly the frozen head passes | 24 hours |
| V1 | A step of f3's clock is `INCONCLUSIVE`. On the pair its own watch says `INTERRUPTED` | lab step on f3 |
| U1 | Which connections and tables the lab's Rocky has before and after a restart, read once and compared | lab step on f3 |

| | Verdict | What was tried |
|---|---|---|
| V2 | met | After SIGUSR1 the real program says `"serving":false`; the review's test passes now. `watch` asks once more after its watcher is up. It is false only in the state `Blocked`, which never ends |
| R1 | met | **Hides no load that never ran:** `PASS load` still wants a running unit and an acknowledged round; a unit that ended, or an I/O error, is a STOP each time. **No two at once:** the unit's name is one for systemd, the mark is not written twice. Two whole played days, one with a mount that failed, one with that and a lost answer of the start: one first life, `VERDICT PASS` |
| P3 | met | Read, and its test: at the end each VM is asked until a look comes in time |
| H3 | met | All five forms of the second look are refused; `virsh ... shutdown NAME` is taken |
| `ALIVE unknown` | met | Unknown, then `no`: not good. Unknown for ever: ends after 30 s, not good. Only `ALIVE yes PID` passes |
| UUID | met | Forgiven: a new UUID of a connection in memory, by name and type. Still named: one more or one less, a second of the same name, another type, one that went from a file into memory or back, a new UUID of one in a file |

**`d7c69cc6`** is `479763e1` with three changed test files and one sentence: no tool and no program changed, no test weakened. The verdict and the conditions are the same for it.

**On my two real VMs, `479763e1`:** `prepare` and `smoke` pass; `watch` ends as `RESULT STOP watch`. No fault: without KVM the daemon's start took 147 s, the dead-man's 120 s had passed, and it
failed the volume. **That is V2's own case, and the cure is seen for real:** at `77b04cfe` this was `RESULT PASS watch`; now the watcher writes `"serving":false`, gives no heartbeat, and the driver
stops the daemon and says so. The cured watcher also wrote the history's use (`"history_operations":985`): A4's open half. Nothing after `watch` was seen on real systems at this head.

**`8a78939a`: the launch guard's list. Met; the verdict carries over.** Only a test, `quickset.py` and two docs changed since `d7c69cc6`; nothing in `cmd/`, `tools/lab/` or the program's sources. A rehearsal
with F3 that passes on `d7c69cc6` therefore meets Z1 for `8a78939a`. Z2 is the full suite on `8a78939a` itself. The day is planned and built from `8a78939a`.
All three lines are rightly no launch of a fence target: `PLAYED` is only printed (`canary_rehearse.py:564`); the second is the `if` before a refusal; the third runs in Rocky, by `systemctl`, which no FreeBSD guest has.

- **G1, before the guard is switched on (slice 5c):** `aClient` is a bare word. `otherVM` must have `vm start rocky;` in its line; `aClient` has no such rule. Tried: the open path `shutdown -r now` in
  hfs-test0, relabelled `aClient`, passes every test, and with the guard on nobody would ask for it again, for that asks only for `open`. The cure: `aClient` wants `systemctl` in its line. (`onlyText` has the same hole, older than this commit.)
- **G2, small:** "the script refuses a lab host" is not true of the names `hfs-test0` to `hfs-test2`, the fence targets themselves, nor of a bare `rocky`: `guards()` lets them in. A guest stops there all the same, for FreeBSD has no
  `systemd-detect-virt`, and the lab's Rocky by its k3s. The cure: the names in `guards()`, after the freeze.

**`f78af16f`: the list of the socket sites. Met; the verdict is meant for this commit.** Since `d7c69cc6` five files changed: two lists in tests, `quickset.py`, two docs. No tool, no program. Z1 may be met by the rehearsal on `d7c69cc6`;
Z2 is the full suite on `f78af16f`; the day is planned and built from `f78af16f`. All six packages in `FIXED` have the tests it names, and both new ones pass.

- **K1, small, no date:** the reason in the list, "with a path too long QEMU does not start", holds from 109 bytes. Tried with the real script and small VMs: up to 107 all works; at exactly 108 QEMU starts, and `off` ends with
  `OSError: AF_UNIX path too long`, status 1. It is loud, `state` still answers and nothing is forced, but that VM must be shut down from inside. The cure: `on` refuses a `NAME.mon` of over 107 bytes.

**R2, small:** the second try of `load` writes over the first one's output, to which the line "the sheet tries again (FILE)" points, and `summary.json` has one `PASS`. The run's own `driver.log` and
journal keep the stop. **U1:** what a boot makes anew under another name (a pod's `veth`) would still end a good canary on f3 as "not as before": too strict, never too mild.

## The second look: the cures on `next-stack-8` (`77b04cfe`, 2026-12-26)

**A2, A3, A4, B1, B2, P1, P2, H1, H2 and S1 are met. V1 is open** (due before a lab step on f3), as are V2 and R1 (found after the cures were
made; before the 24 hours). New and small: P3, H3. My own attacks, on two real VMs in `canary-pair-net.sh`; the authors' runs were not repeated.

| | Verdict | What was tried and seen |
|---|---|---|
| A2 | met | `socat` taken away on the real Rocky: `NOT READY Rocky: not installed: socat`. With it `prepare` passes |
| A3 | met | Fresh VMs, nothing made by hand: `prepare`, then `RESULT PASS cleanup` (both hosts as before); only the empty folder stays. The driver's own comparison in the `sh` of both systems: an empty `hfs-nfs7-keep` is not named; a name in it, a link or a file in its place is. The look says the same |
| A4 | met | The real `smoke` at `77b04cfe` passes: `USE 0` before, `USE 956` after. The watcher asks with the path that gave it 985 operations in run 4; the cured watcher itself I have not seen write its number |
| A5 | met | Without KVM: `NOT READY a VM without KVM` |
| B1 | met | Refused: any second link (`veth`, `ifb`, bridge, `tun`), an open master to `root@rocky.lan`, no `ip`. From inside no link and no address can be made, no namespace; no capability is left. My four planted ways to the real `ssh` are refused before the step |
| B2 | met | A sheet cut behind `smoke`, one cut behind the verdict, one without the step `verdict`: each `RESULT FAIL AT` |
| P1 | met | 15 played files: a VM silent for over 10 minutes, all looks slow, a line cut in the middle or at the end, no end line, an empty file: none is `CLEAN`. Rocky down for F3 is, for up to an hour |
| P2 | met | The real Rocky VM paused for 14 s through QEMU's monitor: `INTERRUPTED the VM rocky was stopped or restarted` |
| H1 | met | 31 forms of the ssh words: nothing behind the host, no `-J`, `-W`, `-S`, no `ProxyCommand` in four spellings |
| H2 | met | A hypervisor elsewhere, this machine's own `poweroff`, a lab name, any `ssh`: refused. The page says in bold what a wrong name does; afterwards `ANOTHER VM WENT DOWN` fails the run. I read that part and did not play it |
| S1 | met | Both rows are there, and `kept` after `not as before prepare` |
| V1 | **open** | Both tests are still expected failures. A step of f3's clock by +1 h is `FAIL`; one of -60 s in F3's pause is `PASS` |

**F3-C: `next-stack-8` at `77b04cfe` cannot pass its `cleanup` after F3. Due: the rehearsal that counts.** The author found it (third trial) and cured it in `d18b174d4` on
`canary-load-steps`, which is not in `next-stack-8`. Seen by me on the real Rocky VM with the text of each head, before and after a restart: the old one differs in
`lo:UUID`, which NetworkManager makes anew at each boot, so `RESULT STOP cleanup: the hosts are not as before prepare`; the new one is the same.
The new one still names a connection that a run would leave, in memory or in a file, also one with a colon in its name. My good `cleanup` for A3 was without F3 and could not show this.

**P3, small: a pause of a VM in the very last look is still `CLEAN`.** The slow look rightly says nothing, but no other comes after it, and up to
10 minutes at the end may have no reading. Seen with the real VM (14 s). By then the verdict is written, so no wrong PASS of the canary. The cure: at the end one more
look in time of each VM, or `UNREAD`. Test: `test_a_pause_in_the_last_look`.
**H3, small:** `timeout 9 poweroff`, `nohup shutdown now`, `env A=1 poweroff`, `setsid -w halt` and a `busctl` call of logind's `PowerOff` pass as power commands. Nobody types these by
mistake; the list cannot be whole.

My VMs have no KVM. For these runs two things were changed privately, never pushed: the look's KVM check, and the 2 s of a call (`PAIR_SLOW_S`). The run stopped at
`watch` as `NOT KNOWN`: I had started a second pair beside it, and the daemon's start took over 180 s. That was my load.

## Verdict of the first look

**PASS WITH CONDITIONS.** I found no wrong `PASS` of the evaluator for a lost, reordered or changed write, and none for a run
without evidence. The one wrong pass is in the script around it (B2: nothing done, "ALL STEPS PASS").

| | Condition | Due |
|---|---|---|
| A1 | The smoke that kills its own driver: use `4a38de64` or later | rehearsal; **cured** |
| A2 | `socat` on the Rocky VM, and on the page | rehearsal |
| A5 | KVM on the laptop: named on the page, looked at by the script | rehearsal |
| A3 | The good `cleanup` on fresh VMs can pass | rehearsal |
| A4 | The history's use can be read in the jail | rehearsal: **no way around it by hand** |
| B1 | The steps can never reach the real `ssh` | rehearsal; by hand tonight, the cure before the 24 hours |
| B2 | No step is no pass | 24 hours |
| P1 | A pair whose VMs' clocks nobody read is not `CLEAN` | 24 hours |
| P2 | A look at a VM that waited says nothing of its clock | 24 hours |
| V2 | A volume that failed for good is not `GOOD` | 24 hours |
| R1 | `load` again in the script, as the sheet has it | 24 hours |
| H1, H2 | The hosts file: no words behind the host; the power commands | 24 hours |
| V1 | A step of f3's clock is `INCONCLUSIVE` | lab step on f3 |
| S1 | The sheet's rows for two last lines | lab step on f3 |

Nothing is due before the merge: every tool is off until somebody types it. Tests: branch `canary-review-load-tests`,
`tools/lab/test_canary_load_review.py`; each open finding there is an expected failure.

## What spoils tonight's rehearsal

**A1, cured.** At `63489c9d` every smoke that passed killed the driver (`canary-loadsteps.sh:220`, `down` without a first value under
`set -u`). `4a38de64` has `local rc=0 down=0`. An older head must not be used.

**A2: install `socat` on the Rocky VM.** `prep-net` proves its filter with it (`nfs7-rocky.sh`, `prep_net_verify`). The cloud image has none,
and Canary-rehearsal.md names it nowhere. Seen in a real run on two VMs set up as the page says: `prepare` stops at `net` with
`failed to run command 'socat'`, `FAIL the out drop counter did not rise (0 -> 0)`. Tonight, before the snapshot:
`dnf install nfs-utils nftables socat`. The cure: the page, and the script's look at the VM.

**A3: on fresh VMs the good `cleanup` is never a PASS.** The tools make `/var/tmp/hfs-nfs7-keep` on both hosts, the parent of every run's
folder, and nobody removes it. `cleanup` compares with `before`: `f3: > hfs-nfs7-keep`, `rocky: > hfs-nfs7-keep`, `RESULT STOP cleanup:
the hosts are not as before prepare`, and so each time. Seen in the real VMs. A rehearsal that went well for two hours ends as
`RESULT FAIL AT cleanup`; the 24 hours too. And a VM that has the folder is refused by `canary-rehearse.sh`'s own look ("something of an
earlier rehearsal is left"), so it cannot be made before. The author's played hosts have the folder already.
Tonight: as soon as the script says `run canary-... in ...`, before its step `state`, in a second terminal and with the logins of
the hosts file: `doas mkdir -m 700 /var/tmp/hfs-nfs7-keep` on the FreeBSD VM, `mkdir -m 700 /var/tmp/hfs-nfs7-keep` on Rocky.
The cure: the state leaves this one parent out when it is empty, and so does the look. On f3: does the folder exist there
and on the lab's Rocky? If not, the canary would end the same way.
*An earlier version of this note said to make it before the snapshots. That was wrong.*

**A4: `smoke` cannot pass on any real FreeBSD, and the watcher cannot either.** Both read the history's use by
`jexec hfsnfs7 .../homelabfs metrics --textfile /var/tmp/hfs-nfs7-RUN/...` (`canary-loadsteps.sh:65`, `canary-watch.sh:275`). In the jail
that path goes over the tool's own symlink `var/tmp/hfs-nfs7-RUN -> ../..`, and the program takes no symlink there:
`path component is not a real directory: /var/tmp/hfs-nfs7-RUN`, status 1. Both throw that text away. Seen in the real run at `4a38de64`:
`smoke` ends 13 s after its daemon began with `FAILED metrics`, `RESULT FAILED smoke`. For the watcher the value stays `null`: no heartbeat, and
the dead-man ends the volume after 120 s. The plays and the watcher's VM script stand another program in its place. The path as the jail sees it works,
tried by hand in the same jail: `--textfile /use` gives the numbers, status 0. The cure: `/use` and `/watcher/metrics` there; keep the
program's error text; and one test of the real program over such a symlink.
**So tonight's rehearsal cannot get past `smoke` without this cure.** With only these two paths changed, in a private copy that is not pushed, the real
run goes on: `smoke`, `watch` and `load` pass.

**A5: the VMs need KVM.** The daemon reads its whole history at each start. In my VMs without KVM that took 130 to 201 s with 1,000 operations, over the
driver's 100 s and the dead-man's 120 s: F1 ended as `RESULT NOT KNOWN fail F1`. **That is my container, no fault of HomelabFS**: on the bare
machine the same volume starts in 2.3 s, and the time grows evenly, about 1 ms an operation (1,010: 1.1 s; 6,005: 6.5 s; 10,006: 11.7 s), so F1 and F3
at T0 + 21 h have room. The page only hints at KVM (`kvmclock`); nothing looks. On the laptop: `systemd-detect-virt` in Rocky must say `kvm`, not `qemu`.

**B1: with some work directories the rehearsal talks to the REAL f3 and rocky.lan.** Everything rests on `$W/bin/ssh` being first on
PATH (`environment`). An entry that cannot be used is passed over in silence, and the user's own `ssh` is next. Planted, with a
harmless `ssh` behind it: a colon in `--work` or TMPDIR, a work directory on a `noexec` file system, a `BASH_ENV` that sets PATH. All
three reach it. The look at the VMs goes another way and passes. B4 to B6 are planted in the copy, so only B9 to B13 stand
between that and `prepare --apply` on f3, which is production now.
Tonight: no `--work`, `unset TMPDIR BASH_ENV`, `findmnt -no OPTIONS -T /var/tmp` without `noexec`; surest, the lab's key is not loaded.
The cure: in `environment`, on each step, `ssh` with a word of its own must be answered by the stand-in, from bash and
through `timeout`, else refuse; and `unset BASH_ENV ENV`.

## Before the 24 hours

**B2: no step at all is `RESULT ALL STEPS PASS`, status 0.** `all_steps` reads its list from `< <(sheet steps)`, whose status nobody
reads. A head line that `canary_sheet.py` refuses, or an empty sheet, gives no step, and `finish` says PASS. The honest end is
`RESULT PASS WITH SKIPS`, status 4: believe only that, with `verdict PASS` in `steps.tsv`. The cure: read the list first, stop if that
fails, and let no run without a `verdict` step end well. Beside it: list and helpers come from the live checkout,
not the run's copy. A branch changed there during the 24 hours changes the run: use a worktree that nobody touches.

**P1: the pair is `CLEAN` when nobody read the VMs.** `canary_pair.py` reads them in a thread of its own. If it dies (a full disk for a
moment), the main thread still writes its end line; `judge` never looks at `guests.jsonl`. The same if no VM ever answers.
The cure: an end line of each, and at most so many minutes without an answer.

**P2: a pause of a VM can go by unseen.** A look that begins in the pause waits, and then says "between 0 and 12 s". It
becomes the last one, and the next fits into it. Seen with the real Rocky VM: 12 s paused, `CLEAN`, only the note that its clock
is more than 5 s off. At a look a minute, a pause of up to 30 s has that chance each time. The evaluator then says `INCONCLUSIVE` (from 10 s
on), so no wrong PASS, but not the word INTERRUPTED that was promised. The cure: a look that took over 2 s changes nothing.

**V2: a volume that is dead for good is `RESULT PASS watch` and `RESULT GOOD look`.** Seen in the real run: the dead-man sent SIGUSR1 (`NFS volume
failed for good: every volume call answers NFS3ERR_IO`, `deadman.fired` in the lifetime's folder). A second later `watch` passed; then `look` said
`GOOD ... the daemon serves`, and the watcher gave heartbeats and wrote `"serving":true` each minute. Only `load`'s mount showed it. `nfs-status`
has no word for that state (`nfsserve.go`, `nfsObservation`), and no tool looks at `deadman.fired` while the daemon lives. No wrong verdict that I can see, for the
workload gets I/O errors; but `minutes.jsonl` and `look` then say what is not true. The cure: `nfs-status` says it, the three ask it; until then
`deadman.fired` of the present lifetime is never `GOOD`. How it came to it needs a start of over 120 s: the dead-man begins after the ready line and reads the
heartbeat from before the start. On real hardware the start takes seconds.

**R1:** the sheet says of `RESULT STOP load` "`load` again, as often as its time allows"; the script takes the first one as the end of the day.

**H1: words behind the host** (`F3_SSH=ssh -p 2201 lab@127.0.0.1 ssh other`) are taken, and stand before every command; so is `LocalCommand`.
**H2: the power commands** are judged by names only: `virsh -c qemu+tcp://ADDRESS/system shutdown rocky`, a script of any name and `systemctl
poweroff` (this very laptop) are taken. Nothing compares the VM of `ROCKY_STATE` and `ROCKY_STOP` with the one behind `ROCKY_SSH`: a wrong
name stops another VM of the laptop in F3. The cure: nothing behind the host; and before the first step the
boot of `ROCKY_SSH` is tied to the power commands, or the page says in bold what a wrong name does.

## Before a lab step on f3

**V1: a step of f3's clock.** `clocks.json` holds one look, at `check`. A step of +10 to +60 min makes a planned new daemon "outside a planned
failure": `FAIL`, which blames HomelabFS for a clock. A step back of a minute while the watcher pauses in F3 is a `PASS`: harmless
for the ledger, yet a clock step in a PASS. The step back is seen everywhere else.

**S1: the sheet.** Read word by word, through each failure. Every last line of the driver has its row, but two: `RESULT NOTHING TO UNDO cleanup`
(what one gets who types `cleanup` after a `prepare` that began nothing), and `RESULT STOP cleanup: the hosts are not as before
prepare`: the driver offers `kept`, the sheet says "`kept` only after `RESULT KEPT cleanup`". While `r2` is configured on f3, even stopped, F3
is refused and the best verdict is `INCONCLUSIVE`; the sheet says so, only in section 8: it belongs into section 1.

## Smaller findings, no condition

- `daemon.log` with a panic in it, or `metrics.prom` of one bare word, passes: kept, never judged.
- `evidence/` and `verdict.txt` of a laptop run do not say so themselves; only `README.md` one level up and the number `r9NN` do.
- An INTERRUPTED run may keep a `RESULT VERDICT PASS` in its folder. The script's last line and `summary.json` are right.
- Data files that were removed by rotation: most were read back once before, a few never. The last check reads the whole ledger and
  the eight kept files.
- After F3 no restart of the daemon comes before the last check: what is written after F3 is checked only through the living daemon.

## What was attacked and held

1. **The verdict**, planted in a whole evidence folder with new sums: FAIL for a ledger in another order, without its first or last
   entry, with one byte changed, a data byte changed, two files swapped. INCONCLUSIVE for the last round gone from volume and log
   together, the log or the whole `workload/` of another run of the same name, a watcher killed without an end, away for five
   minutes, an empty `ended`, a changed plan, every step of Rocky's clock from 10 s on. PASS only inside the stated tolerances.
2. **The ledger.** In 20 and 60 rounds each ACK had exactly its own write, `fsync` and rename right before it. Each of the first eight
   `fsync`s failed once: no ACK, and the check says "not known". Each of 60 entries removed or changed, each kept file changed: always `fail`.
3. **Smoke, load, unload:** SIGKILL to the driver behind every single line of its journal (not only at calls), then the same step again,
   and `cleanup`: about 75 cuts. No mount, unit or export was left; `load` never began twice; no `watch` after a smoke that did not pass.
4. **The pair:** the real watcher against two real VMs: quiet is CLEAN; its own standstill of 66 s and a step of the FreeBSD clock
   are INTERRUPTED; a run without its end line, and one of another boot, are INTERRUPTED. P1 and P2 are the exceptions.
5. **Real hosts:** another address, `HostName`, a jump and the lab's names are refused at every call. B1, H1, H2 are the exceptions.

6. **The sheet**, word by word and through F1 to F3 and section 12: S1 and R1 are what I found. The way back after a failed smoke was
   gone through on the real VMs, with a driver killed in the middle: each refusal named the right next command.
7. **Time and room of the 24 hours**, from the real runs. The history: smoke 956 operations; with 16 a round and 28 with a check a day comes to about 6,000 to
   7,000 of 16,384, under the read-only limit of 13,107. The daemon's memory: 200 to 231 MB after 1,000 operations, limit 512 MiB; the
   smoke's data are most of it. Measured apart, the history adds about 9 MB for 1,000 operations (57 MB at 1,000, 106 MB at 6,000, each just started), so about
   300 MB after a day. What a daemon gathers that runs for many hours I have not seen: read `rss_bytes` at T0 + 6 h. The laptop: 120 MB for a run (43 MB is the program), under 5 MB more for a day's clocks and
   looks; each VM's disk grew by less than 0.2 GB. Time: up to T0 about 15 to 60 min, then 24:02 h, then half an hour: 25 to 26 h, as the page says.

## The real run

Two QEMU VMs in a container without KVM (loopback only), FreeBSD 15.1 and Rocky 9.9, set up by the page; a stand-in for
`systemd-inhibit`. Nothing of the lab was contacted.

| Run | Tree | Came to |
|---|---|---|
| dry | `8431be6a` | `RESULT DRY-RUN`: good |
| 1 | the same | `prepare`, A2; its `cleanup`, A3 |
| 2 | `4a38de64`, `socat`, the folder made by hand | `smoke`, A4. The way back, with the driver killed in the middle of it: `RESULT KEPT cleanup`, `kept`, `RESULT VERDICT INCONCLUSIVE`, as the sheet says |
| 3 | the same with A4's two paths changed (private) | `smoke`, `watch`, `load`, `look` pass; F1, A5 |
| 4 | as 3 | `load`: the dead-man had failed the volume during a slow start, V2 |
| 5 | as 3, with longer limits | ended by me during `prepare`, for the second look |
| 6 | `77b04cfe`, no KVM check, in `canary-pair-net.sh` | `smoke` passes; `watch`: my own load |
| 7 | the same, a second pair | `prepare`, then by hand `RESULT PASS cleanup` (A3) |

## What is not shown

On real systems I have seen no F1 to F3 come to their end, no `unload`, no `unwatch` and no `RESULT VERDICT PASS`: my machine is too slow for F1. Whoever has KVM
shows these. No run was longer than an hour. Nothing was run on f3.

## For the next reviewer

First V1 and V2. Then the evidence of a whole good run on real VMs: change one thing in it and judge again. Then F3 with a Rocky that comes back slowly.
