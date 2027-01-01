# mz3: first pass over the findings of the audit of 2026-10-30

> **Summary (not normative).** What: each finding of [the audit](20261030-multiwriter-review.md) held against `main` at
> `7cfdb707b` (2027-01-01). When: before `mz3` is closed. Sections: Result, The five defects, The seven design gaps,
> Found on the way, What to look at again, What ran.

## Result

**`mz3` stays open.** B1 to B5 are repaired. Of the design gaps D2, D5 and D6 are closed within named limits, D1, D3 and D4
in part, D7 not at all. Nothing that I found can lose a confirmed write: what is missing is refused, not done wrongly. All
of it is off by default and was never on real hosts.

| ID | State | What is left |
| --- | --- | --- |
| B1 to B5 | repaired | for B5, eight more tests of the same kind: repaired here |
| D1 | in part | **a write of the preferred owner itself**, a mount at B (both `9d5`); a fourth node (`nr3`, `n15`) |
| D2 | closed for NFS | mounts by FUSE stay refused |
| D3 | in part | `8r3`, `hb5`; sets with transactions; a node outside the replicas (`nr3`); emergency mode (later version) |
| D4 | in part | transactions from another node than A and over two volumes (`8w3`, later version) |
| D5 | closed in one process | no history from three machines went to the oracle (`jr3`) |
| D6 | replaced | 9p is gone; NFS has its own limit of 16 groups |
| D7 | open | `lz3`, later version |

## The five defects

| ID | In the code now | Tests |
| --- | --- | --- |
| B1 | `nativeGuestHostname` (`internal/labrunner/fault.go`) maps the three short names to `hfs-testN.test`; `admitNativeFault` and the private etcd compare with exactly that | `TestNativeFaultAdmissionRequiresExactPreparedHostname` (12 names for each guest) |
| B2 | `child_bookkeeping` (`tools/lab/smoke-probe.py`) holds the signals back around `fork` and `waitpid`; a child that is lost is never signalled. The other lab scripts that fork set no alarm | `test_smoke_probe.py`: a signal after the fork, after `waitpid`, and at the entry |
| B3 | `ReadJSON` (`internal/labrunner/plan.go`) reads the limit and one byte more, and refuses before it decodes | `TestReadJSONSizeLimit`, `TestReadJSONStrictDecoding` |
| B4 | `check-filesystem.py` and `check-io.py` remove their directory only after a pass, and else name it with the first error | `test_preserve_fixtures.py` |
| B5 | `internal/cluster/lifetime_test.go` sets the mode by `chmod` | the package passes with umask 022 and 077 |

## The seven design gaps

**D1, a write from every node.** Kept: the order, the origin's durable choice, the copy in the memory of a distinct node (nobody
counts itself: `recipient` in `internal/replication/origin`), no fallback to one copy, versioned records. The clients of B and C write one
volume at once in the daemon, also in VMs. Not kept:

- *The preferred owner A takes no write of a client of its own.* The library has it, the daemon refuses it by name (`TestNoSequencerServesAClient`,
  `OwnerOriginReady`; slice 3 of [Core-client-io](../design/Core-client-io.md#remaining-slices)). The NFS mount at A hands each call to C. So a client at A
  depends on C: without C there is no write at A, though A and B are well. `TODO.md` did not name this; it does now.
- *B has no mount.* Only callers in B's own daemon write there.
- *A node outside the replicas* cannot be an origin: a daemon wants three nodes, each with a copy. The model and the library have the case. The
  list of places is in [Takeover part 17](../spec/Takeover/17-moving-a-replica.md#where-the-code-knows-three-nodes-only).

**D2, reads from A's memory.** Closed for the guest path. A's view is complete, every node asks A for its newest cut, and A shows a write before its own disk
has it (`TestLogicalOwnerRAMBeforeDiskAndConflictingOrigins`). For caches the
[cache domain rule](../NFS-guest-path.md#cache-domain-rule) of 2026-12-17 took the place of the audit's demand: what the kernel of a guest keeps is outside
the guarantee, and two guests must not write one file at once. That is weaker than what the audit asked for. FUSE mounts of a shared volume stay refused until there is a barrier (G-08).

**D3, recovery and retention.** Kept: a takeover asks every node that could hold a write, and begins nothing if the only memory of one is gone (row `LostHistory`); what only
the origin had comes back (`LaggingSuccessor`, `AllRestart`); journals are trimmed only below a start that is agreed on, so without `all_origin_transactions` not at all. Open: the resync beside
a takeover and the check of `8r3`; a snapshot set or a rollback of a volume with transactions (refused); an origin outside the replicas; emergency mode.

**D4, transactions.** Kept within one volume: fixed identity and one final answer, one order with the writes of B and C, no half of one seen by a client, also over a takeover (row
`NewPartnerTransactions`, `TestLabTakeoverTransactionsCutThreeVMs`). Open, both `8w3`: only A can be asked, where the audit wants every node, and there is one volume only.

**D5, the oracle.** `CheckConcurrentHistory` (`internal/sim`) takes calls that overlap. It judges histories of clients at B and C over the code of the daemon (`TestClientOperationHistories`), and finds a planted fault.
Those run in one process with a network that the test controls. **The rows in VMs have a judge of their own,** which looks at each client's files alone. So no history of two nodes that change the same names on three machines was ever given to the oracle.

**D6, rights and metadata in the guest.** The 9p path was removed on 2026-12-17, and its findings with it. The same questions on NFS: one class is chosen, a group before the others, so a group can forbid what
others may (`fsservice`, `accessBits`); a new file has the caller's user and the folder's group within the one change that makes it; the mode is taken whole.
Left is the **limit of 16 groups**: a Linux client sends the first 16 and leaves the rest out without a word ([`auth_unix.c`](https://github.com/torvalds/linux/blob/master/net/sunrpc/auth_unix.c), `UNX_NGROUPS`).
The server cannot see that. A later group that permits is then missing, and one that forbids (mode 0604) too: the user counts as one of the others and may read. Read in the code, not tried. It is in the [NFS plan](../NFS-guest-path.md) now.

**D7, moving the preferred owner.** Counters, their exchange and a proposal exist, off. Nothing acts on it, and no handoff is wired. Until then a takeover is the only way to another owner. `lz3`.

## Found on the way

- *Eight tests that need a umask of 022 or 002,* the kind of B5. They failed with 077 and pass with both now: `TestStateDirectory`; `TestEntranceLevelsByKernelUser`, `TestEntranceKeepsPlacesForRecovery`,
  `TestReviewO15NonrootDaemon`, `TestReviewO15RootOnTheOwnSocket`; `TestShowAsAnotherUser`; `TestReviewSocketsTheRefusalThatComesLate`, `TestWhatTheFenceKeysName`. Each set a mode, or started a program as another
  user, and trusted the umask. No product code was wrong.
- *Pages that still said "unimplemented"* of replication, recovery and transactions. They have a dated line now.

## What to look at again

At the end, on the last commit:

1. D7, and the parts of D3 and D4 in the [later version](../../TODO.md#6-a-later-version).
2. D1: a write at A, and the fourth node.
3. D3: trim and resync beside a takeover, the space of removed files with transactions, a lost disk. Others changed these on the day of this pass.
4. D5: one history from three machines.
5. The gates that the [notes](../todo-notes/mz3.md) name: build, vet, race, format, linters, both systems. The audit's own race run was not complete. Since then whole race runs exist ([Handoff state](../Handoff-state.md)), the last one on `44136171c`.
6. The umask: `internal/normalnode` and `internal/daemoncli` were only searched for such tests, and the files found in `daemoncli` ran. `powercut` and `storagecrash` did not run, `fsservice` and `replication/sequencer` not to their end.

## What ran

Without `-race`, with umask 077: all packages of `internal/` but `normalnode`, `daemoncli`, `powercut` and `storagecrash`. The only failed tests were those above, repaired since.
**`fsservice` and `replication/sequencer` did not get to their end:** the run was cut off after 23 and 19 minutes, side by side on 4 CPUs, with no failed test and none that hung in `fsservice`; `sequencer` printed nothing. A search finds no test in them that needs a wide mode. With both umasks: `internal/cluster` and the repaired tests. Besides: the named tests of `labrunner` and `normalnode`, `test_smoke_probe.py` and
`test_preserve_fixtures.py`. The rows in VMs were not run again; their results are in the [run sheet](../lab/Native-suite.md#8-rows-in-vms).
