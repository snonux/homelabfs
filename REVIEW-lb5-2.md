# Review lb5, round 2

Drop this file at merge. Reviewed: `e015076e` on
`claude/lb5-fence-store-slices`, against main `3f3343be` and round 1
(`REVIEW-lb5.md` on `lb5-review-1`). Report only; no code changed, no lab host.

## Checks

| Check | Result |
|---|---|
| `-race` on `fencebroker` with the whole table (`HFS_RACE_FULL=1`) | ok, 105 s beside other work |
| `-race` on `codec`, `filestore`, `sshexec`, `launchverify`, `hostreg` | ok |
| Plain table | ok: 125 states, 103 distinct, 0 skipped, 36,627 changes, 22 questions |
| `go build ./...`, linux and freebsd | ok |
| `go vet` on `fencebroker/...`, `emergency/...`, both commands, linux and freebsd | ok |
| `golangci-lint` on `fencebroker/...`, `launchverify`, `hostreg`, `hfs-fence` | 1 old issue: QF1008 `hostreg/launch.go:22`, not touched here |
| Docs: README size, doc sizes, index, links of 6 changed docs | ok (before this file was added) |
| My two enumerations, 20 mutant runs, one new probe | below |

Not run: anything on FreeBSD, ZFS or the lab, tests of unrelated packages,
`crap-check.sh` (not installed here), the binary comparison of round 1. No shell
script changed.

The merge of main changed one file of the fencing packages,
`sshexec/host_test.go`, exactly as on main. The fix commit does not touch
`filestore`, `sshexec` or `codec`.

## BLOCKING

None. **B1 is fixed.**

- `InspectCopy`, my enumeration: 0 of 168 interrupted writes are called damage
  (round 1: 60), and 0 of 657 older copies are called interrupted.
- The number is sound. The only two places that write a tombstone add exactly one
  revocation or one grant per revision (`machine.go:72`, `guard.go:86`), and
  revocations are never removed. So revision less revocations counts the grants,
  and a later revocation leaves it unchanged.
- `reliedOn` counts the confirmed grant only when store and copy have equally
  many revocations, so only when the newest revision is the grant.
- The worker's `TestEveryHistoryIsToldApart` covers this and fails when either
  part of the fix is taken out.

## Round 1 findings

| | State |
|---|---|
| N1 borrowed confirmation | Closed. 24,318 states: 0 launches without their own confirmed grant (round 1: 688), 0 refused for good. |
| N2 one deciding function | Closed for this branch, see below. |
| N3 ignored copy error | Closed. That mutant is now killed. |
| N4 slow copy sync | Closed by text: refuse until then; only a check with the broker stopped counts. |
| N5 runbook | Running guest and hidden evidence closed. Key: see R1. |
| N6 ordinal | Closed by text in both specs. No production code uses the attested ordinal for order. |
| N7 `Red first:` | Closed in the commit message. I did not repeat those red runs. |

**N2.** `PermitLaunch` holds the whole decision and `CheckLaunch` only adds the
broker's lock. No production code calls either yet: there is no launch guard, and
`sshexec.New` still refuses without one. The other functions that can return nil
(`ReadGuard`, `CheckRecords`, `InspectCopy`, `Current`) are not used to permit a
launch: `launchverify` uses `ReadGuard` as proof that a launch is revoked, and
`store-check` only reports. The comments of `ReadGuard`, `CheckRecords` and
`InspectCopy` say that they permit nothing. Taking out any of its six conditions
fails a test. The order for mb5 (exclusion, read, ask, launch, release when
visible) is in Takeover part 9, slice 5.

## NON-BLOCKING (new)

**R1. The key step can still replace a key.** `docs/lab/Fence-store.md`, step 5:
the check and `openssl genpkey` are in one block. `test ... && echo` does not stop
the lines after it, so pasting the block replaces an existing key although `no key
yet` was not printed. No wrong fence follows: the new key does not match the
allowlist, and the spec has the broker refuse that. But the enrolled key is lost.
Put the check in its own block, or make the later lines depend on it.

**R2. Four rules in `granted` have no test any more.** The number now decides
first in every tested case. These can be removed without a failing test: the
authorization, the launch and the incarnation in the audit detail, and "only the
newest grant record". Three are a second line of defence. The fourth is not
redundant; I showed it with a probe:

1. Grant A is killed before its audit record, then A is granted again (number 2),
   then B (number 3).
2. The tombstone alone is put back to number 2. The audit holds two grants, so
   the count check does not notice, and `CheckRecords` returns nil.
3. The code as committed refuses A, because the newest record is B's. Without the
   rule A is permitted, although B replaced it.

The external copy would also notice this, so two things must fail. A test of these
three steps is worth adding, with one changed audit record for the other rules.

## 8b5's earlier guarantees

None gets weaker. Compared with main:

- The conditions for a launch are a stricter set: the old ones, plus the
  allowlist, the node, a valid launch identity, the newest grant record and its
  number. An unknown VM was permitted before and is now refused.
- Open operation, record checks, revocation, stop, attestation and the audit
  order are unchanged, and the whole table still passes with the same counts.
- The audit detail has a new text. A grant recorded in the old form would be
  refused, which is the safe direction. No store was ever installed.
- `CheckLaunch` can now also return `ErrTarget` and `ErrConfig`. Nothing depends
  on the earlier set.

The daemon still links neither `filestore` nor `sshexec`, and nothing in it calls
the changed functions.

## Mutants

19 changes of the changed lines, plus an unchanged control: 15 killed, 4 survived
(R2).

## Verdict

**lb5: PASS.** It can be merged after dropping this file. R1 is a small runbook
change to make before anyone installs the store. R2 is one test and can go into
mb5.
