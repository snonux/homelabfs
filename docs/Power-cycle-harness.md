# Power the cluster off and on in order: `hfs-lab power-off` and `power-on`

> **What:** the harness of `mv3`: it ends the clients, waits until every write is on all three disks, stops the daemons, etcd and the guests, and starts all of it again in order; for disposable three-node volumes only.
> **When:** before you use or change it, or write a manifest. For a run on real hosts: [runbook 08](lab/Runbooks/08-power-off-and-on.md).
> **Sections:** State; What it does; The manifest; Several volumes; The drain; How a call ends; Decided; Not shown. One node only, while the others serve: [another page](One-node-away.md).
> The rules are those of the [power lifecycle](spec/Power-lifecycle.md); where this page and the spec differ, "Decided" says so.

## State

Built 2026-12-31 (`internal/labrunner/powercycle`). Nothing calls it by itself, no daemon knows of it, and it needs a manifest, so it is off by default. Tried with a fake cluster (an interruption before and behind each
step, too little time, a guest that does not end, wrong targets) and once whole in three FreeBSD VMs with a Linux client (`TestLabPowerCycleThreeVMs`, 31 minutes with emulated VMs, the start alone 19; on 2027-01-02, behind later changes, 21 and 12). **Never on a real host.**

It is no part of the power automation of production, and never will be: no `f3sctl`, no UPS, no monitor.

## What it does

```
hfs-lab power-check  -manifest FILE                  prints the SHA-256 of the manifest, once it is complete
hfs-lab power-off    -manifest FILE -sha256 HASH     [-remaining 90s] [-again NAME,...]
hfs-lab power-on     -manifest FILE -sha256 HASH     [-remaining 90s] [-again NAME,...]
hfs-lab power-status -manifest FILE                  where the run is, and what runs; changes nothing. "complete" only once the last look of STOPPED or SERVING has passed
```

It runs on a machine that is **not** one of the cluster, and keeps its state there (`state_dir`). One manifest is one run: one power-off and the start behind it. The build that began a run also ends it: another one may refuse its state file.
Behind it other nodes have the roles, so the next power-off needs a new manifest with a new `run`.

| Phase | What is done, and what must be so before the next one |
|---|---|
| `PLANNED` | Looks only. All targets run, all three daemons have the volume of the manifest and an open etcd gate. No takeover is at work, and the `plan` of the leader has no block and names the roles of the manifest: what could not start again is not stopped. The launch of each guest and daemon is written down, and the last attempt that the leader knows |
| `QUIESCING` | Each client ends its programs, writes out and unmounts. Nothing else is touched as long as one is open |
| `DRAINING` | Waits for [the drain](#the-drain). All daemons still run, whatever happens here |
| `STORAGE_STOPPING` | Right before the first stop a last look: all three daemons in the launch of the beginning, the same cut in two new passes, no client open. Else the drain begins again. So it is also behind a call that ended between the intent of that stop and its effect; if the sequencer gives no status any more by then, the stop goes on and is no clean one. Then the sequencer first: without it nobody gets a new write confirmed. Then the partner, then the leader, each with one more look |
| `COORD_STOPPING` | etcd, last of all that can decide something |
| `GUEST_STOPPING` | Each guest is asked to shut down, and gets 120 s. Then it is left as it is. **No force, whatever happens** |
| `STOPPED` | All is seen to be down. Behind it only `power-on` |
| `COORD_STARTING` | etcd |
| `PAIR_STARTING` | The guests of the partner, the leader and the former sequencer, each in a new launch. Then the daemons of the first two. **The daemon of the former sequencer stays off:** its guest runs only to prove that its earlier launch is over ("Decided" 2). The journals of the pair have to reach as far as at the drain, as far as they say |
| `RECOVERING` | `takeover-start --cold` at the leader, once. A person approves, and carries the asks to the fence broker and back, [as at any takeover](lab/Runbooks/06-takeover.md#3-one-takeover). One of the approvals is a stop: that of the former sequencer's guest, in the launch of a moment ago. The harness only says what is waited for, and ends if a stop of anything else is asked for |
| `RETURNING` | The guest of the former sequencer, which the broker stopped: a person gives the grant for its start first. Then the two files of `takeover-base`, its daemon, and the wait until it has all copies |
| `OPENING` | The clients mount, and each one with `verify` compares what it finds with what was confirmed to it |
| `SERVING` | All runs, and the leader serves |

## The manifest

Strict JSON. An unknown field is an error, and a changed manifest does not fit the state any more.

```json
{"version":1,"disposable":true,"run":"UUID","volume":"UUID","state_dir":"/abs/dir","seconds":7200,
 "files":[{"path":"/abs/observe-guest","sha256":"HEX"}],
 "limits":{"observe":30,"client":120,"drain":300,"daemon":120,"coordination":60,"guest":120,"guest_start":600,"recover":3600,"copies":900},
 "targets":[{"name":"daemon-c","kind":"daemon","node":"UUID","role":"leader","commands":{"observe":["/usr/bin/ssh","c","..."],"...":[]}}]}
```

Exactly three daemons (`sequencer`, `partner`, `leader`) and their three guests, one or more `coordination` targets, one or more clients. The leader is the node that will lead behind the start: C, as long as A is the sequencer.
**The harness touches nothing else.** Each target has all commands that it may ever get, as a program with its arguments. There is no shell and no default.
`files` names every program outside of `/bin`, `/sbin`, `/usr/bin` and `/usr/sbin`, with its SHA-256. It is compared before each use, so a script that was changed behind the review does not run. A shell, `env`, `sudo`, `timeout` and other programs that run what they are handed are refused: call the script by its own name. What a script calls, here or on another machine, is not seen.

| Kind | Commands | Must |
|---|---|---|
| all | `observe` | print `down`, or `up ID` with one word that is another one after a new start. An error or any other text is *unknown*, and unknown is never down |
| all | `stop`, `start` | do no harm if given twice. The exit code counts for nothing: `observe` decides |
| daemon | `status` | print the answer of the admin socket to `replication-lag`, unchanged |
| leader | `plan` | `homelabfs takeover-plan`, with the same names as `takeover`. It changes nothing |
| leader | `takeover` | `homelabfs takeover-start ... --cold`, with the lost node and the authority of today |
| sequencer | `join` | bring the two files of `takeover-base` from the leader to this node, under another name first and then renamed |
| client | `verify`, if there is one | exit with 0 only if all that was confirmed is there |

- **A daemon must not start by itself at the boot of its guest** (`homelabfs_enable=NO`). The daemon of the former sequencer has to stay off until the pair has taken over.
- `power-check` refuses `kill -9`, `umount -f` and `-l`, `vm poweroff`, `destroy`, `reset`, the programs of a UPS, and every word `r2` or `rocky`. That finds a slip, not a script that hides one: **a second person reads the commands.**
- `ID` of a guest: the UUID of its launch, as the fence broker gave it; anything else ends the power-off before the first effect. Of a daemon: its process number together with the time of its start, and the command has to look that the process is really a daemon, as an old number can belong to anybody after a boot.

## Several volumes

One manifest can take more volumes that have daemons of their own in the same three guests: `"also": ["UUID", ...]` beside `volume`, and a `"volume"` at each daemon and each client. Coordination and guests are for all.
Each phase is done for one volume behind the other, and **no guest ends before the last daemon of every volume has.** The attempts of the start run beside each other: one stop of the former sequencer's guest serves all, though each attempt asks for its own approval if it came that far before the stop.

**All volumes need the same roles on the same nodes,** else the manifest is refused: the start of each has the guest of its former sequencer stopped, and with other roles that ends a node that another volume has just begun to lead on.
Volumes with other roles get the same ones by [taking a node out](One-node-away.md#several-volumes) and bringing it back, as it comes back as the third one of every volume: for two volumes at most two nodes. What the manifest does not name the harness does not know: a daemon of a volume that is left out dies with its guest.

## The drain

It is complete when two looks at all three daemons say the same, with two passes of each between them, so that one pass began behind the last write:

- `converged`, the last pass was not cut, every entry is `CURRENT`, and each node names both others: each journal is whole on two more disks;
- no session is lost, no copy is refused, no journal has a mark or a note of a loss, and nothing was left out of the answer for want of room;
- every earlier journal is known (`earlier_unknown` is empty);
- the etcd gate is open, no attempt of a takeover is at work, and no write waits for the partner.

What the harness does not know holds the drain up. If it does not end in `limits.drain`, all daemons are left running, and the report says what is missing and where.
The last frame of each journal is kept in the state (`cut`).

## How a call ends

It prints a report: the phase, what is up, down and unknown, `drained`, and why it ended. Exit code 0 only if the whole power-off, or the whole start, is done.

| `why` begins with | Then |
|---|---|
| `INCOMPLETE(deadline)` | The next step does not fit into the time that is left (`seconds`, or `-remaining` as of a battery), so it was not begun. Give the call again with more time |
| `WAITING` | Something can still pass by itself, or a person has to approve. Give the same call again: it goes on from what it finds |
| `NEEDS_OPERATOR` | It does not go on by itself: a target in another launch, an older disk, a daemon that went down in the drain while others run, a node of the pair that went down in the takeover, an attempt that ended otherwise. Look first. `-again NAME` tries a step again that showed no effect three times, and takes a guest that a person started again as the right one |

- **After a crash of the harness** the state has a step without an end. The next call looks whether its effect is there, and only else gives it again.
- **`drained: false`** means: this was no clean power-off, and `unclean` says why. It is so if all daemons went down before the drain, as in a real loss of power, and if a journal went on behind the first stop.
  A client that was mounted at a loss of power is left as it is, with nothing to unmount from; it is under `up`. Unmount it by hand once the volume serves.
  The start is the same one then; it has every write that was confirmed as long as the disks of the pair have what they synced ([the cold start](spec/Takeover/21-a-node-that-comes-back.md#the-cold-start)).

## Decided

Under the owner's delegation, the safest default each time; the owner may override.

1. **The clients unmount before the drain,** not behind it. The spec closes the admission of the daemons first; no command of a daemon does that. Who writes past the manifest is seen before the first stop, and the drain begins again.
2. **The guests end by a shutdown, not by a request to the fence broker.** The broker must not be needed to switch a cluster off. But then nobody saw how the launch of A ended, and "it is down" proves nothing to the broker.
   A later start of the same guest by the launch guard does, in the same boot of the host, and a restart of the host does too. So the start brings up A's guest as well, without its daemon.
   The takeover then has the broker stop that new launch, in which no daemon ever ran, with the approval of a person, and A's guest comes back with a grant. The first run in VMs, without this, never came past C3. An attempt that asks for any other stop is `NEEDS_OPERATOR`.
3. **The start is the cold start,** with the leader and the partner, and the former sequencer comes back as a node that keeps copies. No launch that the authority names lives any more, so there is no shorter way.
4. **A daemon that goes down in the drain, beside others that run, ends the power-off.** What the living ones know must not be ended on a guess: bring the volume back by a takeover, and begin with a new manifest.
5. **A frame behind the first stop does not hold up the rest.** The daemon that has it synced it, and there is no way back to a drain without the sequencer. The report never calls that clean.

## Not shown

- A real host, a real UPS, a loss of power of the harness's own machine.
- More than two volumes at once.
- That the whole cut is on the disks before the takeover begins: a daemon without a right names its own journals only in part. The harness compares those and notes the rest; the takeover reads both disks whole.
- That a power-off fits into the time of a battery. `-remaining` begins no step whose own limit does not fit, but a call may last longer than that number by its last report (two times `limits.observe`), and the drain takes as long as it takes.
