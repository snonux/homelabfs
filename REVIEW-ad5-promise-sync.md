# PASS with conditions: a name counts only when its directory is synced, `ad5-promise-sync` cb1d14ce

What it is: the independent review of cb1d14ce (base b968371b). Read it before the merge, and before the emergency commands or the handoff are wired.
Sections: Verdict, Conditions, Findings, `prepared.json`, What held, Not checked, What ran.
Tests: branch `ad5-review-promise-sync-tests` (89f51282), names `TestReviewPSync…`. A test named `Shows` passes while its finding is open and fails once it is cured.

## Verdict

**PASS with conditions.** The five places do what they say, and I found no failure that the change brings to a node with a usual setup. Nothing blocks the merge.
The same mistake is still in three other places (findings 1 to 3). In two of them an acknowledgement rests on it. The daemon cannot reach either of those two today.

## Conditions

| | Condition | Due |
|---|---|---|
| C1 | Finding 1: `ReplayStore.Load` syncs each record, `ORDINAL` and the directory before it answers | before `emergency-resume` or an effect of `emergency-apply` is wired |
| C2 | Finding 2: opening the registry syncs both roots before it trusts `FRONTIER` and `CURRENT`; `Boot` and `local.Restart` settle a witness that they do not rewrite | before anything outside of tests publishes to the registry |
| C3 | Finding 3: the handoff log gets the cure of the controller log, and existing evidence is synced before it counts | before the handoff is wired |
| C4 | Finding 5: `promise.Open` also syncs the control root and each file that it reads, or the spec says that a copy must be synced before the start | with C2 of `REVIEW-ad5-t5.md` |
| C5 | Finding 7: the release note names the new demand, and the error says "the daemon must be able to read this directory" | before the next build goes to a node that has an authority |
| C6 | Finding 6: a comment at `Store` says that one store at a time may use a control root; whoever wires it makes sure of that | when the controller is wired |

## Findings

**1. Medium, missed place: a consumed approval can be forgotten and used again.** `internal/emergency/hostreg/replay.go`, `TestReviewPSyncShowsAnApprovalUsedTwice`.

1. A process consumes an approval. It writes the record under its final name and ends before the syncs.
2. The next process loads the record as consumed. `Admit` for a resume with the same approval returns nil and writes nothing.
3. The power goes and takes the record. `ORDINAL` still has the old number, so `Load` sees nothing wrong.
4. The same approval is admitted for another apply, and the effect runs. The tie of the transition to its plan is lost too.

This is against the rule in the guard itself: "an approval is never admitted on a record that a restart could forget".
Today the daemon cannot get to step 2: a resume request takes no plan, and no effect is wired. The test asks the guard directly, and removes the file to stand for the power cut.

**2. Medium, missed place: the emergency registry.** `internal/emergency/registry/vfsstore.go`, `TestReviewPSyncShowsTheRegistryForgets`.

1. A process publishes revision 2. It renames `FRONTIER` and ends before the sync.
2. The next process sees a pending publish, completes it as designed, makes `CURRENT` durable and acts on revision 2.
3. The power goes. `FRONTIER` is back at 1, and `CURRENT` names 2.
4. Each later open answers `continuity lost`. By design nothing in the code clears that.

It fails closed, but a legal repair ends in a registry that is blocked for good. The daemon only reads the registry today; no code outside of tests publishes to it.

*The boot witness (low, the daemon does reach it):* `Boot` writes the witness only if it changed. If it is already the new one, nothing is synced, also when an ended process renamed it without a sync
(`TestReviewPSyncShowsAnEqualWitnessIsNotSettled`; the missing sync itself is read from the code). After a power cut the older witness is back.
Harm needs an older registry as well, which is just what the witness is there to notice.
By reading: the witness of the emergency journal (`internal/emergency/local/restart.go`, `settle`) is the same. `Restart` syncs everything else again, but this witness only when it raises it. Nothing outside of tests calls it yet.

**3. Low, missed place: the handoff log.** `internal/placement/handoff/store.go`, `TestReviewPSyncShowsTheHandoffLogForgets`. It has the form that the controller log had before this change.
`Load` syncs nothing, so the next process shows a record that a power cut takes away. By reading: `ensureDir` skips a directory that exists,
and `putEvidence` accepts evidence that is there without a sync, so a durable `COMPLETE` can name evidence that is gone. Only a library today.

**4. Low, a choice to know: one volume stops all.** `TestReviewPSyncShowsOneVolumeStopsAll`. If one volume's directory cannot be listed, only that volume is quarantined. If it cannot be synced, the whole store and so the start is refused.
The spec says so, and it is the safe side. A failed directory sync normally concerns the whole pool. No condition.

**5. Low: a promise store that was copied back.** `TestReviewPSyncShowsACopyPutBackIsNotDurable`. After a plain copy without a sync, `Open` syncs neither the files nor the name of the store's top directory.
`DUPLICATE` is answered, and a power cut takes the promise. This is the second finding of `REVIEW-ad5-t5.md`, in the store beside it. A store that the daemon wrote is not affected.

**6. Low: two controller stores on one root.** `TestReviewPSyncShowsASecondWriterIsNotSettled`. A store settles a log once and remembers that. If a second store then leaves a record without a sync, the first shows it and it can still go away.
Two daemons are kept apart by the lock on `node.json`. Nothing keeps two stores in one process, or a tool, apart. The controller is not wired yet.

**7. Low, a new refusal: the authority in a directory that the daemon can pass but not read** (such as mode 0711 of another owner). `TestReviewPSyncShowsAnUnreadableDirectoryStopsTheStart`, run as a normal user:
at the base the authority loads; now it is refused with `installed authority is not durable: … permission denied`, and a node with that setup does not start. `Configuration.md` says so.
The refusal is right, because without the sync nobody knows. But a person who updates sees it first at the start. The plan step of the journal repair now needs the same right.

## `prepared.json`

Leaving it out is **right** (by reading):

- A later process cannot use what an ended one prepared: `member()` wants the lifetime of this process in the manifest.
- The coordinator gets no receipt without a `Prepare` that worked, syncs included.
- `recordCommitted` syncs the same directory before `SERVING` is reported, also on a repeat. From then on `prepared.json` is durable too.

A small neighbour, no condition: a repeated `FormationAbandon` returns success for a directory that is already moved, without a sync. After a power cut that lifetime can be stuck. It fails closed.

## What held

- Controller log: a file sync or a directory sync that fails at each step, three tries each. Each is a refusal, and what was shown at last stays over a power cut (`TestReviewPSyncFailingSyncsAreRefusals`). Content that is unsynced under its final name is covered: the last record is synced before it is read, and only the last can be unsynced.
- The new map in the controller store is under the store's lock.
- Cost of a start: one directory sync for each volume and three for the levels above, not more with more entries (`TestReviewPSyncOpenSyncsOncePerVolume`). The controller log costs two for each log, once.
- The authority is synced once at the start. While it cannot be installed, the 1 s tick tries again, so one directory sync each second at most. After the install there is none.
- A sync that hangs now hangs the start; there is no time limit. The first promise would hang on the same disk, so this is not a new kind of failure.
- Read-only mount, on Linux: a directory sync works on a read-only bind mount and a read-only tmpfs, so the authority still loads.
- Same kind, looked at and fine (by reading): the fence broker's store, the launch permits, the lifetime and binding of the node, the origin journal, the closure store, received segments, the CSI records (rewritten at each open), and the guest boots (losing them only blocks).

## Not checked

- FreeBSD: whether a directory sync on a read-only ZFS mount or a snapshot works. No lab host was used.
- `loss.DirPreserver` and the receiver's root pointer: read, no attack of my own. The author's tests cover both.
- Real power cuts; all cuts are simulated.

## What ran

- Quick set on 89f51282 against cb1d14ce: PASS, 123 s. It includes the builds for FreeBSD and the linter.
- `TestReviewPSyncShowsAnUnreadableDirectoryStopsTheStart` skips as root, so in the quick set too. It ran on its own as a normal user, on cb1d14ce and on b968371b.
- No product code was changed.
