# Runbook 02: three nodes, first on a machine with KVM, then window 1 of the native suite

> **What:** how to run the three-node tests at full speed on a Linux machine with KVM, then window 1 of the
> [native suite](../Native-suite.md) (task `205`) on `hfs-test0` to `hfs-test2`, and which other three-node tasks have no way to run on the lab yet.
> **When:** before and at a lab window with three nodes; for an agent that has only this repository.
> **Sections:** State; What it shows; What you need; Stop rules for these runs; Stage 1, the suites with KVM; Stage 2, window 1 on the lab, and a second window with clients and disk faults;
> When it stops, and the way back; Evidence and report; Stage 3, what has no lab driver.
> This summary is not normative; the text below decides, and for the rows and verdicts the native suite's text decides.

Read [01, before every run](01-before-every-run.md) first: access, the look that a host is free, the scrub of evidence, the report. It is not repeated here.

## State

**Nothing of this has run on the lab, and nothing of it has run with KVM.** Each suite of stage 1 passed on emulated VMs in December 2026, each at its own commit. The driver of stage 2 is
built, tested against a fake lab, and rehearsed on one Linux machine. On 2026-12-31 its offline steps were tried again with real binaries: the four
builds, `plan`, `owed`, `judge` of an empty folder, the rehearsal of step 1, and the refusals of `facts`, `window` and `finish` with an `ssh` that reaches nothing.

**Stage 2 cannot start today.** Two things block it, and an agent can remove neither during a run:

| Block | Why | What removes it |
|---|---|---|
| f3 carries production | `r2` runs there and starts by itself. `facts` refuses while it runs, and `vms.sh start-lab` even beside a stopped `r2` that is set to start by itself | Paul decides how lab work goes on, and moves `r2` |
| Rocky | `facts` wants Rocky running and healthy, since the window stops it and starts it again | Rocky's 12 GB have to be free on f3, which they are not beside `r2` |

The third block of 2026-12-31 is gone: that f2, the target of the replication, is out can be [stated](01-before-every-run.md#4-is-the-host-free) in step 5.

## What it shows

- **Stage 1**: the tests of `205`, `ad5`, `m15`, `n15`, `cb5`, `or3`, `o15`, `pr3` and `tr3` in real time. KVM adds real times, full speed and the races that
  come with it. It does **not** add a real loss of power to a disk (the host's cache keeps what QEMU had written), bhyve and its ACPI,
  hosts and clocks of their own, a real mesh, or the program that stops a real host: the test plays that one itself (`fencehost`).
- **Stage 2**: the eight parts of window 1 on bhyve, the lab's ZFS and its ACPI, with measured times. **No part is a PASS of a row**:
  the judge says `ROW NOT SHOWN` for all 15, by design ([why](../Native-suite.md#1-the-answer-first)).

## What you need

- Stage 1: a Linux machine that carries nothing of value and is no lab host, `x86_64`, with a writable `/dev/kvm`, 4 CPUs or more, 12 GB of free memory
  (16 with `ThreeVolumes`), and the internet. Four VM disks can grow to 28 GB each at most; the images take 4 GB. Root, since `TestLabWholeThreeVMs` puts addresses on the loopback.
- A **full** clone, not a shallow one: `git rev-parse --is-shallow-repository` must print `false`, otherwise `git fetch --unshallow`. `mixed-versions.sh` builds an old commit.
- Stage 2: a workstation with `ssh python3 sha256sum flock timeout tail sync tar`, Go, and the access of part 01. The same commit as stage 1.

## Stop rules for these runs

Beside those of part 01:

- Stage 1 is judged by the last line and the exit code. A test that fails is no reason to run it until it passes. Keep the VMs and the log, and find the cause.
- Never force Rocky or a guest off. Never run a guest beside Rocky. The driver does neither; do not do it by hand to help it.
- After `plan`, change no file of `tools/lab` and none of the binaries until `finish` has passed: the driver refuses to go on with changed tools, also on the way back.
- One run number, one window. A second try is a new number with a new `plan` and new `facts`.

## Stage 1: the suites with KVM

All scripts use the VMs `n0`, `n1`, `n2` (FreeBSD) and `r0` (Rocky) of `tools/cloud/vm.sh` below `~/hfs-vms`, and one lock: only one runs at a time. Another one
says `another run uses these VMs` or `another run of a suite has the VMs`. Work from a tree of its own, because a script that is edited while it runs breaks:

```sh
git worktree add --detach ../hfs-run COMMIT && cd ../hfs-run
test -w /dev/kvm && echo yes          # must print yes; otherwise the VMs are emulated and no time counts
tools/cloud/setup.sh                  # installs packages with apt or dnf. Must say "KVM: yes", and no line "MISSING tool"
export PATH="$(go env GOPATH)/bin:$PATH"
```

Then in this order. The minutes are those of an emulated machine; with KVM nobody has measured them, so note the time of each.

| Step | Command | VMs before | Emulated | The good end |
|---|---|---|---|---|
| 1 | `tools/cloud/three-nodes.sh` | any; it makes and starts them | at most 165 min | last line `PASS, log FILE`, exit 0 |
| 2 | `tools/cloud/native-suite.sh` | any | 45 to 55 min | exit 0, each of the 8 parts `HELD`; it ends with `evidence: DIR` |
| 3 | `tools/cloud/mixed-versions.sh` | any | 22 min | exit 0, the parts `etcd` and `upgrade` `HELD` |
| 4 | `tools/cloud/security-suite.sh` | any | 100 min | exit 0, each of the 10 parts `HELD`. A line `FINDING` is no fault |
| 5 | `for v in n0 n1 n2 r0; do tools/cloud/vm.sh stop $v; done` | | 2 min | `NAME is off` four times |
| 6 | `tools/cloud/takeover.sh` | **n0 to n2 off** | 21 tests, about 20 min each | last line `PASS, log FILE`, exit 0 |
| 6b | `tools/cloud/canary.sh` | **n0 to n3 off** | 2 tests, 28 and 23 min, emulated | last line `PASS, log FILE`, exit 0 |
| 7 | `tools/cloud/transactions.sh` | **n0 to n2 off** | 50 min (47 measured, emulated) | last line `PASS, log FILE`, exit 0 |
| 8 | `tools/cloud/rows.sh $ROWS` (below) | **all four off** | 8 hours | last line `PASS, log FILE`, exit 0 |
| 9 | `MEM=3072 tools/cloud/rows.sh ThreeVolumes` | **all four off** | 62 min | the same |
| 10 | `package-vm.sh` (below) | two new ones | 30 min | last line `RESULT ALL STEPS PASS`, exit 0 |

```sh
ROWS="EtcdAndLinks LostHistory PartnerDies SlowReplica ResyncInterrupted LaggingSuccessor PausedOwner OldOwnerReturns
  PartnerStops PartnerRestarts NewPartner NewPartnerTransactions NewDisk NewDiskInATakeover FourthNode AllRestart TakeoverRace"     # in bash; zsh does not split $ROWS
```

- **Anything else in steps 1 and 6 to 9** ends with `NOT GREEN`, and the log. Read the log for `--- FAIL` and `--- SKIP`; a skip is no pass. `these VMs run: stop them first` is exit 2:
  do step 5 again. The log is in `/tmp`, so copy it. Each test leaves its folder `/hfsdata0/m1-TIME` on every VM.
- **Exit codes of steps 2 to 4:** 1 a part failed; 4 a part was inconclusive or did not run; 2 refused, nothing was done; 3 all held, but the undo failed; 130 interrupted.
  Look into `verdict.txt` in the evidence folder: `~/hfs-vms/native-suite/RUN` or `~/hfs-vms/security-suite/RUN`. The keys are beside it in `RUN.private` and never leave the machine.
  One part again: `--parts routes,etcd,kill`; the security suite has the parts `mesh outsiders tunnel-loss routes-moved stateful stateful-six interface-key locked-key replay family-six`.
- **The limits of time** in the tests were set for emulation. A test that passes there and fails with KVM has found a race, which is the point of this stage: report it, change no limit.
- `TestLabMountTwoGuestsThreeVMs` is in no script. It needs a fifth VM; the header of `three-nodes.sh` has the commands.

**Step 10, the package.** It needs FreeBSD's `pkg` for Linux, which no package of Linux brings: build pkg 2.10 from its source (`libarchive-dev` and `libbsd-dev`, `./configure && make`;
the program is `src/pkg`). The checkout must be clean. The two VMs are used once:

```sh
HFS_PKG=/path/to/pkg tools/cloud/package-vm.sh build /tmp/hfs-pkg
tools/cloud/vm.sh make freebsd pkgf 2410 && tools/cloud/vm.sh make rocky pkgr 2411
tools/cloud/vm.sh start pkgf && tools/cloud/vm.sh start pkgr
tools/cloud/package-vm.sh run pkgf pkgr /tmp/hfs-pkg      # lines "PASS what"; the first "FAIL what" ends it and leaves everything
```

At the end: `tools/cloud/vm.sh list`, then `stop` each VM. Keep their folders until the report is written.

## Stage 2: window 1 on the lab

Only when both [blocks](#state) are gone, stage 1 has passed on the same commit, and part 01 says that the host is free. Rocky is down for about 65 minutes (an estimate).
Whoever uses Rocky must know the time before.

**1. A rehearsal without a VM**, about 6 minutes, on any Linux machine:

```sh
tools/cloud/labtests.sh test_native_suite
go build -o /tmp/nb/ ./cmd/hfs-native ./cmd/homelabfs
(cd tools/lab && HFS_NATIVE_HOLD=45 HFS_NATIVE_SOON=90 unshare -Urn python3 -B native_suite_fakes.py /tmp/nb)
```

The first ends with `0 bad`, the last with `RESULT PASS window: ...`, `LEFT IN THE GUESTS []` and `VMS rocky=True guests=[False, False, False]`; both exit 0. Otherwise the tools or this machine are not fit for a window.

**2. The four binaries**, from a clean checkout of the commit:

```sh
B=$HOME/hfs-window-bin; mkdir -p "$B"
for c in homelabfs hfs-native; do
  CGO_ENABLED=0 go build -trimpath -o "$B/$c" ./cmd/$c
  CGO_ENABLED=0 GOOS=freebsd GOARCH=amd64 go build -trimpath -o "$B/$c.freebsd" ./cmd/$c
done
for f in "$B"/*; do go version -m "$f" | grep vcs; done     # each: the commit, and vcs.modified=false
```

**3. The plan.** `R` is new for each try: the date and `r1`, `r2` and so on.

```sh
N=tools/lab/native-suite-window.sh; R=native-suite-YYYYMMDD-r1
$N plan --run $R --bin "$B/homelabfs" --guest-bin "$B/homelabfs.freebsd" --tool "$B/hfs-native" --guest-tool "$B/hfs-native.freebsd"
```

It must print `plan .../plan.sha256sums sha256 ...` and exit 0. It contacts no host. `REFUSED ... a run number and its folder are never reused` (exit 2): take the next number.
The evidence is in `docs/lab/results/YYYYMMDD-native-suite-rN`, keys and binaries in `~/hfs-RUN`, which is never committed.

**That folder is raw and lies in the checkout.** Exclude it from git before `plan`, with the command in [part 01](01-before-every-run.md#10-evidence).

**4. What is owed.** `$N owed` must say `none of the N runs in ... owes a finish` (exit 0). `OWES ...` or `A DRIVER LIVES ...`: that run comes first. `NO RECORD of a driver ...`
is normal on a new workstation until step 5 has run once. It also means that runs of another workstation are not visible here: ask.

**5. The facts**, read-only for the lab. Rocky runs, the three guests are stopped, nobody is logged in on Rocky:

```sh
$N facts --run $R                                                   # with a replication that works
$N facts --run $R --no-target 'the target of the replication is out'  # as long as f2 is out: read part 01, section 4, first
```

Every line of a check must begin with `PASS`, the last one is `RESULT PASS facts` (exit 0). `RESULT STOP facts` (exit 1): read the lines `FAIL`, put the cause right only if it is yours, and run it again.
Nothing has changed on the lab. They hold for one hour.

**6. The dry window.** `$N window --run $R` must end with `RESULT DRY RUN window: nothing was done` and exit **3**. Read what it would do. With `... and a check FAILED` (exit 1) do not go on.

**7. The window.** In `tmux` or `screen`, on a workstation that stays on:

```sh
$N window --run $R --apply
```

It stops Rocky cleanly, proves that it is down, starts the guests, runs `routes etcd sessions delivery catch-up partition kill pause`, stops the guests, starts Rocky, compares its health with
the facts, and reads the replication. The good end is `RESULT PASS window: it ran and Rocky is back. This is no PASS of a row; the verdicts are in verdict.txt` and exit 0.
After the good end go to step 9.

After a part that failed the others still run, except after `etcd`, `sessions` or a guest that gives no answer (`STOP: no further part after ...`). The last line is then `RESULT STOP window` (exit 1), also when Rocky is back: go to step 8.
`REFUSED window needs install passed` (the facts have not passed; this driver has no step `install`) and `REFUSED facts are older than 3600 s` (exit 2): nothing was done. Back to step 5.

Fewer parts: `--parts etcd,sessions,kill`. `partition` needs `routes`, and all with daemons need `etcd` in the same window.

**8. If it ended otherwise**: `$N owed`. Exit 0: `finish` has passed already, go to step 9. If it names this run: [the way back](#when-it-stops-and-the-way-back), now, before anything else.

**9. The end.** `$N owed` must exit 0. Then look at the lab with your own eyes, as part 01 says: Rocky runs, three guests `Stopped`.

```sh
$N judge docs/lab/results/YYYYMMDD-native-suite-rN
```

Exit 0: all 8 parts `HELD`. 1: one `FAILED`. 4: one is `INCONCLUSIVE` or `NOT RUN`. All 15 lines `ROW ... NOT SHOWN` are right and stay.

### A second window: clients that write, and disk faults

Five failure rows with writing clients can run on the three guests, each as a part of its own ([what they are](../Native-suite.md#9-rows-in-a-window)): `row-etcd-and-links`, `row-slow-replica`,
`row-full-disk`, `row-broken-disk`, `row-slow-pair`. Only after window 1 has passed, and as a new run with a new number. Steps 1 to 9 stay, with these differences:

- **Step 2** also builds the test, for the workstation and for the guests. It stays one commit:

```sh
mkdir -p "$B/rows"
CGO_ENABLED=0 go test -c -trimpath -o "$B/rows/rows.test" ./internal/daemoncli
CGO_ENABLED=0 GOOS=freebsd GOARCH=amd64 go test -c -trimpath -o "$B/rows/daemon-with-client" ./internal/daemoncli
```

- **Step 3**: the same `plan` with `--rows "$B/rows"` at its end. `facts` then wants 20 GiB free on f3 instead of 8.
- **Steps 6 and 7**: name the parts, for example `$N window --run $R --parts row-etcd-and-links,row-slow-replica --apply`. They need no part `etcd`, and can stand beside those of window 1.
  In the emulated VMs the slow copy took 10 minutes, etcd and links 11, the full disk 20, the broken disk 23 and the slow pair 28; a part is ended after 45 minutes. **No new part starts later than 75 minutes after Rocky's stop. With the last part, the clean-up and the stops Rocky can be down for two and a half hours.** Take two or three parts for one window.
  Each part looks first for 20 GiB on f3, as its three files of up to 4 GiB stay until the review.
- **The workstation is part of the test**: the etcd runs in it, and the guests reach it through ssh. If its network goes, the part fails, and that says nothing about HomelabFS.
- The good end of a part: `PART row-full-disk HELD (a part of D01, not the row)`. The whole test is in `parts/NAME/test.log`, the daemons' logs in `parts/NAME/nodeN`. On a failure begin with the last line `..._test.go:LINE:` before the first `daemon N on hfs-testN`.
  Do not read many files on a guest with one call of `sha256`, `md5`, `wc`, `head` or `tail`: on FreeBSD 15.1 such a call can say `Invalid argument` for one file and leave out the rest, though all are whole ([why](../../todo-notes/br3.md), 2027-01-02). `openssl dgst -sha256 -r` reads them all. If a file cannot be read with that either, read it from the kept image (`rows/PART.img`, imported read-only) and compare it with the other guests' copies before anybody calls it a loss.
- **Step 9**: `$N judge` without a part reads only window 1. Read `verdict.txt`, or `hfs-native judge -part row-full-disk EVIDENCE` with the program from step 2.

**A pool that does not go.** A guest that still has the pool of a part may never shut down. So the driver repeats its clean-up in each guest for up to 10 minutes, and then stops with
`STOP: guest N may still have the pool hfsrow`, **before** it asks any guest to shut down. All three guests still run then, and Rocky is down. Read `finish/undo-N.txt` and
`finish/rows-gone-N.txt` in the evidence. In that guest, by ssh (part 01), and only these, in this order:

```sh
mdconfig -l -v -u 77                                        # must name a file below /ns-DATE-rN/rows; if not, stop and tell Paul
gnop configure -r 0 -w 0 -q 0 -x 0 md77.nop                 # the layer under the part's own pool, never another one
zpool clear hfsrow; zpool list hfsrow                       # ONLINE
```

Then `finish --apply` again: it does the rest. If ssh does not answer, try the guest's console from f3 (`doas vm console hfs-testN`, not tried for this runbook). A guest that hangs
there too is Paul's to decide: force nothing.

## When it stops, and the way back

There is one way back for all: `$N finish --run $R --apply`. The window calls it by itself at its end, and it can be repeated until it has passed; after that it says `REFUSED finish passed already`, which is fine. It stops what still runs, starts Rocky, checks it, and must end with
`RESULT PASS finish`. Without `--apply` it only says what it would do. It never forces a VM.

| The driver says | What it means | What to do |
|---|---|---|
| `CANCELLED: Rocky was not asked to stop; no guest is started` | A last look failed; Rocky never stopped | `finish --apply`, then find the cause. New run number |
| `CANCELLED: Rocky was asked to stop once, and no stop was seen in time; no guest is started` | **Rocky may still go down** | Do not ask it again and do not start it. Look at `vm list`, then `$N owed`, then `finish --apply` if it owes |
| `STOP: Rocky is not proven down` | Rocky was asked and still runs, or f3 gives no answer | Wait and look at `vm list`. No force. `finish --apply` |
| `STOP: a guest is not down` | A guest ran before the window's own start | Find out whose it is. `finish --apply` |
| `STOP: not every guest gives ssh after 180 s`, `STOP: guest N: ...` | A guest does not boot, or its setup failed | `finish` runs by itself; the guest's disk stays for the review |
| `STOP: guest N may still have the pool hfsrow ...` | The disk of a part `row-*` still hangs in that guest | "A pool that does not go", above |
| `STOP: replication busy for 600 s`, before Rocky's start | zrepl sends just now: the target came back. No VM starts beside a transfer | `finish --apply` again once it is over |
| `STOP: LIMIT s since Rocky stopped; no new part` | The time is up (4500 s) | Nothing: the rest is `NOT RUN`. Do not raise the limit for a second try without a reason that you write down |
| `STOP: a guest is not proven down. Rocky stays as it is; nothing is forced ...` | Two rounds of ACPI and `shutdown` did not help | **Tell Paul.** Rocky stays down until then. Then `finish --apply` |
| `STOP: Rocky is down and was not started ...` | A reason is above it: memory, a guest, `vm list says "Locked"` | Clear that one reason, then `finish --apply`. Remove no lock file by hand before you know that no process has the VM |
| `STOP: Rocky is not healthy. Rescue: its VNC console` | It runs, but differs from the facts | Look by its console, `127.0.0.1:5900` on f3, through an SSH tunnel. **Tell Paul.** Then `finish --apply` |
| `STOP: Rocky is healthy, but replication is not done or has an error ...` | Rocky is back; zrepl is not done | `finish --apply` later. If the target was lost in the window, it ends only when the target is back: `facts` was not told, and after the window it cannot be. Then a close by hand, below |
| `STOP: Rocky is down, but this run did not stop it ... A person decides` | Somebody else did | Ask. Do not start it |
| `... cannot be written (a full disk?)` | The workstation has no room for evidence | Make room, then `finish --apply` |

**A debt that cannot end**, such as a check that can no longer pass: only while Rocky runs and the guests are proven down, and only after Paul has read the reason:
`$N finish --run $R --close-by-hand 'REASON' --apply`. The reason stays in the evidence.

**What stays in the guests:** the dataset `hfsdataN/ns-DATE-rN`, at most 2 GiB each, and up to 4 GiB more for each part `row-*`. Routes and the second addresses (`172.31.253.21` to `.23`) are undone. Remove nothing before the review.

## Evidence and report

- Stage 1: commit, machine (CPU, memory, disk, kernel; no name), a table with each step, its last line, its minutes, and the logs. No key and no `RUN.private`.
- Stage 2: the evidence folder has `driver.log`, `verdict.txt`, `facts/`, and `parts/PART/nodeN`. **It is raw:** clean it by [part 01, section 10](01-before-every-run.md#10-evidence), and only then add it to git. `~/hfs-RUN` stays on the workstation.
- `docs/todo-notes/205.md`: one dated line with run, commit, verdict of each part, the measured minutes of Rocky's downtime beside the 65 that were guessed, and each STOP.
  For stage 1 one line each in the notes of `m15`, `n15`, `cb5`, `ad5`, `o15` and `tr3`: "with KVM, COMMIT, passed or failed at ...".
- `TODO.md`, `205`: change the state only to what ran. **`205` is not done after window 1**: windows 2 and 3 are not built, and no row has passed.

## Stage 3: what has no lab driver

**Do not improvise these.** But for the five of the second window the Go tests start and stop their machines by `tools/cloud/vm.sh` and `fencehost`, so they cannot be pointed at the lab's guests.
Each line needs a driver with a review first. A takeover on the lab is [runbook 06](06-takeover.md).

| Task | What passed in VMs, and by what | What a lab run needs and does not exist |
|---|---|---|
| `205`, windows 2 and 3; the rows with clients | `tools/cloud/rows.sh`, `takeover.sh` | Five rows have a driver since 2027-01-01: [the second window](#a-second-window-clients-that-write-and-disk-faults). The others stop a guest or need a takeover: the program of runbook 06. The parts of windows 2 and 3 without clients (R06, R08, the long F01 and R09) are not built |
| `m15`, M03 | `tools/cloud/mixed-versions.sh`, 2026-12-29: old and new build in one cluster, node after node, all three daemons stopped at each step. `TestLabUpgradeThreeVMs` in `takeover.sh`, 2027-01-01: one after the other under a client, [with one takeover](../../Upgrade.md) | The part `upgrade` in `native-suite-window.sh`. For the second way the program of runbook 06 that stops a real host, and then the steps of the page |
| `n15`, a new partner | `tools/cloud/rows.sh NewPartner`, 2026-12-31, and `NewPartnerTransactions`, 2027-01-01 | The program that stops a real host (as in runbook 06). A copy moves to a fourth node by `takeover-start --copy-to` ([operator steps](../../design/Fourth-node.md#slice-6)), in VMs by `tools/cloud/rows.sh FourthNode`, 2027-01-02: the script makes the fourth VM `n3` itself, and needs 9 GB of memory and 10 GB of disk for it. The lab has no fourth guest, so there is nothing to run on hosts yet |
| `nr3`, a new disk for a dead one | `tools/cloud/rows.sh NewDisk NewDiskInATakeover`, 2027-01-01 | The program that stops a real host (as in runbook 06, [section 6](06-takeover.md#6-a-node-on-a-new-disk)) |
| `cb5`, S01 | Steps 1 to 3 and 7: `TestSnapshotThreeVMs` (`three-nodes.sh`). 7 with a crash of A: `TestLabTakeoverSetThreeVMs`. 5: `TestLabRollbackThreeVMs` (both `takeover.sh`) | Any driver. Step 4: `TestLabOlderDiskThreeVMs`, by `disk-fill`, and `TestLabOlderPartnerDiskThreeVMs`, [without it](../../design/Fill-an-older-disk.md#the-disk-of-the-partner-or-of-the-sequencer) (both `takeover.sh`). Step 6 is at the start of the test of step 5; the refusals of step 5 ran in one process only |
| `cb5`, S02 | `TestLabRollbackThreeVMs` (`takeover.sh`) | Any driver, and the takeover of runbook 06 |
| `br3`, owners on different guests | Passed in VMs, each by its own test: three volumes with three owners (`MEM=3072 tools/cloud/rows.sh ThreeVolumes`); a daemon or guest that stops (`PartnerStops`, `PartnerRestarts`); cut links (`EtcdAndLinks`, `LaggingSuccessor`); disks that are full, broken or slow, a damaged journal (`FullDisk`, `BrokenDisk`, `SlowPair`, `SlowReplica`, `DamagedJournal`); the checks of `hfs-behavior` for P01, P02 and P04 through the mounts, without a crash or a failover (`TestLabMountBehaviorThreeVMs` in `three-nodes.sh`) | `EtcdAndLinks`, `SlowReplica`, `FullDisk`, `BrokenDisk` and `SlowPair` have a driver: [the second window](#a-second-window-clients-that-write-and-disk-faults). `PartnerStops`, `PartnerRestarts`, `LaggingSuccessor`, `DamagedJournal` and `ThreeVolumes` stop a guest: the program of runbook 06. `TestLabMountBehaviorThreeVMs`: a client with mounts |
| `jr3`, R and F as one suite | `tools/cloud/rows.sh` without a name, then `tools/cloud/takeover.sh`; `tools/cloud/takeover_times.py LOG` has the time of each part | The program of runbook 06, and the parts of `205` |
| `aw3`, transactions | As `u15`, and `TestLabTakeoverTransactionsCutThreeVMs` in `takeover.sh`: A dies while one is asked for. An older [plan](../../../tools/lab/native-txn-plan.md) was never run | As `u15` |
| `u15`, transactions beside real mounts, one volume | `tools/cloud/transactions.sh` (stage 1 with KVM first): `TestTransactionSuiteThreeVMs`, and `TestLabTakeoverMountTransactionsThreeVMs` in `takeover.sh` | A part `transactions` in the lab's window driver: an [empty lab volume](../../../TODO.md#r15-transactions-permissions-locks-and-handles-in-the-file-service) for each run, `all_origin_transactions` on all three nodes, a client with mounts at A and at C, `cmd/hfs-mount-ops` on it, and `homelabfs transaction` as the daemon's user at A. For the takeover the program of runbook 06 |
| `sr3`, emergency, membership, operations | Not started. The security rows: `tools/cloud/security-suite.sh`; on the real mesh only [runbook 05](05-mesh.md) | `jr3`, `nr3`, `or3`, `pr3` and `rr3` first; a fourth node for M01. The cases for a [later version](../../../TODO.md#6-a-later-version) stay "not run" |
