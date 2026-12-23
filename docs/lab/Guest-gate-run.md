# NFS guest gate: run sheet

> **What:** how the guest gate G1-G10 (task b55, prepared by tb5) is run on f3 and
> Rocky with `tools/lab/guestgate.sh`. Nothing was run yet. **When:** after the r8
> window ended with W9 passed, by the person or agent that runs the gate; the rules
> of the verdicts are in [Guest-gate](Guest-gate.md). **Sections:** in short,
> preconditions, placeholders, which binary, steps and times, undo of every step, after a fault,
> unmount by hand, the five faults of review 7b5, rehearsal, assumptions, changes for
> after the window.

## In short

- **Rocky is stopped 0 times and is down 0 s.** The gate needs no VM action. Its
  driver has no step for one, and the window's functions for it are replaced by a refusal.
- Only disposable volumes, on f3 under `/var/tmp/hfs-nfs7-RUN`. No production volume,
  consumer or NFS; pf and f3's configuration are not touched.
- Hard mounts exist only while a watched workload or the driver's own bounded
  step uses them.
- One command per step. Without `--apply` every step only prints what it would do. Its last
  line is then `RESULT DRY RUN NAME: nothing was changed or tested`, its exit status 3, or
  the one of a fault that it found.
- A dry run on a pinned host ends with exit status 1 and names the mount in its last line:
  `RESULT DRY RUN NAME: PINNED, a mount is left: ...`. Then Rocky must not be stopped.
- Exit status of `guestgate.sh`: 0 done or PASS, 1 failed, 2 refused, 3 pinned (with `--apply`) or a dry run
  (without), 4 stopped or INCONCLUSIVE. `status` always gives 0. The RESULT line decides.

## Preconditions

`guestgate.sh check` reads those marked C, and a run refuses without those marked R.

| | Precondition |
|---|---|
| R | The r8 window's W6, W7 and W8 passed and W9 passed: Rocky's private NIC, the switch `hfsnfs`, `nfs-utils`, the LAN pin and the NetworkManager drop-in stay; jail, connection and nftables table are gone |
| R | Every placeholder is set as [below](#placeholders), and the change was reviewed |
| R | `homelabfs` and `guestgate-mount` are built from the reviewed commit (`HOMELABFS_COMMIT`), `homelabfs` has the reviewed hash (`HOMELABFS_SHA256`); all tools have the hash in the reviewed plan |
| | That commit is on main and contains `4ae17540` (2c5, vb5, 1c5, yb5, xb5, bb5, tb5, bc5, pc5) and kc5, which G8 measures |
| | The tools are those of that commit. Their own dry runs then end `RESULT DRY RUN ACTION: nothing was done` with exit 0; the last line and exit 3 of `guestgate.sh` stay |
| R | G1 passed with this binary in this run, before any other gate |
| C | Rocky runs, on kernel `KERNEL`, SELinux enforcing; the three guests, `freebsd` and every foreign VM are stopped; only Rocky has a vmm context |
| C | f3: swap 0, 1 GiB available with Rocky running, 8 GiB free in `/var/tmp`, no `nfs-serve` or zq3 process |
| C | No NFS mount from 172.31.254.1 in any namespace of Rocky; no pin marker on f3 |
| | An image with the tools that the list names is in Rocky's podman store. Nothing is pulled |
| | The rehearsal below ended for this commit with `RESULT PASS WITH SKIPS` and no other skips than `G7-podman-selinux`, `G8-clean`, `G8-killed` and `audit-control`, and `TestRealNFSMount` passed in place of the two of G8 |
| | Nobody plans to reboot Rocky or f3 during the run |

## Placeholders

The nine values of the fill, in [guest-gate-placeholders.json](guest-gate-placeholders.json).
All are `null` today, and `plan` refuses until each is set. The operator is who runs the
gate; the reviewer is somebody else and compares every value with its source. `R8` is
`docs/lab/results/20261223-nfs7-r8`, which passed W0 to W9.

| Placeholder | Who | How | Read there on 2026-12-23, not set |
|---|---|---|---|
| `R8_RUN` | operator | the run name in `R8/README.md` | `nfs7-20261223-r8` |
| `R8_W9` | operator | `W9.outcome` in `R8/state.json` | `passed` |
| `KERNEL` | operator | first line of `R8/W9-final/rocky.txt`; `check` compares it with the running kernel. If Rocky has another one by then, the window's facts do not cover it: stop | `5.14.0-741.35.1.el9_9.x86_64` |
| `PROFILE` | operator | all sub-steps of `R8/W8/p2` passed (`R8/README.md`); only `p2` is allowed | `p2` |
| `HOMELABFS_COMMIT` | reviewer | `git rev-parse` of the commit of main in the preconditions, all 40 digits | not yet: 2c5 and tb5 are not in main |
| `HOMELABFS_SHA256` | reviewer | builds `homelabfs` in a clean checkout of that commit with the command below, then `sha256sum`. The operator builds it again with the same go version (`go version -m FILE`) and must get the same hash | not yet |
| `MSYNC_LIMIT_MS` | operator | 3 x the largest `msync_ms` in the `RESULT` line of `R8/W8/p2/b/mmap.out` | 3 x 274.0 = 822 |
| `OP_SLOWEST_MS` | operator | the largest last field of a `PROGRESS` line in `R8/W8/p2/a/put.out` and `R8/W8/p2/e/rename.out` | 16.8 (`rename-over-existing`) |
| `G7_IMAGE` | operator, on Rocky | as root `podman images --no-trunc`; the ID without `sha256:`. The image needs `sh`, `cat`, `date`, `dd`, `mv`, `sleep` and `tr`; the reviewer checks how that was seen. Nothing is pulled: if no image has them, the gate waits for a decision | not yet: no evidence names an image |

`python3 tools/lab/guestgate_eval.py placeholders docs/lab/guest-gate-placeholders.json`
names what is missing or outside its rule, and exits 0 only if all are set.

## Which binary

The gate judges a binary of main **after** 2c5 is merged; vb5 and 1c5 are in. The window's
binary has none of the three, and G2 fails with it for a known reason (1c5). So the rule
is not "the binary of the window" but "a clean build of the commit that was reviewed":

- `HOMELABFS_COMMIT` is that commit. go writes it into a binary; `plan` and every run
  refuse one with another commit, with changed files (`vcs.modified=true`), or
  without this information (`-buildvcs=false`).
- `HOMELABFS_SHA256` is the hash of the build that the reviewer made with the command
  below. `-trimpath` and the same go version make it reproducible.
- G1 is the smoke case. A run refuses every other gate until G1 has passed in it, and
  `--gate all` ends after a G1 that did not pass.

Why this is enough: the window shows what does not depend on the binary (NIC,
switch, filter, jail, `nfs-utils`, the way back). What depends on it, every gate measures
itself with this binary, and no result of the window is taken over. `MSYNC_LIMIT_MS` and
`OP_SLOWEST_MS` come from the window, but only as limits: a slower binary fails or is
inconclusive and cannot pass because of them. G1 shows with the least at stake that the
new binary starts in the jail, that Rocky mounts it, reads its data back and unmounts.

## Steps and times

The times are estimates from the caps and the window's call times, not measurements.
Build in a clean checkout of `HOMELABFS_COMMIT`, with the output outside of it:

```
CGO_ENABLED=0 GOOS=freebsd GOARCH=amd64 go build -trimpath -o /var/tmp/homelabfs-gate ./cmd/homelabfs
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o /var/tmp/guestgate-mount ./tools/lab/guestgate-mount
RUN=nfs7-YYYYMMDD-rN          # a new name; the tools of the window accept only this form
tools/lab/guestgate.sh plan    --run $RUN --bin /var/tmp/homelabfs-gate --mount-bin /var/tmp/guestgate-mount
```

The review looks at `plan.json` and its hash. `plan.sha256` is in the same directory as the
plan, so the report of b55 quotes the hash that the review saw. Then:

| Step | Command (`tools/lab/guestgate.sh ... --run $RUN`) | Time | Changes |
|---|---|---|---|
| 1 | `check` | 1 min | nothing |
| 2 | `prepare`, then `prepare --apply` | 5 min | jail `hfsnfs7` and staged files on f3; connection, nftables table, namespace holder and staged files on Rocky |
| 3 | `run --gate G1 --apply`, the smoke case | 5 min | volumes `g1-*` |
| 4 | `run --gate all --apply` | about 2 h, of that G8 1 h | volumes `g2-*` to `g10-*`; passed ones are removed at once |
| 5 | `status` | 1 min | nothing |
| 6 | `cleanup`, then `cleanup --apply` | 5 min | undoes step 2 |
| 7 | `python3 tools/lab/guestgate_eval.py evaluate EVIDENCE` | seconds | nothing; can run at any time. The evaluator has its own exit status: 0 PASS, 1 FAIL, 3 INCONCLUSIVE |

- `run --gate Gn` goes on where the evidence ends: passed attempts are not repeated,
  a failed gate is not tried again. `stop` ends the run after the running attempt.
- A failed gate does not stop the others. Each attempt starts with a new admission.
- Longest single waits: one remote call 150 s, a watchdog call 40 s, a workload its cap
  plus the watchdog's limit and 2 min (Guest-gate, Limits).
- The evidence is in `docs/lab/results/YYYYMMDD-guest-gate-rN/`, with `guestgate.log`,
  `journal` and `watchdog.log`. The binaries (`*.bin`) are not committed.

## Undo of every step

`cleanup --apply` is the undo of everything and can run again and from every state.
It first asks Rocky's own mount tables whether a mount from the server is left. If yes, or
if one cannot be read, it changes nothing. The pin marker on f3 does not decide: once
nothing is mounted, `cleanup` removes this run's marker and goes on. The marker of another
run stays, and then nothing is stopped (`RESULT STOP cleanup`, exit 1).

At the end it looks: is a jail `hfsnfs7` on f3, a connection `hfsnfs`, a table `hfsnfs7` or
this run's holder on Rocky?

| Last line | Meaning | Exit |
|---|---|---|
| `RESULT PASS cleanup` | the steps worked, and none of them was seen | 0 |
| `RESULT NOTHING TO UNDO cleanup` | the journal in this evidence directory has no step, and none of them was seen | 0 |
| `RESULT STOP cleanup: still there: ...` | it names what is left. If the journal has nothing to undo, this is the wrong evidence directory: use the one of the `prepare` | 1 |
| `RESULT STOP cleanup: ... not read` | nobody knows; run it again | 1 |

It removes the pods `hfs-gate-a` and `hfs-gate-b` if their label `hfs-gate` names this run,
never with force; a pod that still runs is reported and stays. No other pod is touched. The
pods are made without a pause container, so no pause image is needed or left.

| After | What is there | Undone by |
|---|---|---|
| `plan`, `check` | files in the evidence directory | nothing to undo |
| `prepare`, also half done | jail, epair and run directory on f3; connection, table, holder on Rocky | `cleanup`: each part that the journal says was begun, by the window's own rollback |
| an attempt that ended | no mount and no daemon; its volume only if it did not pass | failed volumes are kept for inspection; `cleanup` leaves them |
| an attempt that was cut off | maybe a mount, a daemon, a workload | see the next table, then `cleanup` |
| `cleanup` | Rocky and f3 as after the window; `/var/tmp/hfs-nfs7-RUN` with logs and failed volumes | removed by hand after the report |

## After a fault

In every row Rocky runs. "Pinned" means that a hard mount is left: Rocky must
not be stopped or rebooted, the server or refuse-all must stay, and the holder's
inhibitor blocks a clean shutdown.

| Fault | State afterwards | Who tells the operator | Next |
|---|---|---|---|
| A workload does not progress | the watchdog ends the volume (SIGUSR1) after 120 s (G9 300 s); I/O gets EIO; unmounted | `WATCHDOG` line and `VERDICT ... FAIL` | goes on by itself |
| It hangs even then | SIGQUIT and refuse-all after 10 s; if it still hangs, pinned | `RESULT PINNED`, exit 3, `PINNED.md` | find the process that holds the mount, unmount by hand (below); then `cleanup`. A pinned run has ended: go on with a new run name |
| A umount fails | second try; then pinned | the same | the same |
| The daemon dies by itself | refuse-all at the next poll; FAIL | `WATCHDOG ... no daemon` | goes on by itself |
| `kill -9` was done, the answer to the start is lost | the watchdog finds no daemon and starts refuse-all, or the new daemon serves | `VERDICT ... INCONCLUSIVE` (`lost`) | goes on, repeats are counted |
| `kill -9` was done, the start reports a failure | FAIL; refuse-all by the watchdog or, 120 s after the last heartbeat, by the dead-man on f3 | log line of the attempt | goes on, or pinned |
| One read fails | tried three times; then the attempt does not start or is INCONCLUSIVE | log, exit 4 | run again |
| One changing call fails or gets no answer | not repeated; the attempt is INCONCLUSIVE; the real state is read and everything is unmounted | `VERDICT ... INCONCLUSIVE` | goes on, repeats are counted |
| ssh hangs or the network to f3 or Rocky is lost | the call ends after 40 or 150 s, a dead connection after 30 s; f3's dead-man fails the volume after 120 s | log; `run` ends with exit 3 or 4 | `status`, then `run` or `cleanup` |
| Ctrl-C, closed terminal, broken pipe | only the view ends; the run goes on | the last line of the view names PID and log | `tail -f guestgate.log`, or `stop` |
| SIGTERM to the driver | as `stop`: ends after the running attempt | `RESULT STOPPED`, exit 4 | `run` |
| The driver is killed, or the workstation crashes | the workload ends or is failed by f3's dead-man after 120 s; the mount stays until it is unmounted; nothing starts again by itself | nobody. A new `run` refuses ("a mount is left"), `status` shows it | wait 2 min for the dead-man, unmount by hand (below), then `run` or `cleanup`. The next `run` stops the daemon of the cut attempt and, in G8, has nodemount close its record. The cut attempt stays INCONCLUSIVE |
| A second start | refused at once by the gate's own lock (exit 2); the first is not disturbed | the refusal names PID and run | wait, or `stop` |
| An NFS7 window, a fence or a power cut run of this user runs (vc5) | with `--apply` the gate also takes `fence-owed.sh`'s lock (`~/.hfs-fence.lock`) after its own: `prepare`, `run` and `cleanup` are refused at once (`cleanup` goes on when the file cannot be written); they are refused while a gate runs | `another driver holds ~/.hfs-fence.lock: <its line>` | follow its log to its `RESULT` line, then start again |
| A second start on another machine | the lock is per machine. `prepare` refuses because the jail has another owner | the refusal | use one workstation |
| f3 reboots | Rocky goes with it, as for every other reason | f3 is gone | f3's own recovery; then `cleanup` |
| Rocky reboots or panics | mounts are gone; the attempt is INCONCLUSIVE (another boot) | facts of the attempt | `check`, `cleanup`, new run name |

## Unmount by hand

After a killed driver, or when pinned. In bash, in the repository on the workstation, with
this run's name; `f3` must still answer (daemon or refuse-all), or a umount waits.

```
RUN=nfs7-YYYYMMDD-rN
R="ssh -o BatchMode=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile=docs/lab/rocky-known_hosts -o HostKeyAlias=rocky root@rocky.lan"
$R "bash -s -- pin-check --run $RUN" < tools/lab/nfs7-rocky.sh     # what is mounted, and in which process
```

Each `PIN` line names a mount point. Which command it needs depends on that:

| Mount point below `/var/tmp/hfs-nfs7-RUN` | Command |
|---|---|
| `mnt-a`, `mnt-b` (the run's own namespace; every gate) | `$R "bash -s -- umount --run $RUN --mnt a --apply" < tools/lab/nfs7-client.sh`, the same with `--mnt b` |
| `nm/g8-clean/mnt` (Rocky's root namespace; G8 clean) | `$R "timeout 60 umount /var/tmp/hfs-nfs7-$RUN/nm/g8-clean/mnt"` |
| `nm/g8-killed/mnt` (Rocky's root namespace; G8 killed) | `$R "timeout 60 umount /var/tmp/hfs-nfs7-$RUN/nm/g8-killed/mnt"` |

Never `-f`, never `-l`. "target is busy": a process still uses it. Look for it with
`$R "timeout 20 fuser -vm MOUNTPOINT"` (package `psmisc`), wait for it to end, and try again. Then `pin-check` again: it
must say `RESULT NOT PINNED`. Then `guestgate.sh status`, and `run` or `cleanup --apply`.

## The five faults of review 7b5

| Fault | Why it cannot happen here | Test in `test_guestgate_runner.py` |
|---|---|---|
| Two drivers at once | one `flock` for every changing action of every run, cleanup included, on a fixed path; also held by an orphaned remote call | `test_1_two_drivers_at_once` |
| Rocky is stopped although its restart is already refused | Rocky is never stopped. The admission that a start would need is still read again directly before each attempt | `test_nothing_can_stop_or_start_rocky`, `test_read_again_before_every_attempt` |
| ssh hangs | `timeout` with SIGKILL after 5 s around every call, `ServerAliveInterval` 10 s x 3 | `test_3_a_hung_ssh_ends`, `test_3_a_workload_whose_ssh_hangs` |
| One failed call decides | reads: three tries. Changing calls: never repeated blindly; the state is read afterwards | `test_4_*` |
| Ctrl-C with `tee` | the driver has its own session and writes its own log; the terminal only runs a `tail` of it | `test_5_*` |

## Rehearsal

`sudo tools/lab/guestgate-rehearse.sh` on a Linux machine with root, an NFS client,
`nft` and `ip`. It needs about 30 min. It uses soft mounts only, inside
`nfs-guard.sh`'s rules, and runs one attempt of every case with `guestgate.sh`'s own
functions, the real daemon, workloads and evaluator.

What this machine cannot do is a step with the result `SKIP` in `steps.tsv` and
`summary.json`. The end is one of:

| Last RESULT line | Exit |
|---|---|
| `RESULT ALL STEPS PASS`: nothing was skipped (not possible today) | 0 |
| `RESULT PASS WITH SKIPS: NAMES`: all others passed | 4 |
| `RESULT FAIL` or `RESULT INCOMPLETE` | 1 |
| `RESULT DRY-RUN (...)`: `--dry-run`, nothing was started | 3 |

Two steps are no gate case:

- `cleanup-pinned`: a mount is left and the marker is set by the real `nfs7-serve.sh pin`.
  `cleanup` must refuse and leave server and mount alone; after a normal umount it must do
  its work, although the marker is still there.
- `audit-control`: the two records of G7 are written and found. SKIP, with the reason,
  where `ausearch` or `auditctl` is missing or auditd does not run.

The orchestrator runs it on a Linux client (7.3, soft mounts). The last run, on 2026-12-23
with tools and daemon of `4ae17540` (tb5, bc5 and pc5 merged): 22 steps PASS, no FAIL, SKIP
`G7-podman-selinux`, `G8-clean` and `G8-killed`. G4 ended after 2,867 files, 64 files and 52
rounds, as computed (Guest-gate, "where a full volume stops"). `TestRealNFSMount`, which
stands in for the two G8 cases, passed on the same commit. The run before it, with the
daemon of `1ec3769c`, had two FAIL, both of the tools: `cleanup-pinned` (zombie processes,
pc5) and `G4-objects` (the evaluator's old minimum, tb5).

A change of the daemon or of these tools after `4ae17540` needs a new rehearsal before the
window. The rehearsal does not cover:

- G8 `clean` and `killed`: `internal/nodemount` mounts hard. Run its own test instead:
  `sudo HFS_NODEMOUNT_NFS=1 go test -run '^TestRealNFSMount$' -v ./internal/nodemount`.
- G7: podman, SELinux and denials in the audit log. Only the exchange between the two shells
  and the audit log's positive control run.
- `guestgate-f3.sh` on FreeBSD. It is tested with a real process and fake FreeBSD
  commands. Its first real `kill -9` is in G3.

## Assumptions to check in the review

- After W9 the private NIC is up to `prep-net`'s expectation and the switch
  `vm-hfsnfs` exists. `check` reads only the switch.
- `ausearch` and `auditctl` exist on Rocky and auditd runs. If not, G7 is INCONCLUSIVE.
- podman works inside the run's private mount namespace.
- `modinfo` finds the file of every loaded module on Rocky. If not, G1 is INCONCLUSIVE.

## For after the window: changes to `nfs7-*` and `vms.sh`

This task changes none of them. This gate works around each point; a later window should
get them in the tools:

1. `nfs7-window.sh`: a time limit and `ServerAliveInterval` for `F3`, `ROCKY`, `F2`; the
   same in `vms.sh`.
2. `nfs7-window.sh`: one lock for all changing actions. Done in vc5: `fence-owed.sh`'s lock, which the gate takes too.
3. `nfs7-window.sh`: repeat the start admission directly before `stop-rocky`.
4. `nfs7-window.sh`: own session and log in place of `tee`; ignore SIGPIPE.
5. `nfs7-window.sh`: retry reads (`f3_snapshot`, pin-check), never changing calls.
6. `nfs7-serve.sh`: `kill9` with removal of the dead daemon's admin socket, and
   `READY_S` as an argument.
7. Done on main (task 4b5): W7 reads back with `--direct` and wants reads at the server.
8. `nfs7-window.sh`: a dry run of `workload` makes the step's evidence directory.
