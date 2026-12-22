# NFS guest gate: run sheet

> **What:** how the guest gate G1-G10 (task b55, prepared by tb5) is run on f3 and
> Rocky with `tools/lab/guestgate.sh`. Nothing was run yet. **When:** after the r8
> window ended with W9 passed, by the person or agent that runs the gate; the rules
> of the verdicts are in [Guest-gate](Guest-gate.md). **Sections:** in short,
> preconditions, steps and times, undo of every step, after a fault, the five
> faults of review 7b5, rehearsal, assumptions, changes for after the window.

## In short

- **Rocky is stopped 0 times and is down 0 s.** The gate needs no VM action. Its
  driver has no step for one, and the window's functions for it are replaced by a refusal.
- Only disposable volumes, on f3 under `/var/tmp/hfs-nfs7-RUN`. No production volume,
  consumer or NFS; pf and f3's configuration are not touched.
- Hard mounts exist only while a watched workload or the driver's own bounded
  step uses them.
- One command per step. Without `--apply` every step only prints what it would do.

## Preconditions

`guestgate.sh check` reads those marked C, and a run refuses without those marked R.

| | Precondition |
|---|---|
| R | The r8 window's W6, W7 and W8 passed and W9 passed: Rocky's private NIC, the switch `hfsnfs`, `nfs-utils`, the LAN pin and the NetworkManager drop-in stay; jail, connection and nftables table are gone |
| R | Every placeholder in [guest-gate-placeholders.json](guest-gate-placeholders.json) is set from that window's evidence, and the change was reviewed |
| R | `homelabfs` is the binary of the window (`HOMELABFS_SHA256`); all tools have the hash in the reviewed plan |
| C | Rocky runs, on kernel `KERNEL`, SELinux enforcing; the three guests, `freebsd` and every foreign VM are stopped; only Rocky has a vmm context |
| C | f3: swap 0, 1 GiB available with Rocky running, 8 GiB free in `/var/tmp`, no `nfs-serve` or zq3 process |
| C | No NFS mount from 172.31.254.1 in any namespace of Rocky; no pin marker on f3 |
| | An image with the tools that the list names is in Rocky's podman store. Nothing is pulled |
| | The rehearsal below passed for this commit |
| | Nobody plans to reboot Rocky or f3 during the run |

## Steps and times

The times are estimates from the caps and the window's call times, not measurements.

```
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o /var/tmp/guestgate-mount ./tools/lab/guestgate-mount
RUN=nfs7-YYYYMMDD-rN          # a new name; the tools of the window accept only this form
tools/lab/guestgate.sh plan    --run $RUN --bin HOMELABFS_FROM_THE_WINDOW --mount-bin /var/tmp/guestgate-mount
```

The review looks at `plan.json` and its hash. Then:

| Step | Command (`tools/lab/guestgate.sh ... --run $RUN`) | Time | Changes |
|---|---|---|---|
| 1 | `check` | 1 min | nothing |
| 2 | `prepare`, then `prepare --apply` | 5 min | jail `hfsnfs7` and staged files on f3; connection, nftables table, namespace holder and staged files on Rocky |
| 3 | `run --gate G1 --apply` | 5 min | volumes `g1-*` |
| 4 | `run --gate all --apply` | about 2 h, of that G8 1 h | volumes `g2-*` to `g10-*`; passed ones are removed at once |
| 5 | `status` | 1 min | nothing |
| 6 | `cleanup`, then `cleanup --apply` | 5 min | undoes step 2 |
| 7 | `python3 tools/lab/guestgate_eval.py evaluate EVIDENCE` | seconds | nothing; can run at any time |

- `run --gate Gn` goes on where the evidence ends: passed attempts are not repeated,
  a failed gate is not tried again. `stop` ends the run after the running attempt.
- A failed gate does not stop the others. Each attempt starts with a new admission.
- Longest single waits: one remote call 150 s, a watchdog call 40 s, a workload its cap
  plus the watchdog's limit and 2 min (Guest-gate, Limits).
- The evidence is in `docs/lab/results/YYYYMMDD-guest-gate-rN/`, with `guestgate.log`,
  `journal` and `watchdog.log`. The binaries (`*.bin`) are not committed.

## Undo of every step

`cleanup --apply` is the undo of everything and can run again and from every state.
It first asks whether a mount from the server is left. If yes, or if that cannot be read,
it changes nothing.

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
| It hangs even then | SIGQUIT and refuse-all after 10 s; if it still hangs, pinned | `RESULT PINNED`, exit 3, `PINNED.md` | find the process that holds the mount; then `cleanup` |
| A umount fails | second try; then pinned | the same | the same |
| The daemon dies by itself | refuse-all at the next poll; FAIL | `WATCHDOG ... no daemon` | goes on by itself |
| `kill -9` was done, the restart fails | refuse-all by the watchdog or, 120 s after the last heartbeat, by the dead-man on f3 | log line of the attempt | goes on, or pinned |
| One read fails | tried three times; then the attempt does not start or is INCONCLUSIVE | log, exit 4 | run again |
| One changing call fails or gets no answer | not repeated; the attempt is INCONCLUSIVE; the real state is read and everything is unmounted | `VERDICT ... INCONCLUSIVE` | goes on, repeats are counted |
| ssh hangs or the network to f3 or Rocky is lost | the call ends after 40 or 150 s, a dead connection after 30 s; f3's dead-man fails the volume after 120 s | log; `run` ends with exit 3 or 4 | `status`, then `run` or `cleanup` |
| Ctrl-C, closed terminal, broken pipe | only the view ends; the run goes on | the last line of the view names PID and log | `tail -f guestgate.log`, or `stop` |
| SIGTERM to the driver | as `stop`: ends after the running attempt | `RESULT STOPPED`, exit 4 | `run` |
| The driver is killed, or the workstation crashes | the workload ends or is failed by f3's dead-man after 120 s; the mount stays until it is unmounted; nothing starts again by itself | nobody. A new `run` refuses ("a mount is left"), `status` shows it | wait for the dead-man, unmount normally in the namespace, then `run` or `cleanup`. The cut attempt stays INCONCLUSIVE |
| A second start | refused at once by the lock (exit 2); the first is not disturbed | the refusal names PID and run | wait, or `stop` |
| A second start on another machine | the lock is per machine. `prepare` refuses because the jail has another owner | the refusal | use one workstation |
| f3 reboots | Rocky goes with it, as for every other reason | f3 is gone | f3's own recovery; then `cleanup` |
| Rocky reboots or panics | mounts are gone; the attempt is INCONCLUSIVE (another boot) | facts of the attempt | `check`, `cleanup`, new run name |

To unmount after a killed driver: `nfs7-client.sh umount --mnt a` as in
`guestgate.sh`'s `umnt` (never forced, never lazy).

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

**It was not run.** The container in which this was written has no NFS client. The
orchestrator must run it before the review. It does not cover:

- G8 `clean` and `killed`: `internal/nodemount` mounts hard. Run its own test instead:
  `sudo HFS_NODEMOUNT_NFS=1 go test -run '^TestRealNFSMount$' -v ./internal/nodemount`.
- G7: podman, SELinux and the audit log. Only the exchange between the two shells runs.
- `guestgate-f3.sh` on FreeBSD. It is tested with a real process and fake FreeBSD
  commands. Its first real `kill -9` is in G3.

## Assumptions to check in the review

- After W9 the private NIC is up to `prep-net`'s expectation and the switch
  `vm-hfsnfs` exists. `check` reads only the switch.
- `ausearch` exists on Rocky and auditd runs. If not, G7 is INCONCLUSIVE.
- podman works inside the run's private mount namespace.
- `modinfo` finds the file of every loaded module on Rocky. If not, G1 is INCONCLUSIVE.

## For after the window: changes to `nfs7-*` and `vms.sh`

Their bytes are pinned by fill r8, so nothing was changed. This gate works around
each point; a later window should get them in the tools:

1. `nfs7-window.sh`: a time limit and `ServerAliveInterval` for `F3`, `ROCKY`, `F2`; the
   same in `vms.sh`.
2. `nfs7-window.sh`: one lock for all changing actions.
3. `nfs7-window.sh`: repeat the start admission directly before `stop-rocky`.
4. `nfs7-window.sh`: own session and log in place of `tee`; ignore SIGPIPE.
5. `nfs7-window.sh`: retry reads (`f3_snapshot`, pin-check), never changing calls.
6. `nfs7-serve.sh`: `kill9` with removal of the dead daemon's admin socket, and
   `READY_S` as an argument.
7. `nfs7-window.sh`, W7: read back with `verify --direct` and require READ above 0. The
   read after the restart came from the page cache.
8. `nfs7-window.sh`: a dry run of `workload` makes the step's evidence directory.
