# Runbook 08: power a three-node volume off and on again in order

> **What:** the drill of `mv3` on real hosts: clients, daemons, etcd and guests end in order, start again in order, and every confirmed write is there.
> **When:** once a takeover has passed on real hosts (runbook 06), before `ov3` and `pv3`; for an agent that has only this repository.
> **Sections:** State; What you need; The commands of the manifest; The run; When it stops; Evidence and report.
> This summary is not normative; the text below decides, and for the harness [its page](../../Power-cycle-harness.md) decides.

Read [01, before every run](01-before-every-run.md) and [the page of the harness](../../Power-cycle-harness.md) first. They are not repeated here.

## State

**Nothing of it ran on a real host.** In VMs `TestLabPowerCycleThreeVMs` does the whole of it; run it first on a machine with KVM: the head of `tools/cloud/takeover.sh` says how.

| Block | What removes it |
|---|---|
| All that blocks [runbook 06](06-takeover.md#state-blocked): the start is a cold start, asks the fence broker for the end of each launch, and has it stop one guest | The same |
| A host whose guests may all be down for an hour | Paul names it. **Never f3 while it carries `r2`** |

## What you need

- The volume of runbook 06, section 2, through step 12, and one takeover on it that ended as `FINISHED` in an earlier run. A new volume is better than that one: here A must be the sequencer again.
- `homelabfs_enable=NO` in each guest, and no guest in the host's list of guests that start by themselves.
- A machine for the harness that is neither a guest nor their host, with ssh to all of them, and `hfs-lab` built from the commit of the daemons: `go build -o bin/hfs-lab ./cmd/hfs-lab`.
- A client on another machine, with a list of what was confirmed to it, and a script that compares that list with the mount and exits with 0 only if all is there. Without it the run shows nothing.
- The service `homelabfs_launch` on in each guest, so that each boot writes its launch file ([runbook 06, section 2](06-takeover.md#2-the-order-from-nothing-to-a-first-takeover)). It is off by default.
- The person who approves, who carries asks and answers, and who gives the grant for A's guest, for the time of the start.

## The commands of the manifest

Write them as short scripts on the machine of the harness, one for each target, and try each `observe` and `status` by hand while all runs, and `observe` once more for something that is off. Each script goes under `files` with its SHA-256. These here are a beginning, **not tried on a host**:

| Target | Command |
|---|---|
| guest `observe` | on the host: `vm list` says `Stopped` **and** there is no `bhyve: NAME` process: `down`. If there is one: by ssh in the guest, `up LAUNCH`, the word `launch` of `/var/db/homelabfs-guest/launch`. No ssh, no file, anything else: an error. **It has to be this UUID,** as the takeover names the guest that it stops by it |
| guest `stop` | in the guest: `shutdown -p now`. Never `vm poweroff`, never `vm stop` twice |
| guest `start` | on the host, only the line `hfs-fence launch -store DIR -copy DIR -name NAME`. Then wait, at most `limits.guest_start`, until the guest answers by ssh and has its launch file from `homelabfs_launch`; without the wait its daemon is unknown and the call ends. The one of A does nothing in `RETURNING`: after the grant a person starts that guest (step 7) |
| daemon `observe` | in the guest: the pid file **and** the name of the process: `up PID-START`; no such process: `down`; no ssh: an error |
| daemon `stop` | SIGTERM to that process, never another signal |
| daemon `status` | `echo '{"version":1,"operation":"replication-lag"}' \| nc -N -U CONTROL/replication-admin.sock` |
| etcd `observe` | `up`, with the member's process, only if it runs, `down` only if its machine says that it does not |
| daemon `start` | in the guest: wait until the launch file of this boot is there, then `service homelabfs onestart`. Without that file: an error. The start has no `--ordered-formation-dir` any more, on any node |
| `plan` | `homelabfs takeover-plan`, with the same three names as the next line |
| `takeover` | `homelabfs takeover-start --config FILE --volume UUID --lost-node UUID --authority HASH --cold`, with the node of A and the authority of today |
| `join` | `takeover-base` at the leader, and its two files beside the authority file of A, 0600, for the daemon's user |

If other volumes have a daemon in one of these guests, they all go into the manifest ([several volumes](../../Power-cycle-harness.md#several-volumes)), and need the same roles on the same nodes. Else stop here: a volume that is left out dies with its guest.

## The run

1. `hfs-lab power-check -manifest FILE`. A second reader reads **every command** of the manifest **and every script under `files`** against the sheet, and writes the SHA-256 onto it.
2. The client writes for ten minutes. `hfs-lab power-status` fails, as there is no state yet; that is right.
3. **Too little time first:** `power-off -manifest FILE -sha256 HASH -remaining 20s`. It must end with `INCOMPLETE(deadline)`, with nothing stopped but perhaps the client. If the client was stopped, that is the beginning of the power-off: go on.
4. `power-off -manifest FILE -sha256 HASH`. It must end with 0, `STOPPED` and `drained: true`. Look yourself on the host: `vm list` says `Stopped` three times.
5. On the host, `hfs-fence grant -store DIR -copy DIR`, which changes nothing without `-apply`. Write down each of the three guests of which it says *it does not start again without a grant*: every guest that a broker ever stopped,
   so A's guest in each drill behind a first one, although it ended by itself this time ([why](../Fence-store.md)). No grant yet.
   Wait ten minutes. Do not restart the host in this first run. Its restart proves the end of all launches too, but by another way ([the restart of the host](../../spec/Takeover/04-rc14-rc15-rc04-accept-loss.md#the-host-boot-route-as-built)), which is a run of its own.
6. `power-on -manifest FILE -sha256 HASH`.
   - **At a guest of step 5 the call ends in `PAIR_STARTING`**, as the guard refuses the start. No takeover is open yet, so do steps 1 to 4 of [A's return](06-takeover.md#3-one-takeover) for that guest now: the grant, then the printed line of `hfs-fence launch`, typed by a person. Start no daemon. Then `power-on` again; it takes the guest as it runs.
   - **Once all three guests run** (the harness says `start` for the first daemon), and before the first approval: the inventory and the enrolment of these new launches, [steps 10 and 11 there](06-takeover.md#2-the-order-from-nothing-to-a-first-takeover). A's daemon stays off; `fence-statement` in A's guest does not need it, only etcd.
     Without the enrolment the broker refuses the one stop, and without the inventory there is no plan.
   - At `RECOVERING` it names each approval that is waited for. Approve and carry [as in runbook 06, section 3](06-takeover.md#3-one-takeover), steps 4 to 7. **Exactly one is for a stop: that of A's guest, in the launch of this start.** Compare the launch with `now` in `power.json` before you approve.
     A stop of any other guest or launch: do not approve, that is a FAIL.
7. At `RETURNING` the call ends, as A's guest is down and only a grant lets it start. Do steps 1 to 4 of [A's return](06-takeover.md#3-one-takeover): the grant, and then the line of `hfs-fence launch` that it prints, typed by a person, for it names the one launch that is allowed.
   Then `power-on` again, with `-again` and the name of A's guest if it says that three tries showed nothing. It takes the guest as it is, brings the two files (`join`) and starts the daemon.
   Then the inventory and the enrolment once more, for this launch of A's guest: the next takeover needs them.
8. It must end with 0, `SERVING`, and the client under `verified`. Then the client writes for ten minutes more, and compares again.

PASS is: 4, 6, 7 and 8 as they say, every confirmed write is there, the one approved stop was that of A's new launch, and nothing else was ended by force.

## When it stops

- `WAITING` or `INCOMPLETE(deadline)`: read `why`, and give the same call again. The state goes on; do not edit or remove it.
- `NEEDS_OPERATOR`: read `why` and the state, change nothing in the state directory. `-again NAME` only once you have seen for yourself how that target is.
- **A guest that does not shut down stays as it is.** The run is then over as failed; do not end it by hand to help. The other guests that are down stay down until a person has decided.
- The drain does not end: the daemons run. Look at `why`; no daemon is stopped by hand to help the drain. To give the power-off up, mount the client again: the same manifest closes it again at the next call.
- **A node of the pair goes down in the takeover:** start its guest and its daemon again by hand, end the attempt with `takeover-end` and begin the next one with `takeover-start ... --cold --supersede ATTEMPT` if it does not go on by itself, and then `power-on -again NAME` with the name of the guest.
- `drained: false` is a FAIL of this drill, also if every write is there afterwards.

## Evidence and report

- The manifest, its SHA-256, the state `power.json` after each call, every report, and what the harness said with its times.
- `vm list` before, at `STOPPED` and at the end; the logs of the three daemons; the client's lists and its comparison.
- Of the broker's store nothing. No key, no certificate, no address of a host of Paul.
- One dated line in `docs/todo-notes/mv3.md`, and the line of the table in [Runbooks](../Runbooks.md).
