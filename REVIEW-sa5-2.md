# Review round 2 for sa5

> **What:** Independent review of the fix of round 1: code `92071c35`, head
> `1e641f97`. **When:** Before merging sa5; drop this file at the merge.
> **Sections:** Result; Checks; BLOCKING; NON-BLOCKING; Round 1 findings;
> Answers; Verdict.

## Result

**B1 is fixed, for `s` and for `g`.** I found no order of requests that frees a
claim under a live mount. One new point blocks: a paragraph that this fix adds to
`CSI-records.md` gives an operator false advice about a lost claim key.
Correcting the text is enough.

Report only: no code was changed. My probes were uncommitted Go tests in the
clone, and one overlay.

## Checks

| Check | Result |
|---|---|
| `go test -race`: csihost, csihostapi, csirecord, csidriver, daemoncli, nfsfront, nodemount, coord, secevent, `cmd/...` | ok |
| `go test -race`, other importers: emergency, labrunner, normalnode, placement, recovery, replication/authz, runtimeprep, fencebroker | ok |
| `go test -race`: controlledruntime, replication/simtest | RUNNING |
| `go build ./...`, linux and freebsd | clean |
| `go vet` of the changed packages and `cmd/...`, linux and freebsd | clean |
| `golangci-lint run` on the five changed packages | 0 issues |
| README size, doc size, links | ok |
| Index check, 63 unit tests of `tools/docs` | one failure each, only because `REPORT-sa5.md` and this file are not in the index; both go at the merge |
| Round 1's steps on the real daemon, last byte held back: late `Unstage`, late `Unpublish`, late `Publish` | all `stale-authority`; claim, publication and mount stay; the export answers 0 |
| 53,000 own random walks (below) | no violation |
| The same walks with the move's effect undone for `Unstage` | fail at seed 22 with B1, so they can find it |
| `TestDriverWalks` (real va5 driver, two workers), 8,000 walks | ok |
| A call held in the service for 7 s, with `Run` and a repeated `Stage`, `-race` | waits, never refuses; serves 6 ms after the call left; one move |
| 15 mutants of the fix in `backend.go` | all killed by the package's own tests |
| `TestCSIKeyAbsentChangesNothing` alone, 5 times | ok (N6) |
| `TestNFSServeFailForGood`, 300 times | ok (N8; round 1 saw 9 failures in 900) |

**The walks.** Two hosts with real backends and records share one memory claim
store. The node service is a faulty one that mounts whatever `Stage` returns; in half
of the walks it follows the node rule. Included: late, lost and
doubled requests of all four kinds, a kill at a random record write step (also
inside a move), restarts, guest reboots, the claim store down, the claim key gone
for a while, a lost claim reply, a failing `Drop`, a failing observer. Checked after
every step: whatever is mounted or bound has its record and claim and is not
refused; one host serves at most; the epoch never falls; the reported epoch is the
granted one. At the end everything mounted is served and can be ended.

**Not run:** `go test ./...` as one run; `crap-check.sh`; a comparison of built
binaries; a kernel NFS client, so how it reconnects after several resets is not
known; FreeBSD at run time; a SIGKILL of the real process inside a move (only the
simulated kill); two real daemon processes on one etcd; anything on a lab host.

## BLOCKING

### B2. The new "Lost claim key" paragraph is wrong where it matters

`docs/spec/CSI-records.md:54-57`, added by `92071c35`. Its subject is a claim key that
was lost and provisioned again. Two statements do not hold:

1. **"a free claim where this host has a complete stage, means JUKEBOX", and "another
   worker can take it; then this host answers `NFS3ERR_IO`".** A host that is
   serving does not look at its claim. It looks only at a `Stage`, a
   `ClaimStatus` or a repeated `Publish`. Shown on two backends: r0 serves; the key
   is lost and provisioned again; r1 stages. After 100 passes of `settle` and a first
   `Publish` on r0, **both hosts answer `serving`**. r0 refuses only after somebody
   calls `ClaimStatus`. Those are two writers, while the text promises none.
2. **"the operator must restore the old value".** That is unsafe once another
   worker had the claim. Shown: r0 is withdrawn; r1 stages (r0 answers IO) and
   unstages; the claim is free again, and r0 goes **from IO back to JUKEBOX**.
   Restoring the old value makes r0 serve, so its guest can write its old pages over
   what r1's guest wrote. Nothing tells the operator that r1 was there.

That a serving host does not look is decision 3, which round 1 accepted, and it stays
right: only an operator can create this state. That is why the operator's
instructions must be true. No daemon step leads there alone.

**Enough to remove the block:** say in that paragraph that

- a serving host goes on serving until its next look, so the key must never be
  provisioned again while any host may have a stage of the volume; first
  stop or withdraw that host;
- the old value may be restored only if no other worker has staged since. A free
  claim whose `Highest` is not 0 shows that one has.

**Better, in code as well (not required now):** answer IO, not JUKEBOX, for a free
claim with `Highest` at or above the host's own `s`, or after `ErrClaimHeld` was
seen once. In the shown case `Highest` was 1 and r0's stage 1. Do it at the latest with
slice 2, the command that provisions a claim.

## NON-BLOCKING

- **M1. A first `Publish` does not read the claim**, only a repeated one does. It would be
  a cheap additional look in case 1 of B2.
- **M2. The link test's exception holds for every command** (`offdefault_test.go:373`).
  Four link the host packages today: `homelabfs`, `hfs-controlled-runtime`,
  `hfs-runtime-prep` and `hfs-retained9p-operator`. The other five do not. Listing
  dependencies per command would keep the old guard for the others.
- **M3. Certificates that are symbolic links are now refused** (`csiFileMode` uses
  `Lstat`), which is how several certificate tools install them. Fail closed, so
  fine; `Configuration.md` should say "regular file".
- **M4. Two gaps of N7 are still open**: no test fails if the views' references are not
  given to reclamation under `nfs_csi` (`nfscsi.go:400`), or if the backend is not
  awaited at stop (`:431`). Found by reading, not with a mutant.

## Round 1 findings

| Finding | State |
|---|---|
| B1 | fixed, in the daemon and in the contract |
| N1 | fixed: `settle` marks the stage adopted only after the look; tested |
| N2 | fixed: every end moves the epoch, granted or not; tested |
| N3 | changed as proposed, but see B2 |
| N4, N5 | fixed; tested |
| N6, N8 | fixed; repeated above |
| N7 | closed but for M4 |
| N9 | fixed: `ClaimStatus` withdraws; tested |
| N10 | unchanged |

## Answers

1. **Is the reason for not moving at `Unpublish` right?** Yes, in every order.
   - *Late `Publish` after `Unpublish`:* adds `g+1`, which nobody has bound. `Unstage` is
     refused until that is retired. Repeating it finds the record and moves.
   - *Late `Unpublish(g)` before a repeated `Publish`:* `g` is gone, so the repeat makes a new `g`.
     Copies of `Unpublish(g)` are then no-ops.
   - *Late `Unpublish(g)` after a repeated `Publish`:* stale.
   - *Late copy of a first `Publish`:* finds the live record and moves once. It costs a
     reset and ends nothing.
2. **Can the move run without end?** No. While it is unfinished no authority is
   reported and `Stage` is refused before it moves anything, so repeats do not add
   revocations; `settle` finishes it. A call that never leaves the service keeps
   the export on JUKEBOX. That is the price of never having two epochs, and is documented.
3. **Starvation.** Each repeated `Publish` resets all pods of the view once. After a kubelet
   restart that is one reset for each pod, a bounded number. The writer test of the
   branch keeps every answered write over 24 moves.
4. **Epochs.** An epoch rises whenever an adopted one ends, and never falls. An epoch that
   was not adopted is never reported, so using it again is safe. After a restart the
   incarnation differs.
5. **`Claim`'s side effect.** Safe: it looks again inside a step and acts only on a denial,
   never on an unreachable store or an expired deadline. A caller can at most make
   other calls answer `busy` for one read.
6. **The link test.** Not weakened in what it is for: `csidriver`, `fakehost`, `walk`,
   `nodemount` and the CSI library stay forbidden, and the three exceptions are
   exact names. See M2.
7. **Without `nfs_csi`.** The fix touches no code of that path; since round 1 the shared files
   changed only by main's own two keys. `TestCSIKeyAbsentChangesNothing` passes.

## Verdict

BLOCKED (B2, text only). The code of the fix passes, subject to the two runs
marked RUNNING.
