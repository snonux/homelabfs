# Report kb5: fencebroker tests

Drop this file at merge. Tests and documentation only; no production code
changed, so the default daemon is unaffected.

## Checks that now have a test

Each was removed on its own, and the named test failed:

| Removed check | Test |
|---|---|
| `granted`: VM, authorization, launch in the audit | `TestUnconfirmedGrantBorrowsNoConfirmation` |
| `granted`: launch in the tombstone | same test, superseded grant |
| `readAttestation` digest | `TestChangedAttestationIsNotReturned` |
| `checkGuarded`: VM and launch of the named operation | `TestRevocationNamesItsOwnOperation` |
| COMPLETED against an UNKNOWN audit | `TestTerminalStateContradictsItsAudit`, `TestStateReachesItsAudit` |
| step comparison in `reached` | `TestStateReachesItsAudit` |
| `nextOrdinal` against the operations | `TestOrdinalLostDuringAStopIsNotReused` |
| incident event for a corrupt record | `TestCorruptRecordIsAuditedAsIncident` |
| path check while opening | `TestStoreReplacedWhileOpening` |

The five rules that only the big table caught before are still caught by it.

## Speed (4 CPUs)

| Run of `internal/fencebroker` | Before | Now |
|---|---|---|
| `-race`, alone | 90 s | 14 s |
| `-race`, beside other work | 325-334 s (reviewer, laptop) | 44 s (12 busy processes) |
| plain | 22 s | 13 s |
| `-race`, whole table (`HFS_RACE_FULL=1`) | 90 s | 59 s |

All 125 states and 36,627 changes stay in plain `go test`, which fails if the
count changes. Default `-race` compares 6 states and logs that it skipped 97 of
the 103 distinct ones. `docs/Test-automation.md` says how to run both.

## Found, not fixed here

A recovery grant killed before its audit record can borrow the confirmation of
an earlier grant with the same authorization and launch UUID, but another
incarnation, or of an identical grant that a later one had replaced.
`CheckLaunch` then allows it. lb5 fixes this.

## Checks

Passed: `-race` on `fencebroker/...`, `launchverify`, `hostreg` and both
commands (no tests there); build and vet for linux and freebsd; golangci-lint on
`fencebroker/...`; docs checks, before this report was added (it makes the
index check fail until it is dropped).

Not run: anything on FreeBSD or a lab host, tests of unrelated packages,
`crap-check.sh`, `shellcheck`.
