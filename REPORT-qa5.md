# qa5 report: durable CSI publication records

- Branch `claude/homelab-nfs-guest-path-avpce9`, code commit `e933c24`. This
  report is a separate last commit, to be dropped at merge.
- Host (`uname -n`): `vm`
- State: the card's "Done when" list is complete. The independent durability
  review is still to come. Not run: the full repository test suite, anything on
  FreeBSD (only built and vetted for it), any lab host.

## What changed

New package `internal/csirecord`; nothing imports it.

- `Store`: one worker's records in one checksummed canonical file. Calls:
  `Create`, `Open`, `Readopt`, `Stage`, `Publish`, `Unpublish`, `Unstage`,
  `EndBoot`.
- `ClaimStore`: one compare-and-set claim per volume, on etcd
  (`claims/<volume-uuid>`, own RBAC range) and in memory.
- `docs/spec/CSI.md`: new section "Record bytes and claim steps".
- `docs/spec/Coordination.md`: new section "Publication claims (qa5)".

Spec gaps corrected in CSI.md:

1. `Stage` took the claim before allocating `s`. A crash in between would leave a
   claim naming a stage its holder does not know. The order is now: durable `s`,
   claim, durable "staged".
2. A missing claim key was undefined. It is now refused, not treated as free.
3. D7 between guests cannot be enforced for RO stages, because the claim records
   RW only. This must be solved before D8 is lifted.

## Proof

Red first, against an API stub that returned "not implemented":

    --- FAIL: TestMemoryClaimContract/MoveOnlyAfterRelease
        contract_test.go:57: not implemented
    --- FAIL: TestCrashAtEveryStep
        crash_test.go:232: clean: create: not implemented
    --- FAIL: TestOpenRefusesMissingAndDamagedRecords
        store_test.go:294: missing file: got <nil>, want csirecord: no record file

All behaviour tests failed this way. The codec and the claim rules were written
before that run. Two strict-decoding cases also failed then, because of a mistake
in the test input. The first crash run failed on a wrong check in the test, not in
the store; that check was corrected.

| Command | Result |
|---|---|
| `go test -race -count=1 ./internal/csirecord` | ok, 32.2 s |
| `go test -count=1 -v -run 'Etcd\|Claim' ./internal/csirecord` | pass; same contract on memory and embedded etcd with RBAC |
| `go test -run '^$' -fuzz FuzzDecodeRecords -fuzztime 15s ./internal/csirecord` | pass, 73792 runs |
| `go test -count=1 ./internal/coord` | ok (package unchanged) |
| `go build ./...`; `go vet` and `golangci-lint run` on the package | clean, 0 issues |
| `GOOS=freebsd go build` and `go vet` on the package | clean |
| `go list -deps` search for importers | none, so the default daemon path is unchanged |
| the five commands of `docs.yml` | pass on the code commit |

**Crash test.** The scripted life of a volume has 129 durable steps: each create,
write, sync, rename, directory sync, claim write and revocation. The process dies
before and after each one, under seven loss settings, with and without a process
death before the power loss, and with a second death 1 to 12 steps later. Every
run must give the same generations, final claim and records as the clean run.

**Do the tests bite?** Ten deliberate breaks were made in copies, one at a time.
Tests caught all ten: no file sync; no directory sync; no rewrite on open; claim
before the durable intent; release before retirement; no revocation; record
removed before release; no fence on abandon; reboot frees the claim; `Highest`
ignored.

## Decisions taken

- Only RWO stages in format 1; ROX and RWX are refused.
- One current stage per volume and worker (D7).
- A missing record file or claim key is refused. `Create` and `ProvisionClaim` are
  explicit setup steps.
- A failed write stops the store until it is opened again.
- After a restart, every stage needs `Readopt`, which checks the claim.
- A guest reboot keeps the old stage as unproven, at most 128 per claim. It
  blocks other workers, and nothing clears it yet.
- Hosts use a separate etcd identity. `coord` and its permissions are unchanged.
- The etcd client is passed in, so TLS setup stays with the caller.

## Open

- Independent durability review.
- No caller yet: the host API (sibling CSI task) must revoke front ends, prove
  that the old VM ended before `EndBoot`, and hold the daemon's exclusive lock.
  The record file has no lock of its own.
- Clearing an unproven stage after a fence (route 2, D5).
- An operator procedure for a claim that contradicts the host's records.
- RO stages in the claim store, before D8 is lifted.
- RBAC cannot limit a host to its own claims, because the key is per volume.

## Overlap

No code file outside the new package was touched. Sibling CSI tasks may also edit
`docs/spec/CSI.md`. `main` moved during the work (`za5`, `docs/spec/Volumes.md`
only), with no conflict.
