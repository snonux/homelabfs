# Durability and read freshness, part 3 of 3: Reuse, journal trim and performance

> **What:** part 3 of 3 of [Durability and read freshness](../Durability.md),
> lines 466-594 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for reuse of the store across a restart (S5), journal
> trim (S6) with the S6b redo of a torn block, and the performance
> consequence. **Sections:** Reuse of the store across a restart (storage step
> S5, task k55, 2026-12-18); Journal trim (storage step S6, task k55 part 2,
> 2026-12-18); Performance consequence and validation. This summary is not
> normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Reuse of the store across a restart (storage step S5, task k55, 2026-12-18)

Switch `storage.Config.Reuse`, **off by default** and not switched on
outside tests before `o55` (S7, power cut on FreeBSD/ZFS;
[S5 plan](../../design/Storage-core-S5-plan.md) 8). With it off every start
rebuilds from genesis as in S4b; nothing below applies. It changes no
acknowledgement boundary and deletes no journal data (trim is S6).

With it on:

- **Writing.** The index syncs every commit. Before a commit the committer
  fsyncs every payload file written or truncated in the interval (C1, I2);
  a failed fsync writes no record and blocks the store. Each record names
  its journal mark: the last selected frame its catalog holds, the chain
  digest at it (D5) and the slot count (C2 checks it never goes back).
- **What a restart trusts, and how it checks it** (plan 6.2):

  | Trusted | Checked before serving |
  |---|---|
  | `index.db` and its checkpoint record | R1: format markers; `index.db` present and private; opened as an existing HFSIDX 2.0 file with no write; record CRC, version, a journal mark. D11 at every reuse: every catalog record recounted, derived records checked, totals and set digests equal to the record's. The service's own index verification at open runs as well. |
  | the record's journal mark | R3: a selected frame of this journal, same reference, same chain digest, slot count equal to the record's receipts. |
  | the journal | R2: complete verification from genesis (the floor is always none at S5). |
  | payload blocks | Not at open. Verified on every read, including every block redo reads, with Trim on or off. |

- **Redo.** The selected effects after the mark are redone through the
  normal apply path in one layer, without a cut, and committed once at the
  journal's end (R7, R8). The suffix is bounded: at most 40,960 frames and
  ten intervals of bytes (R5). Without pre-image logs (not built in part 1),
  redo can meet a block that a lost interval changed in part. That block
  fails its checksum, and the reuse is refused. Redo never merges
  unverified bytes, with Trim on or off.
- **Fall back.** Any refusal (a missing, stale, foreign or corrupt
  checkpoint, a mark not in this journal, a suffix over the bound, a redo
  failure) is `storage.ErrReuseRefused`. The store is closed without a commit.
  For R1-R5 refusals `index.db` stays byte for byte as it was. The service
  then rebuilds from genesis in a fresh workspace (`FreshWorkspace`). The
  refused workspace is preserved, never deleted, and no longer named by
  nfsdev's `workspaces/REUSE` pointer. Without a fresh workspace the start
  fails closed. A refusal never yields a shorter history: the result is the
  full replay or nothing. `Service.Reuse()` reports the outcome and reason.
- **Generation.** A reused workspace serves with a new generation (the
  caller's `Workspace.ID`), so handles from an earlier start stay stale.

## Journal trim (storage step S6, task k55 part 2, 2026-12-18)

Switch `storage.Config.Trim`, **off by default**; it requires `Reuse` (K2)
and is turned on only in tests and through `nfsdev.OpenTrimming` (no daemon
key). With it off nothing below applies. With it on
([S5 plan](../../design/Storage-core-S5-plan.md) 4 and 6.1):

- **Floor.** Each record names a `floor` and a `next_floor`, both SEALs.
  `next_floor` of record K+1 is the last SEAL at or below record K's mark;
  record K+1's floor is record K's `next_floor` if every holder allows it,
  so the floor trails the committed records by one (D4). The redo commit
  raises nothing.
- **When a segment is unlinked (T2).** Only after a commit whose record was
  reread (C5) and whose layer was dropped, never for the redo commit, and
  only closed segments ending at or below that record's floor, oldest
  first, each followed by a directory sync, and only if the segment after
  the floor starts with an OPEN naming the floor (`segment.TrimClosed`;
  the only other unlink is recovery's abandoned rotation file). A failed
  trim leaves the files for the next one.
- **What a trimmed start trusts.** The journal starts after the kept
  record's floor, or after its `next_floor` when the commit that raised
  the floor was lost (R2). Leftovers of a cut-short trim at or below that
  anchor are skipped. A journal that starts anywhere else is a stale index:
  the start fails closed, with no rebuild (genesis is gone), and journal
  and workspace stay as they are. The history, selection, operation IDs
  and receipts (D3) are kept only for the retained window; a reference
  below the floor is refused. An operation journaled again with the same
  ID after its first apply left the window is no longer caught by a
  receipt; the store refuses it by the kind's precondition (design
  Storage-core.md 6.1), tested for create, unlink, rename, write,
  truncate, setattr, link and reclaim (`TestDuplicateAfterTheWindowIsRefused`).
- **Redo over a payload ahead of the record.** The killed run can have
  applied operations the record does not cover. With Reuse on, the redo
  verifies each block it reads against the sums with the file's own length,
  and a Reclaim whose payload is already gone succeeds. A Write or Truncate
  whose payload is missing recreates it empty only when the object has no
  sum record (the trace of a Reclaim the killed run applied: it drops every
  sum before it unlinks); a missing payload whose object still has sums is
  a loss and is refused, with Trim on or off
  (`TestRedoRefusesARemovedPayloadWithSums`). Any block that does not
  match its sums is refused, with Trim on or off: a torn block (a kill
  between the payload write and the sum update) and a loss alike
  (`TestRedoRefusesATornBlock`, `TestRedoRefusesALostPayload`,
  `TestRedoRefusesALossAnEarlierRedoHides`).
- **Consequence (S6a).** With Reuse alone a refusal rebuilds from genesis.
  With Trim on there is no genesis: a kill in the middle of a rewrite can
  leave a volume that refuses to open (`TestTrimKillMidRewriteFailsClosed`).
  Trim must not be turned on outside tests until S6b (the torn-block
  exception with a durable L0) is merged. The requirement that reopen time
  stays bounded also stays open until S6b.
- **Refused while Trim is on (K9).** The controlled cut, its journal info
  and the controlled suspend, and `Store.Export` once receipts were trimmed
  (image 1.0 needs every receipt).
- **Defaults.** 8 MiB segments and a 512 MiB journal window when unset.

## Performance consequence and validation

With A, an unbatched sequential daemon write waits at least
`max(local journal sync, partner receipt) + commit/visibility work`. B would remove
the partner wait from ordinary replies but still pay local sync; fsync would wait
for the partner backlog. B trades lower possible ordinary-write latency for a
weaker failover guarantee. Group commit and bounded pipelining can amortize sync
cost under either option without acknowledging past a missing required prefix.

The historical [PoC benchmark](../../PoC-fuse-and-benchmarks.md) measured host
FUSE/ZFS at 1278.9 random 4 KiB write+fsync IOPS (about 0.782 ms per serial loop),
and 9p/FUSE/ZFS at 867.8 IOPS (about 1.152 ms). Median run fsync p95 values were
0.750 and 0.954 ms respectively, excluding the write syscall. Sequential buffered
writes were 303.3 and 241.7 MiB/s. These are transport-only observations with no
journal or replication. They cannot quantify A versus B latency without partner
and journal measurements; illustrative extra per-write waiting of 1 ms on a
1.152 ms serial loop would reduce throughput to about 465 IOPS. This is arithmetic,
not a prediction or measured network cost.

Future approved tests must exercise positive and rejected operations, short
writes, concurrent barriers, denied access, delayed apply, interrupted accepted
writes, partner loss, daemon restart, journal replay and crash windows. Verify
read-after-write and rename atomicity, permission freshness, writable mmap sync,
directory persistence and cached old-generation fencing on each supported native
adapter and separately on the full 9p path. Include an external oracle of replies
and recovery, and loss of both volatile copies where applicable. No tests were
run to establish these promises while drafting this spec.

References: [Replication](../../Replication.md), [filesystem semantics](../../Filesystem-semantics.md),
[platform contract](../../Platform-interfaces.md), [performance](../../Performance.md),
[deployment gates](../../Deployment-tests.md), [test approval](../../Test-automation.md).
