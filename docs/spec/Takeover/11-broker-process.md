# Ownership, fencing and takeover, part 11: the broker process

> **What:** part 11 of [Ownership, fencing and takeover](../Takeover.md), moved on 2026-12-24 from
> [Takeover in the real daemon](../../design/Takeover-in-the-daemon.md): the process that runs the fence broker, as it was decided, its first two commands, `broker-run` and `grant` as built (`mb5` step 8), and how a guest learns its launch;
> what a node does with the broker's answers (`C3`, task `ad5` T10), which a daemon asks only with [two keys](19-the-successor.md#the-keys-of-a-whole-takeover); and the join records and floors that the nodes keep for it (T12).
> **When:** before building, reviewing or running any of them. **Sections:** The broker process, before it is built; `broker-run`, as built; `grant`, as built; How a guest learns its launch; Who writes the inventory; C3 at the node; The join record at the nodes. This summary is not normative; the text below decides.

## The broker process, before it is built

Step 8 of [mb5](09-v1-authority-and-fence.md#broker-state-machine-sn19). **Proposal of 2026-12-24, its three open points decided below. Built are the two commands of the first slice and, since 2026-12-31, [`broker-run`](#broker-run-as-built); none has run on a real host.**
While it holds the store no guest starts ([limits](../Fence-store.md#limits)). So it is a command that ends, not a service: one operation per run.

**At its start,** in this order. Until step 4 it takes no lock, reads no key and writes nothing, so a wait costs nothing: guests start,
and the [120 s of a recorded exit](../Fence-store.md#looks-and-ends) do not run yet, because they count from `New`.

1. **Clock.** It must be synchronized by the kernel's own word, which must also put the largest possible error at 1 s or less, and not be earlier than the newest time in the records. Else it refuses.
   The limit (`maxClockError`) is provisional: a healthy `ntpd` that polls rarely can pass it for a while, which only makes the run refuse. A day of readings on f3 decides it (Q3).
   FreeBSD's kernel goes on saying *synchronized* after its source is gone; only its `maxerror` grows, by 0.5 ms a second, so a lost source is noticed after about half an hour. **What neither can see:** a clock
   that somebody set by hand, for state and `maxerror` stay as they are. The comparison with the newest time in the records stays the guard for that, and a small step, or one forward, passes it.
   A clock that is behind makes one refusal final (`TestAClockThatIsBehindMakesOneRefusalFinal`). If the
   records are ahead because the clock was wrong when they were written, a flag says so; the operations begun then end at once. *Measured* on FreeBSD 15.1 in a VM: *not synchronized* after a boot without `ntpd` and for more than 150 s
   while it settled (`maxerror` 16 s), then 12 ms; still *synchronized* after `ntpd` stopped and after `date` set the clock back an hour. On f3 `ntpd` runs, with 131 ms.
2. **Store,** read without a lock by `filestore.Read` and `CheckRecords`, never through a `Broker`, which would write an incident. Damage or a newer build's record: it refuses
   and names it. Damage counts only if it is still there [with the broker stopped](../Fence-store.md#reading-beside-the-broker). Required are the plans of the **recorded exits** only: every other operation ends
   without its plan. Damage is looked for at every enrolled guest and at every other one with an open operation. **Guest by guest** (P4): records of one guest that contradict each other, a lost
   plan, a recorded exit that must wait, and an operation accepted under another allowlist or policy are obstacles of that guest. The run names them, leaves that guest alone with all its operations, for the broker ends by guest (Q1), and ends the others; it refuses to start only if
   nothing else is open. A clock, a plans file or a store that cannot be read at all refuses for all. `EndExpired` never completes an exit under another allowlist or policy. The operator puts the old allowlist back; the policy is part of the build, so only the build that accepted the operation can end it. `New` wants one plan at least, so the plans file must hold one, of any approved run.
3. **Inventory and Authorizer,** only if a recorded exit **without a stored proof** is open or a request is to be submitted: both must answer, and the inventory must be of that run.
   It waits, says for what, and ends when the operator ends it. A readable document can still refuse the request; the 120 s are for that.
   To end an exit whose documents never come back, the operator says so with a flag of its own; it then ends UNKNOWN after its 120 s.
   The flag does not help if the exit's **plan** is lost: nothing ends that exit, and its guest stays blocked until the same plan is back.
4. **Lock,** then steps 1 **and** 2 again under it, because the clock may have lost its source and the store may have changed while step 3 waited, and **once more the look for a recorded exit without a stored proof**. If there is one that step 3 did not
   wait for, it gives the lock back and begins again at step 3 (the first slice refuses): `New` would start its 120 s. Only then key, `New` and `EndExpired`, before anything else.

After that it submits its one request, if it has one, and calls `EndExpired` every 10 s while an operation is open that it can end. On `ErrOpen` it sends the same bytes again, at the same pace.
It ends when nothing is open **that it can end**, releases the lock and names what stays: records that contradict each other never close, and holding the store beside them would keep all three guests down. If it is killed, the next run goes on; until then every launch of that guest stays refused.

**Who may call it:** root on f3, by hand, on the command line. No socket, no network, no node, no daemon in a guest, no timer and no start script of f3. The
request, the plan and the enrolment are files that the operator names. How the calls of `C3` travel between the controller's node and here is built and not wired: `internal/recovery/exclusion/brokerfiles`, [one file per ask and one per answer](#the-calls-as-files), which a person or a script carries. `broker-run` answers them. The command line must not name a
guest: the helper would count the process as that guest, and no exit could be proven. A second run is refused by the lock.

**What it refuses,** besides what the broker refuses already:

- any start that fails step 1, 2 or 4;
- a new request while an operation of any guest is open: that one is ended first;
- a new request while the [launch guard](../Fence-store.md#closing-the-open-paths) is not closed for every enrolled guest. Without 5c it can only refuse;
- a plan or request with a role, view or guest that the inventory does not show, and an Authorizer that is missing;
- to print or copy the key, to repair the store, to retry with other bytes, and to stop by any way but the graceful one.

Recovery grants and `GiveUpProof` are a command of their own, [`grant`](#grant-as-built). `RecordedStop` and the word about a guard stop nothing, and a takeover asks for both around its one stop: `broker-run` answers them (decided 2026-12-31).

**First slice, without any power action,** in two commands.

- **Built:** [`hfs-fence broker-show`](../../lab/Fence-store.md#what-is-open) `-store DIR -copy DIR`. It looks once, never waits, never refuses for the clock, and prints each open operation, its
  time left, what a run would do, which run's plan a recorded exit needs, and why a run would refuse. It needs no plans file.
- **Built, not run on f3:** `hfs-fence broker-end -store DIR -copy DIR -plans FILE -apply`; without `-apply` it does nothing. It does steps 1, 2 and 4 and calls `EndExpiredOf` for each guest with an open operation that it can end, until there is none.
  It ends what is over without a recorded exit. **A recorded exit without a stored proof it never touches**, because it has no Authorizer that could say yes, and a run would lose its proof: the 120 s of an exit
  count from the start of each broker, and only a call about its guest can end it. If there is nothing that it can end, it takes no lock and opens no key. It looks at the clock, the records and the plans again before and after each round.
- **What ended is always printed**, also beside an error. What a look refuses stays open, but **a call itself may end an operation early:** if the clock goes back, below the start of the operation, between the look and the
  call, the broker ends it UNKNOWN before its 120 s. That end is final and harmless: this command can end such an operation only UNKNOWN, and a new request can still prove the end of the guest. If a call about
  one guest fails, the run leaves that guest alone from then on and goes on with the others. It exits with 0 only if nothing is open and nothing is wrong.
- **Not in it:** the flag of step 1 for records from a clock that was ahead. Until it is built such a guest waits until the time has caught up. That is the safe side.
- Such an exit stays on purpose, and its guest stays down, until `broker-run` has its documents.
- **An exit whose proof is stored it completes** (decided 2026-12-24 under the owner's delegation; the owner may override). A look had said yes before the proof was stored, only the last step is
  missing, and `EndExpired` does it without another look. It needs the exit's plan; without it the command refuses in step 2. *Stored* means exactly the bytes that the broker would sign
  (`OpenOperations`); any other proof does not count. If the bytes under its name are damaged, nothing ends and nothing is written ([damaged proof](../Fence-store.md#record-checks)).
- Its `Executor` answers an error to `Stop` and `Observe`, and the command never makes the one of the local helper. It has no `Submit`, no grant and no request file.
- **The plans file** is strict JSON, root's and writable by nobody else: `{"plans":[{"run":UUID,"recovery":UUID,"form":1,"plan_sha256":HEX,"targets":[{"vm":UUID,"collateral":[{"kind":"mount","subject":UUID}]}]}]}`.
  A plan of form 2 has `"plan_object":{"kind":2,"length":N,"sha256":HEX}` in place of `plan_sha256`. Kinds are `sequencer`, `partner`, `replica`, `etcd`, `mount` and `workload`. `hfs-fence plan` writes one for one run and one attempt.
- Tests (`end_test.go`), with fakes and real files: no call reaches the executor at any step of any operation; a clock not
  synchronized, behind the records, or set back during the run; a kill at each write; two runs at once; a guard that waits meanwhile; a recorded exit, also one that
  comes between step 2 and the lock, is still there afterwards; one with a stored proof is completed without a look; a lost plan; another allowlist; records that contradict each other.
- It proves the start, the lock and the end of a run. It proves nothing about a stop.

**Decided 2026-12-24 by the owner:** (a) no service and no start at boot, so after a reboot of f3 a person has to run it before a guest with an
open operation starts; (b) how long to wait in step 3: without limit; (c) a clock that the kernel does not call synchronized: refuse, with no flag for that. The price:
without a time source on f3 a guest with an open operation stays down.

## `broker-run`, as built

Built 2026-12-31, `internal/fencebroker/brokerrun`. Off by default: without `-apply` it does nothing, and without `-approvals` it stops no guest. Tried over the real helper on a simulated host, and in takeovers of VMs with the
way to the guests of the test. *Decided under the owner's delegation, the safest default each time; the owner may override.*

`hfs-fence broker-run -store DIR -copy DIR -plans FILE -enrolment FILE -inventory FILE -cluster FILE -calls DIR [-approvals DIR] [-end-unproven OPERATION] -apply`

1. **One run answers every ask that lies in `CALLS/ask`** and has no answer, ends what is open as above, and ends. A request that stays open ends the round, so no other guest is stopped beside it. With nothing asked and nothing open it takes no lock and reads no key. Each
   file and folder is root's and writable by nobody else, as are the directories above it.
2. **The plan** comes from `hfs-fence plan -run UUID -attempt UUID -allowlist FILE -inventory FILE -cluster FILE -out FILE`. It names each enrolled guest with all that the inventory finds there, and prints that for the person who
   approves. Its `plan_sha256` is the digest of just that, and `broker-run` refuses a plans file in which the two do not fit: make another plan and another approval, never edit it. So an approval is for these guests with these roles, and an inventory that finds more later is refused. A guest in the plan is no guest that may be stopped: that takes the approval.
3. **The approval is the very file that the person wrote for the node** (`approval/ATTEMPT-NUMBER`), and **a person brings it** into `-approvals`, never the script that carries the asks. The request names its digest, length and number. The
   Authorizer reads the file anew at each look and wants the same attempt, run, plan and launch in it. **One number of an attempt is for one request**, whatever became of that and whatever the file says now: the requests in the store
   tell, so another run knows it too. To take an approval back, take the file away: nothing more is sent then.
4. **What a person can still bring is waited for or left; what the broker or the host says is an answer.** A missing approval or inventory: the run waits without the lock, says for what, and goes on when it is there. A request or a run that the plans
   file does not have, no `-approvals`, an inventory that is missing for a question: the ask stays without an answer and the run names it at its end. A refusal is written as an answer, and the node goes on in its own way.
   A request that was accepted and not ended is never answered with an error, as that would say that nothing is under way: the next run goes on with it. If the broker cannot go on with it for another reason than a refused look, this run leaves its guest alone and ends.
5. **Before a new request is recorded** it asks the host whether the launch guard is closed at **every** enrolled guest, and has the launch watched (`arm`). If nobody watches it and nobody saw its end, a stop would prove nothing: it refuses, and
   the guest runs on. So a guest that ended by itself before the first run is proven only by its [next start](04-rc14-rc15-rc04-accept-loss.md#a-later-start-of-the-guest).
6. **A recorded exit whose documents went away** after the stop is kept as step 3 says, also one of this very run: it gives the lock back and waits, and each new broker process begins the 120 s anew. An inventory that **is** there and finds a role that the plan does not have is no missing document: the exit then ends `UNKNOWN` after 120 s. `-end-unproven` with the 16 digits that
   `broker-show` prints gives up that one, if its exit is recorded without a proof: it ends `UNKNOWN` after 120 s, unless the documents are there after all.
7. **The exit code** is 0 only if nothing is open, each ask is answered, and no answer is an error or `UNKNOWN`. *No stop is recorded* is an ordinary answer.
8. It is ended by Ctrl-C or killed at any time: the next run goes on. While it holds the lock no guest starts.

**The enrolment** is that of `preflight`, of this boot of the guest that is to be stopped, and it must make the very allowlist of the store. After each start of a guest it has to be made again; without that the stop is refused.

**Not in it:** the flag for a store whose clock was ahead; more than one inventory, so an exit of an earlier run is finished with the files of that run first; form 2 of a request.
**Before a real host** nothing of this part is left to build; [what is open](#c3-at-the-node).

**How the asks travel.** As root on the host, before each run, with `FENCE` of the controller's node; the approval is not among them:

```sh
d=$(mktemp -d CALLS/new.XXXXXX)
ssh NODE 'cd FENCE/ask && set -- $(ls) && [ $# -gt 0 ] && exec tar -cf - "$@"' | tar -xof - -C "$d" && mv -n "$d"/* CALLS/ask/
rm -r "$d"
hfs-fence broker-run ... -apply
```

Nothing asked is an error of `tar`, and changes nothing. The folder between keeps an ask that was cut on its way out of `ask`; one that is half written at the node has a name that `ls` does not show. And back, for each file in `CALLS/answer` that the node does not have: write it into `FENCE/answer` under a name that begins with `.new-`, as the user of the daemon with mode 0600, and rename it. The node takes a file only by its whole name. A run
answers all that is there in seconds, but for a stop. Asks of an attempt that is over go from `CALLS/ask` by hand, before the next run: **a request that lies there still counts if its approval does.**

## `grant`, as built

Built 2026-12-31, `internal/fencebroker/grantrun`. A guest that the broker stopped starts again [only under a grant](../Fence-store.md#launch-guard). Off by default: without `-approval` and `-apply` the command only shows. Tried over the files of a simulated host, and in takeovers of VMs, where the
old owner comes back by it. *Decided under the owner's delegation, the safest default each time; the owner may override.*

`hfs-fence grant -store DIR -copy DIR [-approval FILE -apply]`, as root on the host

1. **Without an approval it says of each enrolled guest** whether it needs a grant, whether one stands, and what an approval has to say. It takes no lock and writes nothing.
2. **The approval is a file that a person writes:** `{"version":1,"id":UUID,"over":{"vm":UUID,"node":UUID,"incarnation":UUID,"launch":UUID},"without_proof":false,"by":"NAME"}`. The command prints it with a fresh `id` and an empty `by`, which is refused: so nobody approves by a copy alone.
   It is root's and writable by nobody else, as are the directories above it. **`over` is the newest launch of the guest, and the person says with it that it does not run any more.** The command asks the host too, by the helper's `inspect`, and refuses unless the guest is `Stopped`,
   with no process that names it and no context in the kernel. *Why:* a grant for a guest that runs would take the proof of its next stop away, the recorded stop too, until the guest has started in the granted launch.
3. **One file is for one grant,** and one grant for one launch, whose identities the command draws. The same file again, as after a kill, shows the launch that was granted, until that one was started; from then on it is refused as used. The guard takes that one launch [again in the same boot of the host](../Fence-store.md#limits), also without this command. A second approval is refused while a grant stands that was not started.
   An approval of before a later start names an old launch, and is refused.
   **Keep the file:** the audit has only its SHA-256 and no name.
4. **It starts nothing.** It prints the line of `hfs-fence launch` for exactly that launch, which also [tells the guest](#how-a-guest-learns-its-launch), and for a guest without that service the [launch file](#the-join-record-at-the-nodes) itself.
5. **The end of the launch that was stopped last has to be proven.** If it is not, because its stop ended `UNKNOWN`, the way is another stop request, by a takeover. `"without_proof":true` gives that proof up, by the name in the file ([`GiveUpProof`](../Fence-store.md#looks-and-ends)). It is refused if the proof
   is there, and wanted also if somebody gave it up before. The look names each launch that was stopped without a proof. A takeover that still needs the proof then waits until the guard has started the guest in the new launch, as [that start is a proof too](04-rc14-rc15-rc04-accept-loss.md#a-later-start-of-the-guest).
6. **It refuses while an operation of any guest is open** (`broker-run` or `broker-end` first), for a clock that is not synchronized or behind the records, and for records of this guest that contradict each other. The broker in it can stop nothing and ask nothing.
7. **When:** behind the end of the takeover that stopped the guest, and never ahead, for a stop that is still to come. A grant behind the stop costs a node that has not yet taken the proof only the first one: it has to ask for the recorded stop. For a guest that ended by itself, a grant takes both away: a takeover
   that needs that end waits until the guest has started again.
8. **A kill between the store and its copy** is an incident until [a person finishes that write](../../lab/Fence-store.md#incident). Then the same approval grants another launch; the one before never was allowed.

**What it cannot see:** whether the name is that of a person; and a guest that ended by itself and was never fenced needs no grant at all.

## How a guest learns its launch

Built 2026-12-31 (mb5), `internal/fencebroker/handin`. The [launch file](#the-join-record-at-the-nodes) of a guest is made at each of its boots, by nobody's hand. Off by default twice: the [launch guard](../Fence-store.md#launch-guard) is off, and so is the service in the guest.
*Decided under the owner's delegation, the safest default each time; the owner may override.*

1. **The host.** The [permit file](../Fence-store.md#closing-the-open-paths) that `hfs-fence launch` makes for one start, and that bhyve reads as a configuration file, has two lines: `system.serial_number=INCARNATION.LAUNCH` and `system.sku=VM.NODE`, each UUID as 32 hex digits.
   bhyve puts both into the firmware tables (SMBIOS) of the machine that it makes.
2. **The guest.** The rc service `homelabfs_launch` of the [package](../../Packaging-and-rollout.md#boot-order-and-refusal) (`homelabfs_launch_enable=NO`) runs `homelabfs guest-launch --out FILE` before `homelabfs`, as root: it reads the tables and writes the file, by default `/var/db/homelabfs-guest/launch`, in a tmpfs that it mounts there.
   The directory has to be root's, writable by nobody else, and in memory; the service mounts only over an empty one.
3. **If the tables name no launch, there is no file,** and the service removes an old one before anything else. That is so after a start by hand, also with an empty permit, after one with the guard off, and with half a text or two different ones, **and if the text is for another machine**: the VM in it has to be the UUID in the same tables. A daemon with the key `all_origin_takeover_guest_launch` does not start then.
4. **It permits nothing.** Whether a guest may start is decided before the permit is written, by the records alone, and a fenced guest gets none without its [grant](#grant-as-built). The text comes with the machine and is on no disk, so a snapshot or a restored disk of a guest does not carry the launch of another start.
   A `vm clone` of a guest has the options of the first one, with its permit, but a UUID of its own: started beside that permit it finds the launch of another machine, and gets no file. The proof of a stop could not see such a clone.
   So this is stricter than the file by hand: that one could be of another start.
5. **What it changes:** if a guard is killed and its permit stays, a start by hand with it is a second run of the *same* launch, and now that guest knows its launch too. Before, its daemon would not have started. No proof is given meanwhile: `arm`, `stop` and `observe` refuse beside a permit, and the next guard removes it first.
   It is the case of [one grant that starts its launch again](../Fence-store.md#limits).
6. **What stays open:** root who copies the configuration of a guest by hand **with its UUID** and starts it under another name beside that permit. Nobody may do that, [as with any start by hand](../Fence-store.md#closing-the-open-paths).

**Not in it:** a guest that boots by UEFI (its tables lie elsewhere: no file), and one that is not FreeBSD. The daemon of a guest that comes back [is still started by a person](21-a-node-that-comes-back.md#the-return).

Shown: FreeBSD 15.1's bhyve reads the two lines (`config.dump`); in a VM under QEMU, with the same tables, the service writes the file at the boot behind a grant, and at a start that names no node it writes none; the guests of the takeover tests read theirs by the command.
**Not shown:** a guest of bhyve. That its tables lie where the command looks is from the sources of releng/15.1. The [runbook](../../lab/Runbooks/06-takeover.md) looks at it before anything else depends on it.

## Who writes the inventory

Built 2026-12-31 (mb5). The broker's [inventory](../Fence-store.md#collateral-inventory) comes from two commands, and a person who runs both. Neither changes anything
that runs, and the broker trusts neither: it holds the document to all its rules at each look. Tried in VMs, with a broker of a test around it.

1. **In each guest, while all its daemons run:** `homelabfs fence-statement --config FILE... --by NAME --nothing-else >NEW-FILE`, as the user of the daemons (an old name would lose the old statement if the command refuses). Name the
   configuration of **every** daemon there, also of one that is off, and by `--view`, `--etcd-member` and `--workload` what else runs there. If `all_origin_etcd_endpoints` has an address of this guest, it asks for `--etcd-member`.
   `--nothing-else` is your word for the rest. Do it again after **each** start of a guest, for that guest: a new launch makes its old statement useless for a stop of it. The daemon need not run then.
   Do it again also after a change of a configuration, the cluster file, a mount or a member of etcd: nothing notices an old statement of a guest that is not the one to be stopped.
2. **Bring the statements to the host at once,** with a copy of the static cluster file, and try step 3 with any run and `-out` to a name that you throw away: what only the host can refuse
   (two persons, one view in two guests, another cluster file) has to come out now. When a takeover needs them, the guest is gone.
3. **On the host, for one run:** `hfs-fence inventory -run UUID -allowlist FILE -cluster FILE -statement FILE... -out FILE`, one statement for each enrolled guest. It prints the
   SHA-256, which the audit of each stop names. It never replaces a file, so take a new name. No path may contain the name of a guest: the helper would count
   the command as that guest. It runs as root, and takes each input, by its absolute path, only if it is root's and nobody else can write to it or to a directory above it (so not under `/tmp`).

**What `fence-statement` compares,** and refuses if it differs:

- the launch that the host handed in (`all_origin_takeover_guest_launch`): one node and one launch for all configurations, and the one that each running daemon started with;
- the static cluster file: the same bytes for all, and what each running daemon loaded (`takeover.loaded` in `replication-lag`). A daemon that runs and does not say it refuses the statement. Only one without the lock of its `normal-journal` counts as off, and none starts in the moment of that look;
- the volume of the daemon that has the `control_dir` of a configuration;
- the volumes of this node in the policy of etcd: one without a configuration on the command line refuses. So etcd has to answer. The other way round is allowed, as a volume counts from its configuration on.

A daemon with `all_origin` but without `all_origin_takeover` refuses, as nothing says then which launch it is in. A daemon without `all_origin` is taken as `own_volumes`, by its
configuration alone.

**What `hfs-fence inventory` checks:** all that the broker asks of the document itself, for a stop of any of the guests. So the broker can later refuse it only
for the request (another run, launch, volume or view), or for a file that changed. One person has to answer for all statements.

**What stays with the person:** that no daemon was left out which etcd does not know, that nothing starts after the statement, and that the file is that of now. A statement has no time in it. An
older one of the same launch is believed.

## C3 at the node

T10 of `ad5`, built 2026-12-30, off without [two keys](19-the-successor.md#the-keys-of-a-whole-takeover): `internal/recovery/exclusion`, with a stored place in
`participant` (`ask_broker.go`, `floor_store.go`) and its side of the controller in `takeover/exclude.go`. It enforces the
[duties 1 to 6](../../design/Takeover-in-the-daemon.md#what-the-node-owes-the-brokers-answers) of the node.
*Decided under the owner's delegation, the safest default each time; the owner may override.*

1. **Only what the broker signed closes a launch that did not answer.** There is no way round it: no force, no word of a person that a guest is off, no timeout. A broker that is away, silent or refuses is `WAITING(close:<node>)`, and a stop that nobody approved `WAITING(approval:<node>)`.
2. **The recorded stop is asked for first,** for every guest launch, in the first attempt too: it stops nothing. The same question takes a [later start by the launch guard](04-rc14-rc15-rc04-accept-loss.md#a-later-start-of-the-guest) for the end, and at a cold start a restart of the host. A stop is ordered only if the broker itself says that it has neither of this launch. Silence never says that. That word stands until the next question: so the status names the approval that is waited for all the time, and one that is written counts at once.
3. **Bytes first.** A question and a request are each a record in the log of the asks before they leave, and what the broker signed is one before it counts. A nonce that any attempt in that log used is refused. A question gets one answer, and only the last one about a launch can get it. A question is asked with the same bytes only while it [still lies there](#the-calls-as-files) or surely never left; else another one is asked, more and more slowly (30 s to 1 h, 1024 for a launch in one attempt; at [`I5`](19-the-successor.md#i5-and-v1) without that end, as no new command would ask for it). A request is sent again as it is until the broker says how it ended. **Behind a refusal** by the broker (`ErrRefused`, `ErrGuard`) the recorded stop is asked for too, as a person may have had the launch stopped meanwhile. Behind no answer it is not: the request may be under way, and the question would [take its place](#the-calls-as-files). No refusal leads to another request. A broker that cannot read the form of a question is [asked for less](04-rc14-rc15-rc04-accept-loss.md#a-later-start-of-the-guest) at once.
4. **A further INTENT for each request.** Whether a stop is needed is known only after the question, so the first INTENT of `C3` may name no bytes. A request is stored in one call of the step, the INTENT that names it and all before it is synced, and only a later call sends it. A question is in no INTENT: it has no effect.
5. **After `UNKNOWN`,** the broker's own word, comes the question again, and then a request with a new nonce and an approval of its own. The approval of the stop before is refused.
6. **The pair is never stopped.** A stop is only ever ordered for the node outside the pair. An old launch of B or C is closed by the answer to that question alone, and such launches come first, so that A is not stopped for an attempt that cannot go on. **An old launch that ran in the very guest in which the pair lives** is closed [by the word of the later daemon there](21-a-node-that-comes-back.md#a-daemon-that-was-started-again-in-its-guest); without it the attempt waits for a new command. If B's or C's own launch has no join record, nobody is stopped.
7. **Two launches of one guest** are proven each for itself. A later start by the guard proves the first, and then the last one can be stopped. If nothing proves either, as with an older guard, only one can still run, and nobody can show how the other one ended: no stop is ordered. If the end of the first is proven, its own request, whose answer was lost, is not open any more, and the second one gets a request of its own.
8. **Which launches there were** comes from the [join records](#the-join-record-at-the-nodes) of both nodes of the pair and the creators of the frames in the own journals. One that cannot be read, A or B without a record, or a creator without one is an error, and `C3` and `C4` wait with `discovery`, as they do for a launch that a node told of and no record has. Such a launch held every later attempt; once its record is there, `C3` covers it. `C4` keeps each launch that the records named once like one that a node told of: a later reading without it is `discovery` too, also for the next attempt. A **stale** record says that a daemon runs in a guest launch that ended. So a recorded stop is no proof while it names another launch of that guest which no record has. That launch has to be over too: `C3` asks the broker about it, and at the node outside the pair it orders its stop, with an approval of its own (`exclusion/next.go`). Then both are over, in whichever the daemon ran. *Why:* a guest of A that starts again behind the close gets no record any more (`JOINS_CLOSED`), and the wait for one had no end. In the guest of a node of the pair nothing is stopped: `discovery`, until its daemon has the record.
9. **An attestation** counts if the request in it is byte for byte the stored one, it is signed by the key of the own allowlist, its guard is current at the first check (the broker is asked) and it is not below the floor. If the guard went on since, nobody says in time that it did not, or it is of no higher revision than the floor, a recorded stop is asked for instead, against the same floor: an attestation has no history, so at the revision of the floor it can be true and cannot show it. That happens behind a stop that ended `UNKNOWN`, as the next one of that launch revokes nothing anew. `C4` checks the bytes again and asks nobody: the question before `V1` is T12's.
10. **The floor** is kept as the very bytes that the broker signed, for each guest, in `fence-floor-v1/<cluster>/<vm>/` of the control root and so outside the attempts. It is synced at **both nodes of the pair** before a proof counts, and the higher of their two is used. Any two pairs of three nodes have a node in common, so the next attempt finds it.
11. **A lost floor** is `WAITING(floor-lost:<node>)`: never written, damaged, or signed by another key. It can be taken only from **both** other nodes, the higher one (`FloorStore.Settle`), or from one if [a person calls the other one gone](21-a-node-that-comes-back.md#a-lost-floor-and-a-new-key-of-the-broker), and never over damage, which a person moves away first. For a guest that is new to all three, a person says so once ([how](#the-join-record-at-the-nodes)). A node that does not say its floor is `floor-unknown:<node>`, two that contradict each other `floor-conflict:<node>`. **A floor of form 1 or 2** (an answer [by a restart of the host](04-rc14-rc15-rc04-accept-loss.md#the-host-boot-route-as-built), and every answer to a `C3` since the later start) needs a build that knows it: an older one calls it lost too, and nothing is. Then put the newer build back, and move no file away.

**What it cannot see.** A floor directory that was put back whole to an earlier state, at every node of the next pair that had the floor: one node is enough if the other one of that pair never had it. A view that the broker's inventory has in A and no record names: it ends with the guest, but it gets no record of its close, and the next attempt's recorded stop is refused for it. A request that the broker refuses for good, of a launch that nothing proves over, stays open: the attempt waits, and a person gives a new command.

**A launch that is open behind `C3`,** as when the guest of A was started again between its proof and `C4`: `C3` is over for its node, and nobody asks about it any more. `C4` then waits with `WAITING(open-after-C3:<node>)` and names the launch, and a person gives a new command. It is a name of its own, as a broker that answers does not end this wait. `C3` has one too, `WAITING(new-command:<node>)`: the broker was asked 1024 times about the launch, or the launch ran in the guest in which the pair lives and its node does not call it over. For both the status says in `needs` what a person does; for every other wait it says that the attempt tries again by itself.

**A guest that ended by itself, before anybody had its end recorded,** is proven by its [next start through the launch guard](04-rc14-rc15-rc04-accept-loss.md#a-later-start-of-the-guest) in the same boot of the host. So it is the last launch that cannot be proven, until the guest is started again; one whose next start an older guard made or nobody recorded; and, without `--cold`, one of an earlier boot. Each takeover waits for those. The look before `D3` asks no broker, so the operator says it with `--stops-recorded`; [`broker-show`](../../lab/Fence-store.md#what-is-open) tells for each guest what is recorded of that.

Shown, with the broker's state machine and signatures over a host that only pretends to run guests: a living A, the next attempt, `UNKNOWN`, lost, late and doubled replies, each wrong field and key, stores that were put back, and a write that fails or a power cut at each write from the question to the records of the closes. **Not shown:** a real broker process or guest.

**Open before a daemon can use it.** The host's side of the [keys](19-the-successor.md#the-keys-of-a-whole-takeover): what serves the questions; the barrier close of a view at a node that lives, which `C3` does not do: such a view waits.

**Open after [the review of T10](../../reviews/REVIEW-ad5-t10.md),** by its numbers. 1, 4, 5, 7, 8 and 9 are cured, and `K1` to `K5` of [the review of the cures](../../reviews/REVIEW-ad5-t10.md#the-cures).

| # | What is missing | Due |
| --- | --- | --- |
| 2 | A view that A opened after the request was stored blocks every later takeover: the rule of the [recorded stop](../Fence-store.md#recorded-stop) for more or fewer views, and no first send of a request that lacks a view | before a view is in a join record |
| 3 | A daemon that was started again in its guest [closes the one before](21-a-node-that-comes-back.md#a-daemon-that-was-started-again-in-its-guest). A guest that ended unseen is proven by its [next start by the guard](04-rc14-rc15-rc04-accept-loss.md#a-later-start-of-the-guest) **in another launch**: if it was fenced before, that takes new identities and a grant for them, as a second start under the standing grant proves nothing | cured 2026-12-31 |
| 6 | A person [settles a lost floor from one node](21-a-node-that-comes-back.md#a-lost-floor-and-a-new-key-of-the-broker) and names the other one as gone; an order for a new key of the broker | cured 2026-12-31 |
| 10 | At the node [cured](19-the-successor.md#the-keys-of-a-whole-takeover): a file for one attempt, launch and number. The broker's `Authorizer` [checks the same bytes](#broker-run-as-built) | cured 2026-12-31 |

### The calls as files

`internal/recovery/exclusion/brokerfiles`: the controller's node puts `ask/<kind>-<32 hex>` into the directory of [its key](19-the-successor.md#the-keys-of-a-whole-takeover), a person or a script carries it to the broker's host, where `brokerfiles.Serve` answers it by a broker, and carries back `answer/<the same name>`.

- **A question or a request stays until its answer is there.** The call of the node ends after one minute or three, the ask does not: the next try has the same bytes, finds it, and takes what came meanwhile (`ErrStillAsked`). So the carrier may take hours. One of the two is open at a time, so another one removes it.
- **Only whether a guard still stands** is asked anew by each call, for one minute, as an old word about it means nothing. Whoever carries more slowly than that brings the recorded stop instead: `C3` asks for it when nobody says that the guard stands, and keeps the attestation meanwhile.
- **The name is random, and it is in the ask.** The answer names the digest of the ask. So an answer that is carried twice, or under another name, counts for nothing else, also between two asks about one guard. An answer that says *the host could not* ends that ask, and the same call gets a new name: whoever keeps the old answer at the host cannot stop it.
- **`ErrNotSent` is said only if no call of this launch ever gave these bytes a name,** and then the nonce is used again.
- **A new launch of the daemon, and the end of an attempt, remove all that lies there.** The next attempt has other bytes, and a request that is carried after its attempt would stop a guest for nothing. What was carried already nobody can take back.

## The join record at the nodes

Built 2026-12-30 (`ad5` T12) and off without the [two keys](19-the-successor.md#the-keys-of-a-whole-takeover), which set `TakeoverOptions.Fence`. `normalnode/takeover_joins.go` writes and brings the records, `takeover_fence_config.go` fills the fields of `exclusion.Config`, `participant/join_store.go` keeps them, `exclusion/guest_file.go` reads the launch of the guest.
It is the record that [part 8](08-rc01-close-and-notes.md#t2-launch-join) asks for. *Decided under the owner's delegation, the safest default each time; the owner may override.*

1. **What it says.** The hash of the authority, the daemon launch, the guest launch in full (VM, node, incarnation, launch) and the serving generation. That is the incarnation of the daemon itself: it is fixed before any right, no other launch has it, and it ends with the launch. Views it has none, as nothing is mounted yet when it is written: a node with a mounted front end refuses the option (finding 2). The [lab's NFS export](../../design/Lab-mount.md#over-a-takeover) is allowed with its key: it runs inside the daemon and asks A for each answer, so it ends with the launch and needs no close of its own.
2. **One for each authority.** Under a successor the same launch has other rights, so it joins again before `V1` installs. A launch of before an authority needs no close under it.
3. **Where.** Synced first at the node itself, in `fence-join-v1/<cluster>/<authority>/<node>-<incarnation>.hfsnjoi` of its control root, then at **one other node** of the authority. A controller is at B or C and reads both, and both live. A launch of A is at the one of them that has it; one of B or C is at its own node, and its copy is the record outside of the guest. To ask for both others would let one node that is away keep a restarted C out. The slower one gets its copy too, if it answers in time; nobody waits for that. A [fourth node](../../design/Fourth-node.md#slice-3b), which keeps no copy, needs two of the three that do.
4. **Before a right.** Every install asks for it, whoever makes it, at the door where a stopped gate is looked for too. A node that waits is held with [`JOIN_RECORD`](15-the-status-of-a-takeover.md) and tries again by itself. It writes its record also while something else holds it, as it can take part in a takeover then. At a start the listener is not open yet, so the first install comes with the first try behind it.
5. **What is no record.** Two that differ for one launch, or a damaged file, are an error for their authority, never *none*. A node takes a record only from the launch that it is about, under the authority of the message, and only for a guest of its own allowlist: any other one would stop every later takeover.
6. **Behind `C1` no new launch of the lost node joins** (`JOINS_CLOSED`), nor of a fourth one. A node refuses a new record of the sequencer's node under an authority that it promised to end, or that is before the activation that it keeps. It looks at that while nobody can read the records. So whoever reads both nodes behind `C1`, as `C3`, `C4`, the look before `I4` and `I5` do, has every launch of A that can ever have a right: a record that was on its way at `C1` was synced before the reading, or is refused. A new launch of A stays held and is not waited for. A record that is there is confirmed again.
   - **B and C still let each other's new launches in.** One of them ends the attempt anyway, and a later attempt needs the record of the new C.
   - **A launch of A with a session and no record** is not told to a controller by a node that is closed to it, as every attempt would wait for that record for good. One that a node told of before its promise is let in later, for the same reason. This is a second line: the daemon takes no session of a later launch of A at all, as the authority names the one that has its rights (`TestALaterAIsNotSeen`).
   - **Where B is replaced and A stays,** the lost node is B, and the same holds for its launches, behind the promise of A and of C ([part 23](23-a-new-partner.md#who-joins-behind-c1)).
   - Under the successor the launch joins like any other: that has another hash.
7. **The launch of the guest** is a file of strict JSON, `{"version":1,"vm":UUID,"node":UUID,"incarnation":UUID,"launch":UUID}`, at most 1 KiB, writable by nobody but its owner, and for this node. It is [made at each start of the guest](#how-a-guest-learns-its-launch), for that start. The daemon cannot see whether it was, so its path must never be on a disk that stays with the guest.
8. **`Config.Runs`** are the records of the own node and of the other one of the pair. One that cannot be read is an error. The lost node is not asked.
9. **`Config.Creators`** are the launches in the headers of all frames of the authority here. It goes on where the looks for a plan and `D1` stopped, so it reads each frame once in an hour. Frames that a release took are not seen: this is the second look, and the records are the first.
10. **`Config.Floors`** are the own floors, and those of the other node by messages, with the same errors. What comes counts only by the signature of the broker, and can only raise a floor.
11. **A guest that is new to all three.** `Node.TakeoverSettleFloors` gives a node its first floor of each guest that has none here. It asks both other nodes, and both have to answer, but for [one that a person calls gone](21-a-node-that-comes-back.md#a-lost-floor-and-a-new-key-of-the-broker). If both have one it takes the higher. If one has none, that is an error unless the caller brings a person's word that the guest is new; and the word is refused if any node has a floor that the broker signed. It is for the command [`takeover-floors`](19-the-successor.md#the-keys-of-a-whole-takeover), at each of the three nodes once. No start does it: a control root that was taken away looks the same as a new one.

**The messages** are kinds 56 `FenceAsk` and 57 `FenceSaid` on the [takeover session](12-participant-messages.md#the-takeover-session), which no other session carries.

| Kind | Body |
| --- | --- |
| 56 `FenceAsk` | `Ask uuid`; `What u8`: 1 keep this join record, 2 the records of the authority in the header, 3 the floor of a guest, 4 keep this floor, 5 the launches before this one in its guest that are over; `VM ?uuid`, with 3 and 4; `Bytes` (max 524,288), with 1 and 4 |
| 57 `FenceSaid` | `Ask uuid`; `State u8`: 1 told, 2 refused, 3 not said, 4 the floor is lost, 5 there never was one, 6 it contradicts what is here; `By Launch`, the sender; `Bytes` (max 524,288), with 1; `Detail string` (max 128), with 3 to 6 |

They need no attempt and pass by the door of the steps: a node joins before anybody asked for a takeover. A node that the authority here does not admit is refused. One ask at a time is at the stores, so beside a disk that hangs each other one ends in its time. A node without the option says so, and an older build ends the session: for both the node that joins is held, with that text. `D1` names an older build before anything is closed, as these asks count as number 14 of [`Asks`](18-building-the-controller.md#9c-what-a-node-says-for-d1-and-d5).

**What it cannot do.** A launch that had rights before the option was set has no record and holds its authority: the option may only be set on a cluster that is formed with it. If the control root of B or C is lost, so are the records that only it had of A; `C3` then waits if A, or a creator of a frame, has none, and does not see any other one. 1,024 launches under one authority fit, and no record is ever removed.

Shown, with three nodes over TCP in one process: no install before one other node has the record, whichever that is; a peer that is away, older, without the option, with another allowlist or with a differing record; a restart; both nodes of the pair with A gone; a launch of A behind the promises; the floors and their first word; a power cut and a failed write at each operation on the disk. A whole takeover with these records in three daemons: [part 19](19-the-successor.md#the-keys-of-a-whole-takeover). **Not shown:** a guest of a real host.
