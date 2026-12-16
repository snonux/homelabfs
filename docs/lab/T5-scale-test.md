# T5 scale test off the lab (task 945)

Status: measured 2026-12-16 in a cloud container (`uname -n`: `vm`, 4 CPUs,
15 GiB). No lab time, no product code change, no fill change. This note
holds the results for the T5 re-plan note (`docs/lab/T5-replan.md`, task 645,
on branch `claude/645-t5-replan-l1y3i4` until it merges). The orchestrator
links it from there. Once 645 is on main, that note's "unmeasured" part
(the `Views.SourceBytes` row and the dirty/drain-scale paragraph) should
point here.

## Short answer

- **Retirement keeps up.** At the exact zq3 spec values, 1024 dirty
  reservations and 1024 DRAIN_WRITE claims went through the real view
  controller and volume code. There was no admission refusal and every claim
  was retired. Live peaks: reservations 4 of 4, unretired claims 25 of 128,
  view identities 16 of 64.
- **Receipt bytes fit.** The source cut grows by **136.9 bytes per
  DRAIN_WRITE**, all of it catalog (receipts). The T5 note allows about
  1,946 bytes. 1024 writes add 140,220 bytes, against 1,993,158 bytes
  left in the note's model.
- **Time does not fit the guest's deadline at rig speed.** The rig took
  **1.33 s per page** (1363 s for 1024 pages). guest.py ends every case
  request after at most **240 s**. At this speed T5's dirtying alone needs
  about 5.7 times that. This is a rig time, **NOT a lab time**. Whether T5
  fits depends on the lab's real per-page cost, which must be at most about
  0.23 s (see "guest.py timeouts" below).

## The test

`TestT5ScaleDirtyDrainRetirement` (`internal/viewcontrol/t5_scale_test.go`).
It uses the package's two-domain rig: the real controller, the real bridges,
the real providers and the real controlled-view service, with no mock in the
retirement path. Its values come from the committed
`internal/runtimeprep/testdata/zq3-spec.json`, through `zq3SpecBounds` and
`zq3SpecLimits`. These are `Views` (Tickets 16, ControlTickets 24,
Reservations 4, Identities 64, Sources 10, SourceBytes 6,291,456) and
`Providers` (Claims 128, credits). The test fails if Reservations,
Identities, Tickets or Claims drift from the four values the task names.

The workload follows `guest.py`'s `mapped_pressure`:

1. m0 sends ROOT, then an exclusive CREATE of `full`, then a TRUNCATE to
   4 MiB (`PAYLOAD`). The canary is always the full 4 MiB, so every source
   cut carries its payload.
2. m0 dirties pages in batches of `Reservations` (4) pages. Each page gets
   one EXCLUSIVE_DIRTY PAGE lease and one DIRTY_RESERVE, which earmarks the
   page's claim number. The release of the batch's first lease starts the
   all-domain recall. m0 freezes each page with guest.py's pattern (4096
   bytes of `page % 251`). It ACKs STOPPED with its manifest (m1 with an
   empty one) and sends one DRAIN_WRITE per page, each of which must answer
   OK with count 4096. The recall then finishes in the guest's ACK order,
   and m0 releases the batch's other leases.
3. After each batch the guest retires every terminal view ticket of both
   domains (VIEW_RETIRE). Once `zq3GuestWindow` (24) answered claims are
   pending, it also retires them (RETIRE).
4. m1 sends LOOKUP and OPEN, then READs the dirtied range in 64 KiB READs.
   The SHA-256 must equal the pattern's, as in `check_canary`.

The model's limits:

- The guest kernel's page-fault and writeback order is modelled, not run.
  The test assumes the kernel holds at most `Reservations` dirty pages and
  drains them through a release recall, as the package's q64 dirty rounds
  do. If the real kernel uses one recall per page, it pays up to 4 times as
  many recalls.
- The rig has no 9p transport and no guest VM. It fsyncs to the
  container's disk. Its times are rig times.

Sizes: the default run is 64 pages, or 48 under `-short` or `-race`. Both
admit at least 3 × Identities view tickets, so both pass the old lifetime
wall. `HFS_T5_PAGES=1024` runs the full T5 page count by hand.

## Results

The full run was
`HFS_T5_PAGES=1024 go test -run 'TestT5ScaleDirtyDrainRetirement$' -count=1 -v -timeout 59m ./internal/viewcontrol/`,
under `ulimit -v 12000000` and `timeout 3600`. It passed in 1373 s.

| Measure | 1024 pages (full) | 64 pages (default) |
|---|---|---|
| DRAIN_WRITE claims / retired | 1024 / all | 64 / all |
| Recalls (all-domain, one per batch of 4) | 256 | 16 |
| View tickets admitted (lifetime) | 4096 | 256 |
| Claims retired (RETIRE calls) | 1096 (46) | 76 (4) |
| Peak live reservations (bound 4) | 4 | 4 |
| Peak unretired claims (bound 128) | 25 | 25 |
| Peak view identities (bound 64) | 16 | 16 |
| Peak ticket rows / leases | 16 / 4 | 16 / 4 |
| Peak retained source cuts (bound 10) | 5 | 5 |
| Peak ledger bytes (bound 197,132,288) | 29,251,395 | 28,374,326 |
| Source cut before dirtying | 4,197,693 B (catalog 3,373, payload 4,194,312) | same |
| Source cut after | 4,337,913 B (catalog 143,593, payload 4,194,312) | 4,206,389 B |
| Source bytes per DRAIN_WRITE | **136.9 B** (all catalog) | 135.9 B |
| Rig time | 1363.4 s: **1.33 s per page**, 0.44 s per T5-note operation | 65.1 s: 1.02 s per page |

Every peak stays at or below half its bound (`requireMargins`). The one
exception is live reservations, which sit at their bound of 4 by
construction. The peaks do not grow with the page count: 64 and 1024 pages
reach the same peaks, so retirement and recycling keep up.

### Acceptance (1): retirement keeps up

Passed. No view op or CALL was refused for lack of tickets, identities,
reservations or claims. Each DIRTY_RESERVE answered GRANTED, each
DRAIN_WRITE answered OK with count 4096, and every one of the 1024 claims
was retired, the last batch by a final RETIRE. m1 read back the hash of
the dirtied range.

### Acceptance (2): receipt bytes per DRAIN_WRITE

The measured cost is 136.9 bytes per DRAIN_WRITE, which **fits** the T5
note's limit of about 1,946 bytes (`SourceBytes`) with about 14 times
margin.

The ftruncate already puts the full 4,194,304-byte payload into the cut.
The drains do not change the payload part, so all growth is catalog
(receipts). That matches the note's model, which counts the 4 MiB canary
but not the dirtying. The 1024 writes add about 140 KB, against the
1,993,158 bytes the note leaves. So source bytes do not stop T5 under the
current spec.

### Acceptance (3): time per operation (first rough guard-charge figure)

**NOT a lab time.** This is the in-process rig in a cloud container.

| Figure | Value |
|---|---|
| Per page | 1.33 s (1024 pages), 1.02 s (64 pages) |
| Per T5-note host operation (3 per page) | 0.44 s |
| T5 dirtying, 1024 pages | about 1363 s |

The rough guard charge for T5's dirtying at rig speed is therefore about
1400 s, before admission, the 64 reads and the release. That is inside the
D run's slot of 1850-2045 s in the T5 note, and above the note's
0.3 s-per-operation line for running T5 after a full matrix.

The cost per page rose from 1.02 s to 1.33 s with size. A likely cause, not
measured: each save writes the whole ledger, about 29 MB, because it holds
up to 5 retained source cuts with the 4 MiB payload each.

### Acceptance (4): guest.py's timeouts and a slow msync

What `tools/lab/retained9p/guest.py` and `controller.py` allow:

- There is no per-call timeout in `Probe.call`. The bound is the request's
  whole deadline, `seconds`, which must be 180..240 s (`REQUEST_SECONDS_MIN`
  / `MAX`). It counts from the guest process start, so the admission alarm
  (`ADMISSION_SECONDS` 150) runs inside it. `controller.py` bounds the SSH
  dispatch at `seconds` + 15 s, at most 255 s.
- The guest kernel has its own windows, each 30 s, per hfs request
  (docs/Test-automation.md, 1a4/x84): the view wait, the lease exchange,
  the allocation wait and the request window. A request that waits more
  than 30 s on a recall fails ETIMEDOUT. That is how r29's `msync(MS_SYNC)`
  failed, after about 40 s behind a stuck ALL recall
  ([r29](results/20261206-zq3-r29/README.md), R29-4).
- The 256-operation budget counts recorded calls only. T5 records about 72
  (create, ftruncate, mmap, msync, fsync, open and 64 preads). Page faults
  are not recorded calls, so the budget is not the limit.

The arithmetic:

- **Whole case deadline.** At most 240 s. r29's admission took 7.3 s, which
  leaves about 232 s for the case body. For 1024 pages that is at most
  **0.227 s per page**, about 76 ms per T5-note operation. With a
  worst-case admission of 150 s it is (240 − 150) / 1024 = **0.088 s per
  page**. At the rig's 1.33 s per page, the dirtying alone needs 1363 s,
  about **5.9 times** the best-case 232 s. **It does not fit.**
- **The msync itself.** At `Reservations` 4 the guest can hold at most 4
  dirty pages. So most of the 1024 drains happen during the mapping loop
  (in page faults), not inside the one `msync(MS_SYNC)`. That msync drains
  at most 4 pages: one recall, about 4 × 1.33 = 5.3 s at rig speed. That
  is inside the kernel's 30 s recall window. One stuck recall still ends it
  ETIMEDOUT, as in r29. A kernel that defers more than `Reservations` pages
  to msync cannot exist under the spec, because DIRTY_RESERVE would refuse
  the fifth live reservation.
- **The binding bound is the 240 s request deadline, not the msync.** Each
  page's own recall (about 5 s per batch at rig speed) fits the 30 s
  windows. The 1024 pages together do not fit 240 s unless the lab's real
  cost is at most about 0.23 s per page, which is about 6 times faster than
  this rig.

## Findings

1. **T5-945-1 (fill or harness, not product).** T5 option D's time slot is
   not reachable by the case as the harness stands. The T5 note gives
   T5 about 1850-2045 s before the guard reserve. But `guest.py` admits a
   case request only with `seconds` ≤ 240 (`admit_identity`), and
   `controller.py` mirrors that bound. So T5's whole body, 1024 dirty pages
   plus msync, fsync and 64 reads, must finish within 240 s of the guest
   process start. That needs at most about 0.23 s per page. This rig
   measured 1.33 s. Before a D fill, either
   the lab's per-page cost is shown to be at most about 0.2 s, or the D
   fill needs a reviewed T5-only deadline in `guest.py` and `controller.py`.
   Changing either is fill work and outside this task, which must not touch
   zq3 fill helpers.
2. **No product problem found.** Retirement, recycling and the
   receipt-byte cost all hold at full T5 scale under the unchanged spec.

## Decisions taken (Paul's rule of 2026-12-15: safest default, recorded)

- **Batch size.** The test uses batches of `Reservations` (4) pages: the
  largest batch the spec allows, which needs the fewest recalls. One recall
  per page would cost more time, so the time figure is a lower bound for
  this model.
- **Size.** The default suite runs 64 pages, or 48 under `-short` or
  `-race`, and the full 1024 is opt-in (`HFS_T5_PAGES=1024`). The full run
  takes about 23 minutes here, too long for the package's default run,
  which already sits near its 20-minute timeout.
- **Branch.** This cloud session may push only `claude/` branches, so the
  work is on `claude/945-t5-scale-test-rxzyiv`, not `945-t5-scale-test`.
- **T5-replan.md not edited.** The note is still on its own branch and in
  review, so the results are here. Its "unmeasured" section is updated once
  645 is on main.

## Checks

- Default run (64 pages): passed in 66 s.
- Full run (`HFS_T5_PAGES=1024`): passed in 1373 s.
- `gofmt` and `go vet ./internal/viewcontrol/` are clean. `golangci-lint`
  could not run in this container: its binary was built with go1.25 and the
  module targets go1.26.0. That is recorded as a gap, not a pass.
- One full `-race` run on commit `b9eb502`, of the changed package and its
  importers (`internal/viewcontrol`, `internal/controlledruntime`,
  `internal/retained9plab`, `internal/runtimeprep`), with
  `go test -race -p 2 -timeout 55m`, under `ulimit -v 16000000`: **all
  passed**. `viewcontrol` 1526 s (including this test at its 48-page
  `-race` size), `controlledruntime` 1402 s, `retained9plab` 1.2 s,
  `runtimeprep` 2.2 s. The later commit changes only a Go comment (so the
  test no longer names this file) plus Markdown files, so under the task-445
  rule it does not re-run.
