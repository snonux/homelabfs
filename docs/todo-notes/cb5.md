# cb5: notes

W10 follow-up (t15): lab S01/S02 of the snapshot barrier (local orchestrator, disposable guests only, never with Rocky; reviewed fill first). Needs the daemon key of the t15 wiring follow-up.

Entry with the state and the next step: [TODO.md](../../TODO.md). Below is every note of the
task database until 2026-12-27, oldest first. An older note can be outdated by a newer one.

- Created 2026-12-22, priority none, tags agent, lab
- Depended on: nothing

- **2026-12-23** see C1 in [common notes](common.md)
- **2026-12-29** First half in VMs: `TestSnapshotThreeVMs` in `tools/cloud/three-nodes.sh`, [result](../lab/results/20261229-snapshot-s01-vm/README.md). DECIDED: the daemons run there as a user of their own, since a policy never gives the daemon's user the Recovery level; root sends `backup-release` by `nc`, as no client for that exists (EW4). DECIDED: one crash of A, by a power cut under HELD; the shorter phases were stopped by their deadlines only. Found: Linux keeps back opens by name in a directory while a new file waits in it, for the whole time under HELD.
- **2026-12-30** Looked at again with the takeover on main: it does not unblock steps 4 and 5 of S01 or S02. No daemon runs `L1` to `L7` (`internal/recovery/loss` has no caller there), nothing restores a set outside of tests, and the snapshot keys exclude C's restart and the resync. A takeover is refused by a node that has the barrier.
- **2026-12-31** That refusal is gone. The barrier captures with the producer beside clients too, which a takeover needs, and the next sequencer ends a set that a lost A left open ([rules](../spec/Checkpoints-W3-producer.md#a-set-beside-clients)). DECIDED: one producer for each store, so the two checkpoint keys exclude each other; no step of a takeover waits for a set or asks about one; a set of the current checkpoint gets that one, read back whole. Found on the way: a turn under the barrier counted as a look for room, so a full view would have refused writes for good behind a release. In process: a set held as A dies, a pair that goes down before the first write of its authority, sets over two takeovers. Independent review: no fault in the data. Cured: behind a set a full view got no room before the next interval, and in one case said `NO_SPACE` (the loop now takes its turn right behind the release); a transition was accepted beside the barrier with clients; a set at a producer that has stopped for good is refused before the gate closes.
