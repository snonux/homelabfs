# Review round 1 for task 755 (NFS4: handles, not-serving, fencing)

Reviewed branch `claude/nfs4-authority-revocation-xpktv1` (head a8b1b5d)
against `origin/main` (merge base 4e81a38). Host: `vm` (cloud container).
There is no `ask` CLI and no crap-check script in the cloud, so neither was run
(not a blocker). This round also applies the observer's criterion on bounded
drain (see BLOCKING 1).

```text
Review round 1 for task 755
Checks run:
- go build ./... : ok
- go vet ./internal/nfsfront/ ./cmd/hfs-nfs1-dev/ : ok; gofmt -l : clean
- go test -count=1 ./internal/nfsfront/ ./cmd/hfs-nfs1-dev/ : ok (23.0 s, 0.005 s)
- go test -race -count=1 -timeout 60m ./internal/nfsfront/... ./cmd/hfs-nfs1-dev/ : ok
  (cmd/hfs-nfs1-dev is the only importer of nfsfront)
- bash -n tools/lab/nfs4-authority.sh : ok
- Test names at the merge base vs HEAD: none lost, 11 added
- Mutants I ran myself (all killed):
  M1 answer() skips the current(epoch) check -> TestRevokeDropsReplyOfCallInFlight
  M2 admit() ignores serving -> TestNotServingAnswersJukebox, TestRevokeDropsReplyOfCallInFlight
  M3 Grant() ignores active != 0 -> TestRevokeTimeoutKeepsDomainOpen
  M4 admitted() skips staleFirstHandle -> TestDeletedObjectAnswersStale
  M5 local() never refuses a foreign volume -> TestForeignHandleAnswersStaleWithoutDispatch, TestHandleAndPermissionErrors
  M6 Revoke() returns without waiting -> TestRevokeDropsReplyOfCallInFlight, TestRevokeTimeoutKeepsDomainOpen
- Stalled-reader probe (scratch test, not committed): a raw TCP client with a
  4 KiB receive buffer pipelines 60 KiB READs and never reads. Three
  Revoke(1 s) calls in a row all return ErrNotClosed, and Grant(2) returns
  ErrNotClosed. The domain stays open until the client reads or the whole
  Server is closed.
- Red-first evidence: commit c7ace62 (STALE tests red first; authority tests
  red through mutants M1-M4). Present.
- crap-check: not available in the cloud (exit 1 equivalent: not run).

BLOCKING:
1. internal/nfsfront/server.go:203-207 (answer) and rpc.go:81 (writeRecord),
   with authority.go:65-84 (Revoke): Revoke has no bounded drain. A reply that
   passed current(epoch) is written with no write deadline, and Revoke never
   cuts that connection, so a client that does not read its socket holds the
   domain open with no limit. Revoke(ctx) then only returns ErrNotClosed;
   repeating it does not help, and the only way out is Server.Close. Safety
   holds: done() runs after the write, so Revoke never reports "closed" while
   old data is still being written. But the observer's criterion needs Revoke
   to wait up to a limit, then close the connections still writing, then
   report closed. Takeover.md "Positive exclusion" fact 3 needs the front-end
   barrier to give positive exclusion, and an unbounded wait on a guest means
   takeover can never reach EXCLUDING while a guest stalls. The worker's
   result doc lists this as a gap (NFS4-result.md, Gaps, 2nd bullet), but the
   criterion makes it part of this task.
   How to see it: the probe above. Fix: make Revoke close (or set a past write
   deadline on) every connection with an admitted call once the drain limit
   ends, and report closed only after those writes have returned.
2. Missing required test (observer): a stalled client with a large READ reply
   in flight; Revoke returns within the limit, and no byte of old data is sent
   after "closed". No such test exists: TestRevokeTimeoutKeepsDomainOpen holds
   the call in the service, not in the socket write, and it asserts the
   opposite outcome (ErrNotClosed).

NON-BLOCKING:
- Cache domain rule vs Takeover.md: apart from BLOCKING 1 (liveness of
  fact 3), no obligation is broken. A reply that passed its epoch check before
  Revoke began and finishes before Revoke reports closed was decided under
  valid authority while no other authority served. That fits "sends no
  successful reply under the old authority" read as "after the domain is
  reported closed". The result doc should say this reading in one line.
- Dropping the reply of a call already committed in the service (WRITE,
  REMOVE, exclusive CREATE) leads to a client retry under the new epoch. For
  non-idempotent procedures that retry can answer EEXIST or ENOENT. This is
  the usual NFSv3 issue; 655's duplicate-request cache must look up and resend
  only under current(epoch), never a reply cached under an earlier epoch.
  Record this as a rule for 655 at merge.
- docs/NFS4-result.md:38 and mount.go:7 say allocations are "never reused".
  fsservice/reservation.go:117-130 draws random v4 UUIDs (122 bits) and checks
  only against the allocations it holds now, not deleted ones. Non-reuse is
  probabilistic (fsapi/types.go:13 makes it the service's job). Say
  "random 122-bit, not reused in practice", or keep a tombstone set.
- The extra Getattr in staleFirstHandle runs only on procedures that are not
  GETATTR, READ or WRITE, and it is an in-memory service call, so it is cheap
  enough. Only the first handle is checked: a deleted target directory in
  RENAME or LINK gets the service's own error, which may not be STALE.
  This is untested.
- MOUNT, NULL and protocol refusals answer in every state. MNT returns the
  configured root handle without a service call, so it carries no volume
  state. Fine.
- A pipelined second call on the same connection is read only after the first
  is answered or dropped (serveConn is sequential), and the connection closes
  on a drop. Fine. A Grant racing a slow Revoke is refused with ErrNotClosed
  until active == 0, and epochs must strictly grow. Fine. ErrNotClosed can be
  recovered without a restart once the held call ends (tested), except in the
  stalled-socket case above.
- Foreign handle BADHANDLE -> STALE: the old expectation in
  TestHandleAndPermissionErrors was changed, with the reason given in
  NFS4-result.md ("this task's behaviour change"). OK. Handle format unchanged;
  the decision to add no incarnation field is recorded.
- Off by default: nil Config.Authority grants epoch 1 at New; the default
  path changes only by the STALE answers and the extra Getattr, both inside
  the off-by-default nfsfront. --authority-signals exists only in
  cmd/hfs-nfs1-dev. No daemoncli or cmd/homelabfs change. No v1/E2 golden
  touched.
- FuzzHandle now releases the admission when held; correct after the 555 merge.
- Test functions over 50 lines: assertDroppedAfterRevoke (51),
  TestNoSuccessfulReplyAfterRevoke (63), nfs4Hammer (70),
  TestDeletedObjectAnswersStale (52). Production functions are all under 50.
- The branch lacks origin/main 0bbb681 (docs only); merge it before the final
  push.
- README status line: accurate, but it should mention the bounded-drain gap
  once that gap is fixed or kept.

Verdict: BLOCKED
```
