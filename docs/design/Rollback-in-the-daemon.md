# Rolling a volume back to a snapshot set (task or3)

> **What:** how a volume of the all-origin core goes back to a captured recovery set on purpose: which steps an operator
> takes, what each of `L1` to `L7` does with real disks and a real etcd, what stays shut for good, what is refused.
> **When:** before work on `or3`, the restore of a set, an authority that begins with files, or S01 step 5 and S02 of `cb5`.
> **Sections:** The short version; Why a new first authority; The steps; The commands in order (the runbook); As built with R6; The restored authority; What keeps the old history out;
> Crashes; What is lost, and the word for it; A disk that is lost; What is refused; What changes in the spec; Slices; Seen in VMs; Decisions. This summary is not normative; the text below decides, and above it
> [the rollback rules](../spec/Backup-policy/03-stale-clients-restore-sn09-sn10.md#rollback-through-restore_baseline) and
> [`L1` to `L7`](../spec/Takeover/04-rc14-rc15-rc04-accept-loss.md#accept-loss-command).

2026-12-31, read on main `858b5fe62`; revised the same day after an independent review and its second look (B1 to B5, M1 to M7, m1 to m5 and N1 to N6 below are the findings). *Decided under the owner's delegation, the safest default each time; the owner may override.*
Roles as ever: **A** sequencer, **B** its partner, **C** the third node.

## The short version

A set is received into new directories. All three daemons are stopped, and the set is checked. Three new daemons start on empty directories, as at
the first formation of a cluster. One command then runs `L1` to `L7`: it makes an authority of a **new recovery generation** that begins with the
files and the IDs of the set. On the way each old control directory is shut for good, where it is. Etcd takes the authority in one transaction, and
the three daemons form under it. What was written after the set is on the old disks, unchanged, and nobody reads it.

## Why a new first authority

A takeover makes a successor in the same recovery generation from all that the disks have. A rollback wants the opposite: less than the
disks have, and nothing of the rest ever again. Two ways were looked at.

1. **Start the daemons on the restored directories and take the volume over (`--cold`).** The disks look like those of a power cut at the time of
   the set. *Rejected:* the generation stays, so an old disk that comes back is an honest member with more history. Epochs and
   attempts that etcd gave out since then collide with what those disks know, and a takeover since the set makes them wait for ever.
2. **Form the volume anew, with files (chosen).** The code of a first formation, and the [base](../spec/Takeover/21-a-node-that-comes-back.md#the-base) that a
   successor begins with, are both there and tested in VMs. New are the check of the set, the join of the two, two transactions in etcd and the
   lock on the old disks. No restored directory ever becomes the directory of a daemon.

So `L3` renames nothing: the old directories can be mount points, which no program can rename. They are **shut in place**.

## The steps

| Who | What |
| --- | --- |
| operator | receives the set into new private directories on one host (`zfs receive -u`, or copies of the snapshots), all components of all nodes |
| `rollback-check --content` there, if wanted before the stop | all of the check below but the state of the nodes. It says so; nothing takes its report for the whole one |
| operator | stops the three daemons |
| `rollback-state` on each node | takes the lifetime lock of the old control directory, changes nothing there, and writes a **statement** (below) |
| `rollback-check` | the [validator](../spec/Backup-policy/03-stale-clients-restore-sn09-sn10.md#sn10-implementation-decisions) over the manifest, its seal and inventory, the records of the set, the checkpoint and the journals, with the statements as the state of the nodes. Then it reads the checkpoint back whole and writes the **restored view**: files, IDs, the answer of each write that the checkpoint keeps, the cut. It writes only that new file and a small **report** for `rollback-plan` |
| operator | makes a new recovery generation (a random ID) and starts three daemons with it (`all_origin_promise_generation`), with new, empty control directories of the same node IDs (`node-init --node-id`), `--ordered-formation-dir` and `all_origin_restored`; `authority-first-identity --ordered` on each |
| `rollback-plan` | `L0`: the evidence report with the `RESTORE_BASELINE` offer, the **terms** and the plan |
| `rollback-approve` | the operator types `restore-baseline <closure> <16 hex of the plan>`; the token |
| `rollback-run` | `L1` to `L7`. It stops when it waits for an answer of a node, says which, and goes on when it is called again |
| `rollback-shut`, `rollback-install`, `rollback-retire` on the nodes | the answers for `L3`, for `L5` to `L7`, and for `L7` |
| the daemons | form as at a first formation, once etcd names the authority |

**The statement** has: the node; each launch that ever ran there; each stream with its end and last frame; the highest slot of each authority; the highest epoch and serial that
anything there knows (frames, promises, authorities and stored successors, also those beside the authority path); each kind 19; each `committed.json`; the
records of the named set from the live book (cut, holds, `RELEASED`), as the snapshot was taken before the last of them were written (B5); and the digest
of all files outside the promise store and the mark (m1). `node.json` counts with the text that the mark has, once there is one, so the digest is the same before and behind the shut (N4). Dead sockets
are listed and left out (N6). Every one of these commands works on a directory that is shut already, under the same lock. Records that were exported with the set do as well: the manifest names them by hash.

**The terms** are what kind 19 and the plan format of today have no place for: the digest of the restored view, the new generation, the three new launches, the
epoch, and with them the whole authority but for its plan digest. The plan gets one optional field, the SHA-256 of the terms, which only a rollback has
and needs. So the approval binds them, and a run that goes on with other terms is refused (M4).

**The statement, as built with R5** (`internal/recovery/rollback/olddir`), where this text was silent:

- **What an order binds** is `Statement.Digest`: all of the statement but the named set, the shut, the dead sockets, and the two numbers (epoch and serial) and the generations that a retirement
  may raise. What raises them otherwise is in the files or in the promises, and those are bound. So a statement made again behind the shut, for another set, or after a dead socket went, compares equal.
  Only an order and the comparison behind a shut use it. The report of the check, the terms and the plan rest on what a statement **says**, so they bind `Statement.Whole`, the SHA-256 of all of it.
- **Four more fields:** the authorities whose journals the node removed whole behind a start (`Cleared`), the launch that each authority here joined with (`Joined`), what the node keeps of the last takeover with every authority before it (`Kept`), and the hash of the promises without the retirements (`Promises`), so that a promise between statement and shut shows.
- **It fails closed.** A name that nobody knows, a link, a damaged file, a hole, no journal root, a journal shorter than its note or its checkpoint, and a launch that `incarnations` lacks are errors
  that name the file. What a cut write leaves is none: the last frame of a journal, the last entry of the book, a temporary file.
- **An authority has to be where the configuration says.** Only a daemon with `all_origin_restored` may have none, while it has no journal, no join record and no formation: that is a new directory before the last order. Everywhere else it is an
  error (another path, or a dataset that is not mounted). A node that came back with an empty disk and was stopped before it got the file: copy that of another node there.
- **The own journals have to be there.** If anything in the directory names a frame that one of its launches wrote, and neither that journal, nor what was set aside of it, nor the mark of its removal is there, it is an error. The plan asks the same across
  the nodes: a copy whose writer has a statement without that journal is refused. Exempt are a lost and a gone disk, and a copy that is only the record of a rollback, which B and C begin before A.
- **Not in the digest:** the files that the configuration names (keys, certificates, the policy, the configuration itself), which are not read either, and empty directories.
- **An emergency** is any file of that format, or a registry past its enrolment, also when the emergency has ended.

**The shut** makes `node.json` a JSON object with one unknown key that names the mark, and the transition as its value. A `node.json` behind a mark that is the whole identity of another node is refused, and
anything else there is a half write, which the shut goes on from. A build of before (tried with that of `b816da43c`) refuses the text at its start too, but advises to restore `node.json` from a snapshot: do not. **The retirement** needs a finished shut, and makes the statement again as the shut does: a node can have two old directories, and an order is for one of them. A retirement names a frame and no transition, so
`rollback-retire` first keeps the frame beside the mark, as `rolled-back-<transition>.hfsn`; it is out of the digest like the mark. A retirement that no kept frame explains is refused, by the statement too.
What an answer names is the hash of the mark, or of all retirements there.

The commands do not reach each other's hosts. As at the first formation the operator carries small files; the restored view is the only large one.
`rollback-run` writes an **order** for each node and each step: the plan, the transition, what has to be there. The command on that node takes the order, does it, reads it back
and writes an **answer** that names the order; the statement, the order and the answer are `rollback.Statement`, `Order` and `Answer` (`internal/recovery/rollback/papers.go`).
None of it runs in a daemon that serves, as none does then. The new daemons are told of the rollback by one key,
`all_origin_restored` (off by default): without it an authority that begins with files is refused.

### `L1` to `L7`

The machine is `internal/recovery/loss.Machine` with its log in a private directory of `rollback-run`. It changes in one point: a rollback stores no
promise in `L4` (the fence still builds them in memory), and `L7` begins with the retirement (M7).

| Step | Here |
| --- | --- |
| `L1` | token against plan, terms, evidence and the revisions in etcd. No emergency: the policy has the normal mode, and no statement has an emergency record |
| `L2` | one transaction in etcd. It compares the policy, the grant, the activation and the reservation that the plan saw. It writes `loss_hold` into the policy; `losses/<transition>` and a valid `transitions/<transition>`, both create-only, the second with the members and the new history of the volume; the reservation of the volume with the transition as its attempt; the next serial of the identity namespace; and a key for the generation, create-only. **While a policy has a `loss_hold`, `Reserve`, `Activate`, `Allocate` and `PutPolicy` refuse**, for the closure of the hold, whatever revision they read (M2) |
| `L3` | `rollback-shut` at each node: under the lifetime lock it finds the digest of its statement unchanged, writes the mark `rolled-back.json` with the transition and the old `node.json`, syncs it, and then writes over `node.json` in place, so that no build takes it for an identity. The step has three answers of this transition, each with its mark read back |
| `L4` | the exclusion of each former launch is that answer of its node (below) |
| `L5` | `rollback-install --view` at A and B: the restored view under its final name, read back, with the digest of the terms |
| `L6` | `rollback-install --record` at A and B: the two frames of the new stream of A, `OriginOpen` and kind 19, read back |
| `L7` | (1) `rollback-retire` at each old directory: `promise.Store.Retire` with the kind 19 frame, three receipts. (2) `rollback-install --authority` at all three new nodes: the authority, the view and the record, read back, three receipts. (3) **The commit:** one transaction compares the hold and the records of this transition, and the grant, the activation and the reservation at their revisions of `L2`. It writes the new grant, the activation with the same attempt, the policy with the new history and without the hold |

**In etcd, as built with R4** ([keys and transactions](../spec/Coordination.md#rollback)), where this text was silent: `L2` and `L7` need a certificate with the operator's and
the controller's rights, as `authority-register` does. The serial is one for the cluster, and `L2` takes it above what the statements know. There is one hold at a time, and
`PutPolicy` refuses everything under it. The terms have the registry revision of etcd's policy, or `L2` refuses them. A takeover that has reserved and not ended blocks `L2`,
unless the plan names it as superseded: then `L2` takes its reservation and it can never activate, and what its nodes stored is on old disks, which their statements name and `L3` shuts. `L2` marks the ended generations as used too, as policy and grant forget them. The activation has the plan hash as its manifest, and
`L7` leaves a record of its own, so that it is known as committed also behind a later takeover. A base says that it came of a rollback, and each later base takes that over, so an ID without an answer
stays "not known" behind a later takeover too. Behind `L7` `PutPolicy` refuses a policy with the old recovery generation.

**A new daemon does not touch its promise store for a restored authority before etcd's activation names exactly that authority** (B3). Else it would meet the
old grant, take it for another lineage and be quarantined for the rest of its life. Until then it says that it waits for the rollback.

## The commands in order

The runbook. Everything goes into private directories (mode 0700), and each path is absolute. No command writes over a file. On any refusal stop and read it; before `L2` nothing has changed.

1. **Lay out the set** in one directory `SET` on one host, by `homelabfs snapshot pack` and `seal` ([how](../spec/Backup-policy/06-pack-and-seal.md)), best right behind the capture and long before it is needed. If wanted, look at it while the volume still serves:
   `homelabfs rollback-check --content --set-dir SET --signer KEY --view-out LOOK/view --report-out LOOK/report`. No plan takes these two files.
2. **Stop the three daemons.** On each old host run `homelabfs rollback-state --config OLD --set ID --out STATEMENT`, with the configuration of the old daemon, and carry the three statements to the host of step 5.
3. **Check:** `homelabfs rollback-check --set-dir SET --signer KEY --statement S1 --statement S2 --statement S3 --view-out VIEW --report-out REPORT`, with `--live DIR` for each directory
   of a daemon on that host. `KEY` is the public key of the capture's signer in hex, from the operator's own records and not from the set.
4. **Start three new daemons.** Make one new random UUID as `all_origin_promise_generation`. On each host:
   `homelabfs node-init --control NEW --node-id ID`, with the ID that the node had; a configuration as before, but with the new directories, the new generation and `all_origin_restored`;
   `homelabfs replication-serve --config CONFIG --ordered-formation-dir FORMATION`, and beside it
   `homelabfs authority-first-identity --disposable-validation --ordered --config CONFIG --output IDENTITY`. **Do not restart them from here on:** the plan names these three launches.
5. **Plan**, on the host of one new daemon, with the certificate of an etcd user who has the operator's and the controller's role:
   `homelabfs rollback-plan --config CONFIG --etcd-cert CERT --etcd-key KEYFILE --view VIEW --checked REPORT --statement S1 --statement S2 --statement S3 --a IDENTITY_A --b IDENTITY_B --c IDENTITY_C --out PLAN`.
   A is the sequencer from now on, B its partner. It writes nothing to etcd.
6. **Approve:** `homelabfs rollback-approve --plan PLAN` prints what is lost and the text to type: read `slots_lost_at_most` and, in `slots_of_each_authority`, whose they are. The same command with `--confirm "restore-baseline ..."` writes the approval.
7. **Run:** `homelabfs rollback-run --config CONFIG --etcd-cert CERT --etcd-key KEYFILE --plan PLAN --view VIEW --dir RUN`. It prints `reached` and, in `waits_for`, one order for each node with the command that takes it.
   A node can have more than one old directory: `statement` in the order's entry is the `digest` that `rollback-state` printed for the right one. Carry each order there, run the command, carry the answer back, and run the same line again with `--answer FILE` for each answer. The rounds are:

   | Orders | Where | Command |
   | --- | --- | --- |
   | `shut` | each old directory | `homelabfs rollback-shut --config OLD --order ORDER --out ANSWER` |
   | `view` | new A and B | `homelabfs rollback-install --config CONFIG --view --order ORDER --view-file VIEW --out ANSWER` |
   | `record` | new A and B | `homelabfs rollback-install --config CONFIG --record --order ORDER --out ANSWER` |
   | `retire` | each old directory | `homelabfs rollback-retire --config OLD --order ORDER --out ANSWER` |
   | `authority` | all three new nodes | `homelabfs rollback-install --config CONFIG --authority --order ORDER --out ANSWER`, at C with `--view-file VIEW` |

   `"committed": true` is the end of the rollback: etcd names the new authority. A run that died is called again with the same line.
   From `shut` on an old daemon does not start any more. **An old build then tells you to restore `node.json` from a snapshot: do not.** That would bring the old history back beside the new one.
8. **Let them form:** carry the attestations and then the receipts between the three formation directories, as at an [ordered first launch](../spec/Replication-protocol-W1-config.md#ordered-first-launch).
   `status` says when the volume has formed. Until then do not restart a new daemon either: if one stops and no node has a `committed.json`, begin again. Mount it anew at every client; an old mount only gets `ESTALE`. Keep the old directories, `SET`, `PLAN` and `RUN`.

**Begin again** if `rollback-run` says so, if `RUN` is lost, or if a new daemon stopped before the volume has formed (no node has a `committed.json` in its formation directory), also behind the commit: stop the new daemons, run `rollback-state` on the old *and* the abandoned new directories, and
go through steps 3 to 7 with all these statements, new directories, a new generation and new names for all files. Give `rollback-plan` `--supersede TRANSITION` for the last rollback.
If it then names an authority that may have served, stop: somebody wrote to the volume since. Take it over, or give up those writes [with `--served`](#what-is-lost-and-the-word-for-it).

**A disk died after the first `rollback-run`,** and its directory still had to be shut or retired: begin again as above. For that directory give `rollback-check` and `rollback-plan` the
statement of the last time (an abandoned new directory needs none), and `rollback-plan` also `--gone NODE --superseded-plan PLAN`, with `PLAN` (or `RUN`) of that last rollback. The text to type then ends with
`and the disk of NODE is gone`. Type it only if that is so, and never start a daemon on that disk again. One node at most ([why](#a-disk-that-is-lost)).

**The partner's disk died, and then the sequencer's daemon ended too:** no takeover begins any more. Give the node a new disk by `takeover-base --new-disk` ([steps 2 and 3](../spec/Takeover/24-a-new-disk.md#for-the-operator)), start its daemon once and
stop it (a volume that was rolled back before refuses that command: then a directory of `node-init` alone, which was tried in memory only), then steps 1 to 8 with `rollback-plan --gone NODE` and no `--superseded-plan`. The text to type ends with the same words.

## As built with R6

Where the text above was silent, *decided under the owner's delegation, the safest default each time; the owner may override*:

- **The directory of a set.** `--set-dir` has, as [`snapshot seal`](../spec/Backup-policy/06-pack-and-seal.md) makes it: `components.json` (for each dataset its node, name, received directory, both ZFS GUIDs and publication),
  `allowlist.json`, `manifest.json`, `seal.json`, `inventory/` (the records of the chain in the order of their names) and `coordination` (the export of etcd). `records/` and `authority` are only for what no statement has.
- **The report of the check** has the set's digest, the checkpoint, the cut and the digests of the statements. The plan takes only a whole one, and wants exactly the statements that the check had, none less and none more.
- **Sizes.** The set does not say how large its volume could be, so the check has the limits of a large one. The plan refuses files that do not fit into the volume of the new daemons (`NoSpace`).
- **The terms file** also has what the run has to know of the old side: directories, predecessors, superseded transitions, ended generations and the revisions in etcd. So one hash in the plan, and one approval, bind all of it.
- **Predecessors** are all authorities in the statements, also stored successors that never served, and at most 1,599. More is refused. *Decided 2027-01-01:* etcd keeps all their hashes, and not only those that could still be activated. So the attempt, the record of the loss and the new lineage name the same ones, and nothing has to judge which could be left out. They are no operations of the transaction: 1,599 take 107 KB in each of three values. A build from before 2027-01-02 reads 32 in an activation, so behind a rollback that ends more no node may go back to one; it does not start there. The three new daemons need the new build before `L2`: an older one shows only behind `L7`, and waits there until it is upgraded.
- **An authority that served,** and **the slots that are lost**: [below](#what-is-lost-and-the-word-for-it).
- **Another rollback** that etcd's hold or a mark names has to be named with `--supersede`; those that it superseded itself come along. A name that nothing knows is refused. With `n` superseded rollbacks each node needs
  at least `n + 1` statements.
- **Sizes of the plan.** The record of the loss takes 4096 entries of a kind, and the plan and the evidence report 4 MiB each. Both name only journals of which something is left out, and one of each directory at least. A node begins a journal at each start, so
  about 1300 starts since the set are the limit, all three nodes together. `rollback-plan` makes the record of `L6` once with placeholders, and refuses here what `L6` could not write behind `L2`.
- **Emergency:** the policy's mode decides, and the plan's emergency revision is 0. **Transactions:** the plan takes their frames if the authority of the set has them, and then the check takes a start in place of the checkpoint ([Transactions, part 24](../spec/Transactions/24-a-set-with-transactions.md)).
- **The proofs in the plan:** the attestation of a former launch is the digest of its statement, and at `L4` that of the shut answer. The holder of an old directory is the first launch that ran there, and its manifest the digest of all its files.
- **The log** of `rollback-run` is one file for each entry, and each has the hash of the one before. Another plan, approval, view or answer in its directory is refused. Orders for all nodes of a step are written at once. Each call behind `L2` asks
  etcd for the hold first, and says "begin again" if it is gone or superseded. Once etcd has the commit, a call only says so.
- **`rollback-install`** needs the daemon to run, on a directory with exactly the one launch that the order names. View, record and authority are never replaced: the same bytes are fine, others are refused. The authority comes by a rename, so
  a crash leaves no second name.
- **`all_origin_restored` in the identity files** of format 2, required, and the same on all three: a forgotten key is seen before `L2` and not behind it.
- **Each launch that something names** has to be in a statement: roles in authorities and in etcd, creators of journals, and each launch that a join record names. For a lost disk there are [three ways](#a-disk-that-is-lost).

## The restored authority

`record.RestoredAuthority(a)`: manifest version 1, an epoch above 1, one generation for the closure and the volume, and a configuration that is the
digest of the volume and that generation (`record.RestoredConfiguration`). A first authority has epoch 1. A takeover keeps the manifest version and the generation, but
always makes another configuration. *Corrected while it was built: the first text had only the version and the epoch, and every successor of today has those.*

- **Generation.** `RecoveryGeneration` and the generation of the volume are the new one, as kind 19 wants. The new daemons and journals have it too.
- **The closure and `all_origin_nameless_end` are those of the old authority** (m3): kind 19 and the next takeover need both. Another one is refused before `L2`.
- **Epoch:** one above the highest that etcd and the three statements know. Term 1.
- **It names what it begins with.** `FenceLineage` has the hash of each predecessor and one digest over the transition, the digest of the restored
  view and the plan. A node makes that digest again from the files beside its authority, at **every** start, and installs nothing without them. So a
  lost or another view is an error and never an empty volume.
- **It is no successor.** Who takes clients, who relays, and what a first formation asks is as under a first authority. What asks
  whether the volume had a history before (the base of the next takeover, the root and its mode, the plan of a takeover) says yes.
- **The disk has to be new.** A takeover has read the disk that it goes on with; here nobody did. So each install and each start looks at the names of all journals and copies,
  and one of another generation is `ErrEarlierData`.
- **The first change.** As ever no read has an answer before the first change of an authority. The lab mount makes one: it gives the root the mode that it has in the set.
- **The next takeover** takes it as its predecessor, with the restored view as the base, as a takeover of a successor does.
- **A's first two frames** are those of `L6`, byte for byte. A writes them when it opens its journal for the first time, before anything else.
  B and C have the same two frames beside their authority, and put them into their copy of A's journal before they open one of their own. *(Review of 2026-12-31: with the
  catch-up alone, an A that died before its first round blocked every takeover, and writes that C had confirmed by then stayed out of reach.)* Every reader of A's stream has to know kind 19: the survey of a checkpoint's lease and the one of an unopened
  stream do not today (m4).

## What keeps the old history out

- **The old disks.** The mark and the overwritten `node.json` stop each start of a daemon, also with an old build. Behind that stand the retired promises, the
  generation in every stream, and etcd. Nothing takes a shut back: before `L2` nothing on the old disks has changed, and the old daemons may simply start again
  (their digest then differs, and the plan is stale); behind `L2` the volume goes on from the set (B2).
- **A frame of the old generation** has another stream, and every reader compares the whole stream. `VerifyLossLineage` refuses one that the loss names.
- **A client with an old mount.** The handle of a file has the volume and the object, and both live on in the new volume. So the kernel of a
  client that was not unmounted would send its unwritten pages again, and an excluded write would come back. So **every handle of an all-origin volume carries the
  recovery generation, always**, and any other handle is `NFS3ERR_STALE`. A takeover keeps the generation, so mounts live on over it, and handles from before a
  rollback stay stale over every later takeover (B1). A build without that part has no `all_origin_restored`.
- **A request with an ID of before.** A request names its authority, and only the origin inside a daemon makes IDs. No protocol lets a client
  bring one. So nothing carries a barred ID to a grant, and the typed identities (`NormalRequestID`) stay unbuilt; the serial and the namespace are recorded for the day
  that one does. IDs up to the set are in the ledger of the restored view, and are never executed twice.
- **An etcd from before the rollback** names an authority of the old generation. The new daemons have only the new one, and form only if etcd names it. Ones that serve
  already are stopped by `all_origin_etcd_gate`, which `all_origin_restored` needs. The old ones do not start. So nobody serves, and the operator is told (S02).

**The proof that a former launch has ended** is `lifetime-exclusion`: (1) `rollback-shut` holds the lifetime lock of that directory, which a daemon holds until its
sockets and services have ended; (2, 3) caches of clients are covered by the handles, which no longer open anything; (4) there is no sequencer left to
revoke anything at, as all three are shut. A launch that ran somewhere else than its last directory has no such proof; the join records of the
old directory name each launch, and `rollback-plan` refuses one that no statement covers and that is not over by [the rules for a lost disk](#a-disk-that-is-lost).

A start opens `node.json` and then locks it. The shut writes over the same file, under the same lock, and a start reads it only behind its lock. So one that opened it before reads the
overwritten one (m5). A crash in the middle of that write leaves no identity either, and the shut goes on from the mark, which has the old text.

## Crashes

| When | What is left, and how it goes on |
| --- | --- |
| before `L2` | nothing has changed on the old disks and in etcd. Go on, or start the old daemons again |
| `L2` to `L7`, `rollback-run` dies | its log goes on with the same transition; `L2` and `L7` find their own records in etcd, also behind an unknown answer |
| **anything else behind `L2`**: the directory of `rollback-run` is lost, a new daemon dies before `L7`, an old daemon started between its statement and `L3` (N5), one disk is lost ([more](#a-disk-that-is-lost)) | nobody serves. **Begin again, always the same way:** new empty directories, a new generation, new statements of the old *and* of the abandoned new directories, and a new plan that **supersedes** the transition by name. Its `L2` compares the old hold and moves hold and reservation; the old key of the generation stays used up (N2). Its `L3` shuts the abandoned directories too. A mark or a retirement of a superseded transition counts as an answer: the directory is shut and retired, whoever did it (M3). The set is still there |
| etcd is restored from before `L2`, behind `L3` | `L7` finds no hold. Begin again; the plan has the superseded transition from the marks. `L2` compares its hold and its records as they are in etcd, also as absent if they are, and takes the epoch and serial above what the statements know (N1) |
| a new daemon dies behind `L7` | **A `committed.json` at any of the three means that the volume has formed**, even if the others do not know: A serves before it tells them. Then it is a takeover as under every authority, and never "begin again" as if nothing had been written (B4). If none of the three has one, the volume has not formed: begin again (the row "anything else"), or take it over, which works too. **Not one after the other:** a successor serves without any `committed.json`, so behind a takeover beginning again gives up what it wrote, and needs `--served` for it |

A volume that has formed can be rolled back once more on purpose: its authority is then one that served, its slots are counted, and the operator approves their
loss with the plan. That is also the way on where a restored etcd does not know the rollback and no newer copy of etcd exists. (N3: a takeover before the first write needs no second rollback.
Each node has a frame of its own from the start, as before the commit of a takeover, and the tests of R2 take such a volume over, also by a cold start. As under every
first authority, a B that is lost before A and C have any frame of its journal has to come back once: A and C cannot know what it wrote.)

`rollback-plan` wants the statements of **all** directories that etcd's activation, the marks and a superseded transition name, and refuses an authority that may have served and is not named as such
([next section](#what-is-lost-and-the-word-for-it)). So nothing hangs on the operator's memory.

## What is lost, and the word for it

**Each authority counts its slots from 1,** so one highest number says nothing. A statement has the highest slot of each authority, and a record that names a slot and not of which authority is an error. The plan adds up:

| Authority | Lost |
| --- | --- |
| that of the set | its highest slot less the cut |
| one that ended before that of the set began | nothing: the set has what is left of it |
| every other one | all its slots |

What ended before is known from the takeovers that the nodes and etcd keep, and from the predecessors that a restored authority names, and not from the epoch. What is not known counts. So the number can be too many (what an earlier rollback gave up counts again, and so does a
slot that was declined), and never too few as far as the disks know: what only a lost disk had is not in it. The cut in the record of a retirement is left out, as the directories of that authority have the slot themselves. The sum and the
highest slot of each authority are in the terms, and `rollback-plan` and `rollback-approve` print both.

**The word.** Going back is for the authority of the set and those that followed it up to that of etcd, so for them the number is enough. `rollback-plan` wants `--served HASH`, one for each, and lists all that are missing, for

- a restored authority with a `committed.json` or a slot;
- a successor of one, by takeover, with a slot, or if etcd names it: who only begins again takes that volume for one that never was, and a successor leaves no `committed.json`;
- any other with a `committed.json` or a slot that etcd's lineage does not have.

One that ended before that of the set needs none. Slots of an authority that nothing else knows are refused: a directory is missing.

## A disk that is lost

There are three ways to know, without its directory, that a launch is over. The plan, the terms and `rollback-approve` name each such launch openly.

**1. A takeover has ended it.** A node lost its disk and came back behind a takeover, and journals and authorities still name its old launch. The plan takes it as over if and only if every place that names it is an
authority that ended before the active one. Its proof in the loss plan is the hash of the active authority, which etcd names. *Why:* a takeover commits only when each launch that joined
the predecessor is closed, C's as well: `C4` counts them from the join records, the creators and the attempts, and `C2` or an attestation closes each. A cold start wants a proof of the end of each.
And every commit and every read goes through the one sequencer launch, which is always among them. So a launch of C that nobody counted can do nothing either: the authority under which it could is over. A rollback that ended an authority counts the same way.

- Refused is one that the **active** authority names, or that joined it: take the volume over first. So is one in a stored successor that never served, in a journal of an unknown authority, and in an earlier rollback that was not committed. A committed one counts as its authority: over once a takeover ended it.
- Etcd has only the last predecessor. Those before it come from what the nodes keep of the last takeover (`Kept`), and only from a file that fits etcd's activation in every field. If no node has it, launches from before the last takeover stay refused.
- This rests on takeovers that move the sequencer, as all do today. Who builds one that keeps it has to look at this rule again.

**2. A person says so,** for a disk that dies behind `L2`. Its shut or its retirement never comes, and the hold refuses a takeover, `PutPolicy` and everything else but a rollback that supersedes it.
`rollback-plan --gone NODE --superseded-plan DIR` takes the directories of **one** node as gone. It wants the superseded plan itself, checked against its hash in etcd, and for an old directory exactly the statement that this plan had.
Such a directory gets no shut and no retirement, and nothing of it is kept. The proof is the hash of the superseded plan, and the operator types the words `and the disk of NODE is gone` behind the usual text. *Why one is safe:*

- `rollback-state` held the lifetime lock, so every launch in the statement had ended. A launch never comes back, as each start makes a new one, and the old authority names only the old ones. So a daemon that starts
  there later has no right as sequencer or partner. It commits nothing and answers no read, with `all_origin_etcd_gate` or without: every read goes to the sequencer, also one that C or the lab export gets.
- A takeover of the old volume would need a reservation in etcd, which the hold refuses and later the new authority, and the disks of two nodes. The other two are shut and retired. So one disk alone brings nothing back, even with an etcd
  from before `L2`. **Two could,** so two are refused.
- If something names a launch of that node that the statement does not have, a daemon ran there since. That is refused as in rule 1.
- If the disk turns up again, `rollback-state` still works on it, and a later rollback can name and shut it. Until then keep every daemon off it.

**3. A person says so, and no takeover can begin any more** (2027-01-02, off as all of this). The partner's disk died, and then the launch of the sequencer ended too: each takeover is refused, as the lost disk alone could know
of a write that a client was told of ([Takeover, part 24](../spec/Takeover/24-a-new-disk.md#what-it-does-not-cover)). `rollback-plan --gone NODE` without `--superseded-plan` takes the launches of that **one** node as over if
each authority that names them, and did not end before the active one, has its *sequencer* in a statement. The proof is the hash of the active authority, and the words are those of rule 2. *Why it is safe:* every commit and every
read goes through that one launch, which has ended, as its statement holds the lifetime lock, and its directory gets shut. A takeover takes the disks of two nodes, and both others get shut, so nothing else of them may be gone.
If the lost disk turns up again, its daemon can do nothing alone. The plan is refused if a sequencer has no statement, if nothing of the node is gone, for
a journal of an unknown authority, and for a plan that supersedes a rollback (then rule 2; if etcd is from before that one, rule 3 holds and its plan cannot be compared). What only the lost disk had is in no count of lost writes. The node needs a statement all the same: of a *new* disk, that was started once. The command does not check that no takeover can begin: that is the operator's to know, and where one can, it loses less.

An abandoned **new** directory of that node (rule 2) may be gone as well, without a statement, if the superseded rollback was not committed: a daemon forms only once etcd names its authority, so it never served. If it was committed, it may have
served, and the way on is a takeover. An old directory that is lost behind the commit needs nothing: it was shut and retired.

**What stays stuck,** as nobody can prove more: two nodes lost behind `L2`; the superseded plan lost too (so keep `PLAN` and `RUN` on two hosts); a disk lost behind `L2` and an etcd from before it. The words are in the plan and in the text of
`rollback-approve`, but the approval token has no field for them.

## What is refused

A set that is not `CAPTURED` and released. More than one volume in the closure. A set with transactions for nodes without them, or the other way round. A node whose old
directory cannot be read whole, or is gone but for the three cases [above](#a-disk-that-is-lost): its launches have no proof, and a rollback without them needs the broker (not in this
version). Two daemons on one of the old directories. An emergency. A set of another cluster or closure, or one whose epoch is not below that of the **new** authority (M5).
`all_origin_restored` without `all_origin_etcd_gate`, or with `all_origin_nfs_lab_restart` until its tests exist: C comes back by a takeover.

## What changes in the spec

Openly, with the slice that builds it (M7):

| Spec | Now | Then |
| --- | --- | --- |
| Takeover part 4, `L2` | allocates the generation | a rollback brings it; `L2` claims it, create-only |
| part 4, `L3` | renames into `loss-preserved/` | or shuts in place, with a mark and the digest of all files |
| part 4, `L4` | the promise at the prospective A and B | a rollback has none: a new store of another generation cannot hold one about the old. The old stores are retired first thing in `L7`, and the mark covers the time before |
| part 4, plan | no place for the terms | `terms_sha256`, only for a rollback; its registry revision is that of the activation, as a volume without a takeover has no reservation (m2) |
| part 5, typed request IDs | needed before a loss is activated; tag 1 barred | needed before any protocol lets a client bring an ID; until then an ID is bound to its authority |
| part 1, `lifetime-exclusion` | four facts | how a rollback shows each |
| part 7, `P1d` | no second retirement | a retirement by a superseded transition is a receipt for the one that supersedes it |

## Slices

| | What | Shown by |
| --- | --- | --- |
| R1 | the restored view: a checkpoint as a base file with all its answers; `rollback-check` | a set of three real daemons, checked and read back; each fault of the validator. *Built 2026-12-31* |
| R2 | `RestoredAuthority`; a daemon that installs one, starts again under it, and is taken over | in process: files, IDs, checkpoints and trims over a kind 19, a takeover, also right behind the formation (N3), a cold start; a missing or another view; an authority that etcd does not name yet. *Built 2026-12-31* (`internal/normalnode/restored.go`) |
| R3 | handles with the generation. *Built 2026-12-31: [Lab mount](Lab-mount.md#file-handles)* | the server; an old handle after a rollback, and after a takeover behind it |
| R4 | etcd: `L2`, `L7`, supersede, the refusals under a hold | contract tests over memory and a real etcd, races with a takeover before and behind `L2`. *Built 2026-12-31* (`internal/coord/rollback.go`); `rollback-plan` and `rollback-run` use it |
| R5 | `rollback-state`, `rollback-shut`, `rollback-retire` | starts of a daemon on a shut directory, also one that had opened the file; a crash at each write. *Built 2026-12-31* (`internal/recovery/rollback/olddir`, `internal/cluster/shut.go`) |
| R6 | plan with terms, approve, run, install; the machine | every step cut in two; the whole way with three real daemons; begin again before and behind the commit. *Built 2026-12-31*: [the commands](#the-commands-in-order), `internal/recovery/rollback`, `internal/daemoncli/rollback_plan.go` and `rollback_run.go` |
| R7 | S01 step 5 and S02 in VMs with real ZFS and a Linux client | *Passed 2026-12-31* on three FreeBSD VMs with a Rocky client: [what was seen](#seen-in-vms) |
| R8 | [`snapshot pack`, `seal` and `key`](../spec/Backup-policy/06-pack-and-seal.md): from the held snapshots to `SET` by commands | three real daemons and a real etcd in one process, with a model of ZFS, to a volume that is back; damaged and foreign archives. *Built 2026-12-31* |

## Seen in VMs

`TestLabRollbackThreeVMs` (`tools/cloud/takeover.sh`; 18 min, 2026-12-31, on `eb5a9b05b`, its first run; 19 min on `b52c416ed`, with a set that `snapshot pack`, `key` and `seal` made of the held snapshots; 17 min on `f0e7f8f41`, 2027-01-01, with the larger bound of ended authorities: commits 2 min 8 s and 2 min 4 s after the first statement). Daemons on ZFS datasets of their own, a real etcd, the stock Linux client, and only the commands above.

- **A wrong set** (step 6 of S01, 2026-12-31): eight kinds are refused by `rollback-check`, each by its reason, with no file, snapshot or hold changed ([list](../todo-notes/cb5.md)).
- **Back to the set.** Two files were written after the set; the new volume has exactly the files of the set and takes writes at A and at C. From the first statement to the commit: 1 min 49 s.
- **The old side.** `zfs diff` against a snapshot of the stopped volume: nothing changed in the journals and the data, and in the control directory only what shuts it. A daemon on it does not start.
- **The client** kept its mounts and one open file: each gets `ESTALE`. It has to mount anew.
- **An older etcd (S02),** a copy of before the rollback, put under the running new volume: all three gates closed, no write was confirmed, and `etcd-accept` was refused at each node (`ETCD_FORGOT_WHAT_THIS_NODE_SAW`).
  A second rollback to the same set, with `--supersede` and `--served`, went through (2 min 34 s), and what the first new volume wrote counted as lost.
- **A takeover behind it,** with A's power cut and a real broker: `FINISHED` 57 s after the command, and C's mount went on.

`TestLabRollbackTransactionsThreeVMs` is the same with `all_origin_transactions` ([part 24](../spec/Transactions/24-a-set-with-transactions.md)): 13 min on `cc99d6035`, 2027-01-01. The last change
before the set is a transaction. The new volume has the files of the set and not the move behind it; the first `homelabfs transaction` of before the rollback, given once more, does nothing (`rolled_back`); new ones go,
also behind a takeover. Commit 2 min 21 s after the first statement, the takeover 1 min 37 s. Its first run, on `c904b28e5`, failed at `rollback-state`: no volume that had decided a transaction could be stated.

`TestLabRollbackSetCutThreeVMs` (18 min on `b51c071d7`, 2027-01-02): the power goes as soon as the first file of the start that a set needs is on a disk. First that of A: C takes over, the set ends `INCOMPLETE`, and every transaction is there.
Then that of all three nodes, in a set that B takes. No takeover begins (such a volume has no cold start), and the volume goes back to the packed set, 1 min 44 s after the first statement. Its first runs found that `rollback-state` could not
read the base of a takeover with transactions.

Not shown there: a power cut in the middle of a rollback (each step is cut in two in one process only) and a second pool. Two rollbacks to one set, never to two sets.

Each slice is off by itself: nothing calls it, or a key that is off by default. R3 is the exception: it is on for the lab mount of all-origin volumes, which is
off by default itself. R2, R4, R5 and R6 get an independent review.

## Decisions

1. **The generation is made by the operator's command and not by etcd,** as the new daemons need it before they have a launch that the plan can name. `L2` refuses one that etcd or a statement has seen, also when it supersedes.
2. **Shut in place instead of a rename.** The digest of all files in the statement is what a rename with a manifest would have shown.
3. **Nothing on the old disks changes before the approval,** so there is no way back to build, and none to get wrong.
4. **The commit is etcd's,** and the nodes have everything on disk before it, as at `I3` and `I4` of a takeover.
5. **No node may be missing.** A rollback is no emergency; a volume with a lost node is taken over first and its third node brought back. The launches of the lost disk are over by then
   ([rule 1](#a-disk-that-is-lost)). Only where no takeover is possible one node may be missing: behind `L2` (rule 2), or with the partner's disk and the sequencer's launch both gone (rule 3).
