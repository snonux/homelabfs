# Report q15: W6, placement counters at frontend admission (slice 1)

q15 is too large for one reviewable change. This is its first slice: the
counters. The handoff controller and everything between the two are **not
done**; see "Remaining slices". q15 should stay open or be split.

- Branch: `claude/homelab-fs-cloud-task-2zzin2`
- Code commit: `b503eb0e`; merges of `origin/main`: `3b73db8f` (at `760f1d82`)
  and `df9714f5` (at `fc30ad6e`)
- This report is the last commit, alone, so it can be dropped at merge.
- `uname -n`: `vm`

## What changed

- `internal/normalnode/placement.go` (new). `Node.PlacementFrontend` wraps the
  `fsapi.Filesystem` a frontend calls and counts each request the filesystem
  admitted. `Node.PlacementSummary` builds the canonical summary (control
  kind 20) of the last five whole minutes, once per window.
- `internal/placement/count/flag.go` (new). `Counter.Flag` marks a bucket so
  that its windows are INCOMPLETE.
- Daemon key `all_origin_placement`, off by default; refused without the
  all-origin wiring.
- Small hunks in `normalnode/node.go`, `normalnode/replication.go`,
  `daemoncli/config.go`, `daemoncli/w1keys.go` and two key-list tests.
- Docs: `docs/spec/Preferred-owner-W6-wiring.md` (new), plus short entries in
  Configuration, Preferred-owner and the generated index.

**With the key on, nothing is counted in the daemon yet.** `replication-serve`
serves no filesystem, so no request reaches the wrapper. Nothing sends a
summary and nothing decides on one.

## Proof

### Red first

1. Tests before any code: build failure (undefined `PlacementOptions` etc.).
2. Tests against a pass-through skeleton: 16 of 17 failed. Excerpt:

   ```
   --- FAIL: TestPlacementForwardedRequestCountsAtItsFirstHost (0.00s)
       placement_test.go:263: counted 0 and 0
   --- FAIL: TestPlacementRebuildWhileTheClockIsBehind (0.00s)
       placement_test.go:506: started 100, want 111
   --- FAIL: TestPlacementNeedsLocalAdmission (0.00s)
       placement_test.go:378: unadmitted launch: skeleton
   FAIL	git.buetow.org/homelabfs/internal/normalnode	0.056s
   ```

   Most of the 16 failed on the skeleton's own `skeleton` error, not on a wrong
   count. The mutations below are the stronger evidence. The 17th,
   `TestPlacementFrontendIsTransparent`, passes on a pass-through by nature.
3. Daemon key declared but not wired: `TestNFSKeysAbsentChangeNothing` and
   `TestPlacementKeyTurnsTheCountersOn` failed
   (`unknown JSON key "all_origin_placement"`). `TestPlacementKeyNeedsAllOrigin`
   passed at that point for the wrong reason; mutation "key without
   all_origin" shows that it does test the rule.

### Mutations

30 deliberate faults in the last full run: 29 killed, one survived ("summary
while behind"). `TestPlacementClockSteppingBack` was tightened and the three
clock mutations were run again: all killed. The other 27 were not repeated
after that test change. Removing the lock in `charge` was tried separately:
`-race` reported a data race.

### Checks

One suite did not pass: `controlledruntime` under `-race` had one failing test
out of the whole package. It is a flaky test that is already on `main`; see
below.

On `3b73db8f` (before the last merge):

| Command | Result |
|---|---|
| `go test -p 2` on every package | exit 0, 1127 s |
| `go test -race` on normalnode, daemoncli, placement/{count,handoff,policy}, metrics, recovery/transition, retained9plab, runtimeprep | exit 0, 86 s |
| `go test -race ./internal/replication/simtest` | ok, 1347 s |
| `go test -race ./internal/controlledruntime` | **exit 1**, 1928 s: `TestRefreshRecordsRefreshLockWait` |
| `-race -count=15 -run TestPlacement` normalnode; `-count=5` daemoncli (no `-race`) | ok, ok |

On `df9714f5` (`origin/main` at `fc30ad6e` merged). That merge brought Go
changes only in `fencebroker` and `emergency/launchverify`, so the full plain
suite, `simtest` and the whole `controlledruntime` suite were not repeated:

| Command | Result |
|---|---|
| `go test -race` on normalnode, daemoncli, placement/..., fencebroker/..., emergency/launchverify | exit 0 |
| `go test -race -count=20 -run '^TestRefreshRecordsRefreshLockWait$' ./internal/controlledruntime` | ok |
| `go build ./...`; `go vet` on normalnode, daemoncli, placement | exit 0 |
| `GOOS=freebsd go vet` on normalnode, daemoncli, placement/count, cmd/homelabfs | exit 0 |
| `golangci-lint` on normalnode, daemoncli, placement | 0 issues |
| `doc_index.py check`, `check_doc_size.py`, `check_readme_size.py`, `check_links.py`, `split_doc.py verify` | OK |

`golangci-lint run ./...` over the repository, run on `3b73db8f`, reports 10
issues, none in a file this change touches (nfsfront tests 7,
emergency/hostreg 1, fsservice 1, storage 1).

**The flaky test.** `probe_retry_test.go:430: refresh wait 4.394299ms, probes 1`.
The test starts a goroutine that queues on a lock, sleeps 5 ms, releases the
lock and requires a wait of at least 5 ms. When the goroutine starts late, the
wait is shorter. This branch does not touch that package. Under CPU load it
failed 2 of 188 runs on untouched `main` (`760f1d82`; 2.17 ms and 1.08 ms) and
0 of 186 on this branch. Not fixed here, as it is outside q15; it needs a task
of its own.

### Default path unchanged

- `TestPlacementOffByDefault`: without the option, `PlacementFrontend` returns
  the given filesystem itself and no counter state exists.
- `TestPlacementKeyTurnsTheCountersOn`: files, descriptors and goroutines
  compared with the key off and on.
- `TestW1KeysAbsentChangeNothing`, `TestNFSKeysAbsentChangeNothing`: the key is
  in both lists.

## For the durability/exclusivity reviewer

This slice makes nothing durable and touches no ownership, fencing, etcd or
commit path. A wrong count can only mislead a later policy, which does not
exist yet.

Tested, all in unit tests with a fake clock:

- new lifetime after a stop: counters lost, INCOMPLETE until five whole minutes
- authority absent, not admitting this launch, replaced (same members, other
  members, other closure), and a gap without one. Replacement is simulated by
  setting the fields, because the node refuses a real one
- node closed
- clock stepping back, a rebuild while it is behind, a clock before 1970
- identity credit exhausted: the request still passes, the window is INCOMPLETE
- dispatch error, retry, late retry, forwarded request, late binding
- concurrent requests, installs and summaries under `-race`

Not tested:

- a real process kill
- a clock stepping forward
- cell-credit exhaustion and counter saturation through the wiring
- time the lock is held near the limit of 262,144 identities
- a mounted frontend, or `nfsfront`, through the wrapper
- any handoff crash point: none of the controller's 20 failpoints is wired
- the lab

## Decisions taken

Safest default each time, also recorded in the W6 document:

- Slice 1 is the counters only.
- One random frontend domain per lifetime, shared by the node's frontends.
- A request counts after `Dispatch` admitted it, not before.
- Lock operations count; release, forget and process bookkeeping do not.
  A cross-mount rename or link is not demand.
- No counter checkpoint, so a graceful restart also starts INCOMPLETE.
- No timer until there is a receiver.
- The key exists now although no request reaches the counters today.

## Remaining slices, in order

1. **Summary exchange and collector.** Carry control kind 20 on the session, a
   minute loop, A's collector per install, rounds visible to the operator. No
   decision taken.
2. **Policy**, as a proposal only; tenure and cooldown survive a restart, or a
   full wait follows one.
3. **Transfer path.** Control kinds 21 and 22, record kinds 20 and 21, the
   image, `ImportTransfer` at the target.
4. **Handoff controller** with real phase actions, resume at each of its 20
   failpoints, and the fall-through to crash recovery. Blocked on replacing an
   installed authority (R17/R19) and on view barriers (G-08).
5. **Counter checkpoint** (`HFSNPCC`) for CONTINUED after a graceful stop.

## Open points

- A summary sorts and hashes its identities while requests wait for the lock.
  Measure or shorten that before slice 1 of the list starts its timer.
- A clock that steps forward leaves empty minutes that look like no demand.
- An adapter that issues several commands for one client request must set
  `OriginalPlacementRequest`, or it overstates demand.
- `fuseadapter.Config.Service` takes `*fsservice.Service`, so the FUSE adapter
  cannot be wrapped as it is; `nfsfront` can.
- `TestRefreshRecordsRefreshLockWait` is flaky on `main`; see Checks.
- `doc_index.py check` reports this root-level report as unlisted. That goes
  away when this commit is dropped.
