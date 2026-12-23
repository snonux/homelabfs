# Per-op payload cost after c45 (task g45)

> **History since 2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md).
> 9p, the custom kernel and zq3 are frozen. Start no new work from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.


Status: implemented 2026-12-17 in a cloud container (`uname -n`: `vm`,
4 CPUs, 15 GiB). Product code in `internal/viewcontrol` only. **Every time in
this note is a cloud-container rig time, not a lab time.** No lab access, no
fill changed. A new candidate is needed before any lab use.

Inputs: [T5-speed-profile.md](T5-speed-profile.md) (b45, the rig and the
profile test) and [C45-retained-cut-store.md](C45-retained-cut-store.md)
(c45, the cut store; its per-op figures DRAIN_WRITE 331 ms, VIEW_POLL
322 ms, VIEW_ACQUIRE 204 ms per call at 4 MiB).

## Short answer

- A fresh CPU and allocation profile of c45's code (main `d4bb73b`) at
  4 MiB puts **SHA-256 at 40% of CPU**. About a third of that
  (`viewcontrol.hash`, 0.85 s of 6.5 s CPU) was the controller re-hashing
  the 4 MiB `State` of cuts it already retains: about 307 full hashes in a
  16-page run, where a fresh capture needs one.
- The fix reads a retained cut's state hash from its `Sources` key
  (`digest(Through) + hash(State)`), which was computed from the cut's real
  bytes when it was retained or loaded, and hashes each fresh capture once
  per request instead of up to four times. `viewcontrol.hash` falls to
  0.16 s.
- Figures, 16 pages, same host, alternating runs (**cloud container, not a
  lab time**): **4 MiB 313 → 269 ms per page (-14%)**, host time per recall
  195 → 148 ms; **64 KiB unchanged** within noise (111 → 114 ms).
- The rest of the payload-dependent cost **reads real stored or captured
  bytes and is kept**: `storage.Export` hashing each stored payload as it
  reads it (20% of CPU), `ViewSource` sealing its fresh capture, and
  `CheckTarget` capturing the current source to compare it byte for byte
  with the retained one (every VIEW_POLL, VIEW_ACK and view reply). Making
  those cheaper would weaken a check, or needs `fsservice` (see "Not done").
- Folded in from c45 review round 2: a `fitTimings` budget sweep, a 1 MiB
  `Timings` cap test and a `phase()` save-clear test. **The sweep found a
  real edge:** a budget from 1 to 41 bytes got the empty timings section
  (42 bytes), larger than the budget, so an OBSERVE within 41 bytes of its
  bound could exceed it. `Timings` now refuses such a budget with
  `NoSpace`, and `attachTimings` already leaves the section out on error.

## Fresh profile (c45's code, before any change)

`HFS_T5_PROFILE=1 HFS_T5_PAGES=16 HFS_T5_PAYLOAD=4194304`, test binary
built from `origin/main` (`d4bb73b`), `-test.cpuprofile`,
`-test.memprofile -test.memprofilerate 524288`, `ulimit -v 12000000`.
357 ms per page in that run, 6.52 s CPU in 6.17 s.

| Where (CPU, cumulative) | CPU | Share |
|---|---|---|
| SHA-256 (`blockSHANI`, all callers) | 2.59 s | 40% |
| of which `storage.(*Store).hashPayload` (`Export`, reads each stored payload) | 0.99 s | 15% |
| of which `viewcontrol.hash` (`target` 0.60 s, `sourceKey` 0.25 s) | 0.85 s | 13% |
| of which `fsservice.(*ControlledCut).ViewSource` (seal of the fresh `State`) | 0.37 s | 6% |
| of which `storage.(*Store).copyPayload` (hash while copying) | 0.32 s | 5% |
| `ViewSource` in total (capture, flush, seal) | 1.95 s | 30% |
| `CheckTarget` (finds the retained cut, recaptures, compares) | 0.58 s | 9% |
| `Controller.save` | 1.00 s | 15% |
| `json.Marshal` (ledger encode 0.36 s, new cut encode 0.32 s) | 0.81 s | 12% |
| GC background marking | 0.53 s | 8% |

Allocations: 2.2 GB in the run; `ViewSource`/`captureState` 0.9 GB (a
fresh 4 MiB `State` per capture), bbolt pages 0.46 GB, `copyPayload`
0.44 GB.

Full-`State` hashes in `viewcontrol` during that run, counted by caller
with a temporary probe (not committed):

| Caller | Hashes |
|---|---|
| `CheckTarget` loop over `Sources` (`target` per retained cut until one matches) | 105 |
| `dropUnpinnedSources` (`target` per retained cut **per domain**) | 60 |
| `admitCut` → `sourceKey`, then `remember` → `sourceKey`, `sourceFits` → `sourceKey`, `observe` → `target` (same fresh bytes) | 66 |
| `acquire` → `target`, then `remember` → `sourceKey`, `sourceFits`, `observe` | 40 |
| `events` → `target` per domain, then `remember` → `sourceKey`, `sourceFits`, `observe` | 40 |

All of those but one per fresh capture hash bytes that were already hashed:
either a retained cut's (whose key holds the hash) or the same capture's
within one request.

## Changes and why each is safe

### 1. Retained cuts: the state hash comes from the key (`heldTarget`)

`CheckTarget`, `retainedTarget` (`receipt_source.go`), `retainedSource`
(`observed_cuts.go`) and `dropUnpinnedSources` iterate `c.state.Sources`
and computed `target(scope, source)` for each cut, hashing its `State`.
They now call `heldTarget(scope, key, source)`, which takes the state hash
from the map key (`heldStateHash`).

The cached hash is bound to the exact bytes it was computed from:

- **Every key in `Sources` is computed from its own cut's bytes.** There are
  three writers: `rememberKeyed` (a fresh capture, keyed in the same request
  from those bytes, see 2), `loadCuts` (each stored cut is decoded and its
  key compared with `sourceKey` of the decoded bytes, a real SHA-256;
  `validateLedger` checks it again) and `RestoreCurrentSources` (replaces a
  cut only by a byte-equal one, `sameSource` uses `bytes.Equal`).
- **A retained `State` is never written.** `ViewSource` allocates a fresh
  slice per capture; nothing in `internal/` writes into a
  `ControlledViewSource.State` (searched: no index assignment, `copy` into
  or `append` onto it). c45's cut store already relies on this: a stored
  cut is never rewritten because its key fixes its content. `SuspendRestart`
  still compares every stored cut with the in-memory one byte for byte.
- **The key must have the cut's shape.** `heldStateHash` accepts a key only
  if it is `digest(source.Through)` of this cut followed by exactly one
  SHA-256 hex; otherwise `heldTarget` hashes the real bytes. So a key of
  another cut, or a malformed one, can never lend its hash.

No check that reads stored or received bytes changed: `loadCuts` and
`validateLedger` hash the stored bytes; `CheckTarget` still recaptures the
current source and compares it with the retained one byte for byte
(`sameSource`) and through `VerifyViewReference`; the service still hashes
each payload as it reads it (`Export`) and against its seal
(`VerifyControlledSource`). What is no longer repeated is hashing the
controller's own in-memory copy to recompute a value its key already holds.

### 2. Fresh captures: one hash per request (`keyOf`, `rememberKeyed`, `targetHashed`)

A captured cut was hashed up to four times in one request (key, fit check,
observe, target). Now:

- `remember` computes the key once (`keyOf`) and passes it to
  `rememberKeyed`, which uses it for the lookup, the fit check (`keyFits`)
  and `observeHeld`;
- `admitCut` passes the key it already computed for pruning;
- `events` hashes the capture once and builds every domain's target and the
  key from that hash (`targetHashed`, `keyWith`);
- `acquire` keys the capture with the state hash of the target it just
  computed from the same bytes; `advanceGrantable` checks the fit with the
  same hash.

Each hash is computed from the bytes of the capture in hand, in the same
request, under the controller mutex, and used only for that capture:
`rememberKeyed`'s contract says its key must be computed from the
source's own bytes in that call, never taken from elsewhere.

### 3. `Timings` refuses a budget below the empty section

See "Short answer". Before: `fitTimings(all, b)` for `b` below 42 bytes
returned the empty section, and `Timings` returned it with no error, so
`attachTimings` (which passes any budget above 0) could add up to 41 bytes
past `lifecycleOutcomeBytes`. Now `Timings` encodes the section it would
return and refuses with `fsapi.NoSpace` if it exceeds the budget; the
caller omits the section, as for every other error. Fail closed, no new
format.

## Before and after

**Cloud container, not a lab time.** `TestT5SpeedProfile`, 16 pages,
`HFS_T5_PROFILE=1 HFS_T5_PAGES=16 HFS_T5_PAYLOAD=65536|4194304`, same host
(`vm`, 4 CPUs), same session, 2026-12-17. "Before" is a test binary built
from `origin/main` (`d4bb73b`, c45 merged) in a second worktree, "after" one
built from this change. Both were built first and run alternately (per
round: 64 KiB before, after; 4 MiB before, after), two rounds, `ulimit -v
12000000`, on an otherwise idle container.

This host is about 3x faster than c45's: c45 measured 0.97 s per page at
4 MiB and DRAIN_WRITE 331 ms; c45's code measures 0.31 s and 117 ms here.
Compare before and after on this host only.

| 16 pages | 64 KiB before | 64 KiB after | 4 MiB before | 4 MiB after |
|---|---|---|---|---|
| wall per page, round 1 / 2 | 114.7 / 108.2 ms | 116.5 / 110.6 ms | 317.9 / 307.1 ms | 268.6 / 268.9 ms |
| process CPU, round 1 / 2 | 2.27 / 2.18 s | 2.32 / 2.24 s | 5.56 / 5.45 s | 4.77 / 4.80 s |
| CALL DRAIN_WRITE, mean per call, r1 / r2 | 36.9 / 34.3 ms | 37.0 / 35.3 ms | 117.3 / 116.3 ms | 109.2 / 107.3 ms |
| VIEW_POLL, mean per call, r1 / r2 | 12.1 / 11.5 ms | 13.0 / 11.6 ms | 99.4 / 99.0 ms | 81.7 / 87.6 ms |
| VIEW_ACQUIRE, mean per call, r1 / r2 | 9.3 / 9.1 ms | 9.8 / 9.3 ms | 61.0 / 56.3 ms | 48.2 / 49.2 ms |
| host time per VIEW_ACK, r1 / r2 | 13.4 / 12.7 ms | 13.3 / 12.7 ms | 40.9 / 37.3 ms | 29.9 / 29.2 ms |
| host time per recall, r1 / r2 | 66.9 / 63.7 ms | 66.3 / 63.7 ms | 204.3 / 186.4 ms | 149.6 / 146.2 ms |
| saves (per page) | 176 (11.00) | 176 (11.00) | 176 (11.00) | 176 (11.00) |

Saves, bytes per save and bbolt figures are unchanged (this change does not
touch the save path). The profile of the "after" build at 4 MiB:
`viewcontrol.hash` 0.85 s → 0.16 s (one hash per fresh capture), SHA-256 in
total 2.59 s → 1.65 s, CPU 6.5 s → 5.1 s.

Reading:

- At 4 MiB the page cost drops 14% and a recall's host time 24%; VIEW_POLL
  and VIEW_ACK drop most, because their `CheckTarget` no longer hashes every
  retained cut to find the one the target names.
- At 64 KiB hashing was already cheap; the difference is noise.
- VIEW_POLL still depends on the payload: each poll's `CheckTarget`
  recaptures the current source (4 MiB read from the store, each payload
  hashed as read, the capture sealed) and compares it byte for byte with
  the retained cut. That is the check that the source a guest is about to
  use still matches the service's bytes. It stays.

## Not done, and why (recorded defaults)

- **`CheckTarget`'s recapture per view request.** It is most of the
  remaining VIEW_POLL and VIEW_ACK cost. Comparing against a cached capture,
  or skipping the recapture when the journal has not moved, would stop
  reading the service's current bytes: a weaker check. Not done.
- **`storage.Export` hashing each payload as it reads it** (20% of CPU).
  That is the integrity check of stored bytes. Not done.
- **Using the `fsservice` seal's hash of a fresh capture** instead of
  hashing it again in `viewcontrol` (the remaining 0.16 s). The seal is
  computed from the same fresh bytes, so reusing it would be safe, but it
  needs a new `fsservice` accessor, and `fsservice` is being changed by 6z4
  and 7z4 on other branches. Left for a later task.
- **Fewer full captures per request** (a request can capture twice: its
  admission and a `CheckTarget`). Merging them changes when the current
  source is read relative to the request's checks. Not done.
- **Raw bytes instead of base64 JSON for new cuts** (`pendingCuts` encode,
  0.32 s): a format change to the stored cut, out of scope (c45 decided
  against it).

## Decisions taken (Paul's rule of 2026-12-15: safest default, recorded)

- **Cache only by the existing key, no new cache.** A cache keyed by slice
  address would need to keep the bytes alive (memory) or could be fooled by
  a reused address; the key is already stored next to the bytes it names
  and checked against them at every entry point. No new memory.
- **Fall back to hashing** when a key does not have the cut's shape, rather
  than failing: the result is then the real hash, as before.
- **The `Timings` edge is fixed in the same change** (fail closed: the
  section is omitted), because the requested sweep test would otherwise
  have to assert the oversized result.
- **`stateHashes`** is an atomic counter of request-path State hashes, read
  only by tests (diagnostics, no decision reads it).
- **Branch:** this cloud session may push only its `claude/` branch, so the
  work is on `claude/g45-per-op-payload-cost-k3gq98`, not
  `g45-per-op-payload-cost`.

## Tests

- `retained_hash_test.go`:
  - `TestRetainedCutLookupsHashNoState`: `CheckTarget`, `retainedTarget`,
    `retainedSource` and `dropUnpinnedSources` hash no retained `State`
    (red first: `CheckTarget hashed 2 States`);
  - `TestRememberHashesCaptureOnce`: a lease-free mutation and `remember`
    each hash the capture once (red first: `remember hashed 3 States, want
    1`);
  - `TestHeldStateHashesBindTheirBytes`: after mutations, a two-domain
    recall, a READ lease, and again after a reopen, every retained key is
    `sourceKey` of its real bytes and `heldTarget` equals `target` for every
    domain;
  - `TestHeldStateHashRefusesForeignKeys`: another cut's key, a truncated,
    extended, hash-only, digest-only or empty key yields no held hash, and
    `heldTarget` hashes the real bytes and equals `target`.
- `recall_timing_bounds_test.go` (c45 review round 2 notes):
  - `TestFitTimingsBudgetSweep`: every budget 0 to 20 KiB on a full
    three-domain ring: the section fits, the next entry would not, each
    exact threshold keeps one more entry than one byte below it, and a
    budget below the empty section is refused by `Timings` (red first:
    `budget 0: encoded 42 bytes`);
  - `TestTimingsCapsLargeBudget`: `Timings(ctx, 1<<20)` returns at most
    64 KiB, fewer entries than the ring holds;
  - `TestPhaseClearsPendingSave`: the pending advance save goes to the
    phase entered next only.
- Mutants, each applied alone and reverted, all killed:

| Mutant | Killed by |
|---|---|
| `heldStateHash` skips the `Through` prefix check | RefusesForeignKeys |
| `heldTarget` ignores `heldStateHash`'s ok | RefusesForeignKeys |
| `acquire` keys the capture with a wrong hash | LookupsHashNoState, BindTheirBytes, RefusesForeignKeys |
| `events` keys the capture with a wrong hash | BindTheirBytes, `TestRealLocalTwoDomainFreezeDrainAppendAndRecall` |
| `remember` hashes outside the counted path | RememberHashesCaptureOnce |
| `fitTimings` wrapper measured with `OldestSeq` 0 | BudgetSweep |
| `fitTimings` without the per-entry comma | BudgetSweep |
| `Timings` without the 64 KiB cap | CapsLargeBudget |
| `phase()` does not clear the pending save | PhaseClearsPendingSave |
| `Timings` returns an oversized section | BudgetSweep |

## Checks

All in the cloud container (`uname -n`: `vm`), 2026-12-17.

- The g45 tests pass; every mutant above makes them fail.
- Plain `go test -count=1 -timeout 55m` of `viewcontrol` and every package
  that depends on it (`controlledruntime`, `retained9plab`, `runtimeprep`
  and the three `cmd` packages, which have no tests), under
  `ulimit -v 24000000`: all ok, 258 s (`viewcontrol` 216 s,
  `controlledruntime` 252 s).
- `gofmt` clean; `go vet` of `viewcontrol` and `controlledruntime` clean.
- **`-race` run, once, on the final code commit `be35e0b`:**
  `go test -race -count=1 -timeout 55m ./internal/viewcontrol/
  ./internal/controlledruntime/` under `ulimit -v 32000000` (the changed
  package and the one that consumes `Timings`): all ok, no data race
  reported, wall 1029 s (`viewcontrol` 675 s, `controlledruntime` 1010 s).
  The Go files' checksums were confirmed unchanged after the run.
- `golangci-lint` not run: the installed binary is built with go1.25 and
  the module needs go1.26 (as in b45 and c45). A gap, not a pass.
