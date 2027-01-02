# The lab mount without node C

Built 2027-01-01 for task `9d5`, off by default, for disposable data only, never on the lab. It extends the
[lab mount](Lab-mount.md): clients at A and B go on writing while C is gone, without a command.

## Why

The owner A takes no write of its own clients: a change is confirmed once it is on the disk of its origin and in the memory of A, and those must be
two nodes ([roles and commit](../spec/Replication-protocol/01-roles-grants-commit.md)). So A hands each call of its clients to C. Before this key B served nobody, and without C
nobody could write at A, although A and B were well (D1 of the [audit's first pass](../reviews/REVIEW-mz3-first-pass.md)).

An A that is an origin itself would be simpler to use, but each cold start and each takeover relies on A having no
writes of its own. B already is a possible origin: it can write since the distributed core began. So B serves too.

## Switch it on

`all_origin_nfs_lab_partner`, on all three nodes or on none, beside `all_origin_nfs_lab_mount` and
`all_origin_nfs_lab_takeover` or `all_origin_transactions`. `authority-first` refuses nodes that differ. Then B has an export of its own, at its
`all_origin_nfs_lab_listen`, which its guests can mount as those at C do.

## Who takes the calls of A's clients

- C or B, whichever said first that it serves; C if both do. Each says so to A on every new session. A then stays with that node until
  that session ends or the node says that it serves no more. C takes them back only after that.
- A's log says `the calls of this node's clients go to another node`, with the node, and each time that it changes. If none of the two takes calls it says
  so once, `status` says `BLOCKED`, and A closes the connection of each client that asks. A hard mount connects again and waits.
- Behind a takeover the sequencer has one partner, and only that one.
- B serves its first client once C has given the root its mode.

## The call that was under way

| The call | What its client sees |
| --- | --- |
| It changes nothing (GETATTR, LOOKUP, ACCESS, READLINK, READ, READDIR, READDIRPLUS, FSSTAT, FSINFO, PATHCONF, COMMIT) | The other node answers it |
| A change, and A has had no request at all from that node since | The other node does it. The first one begins none for a call whose session has ended |
| Any other change, also if that request was one of the node's own clients | `NFS3ERR_IO`: in doubt. It is not repeated. It was done whole or not at all |

So at most one call for each loss of a node gets an error at A. The clients of B see none. A change in doubt never takes effect behind a later one:
either it holds the one slot that A gives at a time, and then nothing else is granted before it ends, or its request goes with the session.

## When everybody still waits

A gives one slot at a time. If a node **dies** (power, network) while it holds the slot, nobody knows what its disk has, so A grants nothing until
that node is back on its session or a takeover ends its slot. Under constant writing at C that is the usual case of a power cut, as a
write holds the slot most of its time. Then:

- C has only lost its network: all go on by themselves once it is back.
- A daemon that is **stopped** ends its write first, so the others go on at once.
- C has lost its power: writers at A and B wait until an operator ends that slot: one command at A [gives C up](../spec/Takeover/25-a-third-node-given-up.md), and both mounts go on (in VMs: row `ThirdDiesUnderMounts`, 4.5 minutes behind the loss). Reads go on, at A
  each behind the writers' tries of up to 5 s. One call of a client at A can get `NFS3ERR_IO` after 30 s: the one whose change was done and whose sync met the held
  slot. B then leaves that call, as nobody waits for its answer.

The same holds for B, where the command makes C [the new partner](../spec/Takeover/23-a-new-partner.md). `WAITING(slot-holder)` in A's log names the node.

## When B leads

Behind a takeover from A, B is the sequencer and takes no client. Without this key its export would be over. With it the daemon closes that export and opens one
at the same address that passes the calls on to C, as A's did. The clients of B connect again by themselves, and their handles go on. A call that was
under way may get `NFS3ERR_IO`, and the repeat of one that was done and not yet answered is told what the first one left (EXIST or NOENT), as after a
restart of any NFS server.

## Limits

- Each node that started again serves as it did before this key: behind the next takeover only.
- Not with `all_origin_nfs_lab_restart` nor `all_origin_nfs_lab_large`, which exclude a takeover.
- A's memory has room for the syncs of both origins that mount, twice that of the lab mount.

## Tests

With real daemons: `TestClientsGoOnWithoutTheNodeOfTheirCalls` (B or C stops), `TestCStopsWithinWrites`, `TestCIsCutOffWithinWrites`,
`TestTheMountAtBGoesOnWhenBLeads`, `TestClientsGoOnBesideTransactions`, `TestMountsAtAAndBGoOnWithoutC` (C is gone for good within a write, and is given up), and those of the independent review, `TestReviewPartner*`, here and in the simulator. In the simulator: `lab_mount_partner_test.go` in
`internal/normalnode`. With a Linux client in VMs, and a power cut of C: `TestLabMountWithoutCThreeVMs`, passed 2027-01-01: the clients at A and B had their next round of file work 29 s behind it, without an error.
