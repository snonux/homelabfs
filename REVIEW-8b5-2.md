# Fencing review of 8b5, slice 1, round 2

Report only. Reviewed: fix commit `98e57682` against its parent `640d2d56` (the
merge of main), and only the B1 fix, its tests and what it changed. Round 1 is
`REVIEW-8b5.md` on `8b5-review-1`. No lab host was contacted and nothing ran on
FreeBSD.

**Verdict: PASS.** B1 is resolved. Nothing new blocks.

## Checks run

| Check | Result |
|---|---|
| `go test -count=1 -race` on `fencebroker/...`, `cmd/hfs-fence`, `cmd/homelabfs`, `internal/emergency/...`, `recovery/fence` | ok; the two `cmd` packages have no tests |
| `go build ./...`, linux and freebsd | ok |
| `go vet` on `fencebroker/...`, `emergency/...` and both commands, linux and freebsd | ok |
| `golangci-lint` on `fencebroker/...`, `cmd/hfs-fence`, `launchverify` | 0 issues |
| `golangci-lint` on all of `internal/emergency/...` | 1 issue (QF1008, `hostreg/launch.go:22`), in a file this branch does not touch |
| README size, doc size, links of the 4 changed docs | ok |
| `doc_index.py check` | fails only on `REPORT-8b5.md`, which is dropped at merge |
| My own mutants: 47, plus 2 unmutated controls | 34 killed, 13 survived (N1); controls pass |
| `crap-check.sh`, `shellcheck`; tests of other packages | **not run** |

### B1: the three cases, over real files

| Case | Round 1 | Now |
|---|---|---|
| State lost after UNKNOWN | COMPLETED, a further stop | incident, no stop |
| State lost after three lost replies | 6 stops | incident, still 3 stops |
| State of another request | COMPLETED | corrupt, no result |
| Guard put back one revision | launch allowed | incident, no launch |

### Every single record, at every reachable state

I wrote my own test, over real files and with two histories. The first has the
worker's calls; the second is mine: hung stops, two grants in a row, and a second
stop on both VMs. The states are those after each call, after a kill behind every
write, and after such a kill followed by a repeat or by a *different* call. The
worker's table does not have that last kind.

At each state I removed, emptied, truncated and rolled back every record, and
swapped it with others of its kind (audit records only with their neighbours).
Then I put 22 questions (submit, grant, launch, verify, guard read) to the
changed and the unchanged store.

| History | States | Changes | Questions | More permissive |
|---|---|---|---|---|
| Worker's calls | 161 | 22,494 | 494,868 | 70 |
| Mine | 232 | 38,326 | 843,172 | 62 |

All 132 are one harmless kind: the last write of a killed call is undone, and the
answer is no more permissive than if that write had never happened. Nobody had
received an answer that relied on it. Spec part 9 names this limit. With both
cross-checks switched off, the same test reports real failures at once.

### Healthy stores

No healthy store is refused. From 308 and 449 states, including two kills in a
row, I repeated the interrupted call, granted a recovery launch, checked that
it may start, stopped it and verified the attestation. All but six succeeded. They
ask again for a recovery launch that was stopped in the meantime, and
refusing that is right.

A grant killed before its audit record allows no launch until it is authorized
again; authorizing it again works.

### The default daemon

**It differs from main only in debug information and build IDs. This does not
block.** The last commit message does not mention a difference; it says only
"Still off by default; nothing opens the store". `REPORT-8b5.md` still says
"byte-identical", which was true for `359674c4` and is not for this commit.

I built all versions in one directory with `CGO_ENABLED=0 -trimpath
-buildvcs=false`:

| Commit | linux | freebsd |
|---|---|---|
| main as merged, `701c978` | `47e4ca2b…` | `aba01f83…` |
| `98e57682` | `c9bd3fdb…` | `d31aee52…` |

- **Same:** every section that is loaded (`.text`, `.rodata`, `.data`, type data,
  `.gopclntab`) and the symbol table.
- **Different:** `.debug_line`, `.debug_info`, and the Go and GNU build IDs.
- **Why:** the daemon links `fencebroker` through `launchverify`, but only its
  package initialisation. The new file `check.go` enters that package's list of
  source files in the debug line table. That table grows by 2 bytes, and 382
  bytes in `.debug_info` change with it. The build IDs follow from the changed
  inputs.
- **Proof:** with `-ldflags='-w -buildid='` both commits give the same file:
  linux `a37e1664…`, freebsd `3c503d43…`.
- **Current main:** `ec4237a` is newer than the merged main and has other code.
  Merged with this branch it gives the same file as without it, by the same
  flags: linux `3f10cfa5…`, freebsd `a6f37aab…`.

The daemon still imports neither `filestore` nor `sshexec`.

## BLOCKING

None.

## NON-BLOCKING

- **N1. Not every check has a test that fails without it.** The code is right in
  all of them. Worth a test, the first most of all, because it decides whether a
  launch may start:
  - `granted` compares VM, authorization and launch with the audit record.
    Dropping any one survives. I killed a second grant that reuses the first
    one's authorization or launch: the code refuses it. All grants in the
    worker's tests use one authorization.
  - `readAttestation` compares the stored bytes with their digest. The table test
    compares outcome and ordinal, not the attestation returned.
  - A tombstone naming an operation with another VM or launch (`checkGuarded`).
  - COMPLETED against an audit that says UNKNOWN, and the step comparison in
    `reached`.
  - `nextOrdinal` against the stored operations, the incident event for a corrupt
    record, and the path check between lock and first read in `Open`.

  Three survivors need no test: two rules are covered by a neighbouring rule, and
  the device number adds little to the inode.
- **N2. The test suite became slow.** On this 4-CPU machine `fencebroker` alone
  takes 23 s, and 98 s with `-race`; before the fix it took about 2 s with
  `-race`. Beside other work it took 325 s. Go's default limit is 10 minutes, so
  a smaller or busy machine could fail for time. Fewer states under `-race` would
  help.
- **N3. An open operation now blocks every launch of its VM,** also of a VM that
  was never guarded. That is right, but if the plan is no longer configured the
  request cannot be resubmitted, and the VM stays blocked until the plan is back.
  The procedure slice should say that plans stay configured while an operation is
  open.
- **N4. One damaged record can block all three VMs.** An audit gap, for example,
  also refuses a launch of a VM that was never fenced. This fails closed, but it
  makes the procedure (slice 3) a condition for the launch guard. The order in
  the spec already has it that way.
- **N5. No second process can read the store while the broker runs.**
  `filestore.Open` takes the exclusive lock, so the launch guard (slice 6) and the
  takeover side (slice 8) cannot use it. `checkVM` is written for a reader
  without the lock, but no such reader exists. Add a read-only opener to slice 6.

### Round 1 findings

| Finding | State |
|---|---|
| N1 untested store rules | resolved; all three mutants are now killed |
| N2 `OpenUnprivileged` | resolved by a test over all non-test Go files |
| N3 whole-store rollback | in the spec, as installation slice; still open by nature |
| N4 two lost records | resolved for the three pairs I named; losing all records of an operation still needs the external copy, and the spec says so |
| N5 lost ordinal | resolved, incident |
| N6 audit gaps | resolved, incident at once; a lost newest record stays unnoticed, and the spec says so |
| N7 documents | resolved |
| N8 replaced root | resolved; the first broker stops for good |

### Remaining slices in spec part 9

The list is complete and the order is right. It has the four missing items of
round 1, starts with the store on FreeBSD, and puts the external tombstone copy
before the guard. It is correct that nothing can give a fence proof before slice
6. The only addition I suggest is the read-only opener of N5.

## Verdict

**PASS.** Drop `REPORT-8b5.md` at merge, as planned. N1 (the `granted` tests) and
N2 are the two I would do soon; the rest belongs to the later slices.
