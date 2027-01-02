# Ownership, fencing and takeover, part 15: the status of a takeover at a node

> **What:** what a node with `all_origin_takeover` shows a person of a takeover, and what that person does (task `ad5`, T6 slice 6h, T3 and T9 slice 9e; C15, C30, C41, C43, C46, C49, C55, C60).
> **When:** before changing `replication-lag.not_installed`, `replication-lag.takeover` or `takeover-plan`, and in an outage.
> **Sections:** Why a node holds; An answer that cannot be read; Attempts; The controller of this node; A stopped node that serves; What a refusal needs; What ends an uncertain write; The plan of a takeover. This summary is not normative; the text below decides.

*Decided 2026-12-25 under the owner's delegation; the owner may override.*

**The status opens nothing, ends no attempt and starts none, and no program decides by it.** It waits for no etcd: what it says of that is what a reader in the background saw last. **Nor does it wait for an answer that is being stored** (C64): what it shows of the answer store has a lock of its own, which is held over no call to the disk. While a disk hangs in an answer, the attempt is there with what was stopped and is not answered. **It can still wait for an install** (C68): that holds the lock of the installed authority while it releases the old roles, and that waits for a publication that runs, so for its sync. Beside a disk that hangs there, the log is what is left.

## Why a node holds

`not_installed` has one `reason`, the one that decides, with its `error`. **`also` has each other thing that holds the node** at the same time, with a reason and an error of its own, so that no error hides behind the first 120 bytes of another (C30). `needs` says what a person does:

| Reason | What ends it |
| --- | --- |
| `NO_AUTHORITY` | The authority file at `all_origin_authority`. The node looks again by itself |
| `AUTHORITY_FILE` | A readable authority file of this cluster. The node looks again by itself |
| `CLOSED` | Only a successor of this authority. No restart, no grant. Never edit or remove the promise file |
| `RETIRED` | Only the authority that the loss record made way for |
| `GATES_STOPPED` | The node **answered** a step, and the answer is on its disk: [only a successor](12-participant-messages.md#a-stored-answer-holds-the-node). A restart opens nothing |
| `GATES_STOPPED_UNANSWERED` | This launch stopped the gates and **stored no answer** (C41). If the attempt goes on, its controller asks again: wait. If it is given up, **a restart of this daemon** ends it, unless the step was a `C1` or `C2`: they keep the promise first, and if that is on the disk the next start says `CLOSED` (C72). The controller's own daemon is not restarted while its attempt runs |
| `ANSWER_UNREADABLE` | If the error says *newer format*: **the newer build again.** Nothing is broken, and no copy is put back. Else that one file from a copy that has it, never the directory, then a restart. Never remove it: that opens gates that an answer may have stopped. [What else there is](#an-answer-that-cannot-be-read) |
| `BEING_ASKED` | Nothing. It passes |
| `BEING_INSTALLED` | Nothing. Another install, that of a transition, has the door at this moment |
| `QUARANTINED` | A person looks. Keep every file of the promise store. **Only if the error calls a file damaged:** that one from a copy, then a restart. If the grant in etcd or the node's own stream contradicts the floor, every file is whole, and an older one that is put back loses a promise |
| `STORE_FAILED` | A write of the promise store or of the answers has an uncertain end. See to the disk **and keep it**, then **restart this daemon**: only a new start finds out what is there. Beside a step, a startup floor or an install that hangs at that disk it ends without closing anything, after 20 s at the latest, and its log names it (C68, C78). If it has not ended after a minute, it hangs in closing its files: kill this daemon, no guest and no host. [That is a crash, and safe](16-the-steps-at-a-serving-node.md#an-ask-and-its-time) |
| `FOREIGN_GENERATION` | `all_origin_promise_generation` and the authority file name the same recovery generation. Correct the one that is wrong; never the store |
| `EARLIER_DATA` | The journal directory has data of another authority. Keep it. Only the authority that it belongs to, or one that follows it, takes it |
| `STARTUP_FLOOR` | By `floor`: `WAITING(coordination)` passes when etcd answers; `coordination-denied` needs this node's certificate or role put right; `coordination-unreadable` needs a person at the grant in etcd; `own-journal-unreadable`: an own journal is damaged, and an attempt was begun whose promise it [may have](13-building-the-messages.md#the-steps-of-t6). Keep the directory, put that one file back from a copy that has it, and restart; without one the node waits for a successor |
| `JOIN_RECORD` | One other node of the authority that runs, with this build and the settings of the fence broker: this launch has no right before that node has its [join record](11-broker-process.md#the-join-record-at-the-nodes). Then it passes. If the error names a file or another record of this launch, a person looks and keeps it. With `JOINS_CLOSED` in it nothing helps this authority: a takeover ends it, and the node comes back under the successor |
| `EMERGENCY` | The end of the emergency, by its own procedure, then a restart |
| `OTHER` | `error` and the log say what failed |

**A restart is said only where it helps.** One exception to each of them, which each text of the status names: the node of B, while A's disk cannot be read. [What B retained](14-the-rights-of-a-serving-node.md#bs-memory-of-transactions) is in its RAM only and goes with the launch.

**No restart makes a node A or B again** (C87, finding 85). An authority names the very launches of A and B. The next launch of such a node installs the same authority and has only the right to choose there, for which nobody asks it. So at the node of A or B every text that names a restart also says that the volume needs a successor in any case: the restart ends the stop of that daemon, and it is needed for what it finds out, but it brings no A back. Only at a node that was neither does it end the matter. That holds for a held node as for one that serves.

## An answer that cannot be read

C34. The node holds every authority, a successor too, for nobody knows what was answered, and about whom. **To remove the file is to say that nothing was answered: it opens the gates.** So a person has two ways, and else the node stays out. The other two nodes go on without it.

1. **The file from a copy** of this control directory, a snapshot or a replica, **that has this very file.** One from before it was written has no such file and is no copy: it opens the gates like removing it. Only the file is put back, never the whole directory: older promises beside newer answers, or the reverse, lose something that the node said. The bytes of an answer never change, so the same file is no other answer. Then restart the daemon.
2. **A successor that is proved.** The file's directory has the ID of its attempt. All of this must hold:
   - etcd still has the record `transitions/<attempt>`, and it lists the predecessors;
   - the volume is served by a later authority, whose install the other two nodes show in their status;
   - `all_origin_authority` of this node names that authority, and it is **none** of the listed predecessors, for a second takeover may have asked about the first one's successor.

   Then the gates that open are those of an authority which this node never installs again. Stop the daemon, take a snapshot of the control directory, **move the file out of it to a place where it is kept,** and start the daemon. If one of the three cannot be shown, this way is closed.

**This is an exception to a rule of [part 7](07-rc09-rc12-rc01-promise-store.md#stored-answers-and-record-codecs-t5),** *never remove, edit, move or replace an answer*, as the node would answer a key a second time. Here that harms nobody: the attempt is over, as its successor serves, and its controller keeps the first answer.

**That the launch which answered is over is not enough by itself.** Once the [exclusion](08-rc01-close-and-notes.md#t2-close-per-launch) of every launch of this node that may have answered is recorded in the attempt, the attempt counts on that and no longer on the answer, and a later launch is asked for itself. But nothing records an exclusion or shows one yet (T9, T12), so nobody can prove it today, and nobody goes this way.

A directory or a file of a **newer version** is not damaged: it needs the newer build. A promise file is [never edited or removed](12-participant-messages.md#the-registry-revision), whatever this section says.

## Attempts

`takeover.attempts` has a line for each attempt that stopped gates here, or whose answer cannot be read. A line is left out once an authority is installed that the attempt does not name: then a successor has opened the gates. At most four are shown, those about the authority of this node first and then the last that were asked for; `attempts_omitted` counts the rest.

| Field | From |
| --- | --- |
| `attempt`, `answered` (steps), `answered_by` (launches), `predecessors` | the answer store, so also after a restart. A damaged answer names only its attempt, and `unreadable` has the cause |
| `unanswered` | this launch stopped gates for it, and no answer about them is stored |
| `last_asked`, `silent_seconds` | the last request of **the attempt's controller** in this launch, by the monotonic clock. Without `last_asked`: not since this start, and the seconds count from it. Whoever else asks is in the log only |
| `controller`, `reservation` | etcd. `UNKNOWN` until a read is answered; then what the last answered read said, as of `etcd_read`, and `etcd_error` while the newer reads fail. The reservation is `THIS`, `OTHER` or `NONE`; if the attempt has several volumes, `THIS` only if all name it. The controller is `NONE` if etcd has no such attempt |
| `refused`, `refused_since`, `detail` | the last refusal by name, as for the controller, if the last request got one; since when it is the same without a break; its text, or the registry revision that this node keeps or has |
| `needs` | what a person does about it, for the refusals [below](#what-a-refusal-needs) |

**`marks`** are for a person:

- `NOBODY_ASKS`, only for an attempt about the authority of this node: no request for longer than ten minutes, or since the start if that is longer ago. The gates are stopped and nobody goes on.
- `NEEDS_OPERATOR(controller-restarted)`: etcd names an earlier launch of **this** node as the controller. That attempt [goes no further](12-participant-messages.md#gates-that-stay-stopped). It is shown as soon as etcd said who the controller is.

Only what this node has on its disk or in its RAM is shown. A controller whose own node was never asked has no line for its attempt here; `controller` shows it.

## The controller of this node

`takeover.controller` is there only with the [certificate of a controller](18-building-the-controller.md#9d-to-9f). It says what this node does as one, of the last attempt over its volume that began **here**, and waits for no disk and no etcd.

| Field | What it is |
| --- | --- |
| `state` | `NO_ATTEMPT`; `NEEDS_OPERATOR(attempt-unknown)`: one began here, and no log says more; `LOG_UNREADABLE`; `RUNNING(<step>)`; a wait or an end [by its name](18-building-the-controller.md#9b-the-controller-up-to-d5), as `WAITING(no-answer:<node>)` |
| `attempt`, `step`, `since` | `since` is when it came to this state and step, or when this launch first saw it. A wait that is tried again keeps it |
| `runs`, `over` | this process goes on with it by itself; nobody ever does. **With neither, nobody goes on until a command does** |
| `detail` | what was read or said behind a wait |
| `stopped` | every node that this controller stopped or may have, under this authority (rule 13). If one can be missing, as the logs of an attempt are gone or cannot be read, `needs` says so in every state |
| `reserved` | etcd has the reservation of an attempt under this authority, or may have it as its answer is not known. That alone [ends the etcd gate](08-rc01-close-and-notes.md#t2-detection) of every node, so an attempt that is over then needs a person, also without a node in `stopped` |
| `last_error`, `last_error_at` | the last call that failed, also if a later one went well |
| `directory` | the one damaged directory, below `control_dir`, only while the last call failed by it. With no command at work a person moves it out and keeps it; the next command opens the log again |
| `command`, `command_since` | one that is at work. If that stays for longer than four minutes, a disk hangs |
| `needs` | what a person does |

**Load:** nothing while no attempt is shown. Else, every ten seconds, one read for each reservation of each attempt shown, and one for an attempt that was not read yet; its record never changes.

`takeover.loaded` says what this process works with: the SHA-256 of the static cluster file as it loaded it, and the launch of the guest as it read it, both at its start. [`fence-statement`](11-broker-process.md#who-writes-the-inventory) compares them with the files.

`takeover.restart` has [`WAITING(restart)`](14-the-rights-of-a-serving-node.md#the-transaction-service) of a stopped A with a transaction in its view, also when its service had failed before the stop (C60). Transactions are switched on by tests only.

## A stopped node that serves

C72. A step takes no authority away, so `not_installed` is not there, and `WAITING(sequencer-gate)` at A says only that something stopped. **So `takeover.stopped` says what a held node is told in `not_installed`:** one `reason`, its `error` and `needs`, with the words [above](#why-a-node-holds). It is there only while an authority is installed under which this node may not act any more, and goes when a successor is installed. It is one of these, the first four after a step:

| Reason | What ends it |
| --- | --- |
| `GATES_STOPPED` | the answer is stored: only a successor |
| `GATES_STOPPED_UNANSWERED` | no answer is stored: wait, or a restart of this daemon if the attempt is given up; not at the node of B while A's disk cannot be read |
| `STORE_FAILED` | the write of the answer has an uncertain end: the disk is kept, then a restart of this daemon shows whether the answer is there, and then it is `GATES_STOPPED`. If an earlier answer about this authority is stored, it is that at once. Also the write of a promise can end so; if the promise is there then, it is `CLOSED` |
| `CLOSED` | a promise is kept, whether an answer is stored or not: only a successor. It is there from the moment that the promise is durable, so in the middle of a `C1` or `C2` |
| `EARLIER_LAUNCH` | the authority names an earlier launch of this node as A or B, and that one is over: only a successor |

**`EARLIER_LAUNCH`** (C87) is what the status says behind a restart that ended a stop without an answer, and after every other restart of A or B with this key, for the node cannot know why it was started again and the volume lacks an A or B just the same. It needs no `--restart`, whose readiness line says it too. Each reason above goes before it. At C there is nothing to say.

**`STORE_FAILED` was added with 6i-5b:** without it the status would say that no answer is stored, which nobody knows, and that a restart opens the gates. **`CLOSED` came with it too,** as the text of `GATES_STOPPED_UNANSWERED` would promise too much from the first kept promise on. **One gap stays:** while a promise is just being written, at a disk that hangs, the status still says `GATES_STOPPED_UNANSWERED`, as nobody knows yet whether it will be there. Who restarts the daemon then may find `CLOSED` behind it; that is safe, and says itself what it needs. What else the promise store says for good (`RETIRED`, `QUARANTINED`, a failed write) stops the rights of a serving node too, and is shown by the same name. A store of answers that failed at a node that no step stopped is not shown here: it stops nothing. There is no time in it: `not_installed` counts one hold after another, and this one ends only once.

## What a refusal needs

| Refusal | What a person does |
| --- | --- |
| `NEVER(registry-revision)`, `PERSON(revision-ahead)` | **Raise nothing and stop no guest:** there is [no safe way to do it today](12-participant-messages.md#what-is-missing-for-a-raised-registry). At `revision-ahead` look at the promise and at the controller first |
| `PERSON(write-uncertain)`, `PERSON(store-failed)` | [Below](#what-ends-an-uncertain-write) |
| any other `NEVER` | The attempt is over. No guest is stopped for it |

**The list of `participant.WayOut` is shown to nobody yet** (C46, C49). How a person reads `Kept` at a node and how an attempt is ended are both still missing, and the list says so itself. `refused` names the one `Kept` of this node that refused.

**A refusal for the registry revision hides nothing worse** (C43). Before a node says `NEVER(registry-revision)` or `PERSON(revision-ahead)` it looks at the floors of **all** predecessors of the request. If one of them refuses for good, that refusal is given, and all guests are not stopped for an attempt that would fail anyway: `counters-exhausted`, `retired`, or `invalid-promise` for counters that are not above the predecessor's. Another promise at the same counters is `PERSON(other)`, as the attempt would end in quarantine.
**Not so yet for `retired`** (C66, finding 61): a predecessor that a loss record retired can be hidden behind the registry of another one, by the order of their hashes, and at `PERSON(revision-ahead)` always. So whoever reads one of these two refusals does not know that the others would agree. Nobody stops a guest for it today, as the status says so. Before `WayOut` gets a caller or a controller acts on such a refusal (T7), the look asks for the retirement too.
*Superseded* at another predecessor is no reason: the next attempt has higher counters and needs `Kept` all the same.

## What ends an uncertain write

A write of a frame, or of an answer, can end without a result: an error of the disk in a sync, or an append that was cancelled. Then **this launch never answers** `D4` or `C2` again (a frame), or any new step (the answer store), whatever is repeated and whoever asks. Whoever only waits, waits for ever. The refusal has a reason of its own for a frame, `PERSON(write-uncertain)`, 15; for the answer store it is `store-failed`, 4. What ends both, in this order:

1. See to the disk: a restart on one that fails helps nobody. **Keep the disk,** also if a new one takes its place: what was written is on it and nowhere else, and step 4 needs its report.
2. **Restart this daemon.** Not at the node of B while A's disk cannot be read ([above](#why-a-node-holds)). If this node is the controller's, its attempt ends with it. At the node of A or B the volume needs a successor [all the same](#why-a-node-holds).
3. The controller asks again. It gets the stored answer if there is one, and else `OTHER_LAUNCH`. Then the old launch is closed by its own [exclusion](08-rc01-close-and-notes.md#t2-close-per-launch) (`C3`), and the new one is asked for itself.
4. What the write left is on the disk, or it is not: only the report of that disk says it (`S1`, T8). For a grant that is the issued frontier too.

The other reasons of `PERSON` can be put right at the running node, but for `damage`, `newer-format` and `promise-gone`, which need the files back and a restart.

## The plan of a takeover

T3, 2026-12-27. `homelabfs takeover-plan --config FILE [--volume UUID --lost-node UUID --authority HASH]` asks the daemon of its node, with this key only, and prints one JSON object. **No plans in a loop while an attempt runs at the other node:** each takes the place of a look of the attempt. **It only reads:** etcd with the daemon's own rights, the journals that are open, the checkpoint and the RAM. With the keys of a whole takeover it asks the other of the two nodes one thing: what that has which this one lacks, for the [free space](21-a-node-that-comes-back.md#the-free-space). That is a look there, as `D1` makes one, and changes nothing. While an attempt of this node runs it asks nobody, as a new session ends that of the controller, and says so under `FREE_SPACE`. A node makes one look at a time: a plan waits for one that runs, and a takeover can wait for that of a plan (`WAITING(other-look)`). It reserves nothing, stops nothing and writes nothing, no audit line either. A person gives it on **both** nodes that are not A and compares, as each counts only what it has itself.

**It promises nothing about a later moment,** and no program decides by it: a takeover checks all of it again. `verdict` is `BLOCKED` or `NO_BLOCK_FOUND`, never a yes; the exit code is 0 only for the latter. `found` has the facts (`taken_over` since 2027-01-01: a takeover made this authority, so it is neither the first one nor one that a rollback began), `blocks` **every** reason found, each with `name`, `reason` and `needs`, and `not_known` what this node cannot tell.

| `blocks` | When |
| --- | --- |
| `NOT_NAMED`, `OTHER_VOLUME`, `LOST_NODE_NOT_A`, `OTHER_AUTHORITY` | the operator has to name volume, lost node and authority, and names what is here. Without them the plan shows them |
| `COMMAND_ON_A`, `NODE_NOT_IN_S`, `MORE_THAN_ONE_VOLUME`, `NOT_THREE_COPIES` | the place and the shape that the first version takes over |
| `LOST_NODE_NOT_B`, `COMMAND_NOT_ON_A`, `LOST_NODE_NEVER_JOINED` | only of `takeover-start --owner-stays`: it is for a lost B ([a new partner](23-a-new-partner.md)) or C ([the third node](25-a-third-node-given-up.md)), and only the A that runs can do it. Any other node is the first name. The last one: [C never ran under this authority](25-a-third-node-given-up.md#a-node-that-never-joined). A plan at A with B or C as the lost node is the plan of that. `WHETHER_B_RUNS` or `WHETHER_C_RUNS` in its `not_known`: only the broker proves the end |
| `NODE_NOT_ADMITTED`, `COPY_NOT_MOVED` | only of `takeover-start` with `--admit` or `--copy-to`: that node has [no prepared place](../../design/Fourth-node.md#slice-5), or it has a copy already or is not admitted ([a copy moves](../../design/Fourth-node.md#slice-6)) |
| `JOINS_CLOSED` | at the node of B or C, while [it is replaced](23-a-new-partner.md#who-joins-behind-c1) or given up: its new launch gets no right under this authority. It is no block for a command that names that attempt (`--supersede`), nor for a cold start: [then another node is the lost one](25-a-third-node-given-up.md#if-something-else-fails-meanwhile) |
| `NOT_INSTALLED`, `STOPPED_HERE`, `EMERGENCY`, `LOSS_HOLD` | this node has no authority, [may not act under it](#a-stopped-node-that-serves), or an emergency (here or in the policy) or a loss record is in the way |
| `OWN_LAUNCH_OVER`, `OTHER_LAUNCH_OVER`, `WAITING(partner-unavailable)` | B was restarted, so its RAM is gone, and only a [cold start](21-a-node-that-comes-back.md#the-cold-start) goes on (`--cold`; `NOT_A_COLD_START` if B lives); or the other node has no session that is ready. A node without an authority has none with anybody, so there it is no block but `WHETHER_THE_OTHER_NODE_RUNS` in `not_known` |
| `MOUNTED_FRONT_END` | this node has the lab's NFS export without [its key for a takeover](../../design/Lab-mount.md#over-a-takeover) |
| `MISSING(all_origin_retirement)` | this node runs without the key, and [the view of a successor](19-the-successor.md#t7-the-view-of-a-successor) needs the permanent ledger that comes with it. A daemon with `all_origin_takeover` does not start without it, so this guards what else makes a node |
| `DISK_HANGS` | the disk of this node did not return in the time of this plan, or of an earlier look, which can be one for a takeover or a plan of the other node, that still ran at the end of that time: `reason` says since when. In the second case it is mostly enough to make the plan again. No other look begins before it returns |
| `TRANSACTION`, `WAITING(discovery)`, `NEEDS_OPERATOR(no-selected-slot)`, `NEEDS_OPERATOR(no-last-frame)`, `NEEDS_OPERATOR(replica-lost)`, `NEEDS_OPERATOR(end-set-aside)`, `TOO_MANY_SLOTS`, `REPORT_TOO_LARGE` | from the disk here: a frame of a transaction under an authority that has none, or [what no successor with transactions could be made of](../Transactions/16-the-takeover-of-a-daemon.md); one that is missing, damaged, in doubt **or not read in the time**, as `D1` would wait for it too ([the next look goes on](#a-look-goes-on)); no selected slot; no frame in any journal of this node itself, which `C2` could name; [the trace of a loss](18-building-the-controller.md#a-node-that-opened-no-journal); an end of an own journal that a repair set aside; more than 3,584 slots (4,096, less 512 for what is written up to `C1`) after the last checkpoint here that can be used, or from slot 1; more than [a report of this node](13-building-the-messages.md#the-report-of-a-node) takes, which is asked before `C1` as the volume stays closed behind it |
| `NEEDS_OPERATOR(disk-set-back)` | only `takeover-start` says it, as it takes both nodes: [a disk of the pair is older](#known-before-anything-is-stopped) than what the other node knows |
| `NO_ROOM_FOR_SUCCESSOR` | a disk of this node has less [free space](21-a-node-that-comes-back.md#the-free-space) than a takeover may write, with all that the other node brings, or 16 successors lie beside its authority file already. Not asked for the space once a promise closed the authority |
| `REFUSED(all_origin_nameless_end)` | the old authority's setting is not this node's, or not known, or its authority and its checkpoint contradict each other. The [authority says it](19-the-successor.md#the-setting-in-the-authority) if it was made by `authority-first` since T7. **One that does not needs a checkpoint of A on this node's disk,** and that is on A's alone. A checkpoint here that cannot be read is this block too, whatever the authority says |
| `ETCD_NO_ANSWER`, `ETCD_DENIED`, `ETCD_UNREADABLE` | then nothing of etcd is known |
| `POLICY_CHANGED_MEANWHILE` | the policy changed between the first and the last read: make the plan again |
| `NO_POLICY`, `VOLUME_NOT_IN_POLICY`, `OTHER_RECOVERY_GENERATION`, `SET_CHANGED`, `OTHER_REGISTRY_REVISION` | the policy is not that of the authority and of this node's registry |
| `NO_GRANT`, `NO_ACTIVATION`, `AUTHORITY_NOT_FIRST` | F3: also a first authority has to be registered before. The last one beside them if its manifest version or an epoch is not 1: then etcd lost something, and nobody registers it again |
| `NO_BASE` | the manifest version or an epoch of the authority is not 1, so a takeover made it, and this node does not have [what it began with](21-a-node-that-comes-back.md#the-base). Until T14 this was `SECOND_TAKEOVER`, against every takeover of a successor |
| `NO_FLOOR` | only with the [keys of a whole takeover](19-the-successor.md#the-keys-of-a-whole-takeover): `takeover-floors` at this node, while all three nodes run, or [with one gone](21-a-node-that-comes-back.md#a-lost-floor-and-a-new-key-of-the-broker) |
| `OTHER_GRANT`, `OTHER_ACTIVATION`, `GRANT_WITHOUT_ITS_ACTIVATION`, `EPOCH_NOT_ABOVE`, `ATTEMPT_LIVE` | grant (with its owner and launch) and activation are for exactly this authority and of one write; the next epoch is above; no attempt has the volume that is not the active one |
| `SUCCESSOR_ACTIVE` | etcd has no successor of this authority activated. Else a takeover of it is done, and no other can be made: go on with the authority that the line names. `SUCCESSOR_LAUNCH_OVER` or `SUCCESSOR_OF_ANOTHER_NODE` beside it say [who can](19-the-successor.md#i5-and-v1) |
| `NEEDS_OPERATOR(etcd-restored)`, `KEPT_ACTIVATION_UNREADABLE` | only for a takeover, not in the plan: etcd lacks [an activation that a node keeps](19-the-successor.md#the-kept-activation), or that cannot be read |
| `CANNOT_SERVE` | only with the [keys of a whole takeover](19-the-successor.md#the-keys-of-a-whole-takeover): this node has nothing that serves a successor. The plan says it of its own node (since 2026-12-30), a takeover of each node of the pair |

**`not_known` is never empty.** Always in it: slots and transactions that only A has, A's disk, whether A runs, the broker with its guard and proof, the other node, front ends elsewhere, the controller's rights in etcd. **So `CANNOT_FENCE` is no block of a plan:** what can be fenced follows from the join records, floors and recorded stops of all nodes, which `takeover-start` asks for before it stops anything; the line `BROKER` says that. A daemon without the keys says under `RIGHTS_OF_THE_CONTROLLER` that `takeover-start` is refused there (`TAKEOVER_NOT_BUILT`). An unread frame is unknown, never none, and always a block; if only the time was too short (12 s), `FRAMES_NOT_READ_HERE` stands here too, with how many are left at least. `FREE_SPACE` is there if a file system never says what is free, or if the other node did not say what it has. `slots.at_least` is what this node knows, never the number of all.

**At a disk that hangs** the plan comes back after 15 s at the latest. If it hangs elsewhere, as at an install, the command gets the error `PLAN_HANGS`, and so does each later one until it returns. The end of the daemon waits for a look at the disk no longer than for [a step](16-the-steps-at-a-serving-node.md#an-ask-and-its-time), and then closes nothing either.

### A look goes on

One look reads some 100,000 frames on a warm disk, and a client write makes about eleven. So a look begins where the last one stopped (2026-12-30, `takeover_plan_kept.go`): it reads the frames that came since, and then those that nobody reached. Plans and the looks of `D1` and `D5` at this node share what they learned. A look that gets through says in every field what one says that reads all by itself.

- **What is kept** are facts in the RAM of this launch, never a frame: the slots, the first transaction, the volumes tied together, the launches, the work and what own journals confirm, for each 1,024 frames together. That can stand because a frame of a verified journal never changes.
- **What drops it:** another authority or install; another source of the journal, which every open, repair, cut and resync makes; an end that is lower; [a disk that was set back](#a-disk-that-was-set-back); a release, for what it took and for the frames that share their facts with that; a frame that cannot be read, for all below it; a restart. The limits, the marks of a loss and every doubt about a copy are asked anew in each look.
- **It is an hour old at most.** A frame can rot on the disk behind the read, and only a new read finds that. So `D5` rests on nothing older. No age excludes it: a frame can rot between `D5` and the report too, which reads all again and is UNKNOWN then. An hour is enough for the largest volume that a takeover takes, about 260,000 frames, at some 4 ms for each, with a look of 12 s in each 42 s. A slower disk is refused as before, and then the number of frames left does not go down.
- **At a node that opened no journal** the look verifies first and reads then, so each frame counts twice in what is left, and both have to fit in the hour from the first look on: that leaves 2 ms for each, not 4. Its hour ends for all frames of a journal at once. How far it verified is kept as long as the directory has the same files, by name, size and identity, and no install and no round began.
- **The baseline of the checkpoint** goes on in the same way (`closurestore.Checks`), in parts of 4 MiB: before, each look began at its first byte, so one that takes longer than a look on a slow disk was never verified. The manifest is read each time. What was read of the baseline is dropped by another baseline, by another file under its name (size and identity) or none, by another authority or install, by an hour, and if its bytes are wrong. The largest one has 1 GiB and comes before the frames, so a disk needs more than 1 MiB/s for it alone. The wait says how many MiB are left. The doubt about each copy rests on the same check and does not read the baseline again.
- **The report (`S1`) uses nothing of it.**
- **A trim beside the look** (2027-01-02). A trim of the same node takes the first files of a journal while the look reads it, and the journal moves its first frame only once all of them are gone. So the trim says before the first one what it releases (`OriginSource.Releases`, behind its anchor). If a file is not there, the look asks again where the journal begins: what was released since is no frame of it any more, and the look goes on with the rest. *A file that is missing and was not released stays a fault* (`see to what cannot be read`), and so does every other error. The trim can also rest on a later checkpoint or agreed start than the one that the look read. Then the look begins with that one again, twice at most, and says `make the plan again` if it was overtaken each time. A start that was noted during the look can cut a frame behind the end that the look saw: that frame is read then. A beginning that the later one does not cover either stays a doubt. As long as the checkpoint is not read to its end, a released beginning counts as not read yet, and no more as a damage.

#### A disk that was set back

An open journal keeps its end in RAM. `zfs rollback` works under a daemon that runs, and then the journal does not hear that its last frames are gone. So **each look reads the highest frame that is kept of each open journal and copy again,** before it uses anything. If it is not there or has other bytes, everything kept of that stream is dropped, and the look reads as one that begins anew. That costs one read for each stream. A journal that nobody opened needs none, as each look lists its files.

Is one frame enough? *For a rollback, yes.* It puts all files of a dataset back to one moment, and the frames of a journal are made one after the other. So it takes an end away: if any kept frame is gone, the highest one is. *It has to be the highest one that is kept, not the last one of the journal:* a journal that goes on behind its lost end has a last frame again, with a hole below it (`TestALookFindsADiskThatWasSetBack`). What lies above the kept ones is read anyway. If the journal ended before the moment of the snapshot, nothing of it is lost. The baseline is one file, made whole under its name: it is there or it is not.

*Not found by it,* but in an hour at the latest: files that somebody takes from the middle, or puts back one by one, and rot. Nor a rollback that comes between this read and `C1`, some 15 s: no look can find that one, only the report.

##### Known before anything is stopped

2026-12-31 (`cb5`, `takeover.setBack`). A node that was down can come back on an older disk (a snapshot, a clone, a copy). `S2` finds that, or `S4`, and by then the volume is closed for good. So `takeover-start` compares
before `C1` and at `D5` what the two nodes say, and refuses by `NEEDS_OPERATOR(disk-set-back)` if a node of the pair has not on its own disk:

- **a frame of a journal of its own** that the other node has a copy of, or that a certificate on either disk names as its choice. What a recovery wrote does not count;
- **a start of its own** that the other node knows by a join record, an answer or a session. That is a node with the right disk back in its place, which ran on the older one meanwhile: at `S4` nobody could report for that launch. So behind a start on the older disk the last one does not help any more.

*No false refusal of a node that writes:* it has each of them on its disk before another node hears of it, and its look comes behind that of the other node; the node with the controller, which looks first, looks once more if it seems to
have less. **The node that is given up is asked too,** beside the look, for 2 s behind the answers of the others: if it still runs, it can be the only one that has a write (`setBackByLost`). *Not found:* what only the lost disk had, or a node that does not answer in these 2 s (the log says so if it hangs; a node that hangs is a reason for a takeover, so nothing waits for it). The other two nodes go on, as nothing was stopped. **The way back** is the offline command [`disk-fill`](../../design/Fill-an-older-disk.md) at the node that is neither A nor B, and for these two [a takeover without that node](../../design/Fill-an-older-disk.md#the-disk-of-the-partner-or-of-the-sequencer); keep every disk.
Shown by `TestATakeoverRefusesADiskThatWasSetBack` with real daemons, and `TestADiskThatWasSetBack`, `TestAFrameBetweenTheTwoLooks`.

**Open** ([review](../../reviews/REVIEW-ad5-t3.md), its numbers):

- 4, before the key is set on a volume in use: a plan holds the lock of the catch-up round while it reads the checkpoint. An install at that moment waits, and the frames of the peers behind it. *Since 2026-12-30* the plan verifies the baseline before it takes the lock. Under it only the manifest is read, or a newer checkpoint that came in between.
- 9: cured 2026-12-29. A checkpoint counts as cover for a trimmed stream only if its cut reaches the first frame left. Else the stream is not known.
- The memory: cured in [9c](18-building-the-controller.md#9c-what-a-node-says-for-d1-and-d5). A plan verifies the bytes of the baseline in parts and reads its header only.
