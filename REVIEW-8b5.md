# Fencing review of 8b5, slice 1, round 1

Report only. Reviewed: code commit `359674c4` on
`claude/homelab-takeover-authority-fencing-98ij00` against its merge base
`9b0caf29`. No lab host was contacted and nothing ran on FreeBSD.

**Verdict: BLOCKED**, by one finding (B1). The file store itself is sound: I
found no crash or failed write that loses, tears or invents a record. B1 is in
the broker that reads the store, in code this commit did not change.

## Checks run

| Check | Result |
|---|---|
| `go build ./...`, linux and freebsd | ok |
| `go vet` on `fencebroker/...` and `cmd/hfs-fence`, linux and freebsd | ok |
| `golangci-lint run` on the same packages | 0 issues |
| `go test -count=1 -race` on `fencebroker/...`, `cmd/hfs-fence`, `cmd/homelabfs`, `launchverify`, `hostreg`, `recovery/fence` | ok (`sshexec` 55.6 s; the two `cmd` packages have no tests) |
| README size, doc size, doc index, links of both changed docs | ok, at the code commit |
| Default daemon, built from base and commit | byte-identical: linux `cf944d98…`, freebsd `def77d1a…`, as the worker reports |
| `go list -deps ./cmd/homelabfs` | contains neither `filestore` nor `sshexec` |
| My own mutants: 46, plus 3 unmutated controls | 41 killed, 5 survived (N1); controls pass |
| My own probes of the broker over real files | results below |
| `crap-check.sh`, `shellcheck` | **not run**, not installed here |
| Tests of other packages | **not run** |

One of the 41 kills (dropping `/zroot` from the helper's loop) only shows that
the test rig checks the helper's text. The owner mutant beside it is killed by
behaviour.

### What holds

- **Write order.** Temporary file, file sync, rename, then every directory from
  the record up to the root. `Put` returns only after all of it, so at most the
  last write is uncertain, and it reads as the old or the new record.
- **Failed writes.** Before the rename nothing changed and the store stays
  usable. From the rename on it answers nothing until reopened, and `Open`
  syncs all directories first. The broker sends no stop after a failed `Put`.
- **Crash model.** POSIX leaves an unsynced rename open, and the store does not
  assume more. ZFS makes the rename atomic. On a file system that can leave
  both names after a crash, the record has two links: it is refused, and the
  next `Put` repairs it. On Linux a second `fsync` can succeed after a lost
  write; reopening after a failed directory sync relies on that not happening.
  ZFS does not behave that way.
- **Torn or unreadable records.** Truncated guard, state, request and
  attestation files all give an error, never "not found". So do symlinks, hard
  links, FIFOs, foreign owners, writable modes and a missing layout directory.
- **Lost guard alone.** `CheckLaunch` and `ReadGuard` report an incident, and a
  completed result no longer verifies.
- **Lock.** A second broker is refused. A live child process does not keep the
  lock. The FreeBSD 15.1 sources accept `flock` on a directory opened read-only.
- **`OpenUnprivileged`.** No production code calls it (see N2).
- **Helper.** The checks run from the top directory down, so a checked parent
  protects what is below it. They run under `lockf` in `inspect`, `arm` and
  `stop`. `stat -f '%u'` and `'%HT %u'` are valid FreeBSD formats. `observe`
  does not check the directories and does not need to.
- **Dry-run tests.** They kill both mutants that survived s15 round 2.
- **Documents.** Spec part 9 and the runbook match the code, except N7.

## BLOCKING

### B1. One missing, foreign or rolled-back record gives a positive result or drops a revocation

The task asks that no such record can turn UNKNOWN into a positive result or
drop a guard or an attempt. Three single-file changes do. In each case another
record in the store contradicts the changed one, and the broker does not look.

1. **Missing `ops/<sha>/state`** (`machine.go:16`, `loadState`). Every missing
   state is read as "killed before the first state write": a new start time and
   zero attempts.

   ```text
   first                          UNKNOWN    1 stop
   resubmit                       UNKNOWN    1 stop
   state lost, restart, resubmit  COMPLETED  2 stops, attestation verifies
   ```

   With lost replies the same request sent 6 stops instead of at most 3. The
   spec says that UNKNOWN is terminal, that a restart never renews the 120 s,
   and that at most three stops are sent. The tombstone already names this
   request in `Revoked`, so the state must have existed.
2. **State of another request** (same function). The record holds its request
   digest, but `loadState` never compares it with the path. With the state of
   request B in the place of A's UNKNOWN state, submitting A returned
   `COMPLETED` with B's attestation.
3. **Guard put back to its previous revision** (`guard.go:51`, `CheckLaunch`).
   Launch L2 was the authorized recovery launch at revision 2 and was revoked at
   revision 3. With revision 2 back in place `CheckLaunch(L2)` returned nil, so
   a revoked launch may start. L2's operation still holds guard revision 3.

**How serious.** In cases 1 and 2 the observed stop was real, so I did not
produce a proof for a running VM. No crash of this store leads to any of the
three: it takes a manual deletion, a partial restore or file damage. Nothing
runs the broker today. It blocks because it is the property the task asks for,
the store makes it reachable for the first time, and no test covers it.

**Fix.**

- State missing while the tombstone revokes the launch for this request: incident.
- State whose request digest differs from its path: corrupt.
- Tombstone whose VM differs from its path: corrupt. `ReadGuard` checks this;
  `loadGuard` does not.
- An operation on the VM with a higher guard revision than the tombstone:
  incident, in `CheckLaunch`, `ReadGuard`'s callers and admission.
- A `Red first:` test for each, over real files.

I tried the first two in a scratch copy: both cases then refuse, and all
existing `fencebroker` and `filestore` tests still pass.

If you prefer to keep this slice to the store, B1 can move to a task of its own.
It must then land before the launch guard and the broker process.

## NON-BLOCKING

- **N1. Surviving mutants.** The code is right in all five; three lack a test:
  - an unreadable write-once record (for example with two links) is refused, not
    overwritten;
  - `Open` checks every parent directory, not only the nearest;
  - directories are opened close-on-exec. This matters once the helper is a
    local child, because its supervisor lives as long as the guest.

  The other two (no `O_EXCL` after the unlink; caller's uid in `Open`) change
  nothing in practice. No test opens a good store with `Open`; my probe did, as
  root, and it worked.
- **N2. `OpenUnprivileged` is protected only by its comment.** As root it
  accepts a store below a world-writable directory. Add a check that no non-test
  file calls it, or have the broker process accept only a store from `Open`.
- **N3. Whole-store rollback.** The store cannot notice it. In FreeBSD's default
  ZFS layout `/var/db` belongs to the boot environment, so activating an older
  one would bring back old tombstones, or none. I did not verify f3's layout.
  Give the store its own dataset, outside boot environments and with
  `sync=standard`, and check that at installation.
- **N4. Losing two records can remove a guard.** With the guard and either the
  state, the request or the operation directory gone, `CheckLaunch` allows the
  old launch. `List` also returns a state without its request, and the broker
  skips it silently; that should be an error. Only the external tombstone copy
  covers the rest.
- **N5. Lost `ordinal`.** Numbering restarts at 1, and two attestations then
  carry the same ordinal. The spec says ordinals strictly increase. No verifier
  reads them today. Compare with the highest ordinal in the stored states.
- **N6. Audit gaps.** The next number is the record count plus one. With records
  1 to 3 of 4 lost, the broker wrote new records 2 and 3 before it stopped at 4.
  A lost last record is not noticed. Nothing is overwritten, but "a gap stops
  the broker" (worker's report) is too strong. After a stop there is also no
  described way to continue.
- **N7. Documents.**
  - Spec: modes are given as 0700, but only the root is checked for that; the
    four directories may be 0755.
  - Runbook: its installation creates only `bin`, `launch` and `lock`. That is
    enough for the exercise, but no document describes installing the store.
  - `docs/design/Emergency-EW1b-plan.md` still lists the file store as not
    written.
- **N8. Replaced root directory.** The lock follows the directory, not the path.
  After the root was renamed and a new one installed, a second broker opened,
  and it allowed a launch that the first had just revoked. Only root can do
  this. Comparing the path with the open directory before each operation would
  catch it.

## Remaining slices

The listed work is right, but **not complete**, and I would change the order.

Missing from the list:

1. The record cross-checks of B1.
2. Installing the store: directories, allowlist, attestation key and dataset
   (N3).
3. A procedure after an incident, an audit gap or a lost record.
4. How the takeover side reads attestations and guards from f3. `ReadGuard` and
   the verifier need this, and no slice names it.

Order:

- **Run the store on FreeBSD first, not last.** `flock`, directory `fsync` and
  the kill test need only a FreeBSD system, no VM lifecycle.
- **External tombstone copy before the guard is enabled.** It is now part of
  slice 5, but it is the only cover for N3 and N4.
- **Launch guard.** It must hold the helper's `lock` until the new bhyve is
  visible to the helper. The broker writes the tombstone outside that lock, so a
  shorter hold lets a launch slip in between. The guard must also treat a
  missing tombstone as an incident when a guarded operation exists. Reading only
  `guard/<vm>` would allow that launch.
- Local transport first, then Collateral, Authorizer and broker process, is a
  safe order. Until the guard exists `sshexec.New` refuses, so no intermediate
  state can produce a fence proof.

## Verdict

**BLOCKED** by B1. The store, the helper change and the dry-run tests can stay as
they are. For round 2 I would look only at the B1 fix and its tests.
