# Upgrade three nodes without a full stop

> **What:** the order in which the daemons of A, B and C get a new build while clients read and write, and what each step costs.
> **When:** before you upgrade a volume with three nodes, or change what a restarted daemon may do.
> **Sections:** In short; Which volume can do it; The steps; If something goes wrong; The way back; Hosts that go down for longer; Shown, and not shown.
> This summary is not normative; the text below decides, and for the protocol [Takeover](spec/Takeover.md) decides.

Task `m15`, 2027-01-01. Tried in VMs only. A, B and C are the roles that the authority gives: A orders the writes, B confirms them, C serves the clients.

## In short

| Node | Can it change its build without a takeover? | What clients at C see |
|---|---|---|
| **B** | Yes. Its daemon stops, and starts again in the living guest | Nothing. A and C go on alone |
| **C** | No. Its new start has no right to serve, so it needs a takeover | **One pause,** from its stop to the end of the takeover |
| **A** | No. It stops for good, and a takeover gives its work to C | Nothing more, if it is the same takeover as that of C |

So **an upgrade without any pause is not possible today**, and one takeover is enough for all three. The three daemons are never all down.
The pause is that of a [takeover](spec/Takeover.md), mostly the time in which a person approves the stop of A's guest. A hard mount waits and goes on; no client gets an error for a confirmed write.

**The price:** from the stop of B to the end of the takeover only A and C have the new writes. Once A is stopped, and until the takeover has copied them to B, C alone has them. If C's disk is lost in that time, a person has to decide what goes on.
So do not leave a day between the steps. Behind the takeover the third copy is back once A has started again.

## Which volume can do it

- One with the [keys of a whole takeover](spec/Takeover/19-the-successor.md#the-keys-of-a-whole-takeover) on all three nodes, and for NFS clients with `all_origin_nfs_lab_takeover`. Without them every step stops all three, as in `tools/cloud/mixed-versions.sh`.
  With `all_origin_nfs_lab_restart` instead, [C comes back by itself](design/Lab-mount.md#node-c-comes-back), but A never does, and `--version-gate` is refused there.
- **Transactions:** the same steps, but while any node is away a change of a client waits. So the restart of B is a pause too, and B has no session until the takeover: then all changes wait from B's stop on. Not tried. A build from before 2027-01-02 (PR 209) ends up to five sessions over each trim of a later one. And unless A and the lost node both have PR 209, `takeover-start --owner-stays` can be refused for good if that node was lost right after a trim.
- **The old and the new build must know each other's records.** The notes of a release say it. In doubt try it in VMs: `HFS_UPGRADE_FROM=COMMIT` with the test below.
  The daemon of a build from before 2026-12-31, 19:04 (PR 156) does not say what it loaded, so the broker has no [inventory](spec/Takeover/11-broker-process.md#who-writes-the-inventory) for A's guest and cannot stop it: not by this page.
  A build from before 2026-12-31 gives its NFS clients other [file handles](design/Lab-mount.md#file-handles): they have to mount again.
- A serves no client then ([why](spec/Takeover/21-a-node-that-comes-back.md#the-cold-start)). A mount at A moves to C first.
- No set, rollback, fill or other takeover may be open, and `takeover-plan` on B and C has no block.

## The steps

`FILE` is the configuration of the node on which the command is given. Wait for the last column before the next step.

| Step | Do | Go on when |
|---|---|---|
| 1 | On C and B: `takeover-plan --config FILE --volume UUID`. Look that the broker, the approvals and the [statements of each guest](spec/Takeover/11-broker-process.md#who-writes-the-inventory) are ready | Exit code 0 and no block on both |
| 2 | **B:** put the new program in place, end the daemon (`TERM`), start it with the same options but without `--ordered-formation-dir`, and with [`--version-gate`](spec/Versioning.md#ew2-version-gate) | B's log has `version gate: this build reads all that the control directory has`, its process runs the new file, and clients at C still write |
| 3 | **A:** put the new program in place. Its daemon runs on with the old one. See to it that the daemon does not start by itself at the next boot (`homelabfs_enable=NO`) | The file is there |
| 4 | **C:** as step 2. *The pause begins* | C's log has the same line |
| 5 | **C:** `takeover-start --cold --config FILE --volume UUID --lost-node A --authority HASH`, then approve the stop of **A's guest** and carry the questions of the broker, [as in every takeover](lab/Runbooks/06-takeover.md#3-one-takeover) | `state` is `FINISHED`. *The pause is over* |
| 6 | **A:** give the broker's [grant](spec/Takeover/11-broker-process.md#grant-as-built), start the guest, copy the two files of `takeover-base` from C, start the daemon as in step 2: [the return](spec/Takeover/21-a-node-that-comes-back.md#the-return) | `takeover-plan` on A for the loss of B has no block |
| 7 | The statements and the inventory again, as A's guest has a new launch | |

- **Which program a daemon runs:** `fstat -p PID` has its inode in the line `text`, and `ls -i` that of the installed file. `nfs-status` names a digest too, but only at a node that serves.
- **B first,** since a build that changes its mind about a file shows it there, where no client waits for it.
- **B and C before the takeover,** so that both of its nodes have the new build. A takeover with an older and a newer one is refused (`OLDER_BUILD`) if one has an ask that the other does not know.
- **`--cold`** is right although A still runs: the daemons of B and C that the authority names are over.
- C orders the writes and serves now, and B confirms. A's node keeps the third copy. Until the next takeover it can be restarted as often as you like, without a pause; B and C again cost what this page says.

## If something goes wrong

- **The new daemon refuses its disk** (`version inventory:` and a name): it has changed nothing. Start the old build again. `UNSUPPORTED_VERSION` is a file that the new build does not know. `CORRUPT` is mostly damage, but also a file in a journal that this build has no name for. `FOREIGN` is a file of another cluster or volume. On B nobody has noticed; on C the takeover is still needed.
- **B does not start at all:** A and C go on. Repair it before step 4. Without B there is no takeover.
- **C does not start:** the clients wait. Start the old build at C, and go on with step 5 if B's build takes it; if it says `OLDER_BUILD`, bring B back to the old one too.
- **The takeover waits:** the status says for what. Nothing is lost while it waits. It is ended and begun again as [any other](lab/Runbooks/06-takeover.md#3-one-takeover).

## The way back

- **Before step 5** each of B and C can start the old build again, if the new one wrote nothing that the old one cannot read. For B the test shows it with the two builds it names. Some changes [bar the way](spec/Versioning.md#downgrade-refusal), and the notes of the release have to say so.
  If the old build refuses its audit log for a kind of line that it does not know, move `replication-admin.audit.jsonl` out of `control_dir`, and keep it.
- **Behind step 5 there is none that was tried.** The records of the takeover are those of the new build. Keep the old program, and a [set](spec/Backup-policy.md) from before the upgrade.

## Hosts that go down for longer

This page restarts daemons in guests that live. To upgrade FreeBSD in a guest, or a host, for which the machine is away for minutes or hours, take one node at a time out and back in, with its role given away first.
That costs a takeover for each role, but the volume has two nodes that confirm and a successor in between.

## Shown, and not shown

`TestLabUpgradeThreeVMs` does the steps in three FreeBSD VMs, with a Rocky client that reads and writes files at C without an end. B goes to the new build, back to the old one and forward again. On an emulated machine (2027-01-01, 18 minutes) no round of the client took longer than 4 s while B changed three times, and 5 s before; the pause for C and A was 8 min 29 s, nearly all of it the takeover. At the end each round of the client is in its log once, and A could lead the next takeover with what it has.

```sh
MEM=1536 TB=256 HFS_M1_VMS="n0 n1 n2 r0" go test -count=1 -timeout 180m -v -run TestLabUpgradeThreeVMs ./internal/daemoncli   # n0 to n2 off, r0 on
```

Not shown: a lab host, a volume with transactions, several volumes in one guest, clients at B, a build that writes a new format, and the way back behind the takeover.
