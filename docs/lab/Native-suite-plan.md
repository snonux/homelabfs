# Native suite on three guests: plan (task 205)

What: which part of F01, F02, F04, R01-R10, D04 and D05
([matrix](../Integration-tests.md)) can run on `hfs-test0` to `hfs-test2`, how,
and what each part waits for. When: before building or running the suite.
Status: plan of 2026-12-23 against main `8203bd29`. No tool built, nothing run.

## 1. The answer first

**No row can PASS with what is on main.** The daemon that has the distributed core,
`homelabfs replication-serve`, "mounts nothing and publishes nothing":

- **No client.** No FUSE mount beside the core (`mount`, `serve` refuse
  `all_origin`), no write, no read: its trust delegate refuses all but the empty
  baseline. So "acknowledged write" and "stale read" cannot be observed.
- **No takeover.** Nothing in the daemon selects a successor, promotes, or asks for
  a fence. The parts are libraries with simulations. `hfs-fence` is a separate
  operator tool, not yet run on the lab, and says `fence_proof: false`.
- **etcd is read once**, at an install, for the promise floor. A running daemon does
  not notice when etcd goes away.
- **A restart of any node needs a new authority on all.** Nothing is ever trimmed.

What does run in the daemon: sessions and READY over TCP, the promise floor on etcd,
delivery of streams to all nodes, catch-up, LOST copies, the restart waits. This has
never run on the lab. The suite tests it **as named parts**. Each report has two lines
per row: the verdict of the part, and `ROW NOT SHOWN: reason`.

The streams need frames. `seed` writes synthetic ones as an earlier journal while the
daemon is stopped, as the loopback tests do. They are valid frames, **not client
writes**; no part may call them acknowledged data.

## 2. A hard node loss, and what replaces it

A hard stop needs a line in AGENTS.md or Lab-operations.md that allows it. **Neither
has one.** AGENTS.md names only Rocky: "never force-kill Rocky;". Lab-operations.md: "The
lifecycle script waits for clean ACPI stops and never force-kills."
[Native-fault-runner](../Native-fault-runner.md) describes an abrupt `vm poweroff`
and calls it "separately approved"; [Power-cut](Power-cut.md) has its own rule for
`hfs-test0` alone. So **205 stops no guest hard.** Instead:

| Fault | How | What it does not show |
|---|---|---|
| process loss | SIGKILL to our own daemon, by the supervisor that started it | the guest's page cache survives: nothing about unsynced data |
| pause | SIGSTOP and SIGCONT, same supervisor | a paused guest |
| node away | clean ACPI stop, at most 120 s; a timeout is a STOP, never force | a sudden loss |
| partition | `route add -host PEER -blackhole` in the guests, both ways | loss of single packets, delay |

**Partition without PF.** Each guest gets a second address for replication, etcd keeps
the first, so each can be cut alone; SSH comes from the host and stays. No PF and no
module is loaded. That FreeBSD 15.1 also drops open connections this way is an
**assumption**: window 1 tests it first on a plain TCP connection, and if it does not
hold, F01, R05 and D04 are refused, not run. Undo: `route delete`; a reboot does it too.

## 3. The rows

"Today": the part that can run on main. Keys: **B** = `all_origin`, `_authority`,
`_cluster`, `_port`; **P** = `_promises`, `_promise_generation`, `_etcd_*`;
**R** = `_admin`, `_retention`; **G** = `_readiness`. Every part uses B, P and R. G only
where `--restart` needs it: with G no daemon ever gets READY today, which would hide faults.
C = client I/O through the core; T = takeover in the daemon; both are section 4.

| Row | It has to prove | Part today, and its fault | Extra | Min | Row waits for |
|---|---|---|---|---|---|
| F01 | a cut-off old A serves nothing after a transfer | cut A, alive, for 5 min: no other node takes its place, no authority changes; heal: sessions return, streams converge | - | 8 | C, T, fence; 1d5 for origins that go on after the heal |
| F02 | old messages and descriptors revive nothing | pause A's daemon for 3 transport timeouts: sessions end; resume: a **new** session, no authority from elapsed time | - | 6 | C, T, fence, 1d5 |
| F04 | leader loss heals; quorum loss gates and asks for the fence | stop etcd's leader: a pending install still completes. Stop two of three: the install is refused; after the return it completes by itself | - | 10 | T: a running daemon that watches etcd |
| R01 | A dies after B's RAM acceptance: nothing acknowledged is lost | **none**: no acceptance exists without a write | | | C, T |
| R02 | no early success, no double effect | **none**, same reason | | | C, T |
| R03 | B returns empty, is filled, only then counts | kill B's daemon, start with `--restart`: `WAITING(partner-transition)`, not READY; A stays up. Then all stop, new authority: B gets every frame | G | 8 | C, T |
| R04 | a lagging C as A' blocks I/O until it has all | **none**: nobody selects an A' | | | C, T |
| R05 | an async replica gets everything after an owner change | cut C, A and B exchange two seeded streams, heal: C has each frame. Then all stop, and a new authority names B as A: again | - | 14 | C, T for a real change |
| R06 | one guest away, three closures: no stall elsewhere | three daemon sets, each guest A of one; clean stop of one guest: the other pair in each set still delivers | - | 15 | C, T |
| R07 | the old A returns with a divergent suffix | **none**: no daemon classifies it | | | C, T |
| R08 | history lost on A and B: block, never guess | the copy at C is renamed away: LOST in the log, sent again in full; `accept-loss` is refused. **Loss at A itself is not noticed today** | `_accept_loss` | 7 | C, T, and a loss report |
| R09 | all nodes reboot, any order | kill all daemons, then a clean stop of all guests; start in 3 orders, A last once: nobody goes READY under the old authority; with a new one all frames are there | - | 16 | C, T; hc5 for more than 64 restarts |
| R10 | a crash at each takeover step | **none**: there are no steps in the daemon | | | T |
| D04 | a receiver behind the retention catches up by a snapshot | cut C 8 times during a delivery: after each heal it goes on, no half frame counts, at the end all is there | - | 12 | hb5 (first real trim), and a resync, which hb5 leaves out |
| D05 | slow disk, full queue, full reserve: back-pressure, no loss | C's journal on a run-owned dataset with a small quota runs full: its copy stops, the frames stay owed, others go on, memory stays bounded; more quota: it goes on (or after a restart, as documented) | - | 10 | hb5 for the reserve; C for the queue |

**What the five tasks change.** hb5 brings trims: the reserve in D05 and a receiver that
is really behind in D04, not its resync. qb5 and hc5 come before hb5's first trim. 9b5
adds snapshot sets to the streams. 1d5 completes the heal in F01 and F02. **None brings C
or T**, so after all five R01, R02, R04, R07 and R10 still have no part.

## 4. What is missing beyond the five tasks

- **C:** a trust delegate for normal phases, the mapping from a request to its plan
  (G-09), a committed store in place of the empty baseline, a mounted frontend.
- **T:** a transition controller with all participants in the daemon, the watch of
  etcd, the fence broker behind it, and a driver for a restarted C.
- No branch for C or T was found. A test node linked from the packages, with a delegate that accepts everything, could
  write and read across the guests. **Not planned:** it would test our glue, and
  [Direction](../Direction.md) counts what the daemon does.

## 5. Evidence and verdicts

Per node and part: exit code and log of each daemon (READY is there), `replication-lag`,
with G also `readiness`, from the admin socket once a second, resident memory, authority hash and launches,
each fault with its time and proof (process gone, probe refused), and at the end a
list of every stream's frames with their SHA-256, read from the closed journals.

- **PASS:** the fault is proven, the expected state was seen in its time limit, and
  at the end every seeded frame is byte-equal on all three nodes.
- **FAIL:** a frame is missing or differs; a state that must not occur (READY without
  an authority, a second A); **or the daemon dies, refuses its start or stops
  delivering where the part does not expect it**; or it answers, but not in time.
- **INCONCLUSIVE:** only if nobody got an answer: the fault cannot be proven, the guest or
  SSH was gone. Never for a silent daemon. The suite is `PARTS PASS` at best.

## 6. Tools (step 2)

- `cmd/hfs-native`, one static binary for the guests: `seed`, `supervise`, `observe`,
  `inspect`, `judge`, and `etcd`. **No etcd package for FreeBSD exists in the lab
  bundle.** `embed` of etcd 3.6.16 is in `go.mod` and compiles for FreeBSD (checked;
  not run there), so no package is installed.
- Certificates: made for the run in its private folder, never in the evidence.
- `tools/lab/native-suite-window.sh` with `plan`, `facts`, `window`, `finish`, `judge`,
  `owed`. Copies with hashes at `plan`; each step is a dry run without `--apply` and
  names its last line. Ports are above 1024.
- **Lock and `owed`:** `origin/vc5-window-lock` is not on the remote today. I build on
  `tools/lab/fence-owed.sh` of main and move to vc5 when it is there; the run kind is
  `native-suite`.
- Rehearsal: three real daemons and three etcd members on loopback, the partition by a
  relay, fake `vm`, `route` and `zfs`. It cannot show FreeBSD's routes, ZFS or ACPI.
  It also decides which "today" cells hold: they come from reading code and tests.

## 7. Windows, time, disk

| Window | Content | Rocky down, estimate |
|---|---|---|
| 0 | `facts`, read-only, guests down, Rocky up | none |
| 1 | network and etcd probe, base (three nodes READY, converged), F04, R05, R03 | 65 min |
| 2 | F01, F02, D04, D05, R08, R09 | 90 min |
| 3 | R06, then F01, R03 and R05 with the roles rotated twice | 115 min |
| later | D04 and D05 again after hb5; the rows with C and T when those exist | open |

Each has about 25 min for Rocky, boot, copy and undo. All times are guesses from the
timeouts; window 1 measures them. A FAIL in base ends the window. No window needs one of
the five tasks, but [Direction](../Direction.md) puts hb5 and the fence run before 205.
**Default: build now, window 1 after the fence window, 2 and 3 after 1d5 and 9b5.**

**Sheet:** it reads the state of all VMs and refuses if a guest and Rocky run together;
clean stop of Rocky, `start-lab`, parts, `stop-lab`, clean start of Rocky. A VM that
does not stop is a STOP with everything left as it is.

**Disk (estimates):** one dataset `hfsdataN/ns-RUN` per guest, quota 2 GiB, about 200 MiB
used; etcd below `/var/tmp/hfs-run-RUN`, 64 MiB; f3, and by zrepl f2, at most 2 GiB per
window. The received sink is not touched. All of it stays for the review. **Undo:** routes
and second addresses go, our daemons end by their supervisor; f3's settings stay as they are.
