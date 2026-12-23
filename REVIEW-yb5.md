# REVIEW yb5: security and exclusivity

> **What:** independent review of `yb5-claim-command`, code commit `4f253315`. Report only:
> no code is changed here. **Sections:** Result; BLOCKING; NON-BLOCKING; The questions;
> Trial merges; What held; Not checked.

## Result

The command is sound: it never overwrites a claim, and it is restricted and audited as
stated. The IO rule is not: once a stage got IO, that memory is only half a latch. The
same stage can serve again by itself, and afterwards a mere outage gives the guest IO.
One change fixes both blocking findings.

Each finding marked *tested* was reproduced with a throwaway test against `4f253315`.

## BLOCKING

### B1. After a restored claim, a doubt gives IO and drops unwritten pages (new in yb5)

`internal/csihost/backend.go:260-271` sets `b.lost` when a look finds the claim refused.
Nothing ever clears it. The spec allows the next step: "Only a claim that names `s`
again, which an operator restored, serves it again" (`CSI-records.md`, "IO stays"). The
stage then serves and holds its claim, but `b.lost` still names it. From then on
`withheld` turns *unknown* into *refused*.

*Tested*, the same fault with and without that history:

| Fault on a serving stage that holds its claim | Never refused before | Refused once, then restored |
|---|---|---|
| Store fails between the two reads of a repeated `Publish` (`backend.go:423`, then `settle.go:133`) | `waiting` (JUKEBOX) | **`refusing` (IO)** |
| The key is lost for the first time | `waiting` | **`refusing`** |

Both break the table in `CSI-records.md`: an unreachable store must not give IO, and a
missing key must give JUKEBOX. In the first row the claim still names the stage, so the
pages are lost for nothing. A repeated `Stage` takes the same path (not tested apart).

### B2. After IO the same stage serves again by itself, also beside the other holder

`settle.go:96-114` looks again every second and serves as soon as the claim names `s`,
whatever `b.lost` says. No operator action at this host is needed.

*Tested*: host X has stage 1. The claim store changes; host Y takes the claim. X looks:
IO. The store goes back to the copy in which X held it. X's next pass: `settle <nil>`,
answer `serving`, **while Y still has its stage `staged`**. Both hosts then write: a serving
host does not look at its claim.

The daemon has seen the proof that forbids this. `CSI-records.md` says that the old value
may be restored "only if no other worker has staged since: otherwise the old guest could
write its old pages over newer data". X saw the other worker's claim and serves anyway.

In fairness: serving again is older than yb5 (`TestDeniedClaim`, "The claim is back",
from `sa5`), and it needs a claim store that went back while publications live, which
`Coordination.md` forbids. It blocks because yb5 adds the memory that could stop it, and
writes the opposite down as the rule.

### Fix for both

Make it a full latch: in `readopt` (`settle.go`), before the claim is read, refuse a
`Staged` stage whose generation is `b.lost`: set the gate to `ClaimRefused` and return
`ErrClaimMismatch`. Tried here: B2's test then stays at `refusing`, and B1 cannot arise,
because the stage never serves again.

- Three existing tests expect the old behaviour and must change: `TestDeniedClaim` (its
  two IO cases), `TestClaimSeenHeld` and `TestFirstPublishReadsTheClaim`.
- The sentence in `CSI-records.md` becomes: after IO, only a daemon restart looks at the
  claim anew. State there that before a restart the operator must know that nobody else
  has a stage, because the memory does not outlive the daemon.
- Only clearing `b.lost` when the claim names `s` again would fix B1 but not B2.

## NON-BLOCKING

**N1. "The right has passed on" is not certain for a free claim with `Highest >= s`.**
`csirecord/store.go:461-464` raises `Highest` when a stage is *abandoned*, that is, when
the claim may never have named it. *Tested*: X has stage 1, the claim is lost and made
again, Y's `Stage` gets no answer and is ended. The claim is free, `Highest` 1, nobody ever
held it, and X goes from `waiting` to `refusing`. It needs a lost claim plus a failed
`Stage`. The claim's bytes cannot tell the two apart, so correct the table and the comment
at `csirecord/types.go:57-61`: "may have passed on; treated as if it had".

**N2. An older copy of the claim store gives IO to the rightful holder** (older than yb5).
The table treats a *free* claim below `s` as an older copy: JUKEBOX. A *held* one below
`s` gives IO. *Tested* twice, with this host at stage 2: a copy that names this host's own
stage 1, and one that names another worker's stage 1. For this worker's own older stage
nobody else is known to have staged, so by the table's own reason it should be JUKEBOX.
For another worker, IO is defensible, because it may be a real new holder; say so.

**N3. The operator is not told before confirming what the command cannot see.** The
refusal text (`daemoncli/nfscsiclaim.go:57`) says to confirm only if no host ever staged
the volume. It does not say that the daemon checks *only its own* record file. Suggested
addition: "This checks only this host's records. It cannot see: a stage or a serving export
on another host; a claim that was deleted, or lost when etcd was wiped or restored; records of
this host that were made anew or rolled back. Check every host first." The spec has half
of it (other hosts, records made anew), not etcd and not rolled-back records.

**N4. After IO the driver cannot clean up.** `CSI.md` says of IO that "a leftover mount can
be unmounted". After a withdrawal `Status` names no authority, so the mount library
stops with `export-unknown` (`nodemount/manager.go:479`) and the driver sends no `Unstage`
(`csidriver/node.go:511,535`); the host refuses a new `Stage` as `stage-unverified`. *Tested*
at the host; read in the driver. The host would accept the `Unstage` under the stage's
recorded authority. This is older than yb5 for a held claim; yb5 adds the claim that passed
on. It blocks this worker, not data. Fix it or correct the sentence.

**N5. The link test does not cover the FreeBSD daemon as built.** `link_test.go:27` lists
only `CGO_ENABLED=0`, but `tools/integration/artifacts/daemon.py` requires cgo. *Tested*: an
import added to `hfs-fence` is caught on both systems; the same import in `hfs-lab` behind
`//go:build cgo` is **not**. Add a run with `CGO_ENABLED=1`; `go list` needs no compiler for
it. The comment "only the key `nfs_csi` reaches these packages" is about configuration, and
the test does not show it.

**N6. Smaller points.**
- A record directory that is used again for another volume keeps its `LastStage`, so the
  command calls that volume's first claim "lost". It fails closed; a hint would help.
- A panic after the write is audited as `rejected`, not `uncertain`. A repeat clears it up.
- The hook has 1.5 s (`claim_serve.go:28`), one etcd request alone may take 3 s. On a slow etcd
  the answer is an error or `uncertain`; repeating is safe.

## The questions

**1. Can it create a claim where it must not?** It cannot replace one: the write compares
the key's revision with 0 in one transaction.

| Case | Result | Seen by the command? |
|---|---|---|
| Two hosts at once | One creates, the other gets `exists`; 16 writers on a real etcd: 1 winner | Yes |
| Claim exists, free or held | Unchanged | Yes |
| Lost, and this host once staged | Refused (`LastStage`) | Yes |
| Timeout after the write | `uncertain`; a repeat says `exists`; a late write loses to any claim | Yes |
| Records copied from another host | The daemon refuses to start if the worker differs | Yes |
| etcd restored from an older backup that has the key | `exists`, with the old holder | Not that it is old |
| etcd wiped, or restored from before the key | **Created** | No, unless this host staged |
| Key deleted | **Created** (real etcd) | No; the old value is still in etcd's history |
| Key deleted and compacted | **Created** (real etcd) | No, and it cannot be |
| Another host staged and serves | **Created**; then this host stages, and both serve (*tested*) | No |
| This host's records made anew or rolled back | **Created** (made anew: *tested*) | No |

The "No" rows rest on the operator's word alone, hence N3.

**2. Who may call it?** Only the daemon's effective UID, from the kernel's peer credentials
(*tested* with foreign UIDs, root included), behind a 0600 socket in a 0700 directory. It is
Control level, and an `Authorize` hook can only narrow it. The daemon checks the confirmation,
node, volume and generation itself, so a caller without the CLI gains nothing. `requested`
is durable before the effect; if it fails, nothing is done. If the *result* cannot be
recorded, the claim stays, the caller gets an error that says so, and every later control is
refused until a restart (*tested* with the real audit file). The file then ends with
`requested` and no result. Malformed requests are not audited, as elsewhere in admin1.0.

**3. Is every IO proven?** No: B1, N1 and N2. Proven or safe: a stale `ClaimStatus` read (it is
read again inside the step, *tested*), a restart with the store down (JUKEBOX, *tested*), an
outage under concurrent calls (*tested* under the race detector). No decision uses the wall
clock. The reverse, a stage that never gets IO although its claim is gone:
- a serving host does not look by itself (documented);
- after a restart, a claim that was another's and was then lost gives JUKEBOX (documented);
- if another worker staged and ended *below* `s` between two looks, JUKEBOX without end. The
  spec's "may show that one has" covers it.

None of these serves after a look.

**4. Can the stage serve again after IO?** Yes: B2.

**5. A first `Publish`.** The look comes first, in the same step, and nothing is recorded if
it fails. A store that is down now refuses a first `Publish` while the export goes on
serving. A claim lost right after the look is found by the next look (*tested*).

**6. The link test.** It proves package dependencies for `CGO_ENABLED=0`, transitively and for
every command in the module; see N5.

**7. The default path.** Unchanged. Without the hook the operation is denied and audited as an
unknown one, `nfsserve.go` and the front end are untouched, and `startAdmin` without hooks
builds the same configuration.

## Trial merges

**With `origin/candidate-vb5`**: four files clash. In each, both sides stay:

| File | Clash |
|---|---|
| `internal/admin/types.go` | Two places: `CSIClaim` beside `metrics`, `ProvisionClaim` beside `Metrics` |
| `internal/daemoncli/admin.go` | The hook loop beside `serveMetrics` |
| `internal/daemoncli/nfscsi.go` | `provisionHook(backend)` beside `local.frontend`. **Taking the candidate's side drops the command without a compile error in the daemon**; `TestCSIClaimCommand` guards it |
| `docs/spec/Administration.md` | The "Observation only" sentence |

`internal/admin/server.go` merges by itself and correctly. With the three code files
resolved so, vet is clean and the tests of `admin`, `csihost`, `csirecord` and `daemoncli` pass.

**With `origin/ta5-export-supervisor`**: only `docs/spec/Configuration.md` clashes (the `nfs_csi`
paragraph; keep both sentences). `cli.go` merges cleanly, although `REPORT-yb5.md` expects a clash. Vet is clean
and the same four packages pass.

Not yb5's matter, but next in line: the candidate and `ta5` clash with each other in `cli.go`,
`config.go` and `docs/Index.md`.

## What held

- The write is create-only, on memory and on a real etcd.
- An existing claim keeps its bytes and its revision.
- The confirmation is checked twice; the CLI asks the daemon nothing without it.
- Strict decoding: duplicate, unknown, null and respelled fields never reach the hook.
- `Publish`, `ClaimStatus`, outages and `Status` at once: no IO and no race report.
- `go test -race` of `admin`, `csihost`, `csirecord` and `csihostapi`, and `go test` of `daemoncli`
  and `csidriver`: ok. `go vet` of the four changed packages for FreeBSD: clean.

## Not checked

- No lab host, no FreeBSD run, no kernel NFS client. That IO drops the pages is the spec's word.
- The full `go test ./...`, the linter and the documentation checks were not repeated.
- An etcd with several members, a real etcd restore, and a real network timeout after the
  write: simulated with the memory store only.
- The three branches merged together.
- The driver's side of N4 was read, not run.

BLOCKED
