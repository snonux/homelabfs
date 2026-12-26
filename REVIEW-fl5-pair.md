# Review: fl5, D6, the window on a local pair of VMs

> **What:** two reviews of fl5's condition D6. First the evidence of the two runs of 2026-12-26, then the scripts before
> them, at cd3404e4. **When:** before `remove_old_workspaces` is set anywhere, before the pair runs again, and before the
> limit of 15 s is discussed. **Sections:** Evidence of 2026-12-26 (verdict, what is due when, the raw files, what counts for D6,
> the 15 s, the first review's conditions, the index); then the first review, from "Verdict" on.

# Evidence of 2026-12-26

Reviewed: `fl5-pair-run1` at cae9ade6, `docs/lab/results/20261226-old-workspaces-pair-r2` and `-r1`. Tests: `fl5-pair-review-tests` at 65da95c3.

## PASS with conditions: r2 is D6's window, and fl5 may be closed with the key off

r2 shows what the spec asks, by its raw files and not only by its README. r1 shows the same and fails by its time alone. **Nothing here
blocks the merge or the closing of fl5.** The conditions are for whoever sets the key, and for turning it on by default.

**One correction:** ff4b0542 was not my last review. That was cd3404e4. I read the change to ff4b0542 now, and attacked its judge below.

| | What | Due |
|---|---|---|
| E1 | The refusal in `held` says something untrue (F1). Mend the sentence | before an operator sets the key |
| E2 | [Configuration](docs/spec/Configuration.md#remove-old-workspaces), at the key, says what is under "What the operator must read" | before an operator sets the key |
| E3 | The pair runs again after 6m5 is merged: that changes the start and the reading before the removal. It takes 4 minutes | before an operator sets the key |
| E4 | The judge asks the four things of F2, and `READS` tells a mixed start (F3) | before the run of E3 |
| E5 | A run with two kills in a row on the full volume: the slowest start there is, and nobody has timed it (below) | before the key is on by default |
| E6 | f3's disk and CPU (L3), a dataset under its snapshot job (L2), and the guard for its guests (L1) | before the key is set on f3, and before it is on by default |
| E7 | The sheet ("Not run yet"), the spec ("It has not run yet") and `docs/Index.md` ("not run") say that r2 passed, and for which size | with the merge |

## 1. r2 from its raw files

| Asked | Seen |
|---|---|
| Eight starts | By the supervisor's own clock, signal to serving: `clean-1` to `clean-3` 8.47, 8.16, 7.97 s; `kill` 7.92; `clean-4` 8.13; `snapshot` 8.38; `freed` 8.00. `begin` is an empty volume. "9 to 10 s" in the README is rounded up twice, as it says |
| Data | 289 files in each of the 8 checks, with size and SHA-256. The bytes are made from the run's name, so no check can be of another run |
| Old ones go | Each time one workspace with 586 files and 74.6 MB, less than a second after serving. **The space came back**: free 33.3 MB, then 113.0 MB, to 4 KB the same after each |
| The kill | `UUID-4` has the same marker, `progress`, 587 files and bytes before the kill, after it, and beside the next daemon. The log says why it stays |
| `clean-4` | `UUID-4` went within 2 s of the signal, before the new workspace was built, and the start was no slower. But the first space that came back was 94.9 MB for a need of 93.7: **1.2 MB less, and it would have waited for ZFS's next round** |
| `snapshot`, `held` | It holds 79.7 MB. The second start asked for 60.4 MB more, waited 10 s and was refused after 12.1 s. `UUID-7` stayed whole and `STOPPED`: 587 files, the same bytes |
| `freed` | 113.0 MB free 1 s after the `destroy`, then a start with all 289 files |
| One life | One boot, one supervisor, nine daemons; the eight that served have the hash of the plan; the scripts' hashes are those of ff4b0542 |

r1 is the same line for line once times, PIDs and byte counts are taken out of `supervise.log`. The evidence has no address, name, serial number or home path.

**What the kill does not show.** The killed daemon had served for 23 s and had written nothing: all writes are of the first daemon. So its index knew
no more than the journal by construction, and question 6 was asked but not tested. The text has "a kill while a client writes" under "not shown"; this is why it matters.

### F1. The refusal speaks of a removal that never began

`held`, in r1 and r2: "With remove_old_workspaces **0** workspaces of earlier starts were removed ... **The time ended a removal that had begun; the next
start goes on with it.**" Nothing had begun: the only workspace is that of `LAST`, which stays, and it was untouched. `makeRoom`
(`internal/daemoncli/oldremoval.go`) asks only whether its time is over, and after a whole wait it always is. No data is at risk. But it tells an operator to try again,
where only the snapshot's end helps. It should be said only if `remove` came back with the time's error. Pinned by
`TestKnownGapFL5_ARefusalSpeaksOfARemovalThatNeverBegan`. The existing tests miss it because their clock leaps and the limit's does not.

Nothing else in the three logs is unexpected: no WARN or ERROR but those of the refusals, no panic, no leaked reference. `last_stop` is `killed` in `freed` after a clean stop,
since refuse-all came between; the log rules name that.

### F2. What the judge still does not ask

I took lines of r2's evidence away one at a time, or changed a digit in one: 6,681 times (of `CPU`, `DISK` and `FILE` lines two of each form). Most survivors are readings that decide nothing. Four matter, and **r1 and r2 have none of
them**: I read those lines. They are `STILL_OPEN` in `test_old_workspaces_pair_review.py`, as expected failures.

- **The space of an old workspace need not come back**: `free_settled` may equal `free_served`. That is what the key is for.
- After `held` the workspace may have lost `progress` or files: only its marker is compared. Without `progress` its removal has begun.
- `LAST` before a start may name any workspace.

### F3. `READS` calls a start the product's that was half the disk's

In r1 the free bytes show the parts of a start: about 23 s of reading, 21 s of writing the workspace, 5 s at the end. While it wrote, the daemon used 4 s of CPU.
The judge sees 35 of 50 s of CPU, over its 60 %, and says "the product's own work". The laptop's load itself is in neither evidence, only in the hand-written lines.
What the raw files have agrees with them: SHA-256 of 256 MiB took 2.2 s in r1 and 0.9 s in r2, and a write waited 1.0 ms and 0.05 ms. The driver runs on the laptop and could keep `/proc/loadavg`.

## 2. Does the pair count as D6?

**Yes.** D6 asked for one lab window with the key; ZFS with a snapshot was done before. What it was for is shown on real ZFS, in a jail, with the supervisor, the
real client and a full volume. The owner's default of 2026-12-25 stands. **Nothing in the removal itself needs f3.** What stays open:

| Open | Needs |
|---|---|
| The time of a start on f3's CPU and disk | **f3.** A start makes some 20,000 disk writes for these 289 files (`DISK` lines), after seven syncs for each file (6m5 counted them). At r1's 1 ms for a write that part took 21 s, at r2's 0.05 ms 3 s |
| A pool that others use too: space that comes back later than 5 s | **f3**, or the pair with a second load on its pool |
| A snapshot job each 10 minutes over the dataset | the pair can show it; f3 has the job |
| Two kills in a row on a full volume | the pair (E5) |
| A kill while a client writes | the pair |
| A removal at the dataset's own quota | shown by `TestZFSFullDatasets`, without the daemon. Enough |
| A power cut | task o55 for the store; the removal has `TestPowerCutAtEachStep`, not on ZFS |
| bhyve, `pf`, a VNET jail | nothing for the key: they do not touch the removal |

## 3. The 15 s

**The limit belongs to a lab script, not to the product.** `READY_S=15` is in `nfs7-serve.sh`; `nfs-supervise` waits 120 s (`nfs_ready_timeout_ms`), and a hard mount waits longer. A
start that is too slow costs time and no data. For D6 the rule is met, **for a journal of 75 MB on this laptop, with 6.5 s to spare**, and for no other size.

1. **It grows with the journal, not with the volume.** Your numbers, 6.2 s for 73 MB and 14.7 s for 145 MB, are a little more than linear. A volume may have 128 MiB, and its journal 4 times
   that (`nfsbudget.JournalFactor`), since overwritten data stays. The key excludes `trim`, so nothing shortens it. At 512 MiB I reckon a minute or more on a quiet laptop; at r1's
   speed it would pass the 120 s, and then the supervisor ends the daemon and the export answers errors. That is so without the key too.
2. **The key adds a wait of up to 10 s before the start.** The spec leaves the start 5 s for that. This volume takes 8, so the sum is up to 18 s. r2 did not meet it because the space came at once.
3. **Two kills in a row on a full volume miss the 15 s on this laptop, by the code.** The older evidence goes only after 7 s without room. I timed that wait on Linux with a played lack of space: 7.0 s, then
   the start. 7 and 8 s are 15 before the removal and the wait for its space. `clean-4` is not the slowest start after all.
4. **6m5 helps, and is not the whole cure.** Its own table: 10.0 to 2.8 s for 75 MB, 21.4 to 6.2 s for twice that, on its VM. If FreeBSD gains as much, the sums of 2 and 3 come to about 15 s or less for this size; E3 and E5 say it. It cures the readings (about 4 to 5 of the
   8 s here), not the writing of the workspace, and at 512 MiB it is still over 15 s by the same reckoning. It is on `start-time`, not merged.

So do not raise `READY_S`, and do not tie the key to it. Say the limit with its size: "15 s up to a journal of N MB", N measured on the host in question. For an operator the limit that counts is `nfs_ready_timeout_ms`.

## 4. Closing fl5, and what the operator must read

**fl5 may be closed now with the key off by default.** Off, nothing is removed. E1 to E6 need a task of their own that names the key, or they are lost with fl5.

**What the operator must read**, at the key in `docs/spec/Configuration.md`. Today that line says only that it deletes and nothing undoes it. The sheet and the READMEs have most of this, but no operator reads them:

- **Snapshots:** a snapshot keeps the space of what was removed. On a full dataset the second start after any snapshot is refused, and the export answers errors, until the snapshot goes or the
  quota grows. After a kill and a snapshot already the first is refused, and may take the evidence for nothing. So: no snapshot job over the dataset, or room for one more workspace for each start while a snapshot is kept.
- **Time:** `nfs_ready_timeout_ms` is at least twice a measured start with the longest journal, and 10 s more.
- **Evidence:** after a kill copy the workspace out before the next clean restart, with its empty directories ([how](docs/spec/Durability/06-old-workspaces.md#after-a-kill-a-panic-or-a-hang)).
- **What to watch:** `old_workspaces_removed` and `old_workspaces_kept` in `nfs-status`, and an ERROR "the journal has lost its end": then nothing is restarted before that workspace is copied.
- **Not with `trim`**, so the journal and the time of a start only grow.

### The first review's conditions

| | State |
|---|---|
| V1, V2 | **Met.** The clocks were 0 s apart, `facts` has the address and the route, and the judge asks |
| V3 | **Met.** `CPU` and `DISK` lines in each step |
| V4 | **Met.** The sheet said before the run what a red means |
| V5 | **Met** in the sheet; no run stopped |
| K1 | **Met.** The 19 planted gaps are shut. New ones: E4 |
| K2 | **Met** in the sheet and both READMEs |
| K3 | **Half met.** Sheet, READMEs and spec say it; Configuration does not: E2, before an operator sets the key |
| K4 | **Met**, each with a test |
| L1 | **Open**: E6. Each action but `facts` now wants `10.99.0.1` or `10.99.0.2`. That is still only an address |
| L2, L3 | **Open**: E6 |
| J1, J2 of fl5's fourth look | **Met**: the text has the copy without empty directories and the older build |
| D6 | **Met** by r2, for the size and the machine it ran on |

## What `docs/Index.md` needs

`doc_index.py check` is red at cae9ade6: neither README is listed. I changed nothing. Tried in a scratch merge with `main` (95669e71), where it then passes at 24,574 of 24,576 bytes:

- in `LIVE` of `tools/docs/doc_index.py`, after the sheet: `("docs/lab/results/20261226-old-workspaces-pair-r2/README.md", "Its run r2: PASS.")`, and in the sheet's line `r2 passed` for `not run`;
- r1 is superseded: `"docs/lab/results/20261226-old-workspaces-pair-r1/"` into the patterns of `HISTORY` for `docs/lab/results/`. That costs no line;
- some 170 bytes less elsewhere: "NFS7 window r8: W0-W9 PASS, hard mounts from Rocky; results, limits."; "NFS guest gate r9 (b55): G1 to G10 passed, 76 of 76; numbers, limits."; "Fence exercise r2 (7b5): all five cases passed;
  not a fence proof."; `NFS7-r8-jail.md` without ", assumed FreeBSD behaviour"; `Guest-vm-window.md` without ", by-hand checks".

It then has two bytes left: the next document needs a real cut.

## What to attack first

The time of a start after two kills, on the pair (E5). Then a kill while Rocky writes, since only that puts question 6 to the test on ZFS.

# The scripts at cd3404e4 (first review)

Reviewed: `fl5-pair-window` at cd3404e4 against `main` (15e5d582). Tests: branch `fl5-pair-review-tests`. No product code changed.

## Verdict: PASS with conditions

**Nothing in the scripts blocks the run in the VMs tonight.** Four things are done by hand first, and one is decided first.

I ran the author's scripts on a real FreeBSD 15.1-RELEASE (ZFS) and a real Rocky 9.9, two throwaway VMs in the reviewer's container; no
host of yours was contacted. They were emulated without KVM, so **a start took about 100 s and the 15 s limit could not be judged**. A
full run (`r3`) had one line changed in a scratch copy, the smallest quota (70 MiB). It went from `begin` to `end`, and every
rule of the judge but the 15 s held: with that limit at 200 s its evidence gets PASS.

### Before the run in the VMs

| | What | Why |
|---|---|---|
| V1 | `date -u +%s` in both VMs: the same to some seconds | Certificates begin 1 h before they are made. With Rocky 2 h behind FreeBSD, `facts` said OK and `stage` failed: "not yet valid". A VM clock in local time does that |
| V2 | On Rocky `ip -br addr \| grep 10.99.0.2` and `ip route get 10.99.0.1` without `via` | `rocky facts` looks for neither. Without the address all facts were OK, the request left by the default route, and the run stopped at `stage` |
| V3 | A second shell in the FreeBSD VM with the two loops of [question 6](#6-the-15-s-limit), from `begin` to `end` | The evidence has no CPU or disk reading, and it cannot be had afterwards |
| V4 | Say now what a red of rule 1 will mean, above all in `clean-4` | It is likely, see question 6 |
| V5 | If it stops between `stage` and `unstage`: Rocky `umount`, then on Rocky `python3 -I - unstage RUN` with the script on stdin, then the sheet's order | The supervisor refuses SIGTERM while a stage is recorded, so the sheet's order hangs at its second point. Seen; with `unstage` first the rest of the order worked |

### Before the key

| | What |
|---|---|
| K1 | The judge: the gaps of [question 1](#1-the-judge). They can be mended after the run, and the kept evidence judged again |
| K2 | The sheet and the README that the driver writes say what "full" means here, and that no removal ran at ZFS's quota ([question 5](#5-full-with-2-mib-above-the-reserve)) |
| K3 | They also say that the start after a kill **and** a snapshot is refused, and so is **the second start after any snapshot** ([question 4](#4-clean-4)). Whoever turns the key on must know it |
| K4 | `unstage` in "If it stops"; Rocky's side asks whether it is a VM and has `10.99.0.2`; `sysctl` without an answer is a refusal; the driver does not say REFUSED, exit 2, once something was changed |

### Before a lab step

| | What |
|---|---|
| L1 | The guard "is a VM guest" does not keep the scripts off the lab: `hfs-test0` to `2` and the Rocky VMs are guests too. Only the addresses do. Another guard is needed before anything like this goes near f3 |
| L2 | No snapshot job may cover the small dataset, or it needs room for what snapshots hold: f3's job takes one every 10 minutes |
| L3 | The time limits on f3's disk and CPU |

## 1. The judge

**Seen, 13 of 13** (`Evidence.test_seen`): foreign steps by PIDs, foreign checks by hashes, cut files, doubled readings, evidence of the kill
that lost a file, a daemon that hangs, ENOSPC only for large files, numbers without an answer.

**Still PASS.** Each is a test marked `expectedFailure`; once mended it "passes unexpectedly", then the mark goes.

| Weight | Planted | Why it matters |
|---|---|---|
| High | **The verdict depends on Python's hash seed.** `kill` names a killed workspace that `clean-3` never left: 2 of 6 seeds said PASS | `old_go` takes "the other one" from a set, and never compares `kill`'s BEFORE with `clean-3`'s AFTER |
| High | An `ERROR` "the journal has lost its end", a `WARN` "goes on without its marker", a `panic:` in the daemon's log | The judge reads only the lines it looks for. A warning that nobody expected should be a FAIL, or at least be printed |
| Medium | `state.log`, `supervise.log`, `etcd.log`, both `facts` missing; facts of FreeBSD 14.4 | The sheet says that what is missing is a FAIL. The driver drops a log that it cannot fetch without a word |
| Medium | A check cut behind its files, or ending in `RESULT STOP`; a file that only fill's own count still has | Rocky's `RESULT` lines are never read |
| Medium | A plan or snapshot of another run, another quota, a step a day older than the one before | Nothing ties the FreeBSD side, Rocky's side and the plan together but PIDs and hashes |
| Low | The new workspace with 0 files | It serves, so the checks would fail first |

Two more, not planted. The script reads `launched` when it sees the line, so on a VM that stalls a start is measured too short: the supervisor's
log has milliseconds ("restarting the daemon", "serves the export"), and the judge should compare. And it does not ask that `clean-4` removed
the killed workspace **before** its start. It did in `r3`.

## 2. Hosts, variables, stops

- **No wrong word reaches anything** (`Variables`): 16 calls with empty, foreign or odd words end with 2 and make nothing; so do
  a link in place of the folder and another run's folder.
- The scripts destroy nothing: the only removals are `jail -r hfsoldpair` and `umount` of the jail's `/dev`, both at a clean end.
- f3 itself is refused twice (no VM guest, `vmm` loaded). For its guests see L1. **Rocky's side has no guard at all**, against the sheet's
  first paragraph. With a wrong `--rocky` it leaves a folder and a client key on that machine, and removes nothing.
- `kern.vm_guest` is compared with `none`, so no answer counts as a VM. The driver says REFUSED and exit 2, "nothing was changed",
  also when its prefix goes away in the middle.

Left after a stop, with the connection lost at each step (`Stops`), and seen in real stops at `stage`, `clean-1` and `kill`:

| Lost at | Dataset, folder | Jail, `/dev`, claim store, supervisor | Mount on Rocky | Stage |
|---|---|---|---|---|
| `install`, `begin` | yes | no (inside `begin`: what it got to) | no | no |
| `full` to `snapshot` | yes | yes | no | **yes: V5** |
| `end` | yes | yes | no | no |

If the laptop loses the connection, a FreeBSD step goes on to its end in the VM. Look at its file there before removing anything. Rocky's side
unmounts first. A mount stays only if `umount` itself fails, and the script says so.

## 3. The assumptions on FreeBSD

**All held on 15.1.** How to see each within a minute in your VM; `D=/var/tmp/hfs-RUN`:

| Assumption | Held | Look |
|---|---|---|
| Loopback in a jail that shares the stack | yes | `jls -j hfsoldpair ip4.addr` has both; `sockstat -4l \| grep 32379` shows `127.0.0.1`; `begin.txt` ends with `RESULT OK` |
| PIDs through `daemon -p`, `sh -c exec`, `jexec` | yes | `ps -axww -o pid= -o ppid= -o jid= -o args= \| grep nfs-`: the supervisor's PID is that in `$D/supervise.pid`, the daemon's parent is it, the jail's number is not 0. `daemon(8)` stays as a parent with jail 0 |
| The program finds itself in the jail | yes | `binary_sha256` in `begin.txt` is `homelabfs.freebsd` in `plan.txt` |
| The removal's mount check in the jail | yes | `clean-1.txt`: `LOG ... removed a workspace ... marker=STOPPED` and `"old_workspaces_removed":1` |
| It still protects there | yes, not part of the window | `statfs` gives name `[restricted]` and identity 0 for every mount, so only `st_dev` tells them apart. It does: nullfs of the same file system, tmpfs and a child dataset all stop the removal (`TestReviewPairMountsSeenFromAJail`, 7 of 7) |
| `ps`, `find -ls`, `sed`, `date +%s`, `kern.boottime`, `sockstat`, `tail -n +N` | yes | `begin.txt`: `boot`, `pid`, `launched` have numbers; `AFTER` has files and bytes over 0. `ps -o a=,b=` does **not** work; the script does not use it |
| Free space comes back, and 8 s without change say so | yes, after about 5 s | `settle_seconds` is 13 to 14 after a removal, 8 to 9 without one |
| Rocky, SELinux enforcing, runs `hfs-lab` from `/var/tmp`; `ENOSPC` reaches it for 4 KiB | yes | `rocky-stage.txt`, end of `rocky-fill.txt` |

## 4. `clean-4`

**Justified, and still it hides what matters in use.** The spec says that the evidence goes at the start after the next clean stop, and that a
snapshot over two workspaces makes the next start fail. `clean-4` also tests what no other step does: a start without room, which
removes the evidence first. In `r3` that happened, 25 s into the start. Keep it.

What it steps around, seen on real ZFS with a full volume (`r4`):

1. **Kill, snapshot, start: refused, the export answers IO.** The evidence of the kill was removed for nothing, since the snapshot holds its
   space. A second start was refused too. With the snapshot destroyed the next one served, and all 72 files had their hashes.
2. **No kill at all: snapshot, start, start.** The first serves, **the second is refused** (12.7 MB free, 24.4 MB needed). The window ends just between the two.

No data is lost, it is as the spec says, and without the key it is no better. But a dataset under a periodic snapshot job meets it. One more step
after `snapshot` would show it: SIGHUP, expect `refusing`, destroy the run's own snapshot, SIGHUP, check. If not that, K3.

## 5. "Full" with 2 MiB above the reserve

The measure is right for the volume: the readings were 35 to 270 KB over the reserve, and `ENOSPC` came for 4 KiB. **But the dataset is not full when the
removal runs.** The reserve is there for the start, which spends half to two thirds of it, and the rest was free: 12 of 70 MiB at each
removal, and about 40 of 256 MiB by the author's numbers. So each removal began with the rename to `REMOVING`, and the way without it, by `progress`, never ran.

That way is shown elsewhere, by the `last-block` cases of `TestZFSFullDatasets`, outside a jail and without the supervisor. The window
cannot easily do it: with nothing free, a start needs two old workspaces that may go. I accept it, if the text says so (K2).

## 6. The 15 s limit

**From this evidence alone it cannot be told apart.** Keep the readings of two loops (V3; both forms tried on 15.1):

```sh
zpool iostat -T u -l POOL 1 >/var/tmp/pair-disk.log &
while sleep 1; do echo "$(date +%s) $(ps -axww -o pid= -o time= -o args= | grep '[n]fs-serve --config') free $(zfs get -Hp -o value available POOL/hfs-RUN 2>/dev/null)"; done >/var/tmp/pair-cpu.log
```

Take the daemon's CPU time at `served` and compare it with `served - launched`:

| CPU time | Disk | A red is |
|---|---|---|
| Most of the start (here 78 to 84 of 96 to 102 s) | any | **On the product**: work that grows with the volume. No disk cures it. Give the VM's CPU with the result |
| Much less | busy, waits of many ms | **On the VM's disk**. Say nothing of the product; f3's disk decides |
| Much less | idle, `free` rises only at the end | **On the product's design**: the wait for ZFS to give space back |

**Expect red in `clean-4`.** The author's starts took up to 10 s on tmpfs, without a disk and with space that comes back at once. On ZFS it came
about 5 s later, and only `clean-4` has to wait for it. The spec gives removal and wait 10 s and leaves the start 5 s, which a volume of
74 MB does not meet. That would be a finding on the limit or on the product, not on the scripts. A red of rule 1 does not stop the run, so all other rules
are answered all the same; only a start over 2 minutes stops it.

## Not shown

The 15 s; the quota of 256 MiB with real speed; a VM with KVM; that each of Rocky's reads came from the daemon (it does remount for each
turn); the race suite. `golangci-lint` without limits names one `errcheck` in `supervise_refuse.go:134`, a file that this branch does not touch.

## What to attack first

Whoever reads the evidence: the daemon's log for `ERROR`, `WARN` and `panic`, since the judge does not; then the CPU time in each start.
