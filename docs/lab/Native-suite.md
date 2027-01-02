# Native suite on three nodes (task 205)

> **Summary (not normative; the text below decides).** What: which part of F01-F04,
> R01-R10, D04 and D05 ([matrix](../Integration-tests.md)) runs on three storage
> nodes, how, and what each row waits for. When: before running or changing the suite, or
> the rows in VMs. Sections: the answer first, a hard node loss, the rows, how a row gets
> shown later, evidence and verdicts, how to run it, windows, rows in VMs (since 2026-12-30:
> clients that write while a node, its links or etcd fail), five of those rows in a window (since 2027-01-01).

Status, 2026-12-31: window 1 is built and rehearsed with real daemons, on one Linux
machine and on three FreeBSD VMs (section 6). Since then seventeen rows have tests with writing
clients, on three FreeBSD VMs only ([section 8](#8-rows-in-vms)). **Nothing has run on the lab**, and f3
carries production, so no window opens there until Paul decides how lab work goes on. For whoever runs it on the lab then: [runbook 02](Runbooks/02-three-nodes.md).

## 1. The answer first

**No row can PASS yet: a row passes on the lab alone.** There are two sets of tests:

- **The suite of window 1** (sections 3 to 7) tests named parts of the rows with `cmd/hfs-native`, without
  a client and without a takeover. Its report gives each part one of `HELD`, `FAILED`, `INCONCLUSIVE` and `NOT RUN`,
  and each row `ROW NOT SHOWN: reason`. That stays so, also with the five rows that a window can run since 2027-01-01 ([section 9](#9-rows-in-a-window)).
- **The rows in VMs** ([section 8](#8-rows-in-vms)) have clients that write while the fault happens, with the keys for takeover, catch-up
  and the lab's NFS mount, which are all off by default. A client calls the daemon there or writes through NFS; nothing is a production workload.

A fourth node beside a living owner (the rest of F05) has a test since 2027-01-02 (`FourthNode`, section 8), and a new
partner beside one since 2026-12-31 (`NewPartner`).

In window 1 the streams need frames. `seed` writes synthetic ones as an earlier journal while the
daemon is stopped, as the loopback tests do. They are valid frames, **not client
writes**; no part may call them acknowledged data.

## 2. A hard node loss, and what replaces it

Nothing in AGENTS.md or [Lab operations](../Lab-operations.md) allows a hard stop of a guest here;
[Power-cut](Power-cut.md) has its own rule for `hfs-test0` alone. So **205 stops no guest hard**:

| Fault | How | What it does not show |
|---|---|---|
| process loss | SIGKILL to our own daemon, by the supervisor that started it | the guest's page cache survives: nothing about unsynced data |
| pause | SIGSTOP and SIGCONT, same supervisor | a paused guest |
| node away | clean ACPI stop, at most 120 s; a timeout is a STOP, never force | a sudden loss |
| partition | `route add -host PEER -blackhole` in the guests, both ways | loss of single packets, delay |

**Partition without PF.** Each guest gets a second address for replication, etcd keeps
the first, so each can be cut alone; SSH comes from the host and stays. No PF and no
module is loaded. FreeBSD 15.1 drops open connections this way too: seen in the VMs on
2026-12-27. Part `routes` shows it again first in each window, on a plain TCP connection;
if it does not hold there, `partition` is not run. Undo: `route delete`; a reboot does it too.

## 3. The rows

"Today": the part that window 1 has. What runs with clients in VMs is in [section 8](#8-rows-in-vms). Keys: **B** = `all_origin`, `_authority`,
`_cluster`, `_port`; **P** = `_promises`, `_promise_generation`, `_etcd_*`;
**R** = `_admin`, `_retention`; **G** = `_readiness`. Every part uses B, P and R. G only
where `--restart` needs it: with G no daemon ever gets READY today, which would hide faults.
C = client I/O through the core; T = takeover in the daemon; see section 1.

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

Window 1 has these parts: `routes`, `etcd` (F04), `sessions`, `delivery` (R05, R09),
`catch-up` (R05, D04), `partition` (F01, R05, D04), `kill` (R03), `pause` (F02). R08, D05, R06 and
the longer forms of F01 and R09 are not built. R01, R02, R04, R07 and R10 have no part.

**What these parts do less than the table says:**

- `partition` (F01, D04) cuts A and C from each other for 75 s, and B reaches both. There are two
  cuts: before their first session, with frames owed, and after all is delivered. None is made
  during a delivery. Nobody checks that no authority changed; nothing in a daemon could change it.
- `etcd` (F04) kills the leader, then a second member, and writes and reads a key of its own each
  time. It installs no authority.
- `kill` (R03) starts B's daemon again as part of a full stop with a new authority. It never uses
  `--restart`, so `WAITING(partner-transition)` is not seen.
- `delivery` (R05, R09) stops and starts all daemons once, in one order and with the same A and B.

## 4. How a row gets shown later

`internal/nativesuite/judge.go` has the rows with their `Needs` and an empty `Client`. Who brings
client I/O over a restart, or a takeover, records what the clients saw beside the other files,
sets `Client` for the row and removes the need. Nothing else changes, and a row is shown
only if all of its parts held too.

## 5. Evidence and verdicts

Per node and part: exit code and log of each daemon (READY is there), `replication-lag`,
with G also `readiness`, from the admin socket once a second, resident memory, authority hash and launches,
each fault with its time and proof (process gone, probe refused), and at the end a
list of every stream's frames with their SHA-256, read from the closed journals.

- **HELD:** the fault is proven, the expected state was seen in its time limit, every process
  that began has its end on record, and at the end every seeded frame is byte-equal on all
  three nodes, in the right tree.
- **FAILED:** a frame is missing or differs; a state that must not occur (READY without
  an authority, a second A); **or the daemon dies, refuses its start or stops
  delivering where the part does not expect it**; a signal that we did not send ends it; or
  it answers, but not in time.
- **INCONCLUSIVE:** only if nobody got an answer: the fault cannot be proven, the guest or
  SSH was gone, a record is missing or damaged, or an end is not on record. Never for a silent daemon. `HELD` is
  the best word there is, and it is never a pass of a row.

**READY blinks.** The transport drops a connection on which nothing was said for 30 s and dials
again, so READY is away for about a second then. The judge takes that as READY where it is wanted
(5 s before the end of a stage), and never the other way round. So a READY that goes away for good
in those last seconds is only a note.

The judge does not see bytes behind the last whole frame of a journal, and a part is judged twice:
when it ends, and at the end of the window, since etcd goes on after its part. The last word counts.

## 6. How to run it

`cmd/hfs-native` is one static binary: it seeds, supervises, observes, reads the disks, judges, and is
the etcd, since no package of it for FreeBSD is in the lab bundle. Certificates are made for the run
in its private folder and are never in the evidence.

**Three FreeBSD VMs of this machine** (no lab host): `tools/cloud/native-suite.sh`, or only some
parts with `--parts routes,etcd,kill`. It uses the lab's steps, guest script and judge, and replaces
only the way to a guest and what surrounds a window. All three share one host and one clock, and
their times say nothing. The evidence is in `~/hfs-vms/native-suite/`. The VMs run on afterwards.

**An old and a new build together** (`m15`, first pass of M03): `tools/cloud/mixed-versions.sh [COMMIT]`, on
the same VMs. Its header says what the part `upgrade` shows and what it does not: each step stops all
three daemons. One after the other, under a client: [Upgrade](../Upgrade.md).

**One Linux machine**, three network namespaces, with fake `vm`, `zfs` and `route` but a real cut, real
daemons and a real etcd. Six minutes. It also plays Rocky's stop and start, which the VMs do not:

```sh
go build -o /tmp/nb/ ./cmd/hfs-native ./cmd/homelabfs
cd tools/lab && HFS_NATIVE_HOLD=45 HFS_NATIVE_SOON=90 unshare -Urn python3 -B native_suite_fakes.py /tmp/nb
```

**The lab, once Paul allows a window.** [Runbook 02](Runbooks/02-three-nodes.md#stage-2-window-1-on-the-lab) has what comes
before, the builds, each answer and the way back. As long as f2 is out, `facts` needs `--no-target 'REASON'`. Each step is a dry run without `--apply` and names its last line:

```sh
N=tools/lab/native-suite-window.sh; R=native-suite-YYYYMMDD-r1
$N plan --run $R --bin HOMELABFS --guest-bin HOMELABFS-FREEBSD --tool HFS-NATIVE --guest-tool HFS-NATIVE-FREEBSD
$N facts --run $R             # read-only; every line PASS
$N window --run $R            # dry run, exit 3: read it
$N window --run $R --apply    # Rocky stops, parts, guests stop, Rocky starts
$N owed                       # nothing may be owed at the end
$N judge docs/lab/results/YYYYMMDD-native-suite-r1
```

It refuses if a guest and Rocky run together. A VM that does not stop by ACPI is a STOP with
everything left as it is; `finish --run $R --apply` goes on from there and may be repeated. A part
that fails does not end the window, but no part follows a failed `etcd` or `sessions`, or a guest that
gives no answer. `fence-owed.sh` has the lock and what a run owes; the run kind is `native-suite`.
Its tests on a fake lab: `tools/cloud/labtests.sh test_native_suite`.

**Rehearsals of 2026-12-29.** Linux: all 8 parts held. FreeBSD VMs, emulated without KVM: all 8 too.
What they found: `replication-lag` said `converged` while a replica had never connected (repaired:
it is listed as disconnected). Not shown by either: the lab's ZFS and ACPI, real disks and clocks,
and any row.

## 7. Windows, time, disk (estimates of 2026-12-23)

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
**Default: window 1 when lab work goes on, 2 and 3 when their parts are built.**

**Sheet:** it reads the state of all VMs and refuses if a guest and Rocky run together;
clean stop of Rocky, `start-lab`, parts, `stop-lab`, clean start of Rocky. A VM that
does not stop is a STOP with everything left as it is.

**Disk (estimates):** one dataset `hfsdataN/ns-RUN` per guest, quota 2 GiB, about 200 MiB
used; etcd below `/var/tmp/hfs-run-RUN`, 64 MiB; f3, and by zrepl f2, at most 2 GiB per
window. The received sink is not touched. All of it stays for the review. **Undo:** routes
and second addresses go, our daemons end by their supervisor; f3's settings stay as they are.

## 8. Rows in VMs

`tools/cloud/rows.sh [NAME...]` runs `TestLabRow<NAME>ThreeVMs` of `internal/daemoncli` on the FreeBSD VMs `n0` (A), `n1` (B) and `n2` (C)
of this machine; nothing of it is a run on the lab. The VMs, the takeover and its fence host are those of
[`takeover.sh`](../Cloud-handoff.md) (`ad5`). At B and C two clients call the core inside the daemon and write all the time. The second one
writes each place of a file twice, with other text, and gives another file one name after the other. Its judge (`rowsSaid.judge`)
takes a call without an answer as done or not done, and never as done in part. Such a call may also come late, over a
later one that was confirmed; that looks like a loss of the later one, so the log names each such place.

| Test | Row | What it shows | What it does not |
|---|---|---|---|
| `LaggingSuccessor` | R04, R01, R02 | C is cut off while its clients have no call open, and lacks A's newest frames, B's disk is slow. A loses its power with calls of B's client open. C takes over with B, confirms nothing before the last step (as looked at every 2 seconds), and has every confirmed call then. Open ones count once or not at all | a C that is cut off with a write open: it keeps its slot, and A refuses every other write (`WAITING(slot-holder)`); a call that was repeated with nothing behind it (it leaves no trace); R01 where A itself writes, as A serves no clients; that B had the last frames in its memory: only that A had no word that they were on B's disk |
| `PausedOwner` | F02 | A's guest hangs, and C begins a takeover. A goes on once and finds its authority ended for good. Then it hangs as the broker presses its power button: the takeover waits, however long. As the guest goes on it stops, and C serves | a client at A that reads or has files open |
| `EtcdAndLinks` | F04, F03 | the leader of three etcd members dies hard: writes go on. Without a majority nothing is confirmed. A without etcd, and A with etcd but without the other nodes: nothing is confirmed. After each the same authority goes on, and nobody reserved a takeover | the request for a fence: a takeover starts only by a person here |
| `LostHistory` | R08 | A and B lose their power, B comes back without its memory: no takeover begins at B or C, nothing is confirmed | the way out by accepted loss |
| `PartnerDies` | R10 | B loses its power during a takeover: the attempt ends by the name of B's new launch, the volume stays closed | the other participants: the controller is in `TestLabTakeoverControllerDiesThreeVMs` |
| `ResyncInterrupted` | D04 | B is ordered to fetch A's checkpoint while C is out of its reach, and the link is cut in the middle of the fetch again and again. The checkpoint is one chunk, so the fetch begins it anew each time. B gives no view before all is there, and then the same digest as A. Clients write through the NFS mounts of A and C meanwhile | a journal that was trimmed: no daemon trims here. The order also reaches B only behind all frames of A before it |
| `SlowReplica` | D05 | C's disk is slow and C falls behind; B's client goes on, and C has all afterwards | the bound of a queue, and the reserve of the retention |
| `OldOwnerReturns` | parts of R07 and R05 | A is cut off under load, so the end of its journal (its own grants, no data of a client) is nowhere else, and loses its power. C takes over with B. A comes back as a node that keeps copies. The end of its old journal stays on its disk and is in no copy at B or C, and what the clients of B left stays the same. Then B dies, and A serves with C: it has what was written while it was away | R07: old frames sorted into kinds, a journal that is locked against writes, a planned way back to A. R05: a C that is cut off over a change of the owner |
| `PartnerStops` | parts of R03 | B goes down and stays down, and A and C are healthy. Once its daemon is stopped in the middle of its clients' writes. Once it loses its power just after a write, with its last frames not on A's disk as the test looked last. Each time C's clients get 150 more confirmations, far beyond the 63 changes at which all writes once ended, A's checkpoints go on, and every confirmed write is there. After the power cut A wrote B's missing frames to its disk by itself | the stop in order shows the outcome only: it could pass by luck without the repair. Before the power cut a switch in the test's daemon ends B's delivery, and only one of B's clients writes; C's rest until B is gone. A B that dies with a write of its own open stops all writes until a takeover, by design |
| `PartnerRestarts` | parts of R03 | B loses its power with its clients at rest, and starts again beside a healthy A. C goes on writing. A's count of what B has stands still, B gets no more of A's journal, is not READY and confirms nothing. The next takeover, a cold start at C, stops A, and at the end B has all of A's journal | B is not replaced under a living A: the owner moves to C, and `NewPartner` is the other way. A B that dies with a write of its own open: then writes stop until the takeover |
| `NewPartner` | parts of F05 and R03 | B loses its power in the middle of its clients' writes, and A is healthy. One command at A makes C its partner. A's daemon and guest run on, and C's clients go on with every confirmed call. B comes back as a node that keeps copies. Then A loses its power, and B takes over with C and has all of it | the pause on real hardware; a fourth node; the race with another command |
| `NewPartnerTransactions` | parts of F05 and R03 | `NewPartner` with `all_origin_transactions`. A script at A moves one file from name to name by `homelabfs transaction` while B loses its power. Each number has one final answer, the same at A behind the change and at C behind the loss of A, and the file has one name | a transaction under way as A dies: `TestALosesItsNodeInTransactions` has that on one machine |
| `ThirdGivenUp` | parts of D01 and F05 | On a volume with `all_origin_transactions` the disk of C fails within a write of its own, and the writes of all nodes wait. `takeover-start --owner-stays` at A with C as the lost node: A and B run on in their launches, B's clients go on, every confirmed write and every answer is there. C comes back on a new disk, A loses its power, and C leads the takeover from that disk | a C that is away until the volume is full: `TestTransactionsGoOnWithoutC` has that on one machine |
| `ThirdDiesUnderMounts` | parts of F05 | A Linux client has the volume mounted at A, B and C. C writes without a pause, is cut off within a write and loses its power a moment later, in the middle of a round of programs at A and B on the same names. The same command gives C up: both programs go on in the calls that waited, with no new mount, and each round has one order that explains it. What C's program was told of is there. C comes back with its old disk | transactions; a call at A that was under way by C: none was in doubt in the run of 2027-01-02 |
| `NewDisk` | part of F05 | each node in turn loses its power and its disk for good, and comes back with its ID on a new, empty one ([Takeover part 24](../spec/Takeover/24-a-new-disk.md)). C, the third node, is filled from snapshots of the other two and takes over as A is lost. A comes back and takes over as B is lost. B comes back, and its plan has nothing against a third takeover. Every confirmed call is there each time | transactions and a third takeover (in one process); a new guest or host, which the broker does not know; a fourth node |
| `NewDiskInATakeover` | part of F05 | A loses its power, C leads the takeover, and loses its power and its disk for good in the middle of it, when B has C's report. Nobody serves then. A starts again by a grant, C is filled on new datasets from snapshots of B and A, and its next takeover names the lost one. C has every confirmed write and serves, A comes back, and its plan has nothing against a takeover | the last steps, `I2` to `V1`: a new disk of C is refused there, shown with real daemons only |
| `FourthNode` | the rest of F05 | On a fourth VM, `n3`, and without `r0`: four nodes form, and the clients of B, C and D write, D without a copy. C loses its power under writes. One command at A, `takeover-start --owner-stays --copy-to D`, gives C up and moves its copy to D, whose guest is stopped for it; A's and B's run on. D comes back and gets all frames. C comes back, serves its clients without a copy, and D has what they write. Then A loses its power, and D, which began without a copy, leads the takeover with B. C and A come back. Every confirmed call is there each time | a mount, transactions, and a node that is taken in later (`--admit`): these with four daemons on one machine ([design](../design/Fourth-node.md)) |
| `AllRestart` | R09, in the order C, B, A | C loses its power first, so it lacks what B's clients were told of after that; then A and B go in the middle of calls. With all three there again nobody is READY and nothing is confirmed. C, which knows the least, takes over by a cold start and has every confirmed call. The old owner comes back as a copy | the order B, C without A, and a power cut of the whole host: `TestLabTakeoverColdThreeVMs` and `TestLabTakeoverHostCutThreeVMs` (`ad5`). A disk that loses what was not synced: the host keeps it |
| `ThreeVolumes` | R06 | three volumes on three nodes, each with another node as its A, so three daemons in each VM. A node loses its power: it is A of the first volume, C of the second and B of the third. The first confirms nothing until its C has taken it over with its B. The other two go on from the cut to beyond the end of the takeover, and no client there waited longer than a minute (17 seconds in the run of 2026-12-31, with clients that write once in 5 seconds). They keep their first authority, nobody reserved an attempt at them, and the A of the second counts what its lost C lacks. Every confirmed call is there in all three | a node that dies with a write of its own open: that stops the volume until a takeover, by design, so its clients in the second and third volume rest before the cut. What a lost B stops at A itself, as A serves no clients. Volumes under load: with clients at full speed writes in the other two volumes waited up to 2.5 minutes, and about one record in ten was refused (`NO_SPACE`, `UNAVAILABLE`), as A's checkpoints read the whole history and took up to 3.5 minutes ([notes](../todo-notes/205.md)). The new B of the third volume, and the return of the lost node. A takeover while the old A's guest still runs: the fence then stops it for all three volumes |
| `TakeoverRace` | part of F05 | A dies, and the command is given at B and at C at the same moment. One attempt gets the volume and finishes. The other command is refused or its attempt ends, and it stops nobody. Only C serves, with every confirmed call | both attempts at etcd together (`TestTakeoverTwoCommandsAtOnce`, in one process), the replacement of a partner (`NewPartner`), a fourth node, and a client that moves its mount |
| `FullDisk` | D01 | the disk of C, B and A is full in turn, by room that another dataset of the pool reserves: below the floor, then with not one byte left. A full B or C tells its own clients `NO_SPACE`, and the clients of the other get 150 more confirmations each time. A full A refuses all. Reads go on at a full B or C. With room again all goes on by itself, under the same authority. At the end no journal has a gap on its disk, and each copy is the same byte for byte | a disk that fills up in the middle of a write |
| `BrokenDisk` | D01 | each read and write of a node's disk fails, and ZFS stops the pool. C and B in turn, first with their clients at rest: the clients of the other go on. Then those of the node write again, and then the disk goes in the middle of their writes; last A: that node confirms nothing meanwhile. Once the disk is back all goes on by itself under the same authority. At the end the journals are compared as in `FullDisk`, and a scrub finds nothing | a disk that never comes back: a takeover, as for a lost node. If a write of that node has its slot, or gets one later, all writes wait for the disk, by design; the log has how many the other node confirmed, and the test wants no number. A pool with `failmode=continue`, which hands errors to the daemon |
| `SlowPair` | D05 | the disk of A, then that of B, does ten reads and writes in a second. With A's disk slow all writes go on, but slowly, by design: A syncs each grant and each certificate before anybody hears of it (21 confirmations in 2 minutes, and 137 before). With B's disk slow C's clients wait for the writes of B that have a slot (60 confirmations), also by design. While B's clients rest they get at least half of those of before. Each time C reads what the clients were told of | a loss of that node just then, with its disk behind: that is `LaggingSuccessor` and `TestLabTakeoverCutOffThreeVMs` |
| `SharedNames` | part of R01 and F03 | clients at two nodes change the same few names and files at once, and `sim.CheckConcurrentHistory` looks for one legal order of each history, all clients together (at most 16 calls in one). The clients are inside B and C: C's wire is cut in the middle of their calls, then A loses its power in the middle of them, C leads the takeover, and its clients go on. In some histories one look is changed to a wrong one, and the checker must refuse at least one of them | clients at all three nodes: the node that gives the order takes no calls of a client inside it. Two nodes behind the takeover: B gives the order then, and an A that comes back only keeps copies |
| `SharedMounts` | part of R01 and F03 | the same with programs in the mounts at A, B and C ([key](../design/Lab-mount-without-C.md) `all_origin_nfs_lab_partner`). B's wire is cut in the middle of their calls, then C's, then A loses its power under the programs at C. No program at B or C gets an error, and behind the takeover the mount at B goes on | A as an origin of its own: it passes the calls of its mount to B or C, and one under way as that node goes may end as an error, in doubt, by design. Calls of the program at B as A is lost: it rests then. The kernel does not say which file a rename or a removal was about, so the checker takes any that fits |
| `DamagedJournal` | D02 | all lose their power, and C's own journal ends in half a frame that B has whole, or has a changed byte in the middle. C finds both as it starts, no takeover begins, and its frames stay as they are. Then C's disk goes back to a snapshot from before its last writes, and `disk-fill --starts` brings those from the disks of A and B, and the starts from the damaged disk. With the beginning of a frame that was never whole at its end, a cold start at C then has every confirmed call | damage at A or B, or in a copy. Without a snapshot from before the damage C needs a [new disk](../spec/Takeover/24-a-new-disk.md). Half a frame at the end that no disk has whole counts as never written. If C had synced it and the damage came later, only a copy or a word of it on another disk shows that |

F01, a cut-off A, is `TestLabTakeoverCutOffThreeVMs`.

## 9. Rows in a window

Since 2027-01-01 `native-suite-window.sh` can run five rows of section 8 on the guests of a lab window, those that stop no guest.
They are parts that run only if `--parts` names them, and only with a plan that had `--rows`:

| Part | Test | The fault |
|---|---|---|
| `row-etcd-and-links` | `EtcdAndLinks` | etcd without its leader, then its majority; A alone without etcd, then without the other nodes (`ipfw` in A's guest) |
| `row-slow-replica` | `SlowReplica` | each read and write of C's disk waits for a second |
| `row-full-disk` | `FullDisk` | a dataset that reserves the room of the pool |
| `row-broken-disk` | `BrokenDisk` | each read and write of the disk fails, and ZFS stops the pool |
| `row-slow-pair` | `SlowPair` | the same at A, then at B, with 0.3 seconds |

- **The test is the same program as in the VMs.** It runs on the workstation, reaches the guests by `tools/lab/native-suite-way.sh` in the place of `vm.sh`, and has
  the etcd in itself. The guests reach that through a tunnel of ssh, as they have no way out. The way knows no start, stop or cut of a guest, and the
  test's fence host refuses them too. So no other row can run like this: a takeover needs [runbook 06](Runbooks/06-takeover.md).
- **The disk that fails is never the guest's.** Each part gets a pool of its own, `hfsrow`, on a sparse file of 4 GiB in the run's dataset, over `md77` and a `gnop` layer. That layer breaks or slows it. A full
  disk is that pool too. ZFS below ZFS is slower than a disk, so no time of these parts is one of the hardware.
- **What is taken back** after each part, and again by `undo` before a guest stops: the layer is mended first (a guest with a pool that stands still does not shut down), the daemons end, the pool is exported, layer and
  memory disk go. It touches them only if this run made them. **While a guest may still have that pool, the driver asks no guest to shut down**, and Rocky stays down:
  then a person mends it ([runbook 02](Runbooks/02-three-nodes.md#a-second-window-clients-that-write-and-disk-faults)). The file stays for the review, and the daemons' logs are in the evidence. The modules `geom_nop` and `ipfw` (open by default) stay loaded until the guest stops.
- **The verdict** is the test's own: `HELD` only if its log says once that it passed. `verdict.txt` names the row with "a part of D01, not the row". No row is shown by it.
- In the three VMs: `tools/cloud/native-suite.sh --parts row-full-disk`. Only the way to a guest is another one there.
