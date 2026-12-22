# ra5: security and exclusivity review, round 1

Commit `ce65d3e` against its merge base `b85afb6`. The worker's report
(`591dd30`) was read and its claims checked. `uname -n`: `vm`. No code was changed.

```text
Review round 1 for ra5
Checks run:
  go build ./...; go vet (3 changed packages)                       ok
  GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go build ./...            ok
  golangci-lint run (3 changed packages)                            0 issues
  go test -race -count=1 csihostapi csirecord secevent transport authz   ok
  go test -race -count=8 ./internal/csihostapi                      ok, 19 s
  FuzzHostAPIRequest, 20 s, 227056 execs                            ok
  readme size, doc size --base b85afb6, doc index, links, unittest  ok
  go list -deps ./cmd/...: neither csihostapi nor csirecord; no importer of csihostapi
  63 mutants with go test -overlay; 9 probe tests over real TLS and real records
  crap-check.sh: NOT RUN, the script is not on this machine
  full go test ./...: NOT RUN
BLOCKING: B1, B2, B3 below
NON-BLOCKING: N1 to N9 below
Verdict: BLOCKED
```

I found no way around the certificate identity, no way for one worker to
release, move or steal another worker's claim, and no way for
`RequestExclusion` to succeed. The three blocking points are one wrong statement
in the `Backend` contract with a real consequence, one test gap on exclusivity, and one
false sentence in CSI.md. All are small.

## BLOCKING

**B1. ra5, `internal/csihostapi/api.go:174-177`: the `Backend` contract says
`internal/csirecord` decides the authority comparison. For a new stage it does not.**
With no current stage, `Store.Stage` compares only `Authority.Incarnation`
(`internal/csirecord/store.go:240`). `Epoch` and `Closure` come from the guest and are stored
as sent. The server does not compare them either, and `recordBackend` in the tests, described as
"the smallest Backend over the real records", has the same hole. A backend written to
this contract (`sa5`) lets a compromised guest choose the recorded authority.

How to see it: through the API, send `Stage` with the right incarnation,
`Epoch` 2^64-1 and `Closure` `cdcd…`. Observed:

- `Stage` succeeds, generation 1, and the claim is taken.
- `Store.Readopt` under the installed authority's next epoch: `ErrStaleAuthority`.
- `Store.EndBoot` under the installed authority: `ErrStaleAuthority`.

So until the daemon restarts with a new incarnation, the host can neither readopt
that stage after an authority transition nor end it after a guest reboot, and the claim
blocks every other worker. It fails closed: there are never two writers. It also
breaks the K03 rule that a record update under an authority other than the installed one is refused.

Fix: state in the contract that the Backend must compare the whole authority with the installed
one before `Stage`, and that csirecord checks only the incarnation there. Make `recordBackend`
do it, with a test that a wrong epoch and a wrong closure are refused as `stale-authority` and
take no claim. A check in the server or in csirecord would also do.

**B2. ra5, `internal/csihostapi/dispatch.go:145` and `:52` (tests): what the API says about another
worker's claim is not tested.** The only `ClaimStatus` success in the tests is this worker's
own claim with no unproven stage (`operations_test.go:37`). These mutants pass the whole suite:

| Mutant | Effect |
|---|---|
| `Worker: s.c.Worker` instead of `c.Worker` | A claim held by r1 is reported to r0 as r0's own |
| `Unproven: 0` | A claim blocked by a rebooted guest looks unblocked |
| `Unpublish(…, 1)` instead of `r.Publication` | The caller's publication generation is ignored |

The first two are the "never says more than was proved" rule; the third is the stale
generation rule. No test has a second worker holding the claim in the shared store.
The code itself is right: my probe with r1 as the real holder got `claim-held` for every `Stage`,
the claim was unchanged after all eight operations by r0, and it stayed blocked after
`EndBoot` by r1 (`{Worker:r1 Stage:0 Unproven:1}`).

Fix: add that two-worker test, and one `Unpublish` of a generation other than 1 with a
stale repeat after a newer publication.

**B3. ra5, `docs/spec/CSI.md:310-311` ("Keeping pods off the port"): false for the host API.**
The paragraph is about "any export or the host API" and says "The host admits one client address
and reserved source ports". `nfsfront` checks the source port; `csihostapi` does not (the
worker's trust decision 5 says so). A reader would think an unprivileged guest process cannot
occupy the handshake places. Fix: limit the port clause to the exports, or check
the port in `admits`. The text is older than this commit, but this commit made it wrong.

## Trust decisions 1-17

| No. | Finding |
|---|---|
| 1 identity | Sound. Refused: other worker, prefix, cluster or role; `%72` escape; port, user info or query in the URI; two URIs; DNS name; CA leaf; other usages. No request field names a caller. See N1 |
| 2 one client CA | Sound. A missing CA is refused, so no system roots. An intermediate signed by the CA is trusted too, as in any chain |
| 3 expiry | Sound, checked per request over the chain, before parsing |
| 4 no revocation list | Acceptable and documented. A stolen key works until the API restarts |
| 5 client address | Sound as a filter. See B3 |
| 6 order | Matches the code and the package comment |
| 7 foreign view | Sound: same code and reason for all eight operations |
| 8 `ClaimStatus` | Sound: only volumes with an allowlisted view. See B2 for its tests |
| 9 `Status` | Sound: only this host's record, only for the asked view |
| 10 exclusion | Sound: refused before any function runs, no Backend method, status is a constant |
| 11 RO and subtree | Sound for `Stage` and `Publish`; ending them stays possible |
| 12 trusted backend | Contract is wrong on the authority: B1. See also N5 |
| 13 error text | Sound for errors. See N4 for `Status` |
| 14, 15 events | Sound: fixed fields only. The volume in `-view-refused` is 16 bytes the caller chose, as documented. See N6 |
| 16 handshakes | Sound: 4 places, 5 s, counted apart from the 8 connections |
| 17 stop and deadline | Sound: a running call finishes, requests pipelined behind it do not run |

## Other points checked

- **Claims.** Silence, a lost connection, a deadline and a stop release nothing. Only
  `Unstage` with the current generation and adopted authority does, after revocation, and
  never with live publications. Repeats are idempotent; retired generations are no-ops;
  unknown ones are refused.
- **Parsing.** Duplicate, unknown, missing, reordered and respelled fields, `null`, wrong
  case, trailing bytes and deep nesting are all refused. The body is at most 32 KiB and is allocated only
  after the certificate and the length were checked.
- **Slow callers.** Absolute deadlines cover handshake, idle time, a whole request and the reply. A
  client that read nothing lost its connection.
- **Worker's mutants.** Its red results hold. The two "hangs" are red as well: with
  `-timeout` the named tests fail first; then `TestStopWaitsForTheRunningCall`, which waits
  without a bound, or the 10 s event waits use up the time. The row "other names" is
  proved for DNS names only (N2).
- **Documents.** Apart from B3 and N1, the changed text in CSI.md, CSI-records.md, Coordination.md (claim key,
  what the API can change) and Security.md (SEC06, SEC07, eight reasons) agrees with the code.

## NON-BLOCKING

- **N1.** `CSI.md:483` and `config.go:93` say the certificate carries "no other name". A
  certificate that also has an `otherName` SAN is served, because Go does not report that
  type; the CN is ignored as well. An upper-case scheme and an empty `#` are also accepted.
  Only the CA's operator can make such certificates. Say "no other DNS, IP or email name".
- **N2.** Guards whose removal no test notices: IP and email names; unknown key usages;
  `NotBefore` on an open connection; expiry of the CA itself on an open connection; reply write deadline; `Status`
  record of another volume; server certificate usage; session tickets. The last is a second
  line of defence only, since `VerifyConnection` also runs on resumption. The write deadline is the one worth a test: without
  it 8 callers that never read hold all connections.
- **N3. A late `Stage` can take a free claim again.** Probe: `Stage` incomplete on connection A; the same
  `Stage`, then `Unstage`, on B; then A's last byte. A gets generation 2 and the claim is r0's again,
  although the node believes it has unstaged. It cannot take a claim that another worker
  holds, and it fails closed, but it blocks other workers until r0 notices. The
  authority does not help, because nothing restarted. Write down for the node client: close the
  old connection before repeating, and read `Status` after an `Unstage`.
- **N4.** `Status` passes `Answer` and `Stop` through unchecked, and `Reason` too when `Ready` is true.
  A probe got `open /secret: x` to the client. Check all three against their fixed values, so
  that "no error text is ever sent" does not depend on the backend.
- **N5.** The contract should also say that a guest reboot needs the host's own observation
  and `EndBoot`, since a `Boot` value in a request proves nothing, and that `Config.Worker` must
  equal the record store's worker. Nothing checks the latter.
- **N6.** Refusals before authentication can use up the burst of a shared `secevent.Sink` and suppress
  transport events. `sa5` should give this API its own sink. `Config.Log` has no rate limit either: with a
  failed record store, every request of the guest writes one line.
- **N7.** A `coord.ErrUnavailable` from a claim write with a lost reply becomes `unavailable`,
  "try again later". The outcome is unknown there, as for `deadline`; say so at `CodeUnavailable`.
- **N8.** A panic in a Backend call ends the whole storage daemon. Decide in `sa5` whether that is wanted.
- **N9.** If the server rejects a `StageResult` (for example no root `fileid`), the caller gets
  `internal` while the claim is already held. That is safe and `Status` shows it; mention it in the `Backend` comment.

"Red first" is missing, as the worker says. As instructed, I judged the tests by mutants instead.
