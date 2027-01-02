# Upgrade three nodes without a full stop

> **What:** the order in which the daemons of A, B and C get a new build while clients read and write, and what each step costs.
> **When:** before you upgrade a volume with three nodes, or change what a restarted daemon may do.
> **Sections:** In short; Which volume can do it; The steps; With transactions; If something goes wrong; The way back; Hosts that go down for longer; Shown, and not shown.
> This summary is not normative; the text below decides, and for the protocol [Takeover](spec/Takeover.md) decides.

Task `m15`, 2027-01-01. Tried in VMs only. A, B and C are the roles that the authority gives: A orders the writes, B confirms them, C serves the clients.

## In short

| Node | Can it change its build without a takeover? | What clients at C see |
|---|---|---|
| **B** | Yes. Its daemon stops, and starts again in the living guest | Nothing. A and C go on alone |
| **C** | No. Its new start has no right to serve, so it needs a takeover | **One pause,** from its stop to the end of the takeover |
| **A** | No. It stops for good, and a takeover gives its work to B's node | Nothing more, if it is the same takeover as that of C |

So **an upgrade without any pause is not possible today**, and one takeover is enough for all three. The three daemons are never all down.
The pause is that of a [takeover](spec/Takeover.md), mostly the time in which a person approves the stop of A's guest. A hard mount waits and goes on; no client gets an error for a confirmed write.

**The price:** from the stop of B to the end of the takeover only A and C have the new writes. Once A is stopped, and until the takeover has copied them to B, C alone has them. If C's disk is lost in that time, a person has to decide what goes on.
So do not leave a day between the steps. Behind the takeover the third copy is back once A has started again.

## Which volume can do it

- One with the [keys of a whole takeover](spec/Takeover/19-the-successor.md#the-keys-of-a-whole-takeover) on all three nodes, and for NFS clients with `all_origin_nfs_lab_takeover`. Without them every step stops all three, as in `tools/cloud/mixed-versions.sh`.
  With `all_origin_nfs_lab_restart` instead, [C comes back by itself](design/Lab-mount.md#node-c-comes-back), but A never does, and `--version-gate` is refused there.
- **With transactions** the order is [another one](#with-transactions), and all changes wait from the first stop to the end of the takeover.
- **The old and the new build must know each other's records.** The notes of a release say it. In doubt try it in VMs: `HFS_UPGRADE_FROM=COMMIT` with the test below.
  A build from before PR 209 (2027-01-02) ends up to five sessions with each newer node over the first frame of that node's journal and over each trim. Each comes back by itself.
  And unless A and the lost node both have PR 209, `takeover-start --owner-stays` can be refused for good if that node was lost right behind one of these.
  The daemon of a build from before 2026-12-31, 19:04 (PR 156) does not say what it loaded, so the broker has no [inventory](spec/Takeover/11-broker-process.md#who-writes-the-inventory) for A's guest and cannot stop it: not by this page.
  A build from before 2026-12-31 gives its NFS clients other [file handles](design/Lab-mount.md#file-handles): they have to mount again.
  A volume that was made with **both** `all_origin_transactions` and `all_origin_nameless_end` by a build from before PR 215 (2027-01-01) has no upgrade: newer builds refuse it, and it begins anew ([why](spec/Transactions/23-no-end-of-the-ledger.md)). The same the other way: no older build goes on with such a volume of a newer one.
- A serves no client then ([why](spec/Takeover/21-a-node-that-comes-back.md#the-cold-start)). A mount at A moves to C first.
- **Clients at B** ([`all_origin_nfs_lab_partner`](design/Lab-mount-without-C.md)) wait from step 2 on, as a B that started again serves nothing before the takeover. So let them mount at C first. Not tried with this page.
- No set, rollback, fill or other takeover may be open, and `takeover-plan` on B and C has no block.

## The steps

`FILE` is the configuration of the node on which the command is given. Wait for the last column before the next step.

| Step | Do | Go on when |
|---|---|---|
| 1 | On C and B: `takeover-plan --config FILE --volume UUID`. Look that the broker, the approvals and the [statements of each guest](spec/Takeover/11-broker-process.md#who-writes-the-inventory) are ready | Exit code 0 and no block on both |
| 2 | **B:** put the new program in place, end the daemon (`TERM`), start it with the same options but without `--ordered-formation-dir`, and with [`--version-gate`](spec/Versioning.md#ew2-version-gate) | B's log has `version gate: this build reads all that the control directory has`, its process runs the new file, and clients at C still write |
| 3 | **A:** put the new program in place. Its daemon runs on with the old one. See to it that the daemon does not start by itself at the next boot (`homelabfs_enable=NO`) | The file is there |
| 4 | **C:** as step 2, while A runs and leads. *The pause begins* | C's log has the same line |
| 5 | *Before it, B and C can still go back one by one. Behind it only all three together, with one more pause, and not from every build:* [the way back](#the-way-back). **C:** `takeover-start --cold --config FILE --volume UUID --lost-node A --authority HASH`, then approve the stop of **A's guest** and carry the questions of the broker, [as in every takeover](lab/Runbooks/06-takeover.md#3-one-takeover) | `state` is `FINISHED`. *The pause is over* |
| 6 | **A:** give the broker's [grant](spec/Takeover/11-broker-process.md#grant-as-built), start the guest, copy the two files of `takeover-base` from C, start the daemon as in step 2: [the return](spec/Takeover/21-a-node-that-comes-back.md#the-return) | `takeover-plan` on A for the loss of B has no block |
| 7 | The statements and the inventory again, as A's guest has a new launch | |

- **Which program a daemon runs:** `fstat -p PID` has its inode in the line `text`, and `ls -i` that of the installed file. `nfs-status` names a digest too, but only at a node that serves.
- **B first,** since a build that changes its mind about a file shows it there, where no client waits for it.
- **B and C before the takeover,** so that both of its nodes have the new build. Look at it yourself: only a newer build at the place of the command refuses an older one on the other node (`OLDER_BUILD`), not the other way round.
- **`--cold`** is right although A still runs: the daemons of B and C that the authority names are over.
- **The roles behind step 5:** B's node orders the writes, C's confirms them and still serves the clients, and A's keeps the third copy. A's can be restarted as often as you like, without a pause.
- **The next upgrade** is this page again with the new roles: A's node first (free), then C's as step 2 and A's as the place of `takeover-start --cold` with B's node as the lost one. *The clients of C have to unmount before C's daemon stops, and mount at A's node behind it,* as [C's mount ends there](design/Lab-mount.md#over-a-takeover).

## With transactions

With [`all_origin_transactions`](spec/Transactions/17-the-key.md) B alone has no free restart: what it confirmed of A's own work is in its memory only, and no change ends while B is away. So one pause has all of it, and C's daemon ends first, then A's:

1. Step 1, and the new program in its place on all three nodes. A's daemon must not start by itself at the next boot (step 3).
2. **C:** end the daemon, and leave it off. *The pause begins.* It is first, since a hard mount waits for a C that is off, but [a change that waits at C for A gets an I/O error](design/Lab-mount.md#over-a-takeover) if C's daemon ends then. One run in the VMs had A first, and its client got that error.
3. **A:** end the daemon. It may leave with an error that says `still retains published claims` and `BUSY`: [that is its usual end](Live-smoke-tests.md). Do not start it again before the takeover is over. Then `takeover-journals --config FILE --authority HASH`, and copy the file that it names to B, [under the same name, with mode 0600, owned by the user of the daemon](spec/Transactions/19-the-disk-of-the-lost-node.md).
   **Go on only if the command ended with 0 and both copies have the same SHA-256.** If it refuses, *do not end B's daemon.* It still has all in memory: start C with the old build, and `takeover-start --stops-recorded` there, without `--cold`, brings the volume back.
4. **B:** end the daemon, and start it as in step 2 above. Go on when its log has `this node has all journals of the lost node now`.
5. **C:** start it as in step 4, then steps 5 to 7. Do not wait with step 6: without the third node the volume takes changes only [up to a bound](spec/Transactions/18-one-node-away.md). Delete both copies of the file behind step 5.

**What can still go wrong in point 4:** B's log names `journals of the lost node` with an error. If it says that A had more than the file, A's disk was set back at some time. Then do not approve a takeover, and keep all three disks: only the file of the right disk helps.

From point 4 on only step 5 opens the volume again. It can be done with the new build or with the old one, as long as B and C run the same (for an old one from before PR 178 see [the way back](#the-way-back)).

## If something goes wrong

- **The new daemon refuses its disk** (`version inventory:` and a name): it has changed nothing. Start the old build again. `UNSUPPORTED_VERSION` is a file that the new build does not know. `CORRUPT` is mostly damage, but also a file in a journal that this build has no name for. `FOREIGN` is a file of another cluster or volume. On B nobody has noticed, if the volume has no transactions; on C the takeover is still needed.
- **B does not start at all:** without transactions A and C go on. Repair it before step 4. Without B there is no takeover.
- **C does not start:** the clients wait. Start the old build at C, and bring B back to the old one too, and go on with step 5. If the old build is from before PR 178, both guests have to start again for it ([the way back](#the-way-back)).
- **The takeover waits:** the status says for what. Nothing is lost while it waits. Do not end C's daemon then, if it does not have to be: a change that waits there gets an I/O error. It is ended and begun again as [any other](lab/Runbooks/06-takeover.md#3-one-takeover).

## The way back

- **Before step 5** each of B and C can start the old build again, if the new one wrote nothing that the old one cannot read. For B the test shows it with the two builds it names. Some changes [bar the way](spec/Versioning.md#downgrade-refusal), and the notes of the release have to say so.
  If the old build refuses its audit log for a kind of line that it does not know, move `replication-admin.audit.jsonl` out of `control_dir`, and keep it.
- **Behind step 5 a node alone cannot go back.** All three can, by another takeover and another pause, if the old build reads what the new one wrote. It is the next upgrade of the steps above, with the old program:
  1. **A's node first,** which costs nobody anything. It has a copy of all journals, so it is the trial. A build from PR 192 on, started with `--version-gate`, refuses here by name what it does not know. *Then there is no way back:* start the new build again, nothing has changed.
     An older one has no such flag for these volumes, and may meet an unknown record only in the takeover, with the volume closed. Then the way out is forward: the new build on A's and C's node, and another attempt with `--supersede` (not tried). So with such a one go by the notes of the release, or try the two builds in VMs first.
  2. `takeover-plan` on A's node, with the old build and B's node as the lost one, has no block.
  3. The clients of C unmount. With transactions, points 2 to 5 of [that section](#with-transactions) now, with A's node as C, B's as A and C's as B. Else the old program is put in its place on both, and C's daemon ends and starts with it. *The pause has begun.* B's must not start by itself at the next boot.
     C's node has files that A's has not, so this is the second trial. If it refuses, the new build goes back on C's node **and** A's, and the takeover of point 4 is done with that.
  4. `takeover-start --cold` **at A's node,** with B's node as the lost one, and the approval for B's guest. Then the clients mount at A's node.
  5. B's node comes back with the old build, as in step 6.
- **An old build from before 2027-01-01, 00:10 (PR 178)** does not take the word of a daemon that the earlier ones in its guest are over, and refuses point 4, and step 5 with the old build, by name (`CANNOT_FENCE`). With such a one the guests of A's node and of C's node have to start again, through their [launch guard](spec/Takeover/11-broker-process.md), where points 1 and 3 change the daemon.
- **An old build from before PR 185 (2027-01-01) is no way back for a volume with transactions:** from PR 179 the volume came back and took no transaction any more, most likely for a fault of that build behind a slow takeover.
- **What takes the way back:** a key or a command that only the new build has, as its records can be new. Do not use one before you are sure that you stay. Keep the old program, and a [set](spec/Backup-policy.md) from before the upgrade. A volume with transactions has no sets yet, so it has nothing to fall back on but its three disks.

## Hosts that go down for longer

This page restarts daemons in guests that live. To upgrade FreeBSD in a guest, or a host, for which the machine is away for minutes or hours, take one node at a time out and back in, with its role given away first: [one node away while the others serve](One-node-away.md).
That costs a takeover for each role, but the volume has two nodes that confirm and a successor in between.

## Shown, and not shown

`TestLabUpgradeThreeVMs` does the steps in three FreeBSD VMs, with a Rocky client that reads and writes files at C without an end. B goes to the new build, back to the old one and forward again. On an emulated machine (2027-01-01, 18 minutes) no round of the client took longer than 4 s while B changed three times, and 5 s before; the pause for C and A was 8 min 29 s, nearly all of it the takeover. At the end each round of the client is in its log once, and A could lead the next takeover with what it has.

`TestLabUpgradeTransactionsThreeVMs` does those of a volume with transactions, from PR 185 to this build, and the way back (21 minutes). From the first stop until the new pair led it took under 4 minutes in two runs, with a client that saw no error, and 4 to 5 minutes on the way back, when none was mounted. Each transaction that one build had confirmed has the same answer from the other, and the next one works.
`TestLabUpgradeBackThreeVMs` goes back without transactions to PR 156, which is from before PR 178, so with the guests of A's and C's node started again (22 minutes). Without that the old build refused the takeover by name. From the first stop of the way back until the new pair led it took 5 min 55 s; a new client at A's node then found each file of the one before, and wrote.

```sh
MEM=1536 TB=256 HFS_M1_VMS="n0 n1 n2 r0" go test -count=1 -timeout 180m -v -run 'TestLabUpgrade.*ThreeVMs' ./internal/daemoncli   # n0 to n2 off, r0 on
```

Not shown: a lab host, several volumes in one guest, clients at B, a build that writes a new format, and a way back that the old build refuses.
