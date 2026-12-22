# Fencing review of kb5 and lb5, round 1

Report only. Reviewed: `1d9ae868` (kb5, tests) and `301109ef` (lb5) against main
`fc30ad6e`. I wrote none of it. No lab host was contacted and nothing ran on
FreeBSD.

**Verdict: kb5 PASS, lb5 BLOCKED on B1.** B1 frees no launch: the inspection tool
calls an undamaged copy damaged, and the runbook then gives the guests up. The
fix is a few lines.

## Checks

| Check | Result |
|---|---|
| `go test -count=1 -race`: `fencebroker/...`, `launchverify`, `hostreg` | ok |
| The same for `fencebroker/...` with `HFS_RACE_FULL=1` | ok; `fencebroker` 154 s beside other work |
| Whole state table, plain | ok: 125 states, 36,627 changes, 0 skipped, 13 s |
| `go build ./...`, linux and freebsd | ok |
| `go vet`: `fencebroker/...`, `emergency/...`, `cmd/hfs-fence`, `cmd/homelabfs`, linux and freebsd | ok |
| `golangci-lint`: `fencebroker/...`, `emergency/...`, `cmd/hfs-fence` | 1 issue, QF1008 in `hostreg/launch.go:22`, a file not touched here |
| README size, doc size, links of the 6 changed docs | ok |
| `doc_index.py check` | fails only on the two REPORT files and this one, all dropped at merge |
| My mutants: 45 and one unmutated control | 42 killed, 3 survived (N3); control passes |
| `shellcheck` | not needed, no script changed |
| `crap-check.sh` | **not run**, not installed here |
| Tests of other packages; anything on FreeBSD or ZFS | **not run** |

My own probes were Go tests, added with `-overlay`:

| Probe | Result |
|---|---|
| Grants, stops, kills and resumed stops in every order up to 4 calls, 24,318 states | no launch without a newest confirmed grant; nothing refused for good |
| Tombstone write killed between store and copy, 168 histories | **60 called damage (B1)** |
| Copy put back to every older version after an answered call, 657 cases | none called "interrupted" |
| Every sync and rename of one tombstone write fails, before and after acting | never "copy newer than store"; no failed write reported as done |
| Same directory twice, symlinks as store, copy or parent | refused by the broker's open path; `Read` refuses by its file system check |

## BLOCKING

- **B1 (lb5), `internal/fencebroker/copy.go:199`, `reliedOn`: an interrupted
  write is reported as a damaged copy while a confirmed grant stands.**

  Steps:
  1. Complete a stop of the guest.
  2. Authorize recovery launch A. It is answered.
  3. Authorize A again (for example because the reply was lost), or request a
     stop of a launch other than A.
  4. Kill the broker after the tombstone reached the store and before it reached
     the copy.
  5. Run `store-check`.

  Seen: `the copy is older (revision 2) than the store (3)`. Expected:
  `tombstone write interrupted before its copy`.

  **Effect:** the runbook says of that line "nothing: copy is damaged", and a
  damaged copy has no way back. So the three guests are given up although nothing
  is damaged and one copied file would finish the write. The spec's claim that
  `InspectCopy` recognises "exactly this trace" is false.

  **Cause:** `reliedOn` asks whether the standing grant is confirmed. It does not
  ask whether that grant is what the *newest* revision wrote.

  **A fix that works** (tried as an overlay only):
  - put the grant's number, `Revision - len(Revoked)`, into its audit detail and
    compare it in `granted`. A revocation does not change that number;
  - in `InspectCopy`, let the grant count only if store and copy have the same
    number of revocations.

  With it, 0 of 168 are called damage and still 0 of 657 older copies are called
  interrupted. The worker's grant, copy, kill and rollback tests pass. It also
  removes N1.

## NON-BLOCKING

- **N1. A repeated grant still borrows a confirmation, but only its own.** Grant
  A confirmed, grant B killed before its audit record, grant A again killed
  before its record: `CheckLaunch` allows A, although the last call failed and A
  was refused in between. A was confirmed with the same launch, incarnation and
  authorization, no other grant was confirmed since and A was never revoked, so
  I see no fencing risk. But the spec says a grant counts "only with *its* audit
  record", and that is not so here.
- **N2. The rule for the launch guard (decision 5) is right but too short for
  mb5.** Part 9, slice 5, should also say:
  - take the exclusion first, then read, check, launch, and release only when the
    new bhyve is visible. A read made before the lock is worthless;
  - permission is only what `CheckLaunch` decides: no open operation, and either
    no tombstone or the newest confirmed grant. That is a method of the broker.
    Someone holding a `Read` result finds only `ReadGuard` and `CheckRecords`,
    and a nil from either is **not** a permission. Export one function over
    `Reader` and let the broker use it too;
  - any error refuses, `ErrBusy` included;
  - a VM outside the allowlist must be refused. `CheckLaunch` says yes to every
    VM without a tombstone, also for a mistyped UUID.
- **N3. One surviving mutant needs a test.** If `copiedStore.Put` ignores a failed
  copy write, no test fails. The code is right. Without the check, a grant would
  be recorded and answered as confirmed without its copy. The other two survivors
  change no answer.
- **N4. A slow disk can look like an incident to the reader.** `Read` gives up
  after about 190 ms. A copy sync that takes longer gives `ErrIncident`, although
  the broker is only busy. It fails closed, but the spec should say that such an
  incident counts only with the broker stopped.
- **N5. Runbook.**
  - Install step 5 overwrites an existing key if it is repeated. Test for the file
    first.
  - Incident step 1 says to leave the guests as they are and send no stop; "keep
    the guests stopped" later does not say what to do with a running one.
  - The new mount also hides the helper's `launch` directory, which holds
    exercise evidence. It is not destroyed, but the step should say to keep it.
- **N6. Decision 3 makes one older sentence false.** After such a rollback one
  operation can have two different attestations with the same ordinal; I
  reproduced it. Part 9 still says "at most one attestation exists per
  operation". Add that nobody may use the ordinal for order or replay.
- **N7.** The task records have no `Red first:` note. I checked it instead:
  restoring the old grant rule fails `TestEarlierConfirmationIsNotReused`.

## What holds

1. **The fixed fault.** A grant can no longer borrow the confirmation of another
   incarnation, authorization, launch or VM. In every enumerated state an allowed
   launch is the one named by the newest confirmed grant, and it is not revoked
   and no operation is open. No state refuses a launch for good: once an open
   stop is finished, authorizing again always works.
2. **The copy.** "Store, then copy, then rely" is kept on every path, including a
   failed sync, a failed rename and a restart. After a kill, `Open` syncs both
   before anything is read.

   | Case | Result |
   |---|---|
   | store older, copy older, either from another VM or history | incident |
   | both put back to the same moment | not noticed; the spec says so |
   | missing pool, empty directory in place of the mount | refused |
   | same dataset twice | refused (same file system) |
   | two datasets of one pool | `Open` accepts, `store-check` fails; the spec says so |

   **Decision 3 is harmless for fencing.** Every revocation and every grant is a
   new tombstone, so a rollback behind one is noticed. After the newest one only
   the stop of an already revoked launch can run again. Both attestations are then
   true and bind the same guard, and no code reads the attested ordinal.
3. **The reader** cannot mix two moments. No record returns to earlier bytes and
   none is removed, so two equal reads prove that everything was unchanged at the
   moment between them. The answer can be stale; the spec says so (N2).
4. **The installation check** only reads. It never opens the key: `lstat` only, and
   the record listing does not enter `key/`. An unknown mount, property, pool or
   root file system is a failure, and so is an unreadable store. Its one outside
   command is `zfs get`.
5. **The runbook** destroys no evidence. Finishing a write by hand only moves the
   copy forward to a tombstone with all earlier revocations, so it cannot free a
   revoked launch. **Decision 2** (no automatic repair) is acceptable once B1 is
   fixed, because the manual step depends on the right diagnosis. **Decision 4**
   (new guests, UUIDs and key) is the safe direction.
6. **kb5.** Twelve checks from the last review, removed one at a time, each fail a
   test, eleven of them one the report names (the twelfth stops earlier, at the
   rollback test). The short `-race` run skips 97 of 103 distinct states and says
   so; plain `go test` covers all of them and fails if the count changes. The
   broker answers one call at a time, so nothing is lost as long as both runs are
   made, which the docs demand.

### The default daemon

It links neither `filestore` nor `sshexec`, and of `fencebroker` only the 73-byte
package initialisation. Built from both commits with
`-trimpath -ldflags='-w -buildid='` for linux:

- All 26,124 code symbols have the same names, sizes and addresses.
- The 144 bytes are all in the line table's index of source files per package
  (`cutab`, 60,600 to 60,744 bytes). The list of functions and the list of files
  are identical. `fencebroker` is the only linked package whose source changed
  (`copy.go` is new).
- Read-only data after it moves by 144 bytes and writable data by one page. The
  differing code bytes are operands of those addresses. 56 functions differ by
  other small distances; the 12 I looked at are address loads as well.

So the daemon's behaviour does not change. I did not repeat this for freebsd.

## Verdict

**BLOCKED** on B1 (lb5). kb5 passes and can be merged alone. For round 2 only B1
and its test are needed. N2 belongs into the criteria of mb5 before that work
starts.
