# Review round 2 for task 755 (NFS4: handles, not-serving, fencing)

Reviewed commit `3c39743` on `claude/nfs4-authority-revocation-xpktv1`
against the round-1 report (`REVIEW-755.md` on `755-review-1`, head `a8b1b5d`)
and the observer's drain criterion. Only the round-1 fixes were checked.
Host: `vm` (cloud container). There is no `ask` CLI and no crap-check script
in the cloud, so neither was run (not a blocker).

```text
Review round 2 for task 755
Checks run:
- go build ./... : ok; go vet ./internal/nfsfront/ ./cmd/hfs-nfs1-dev/ : ok; gofmt -l : clean
- go test -count=1 ./internal/nfsfront/... ./cmd/hfs-nfs1-dev/ : ok (19.0 s, 0.003 s)
- go test -race -count=1 -timeout 60m ./internal/nfsfront/... ./cmd/hfs-nfs1-dev/ : ok (74.4 s, 1.0 s)
- Test names a8b1b5d -> 3c39743: TestRevokeTimeoutKeepsDomainOpen renamed to
  TestRevokeBoundedWhileServiceCallRuns (explained in the commit and in
  NFS4-result.md section 5); TestRevokeCutsStalledReader and
  TestSecondHandleOfRenameAndLinkStale added. None lost.
- Mutants, run in a separate worktree:
  R1 no reset after the drain -> killed (TestRevokeCutsStalledReader: "a reply write did not return after the reset")
  R2 graceful close instead of linger 0 -> killed (TestRevokeCutsStalledReader: "44032 received, 10240 queued before")
  R3 first handle only -> killed (TestSecondHandleOfRenameAndLinkStale: "RENAME into a deleted directory 2")
  R3b LINK case only removed -> killed ("LINK into a deleted directory 2")
  R4 Revoke ignores the drain limit -> killed (10 min test timeout, stuck in TestRevokeBoundedWhileServiceCallRuns)
  R6 Grant ignores active calls -> killed (TestRevokeBoundedWhileServiceCallRuns: "Grant while an old call is in the service <nil>")
  R5 reset() does not wait for sending == 0 -> survived; equivalent in Go (see NON-BLOCKING)
  R7 no 30 s reply write deadline -> no test (the mutant only broke the build: unused import)
- Probe (scratch test, not committed; source in the appendix below):
  connections that close themselves leave old reply bytes after "closed"
  (BLOCKING 1). It fails 10 of 10 runs on 3c39743. Changing the close in
  serveConn's defer to resetConn makes both probe variants pass, and the
  rest of the suite still passes.
- crap-check: not available in the cloud (not run).

BLOCKING:
1. internal/nfsfront/server.go:176-183 (serveConn defer: detach(), then a
   graceful conn.Close()), with authority.go:93-145 (Revoke/reset) and the
   claims at authority.go:93-95, docs/NFS4-result.md:35-36 and README (NFS4
   line): "after closed, no byte of a reply of the old epoch is written or
   put on the wire" does not hold. reset() only resets connections that are
   still attached. A connection that ends by itself detaches first and then
   closes gracefully. The kernel keeps sending the reply bytes still in its
   send buffer after Revoke has reported closed. The round-1 fix assumed
   (NFS4-result.md section 4: "no buffered old byte may go out after
   closed") that every such connection would be reset. That is not so.
   The usual way to hit it is the stalled-reader case this round was meant to
   close. Pipelining is normal for the Linux NFS client:
     a) The client pipelines READ (64 KiB) and LOOKUP and stops reading. The
        READ reply passes beginReply and its write returns into the send
        buffer; 4 KiB reach the client.
     b) LOOKUP is admitted and is still in the service when Revoke starts.
     c) LOOKUP's beginReply fails, answer returns false, serveConn detaches
        and calls conn.Close() (graceful). Revoke's reset then finds no
        connection to reset and reports closed.
     d) The client starts reading again and gets the complete 64 KiB
        successful READ reply (65668 bytes; 4096 were queued before Revoke).
        Result: 10 of 10 runs.
   A second variant: the client sends READ, half-closes and stops reading,
   and Revoke runs while nothing is active. The whole old reply still
   arrives after closed (61572 bytes after closed).
   A complete successful reply that reaches the client after "closed" breaks
   the observer's criterion ("no byte of old data is sent after closed"). It
   also breaks the rule as NFS4-result.md itself reads it ("none after the
   domain is reported closed"). Takeover.md fact 3 would then rest on a false
   barrier.
   How to see it: the appendix probe (`go test -run TestProbe -v
   ./internal/nfsfront/` with the file copied in as `zz_probe_r2_test.go`).
   Suggested fix: every server-side close of an NFS connection uses resetConn,
   i.e. linger 0. A graceful close could leave unsent old bytes. Another way is
   to keep a connection attached until its socket is gone. Add the probe's
   pipelined case as a test (red on 3c39743).

NON-BLOCKING:
- Resetting every connection, not only the stalled ones, is right and
  necessary. A write that has returned can leave unsent bytes in any socket,
  stalled or not, and only an abortive close discards them. Linger 0 is the
  mechanism: close(2) sends RST and drops the send queue, on Linux and on
  FreeBSD alike. Go's FD.Close waits until the real close(2) has run, after a
  blocked Write has dropped its reference. So when resetConn returns, nothing
  more of that socket can go out. The cost is one reconnect per client per
  Revoke, and that is documented.
- A write that has "returned" can be partly sent before the reset. Its
  unsent rest is dropped and the client sees a truncated record, which it
  discards. Because resetConn returns only after close(2), all of this
  happens before "closed" for attached connections. That is fine. The hole
  is only the detached connections in BLOCKING 1.
- R5 survives because it is equivalent. reset() waiting for sending == 0
  adds nothing after a Go Close that has returned. Keep it as a guard, but
  the cutWait / ErrNotClosed path cannot be reached by a test. Say so in the
  comment, or drop it.
- R7: the 30 s reply write deadline has no test. It only bounds stalls while
  serving and does not affect revocation. Fine to leave untested, or add a
  short-deadline test.
- TestRevokeBoundedWhileServiceCallRuns: the rename and the change of
  meaning are justified. The old test asserted ErrNotClosed from Revoke
  while a call was in the service. Under the bounded drain, Revoke closes the
  front end (the held call can never reply, because beginReply fails) and
  Grant waits. The new test keeps the Grant half (R6 killed) and adds the
  time bound (R4 killed).
- Takeover.md CLOSING ("serialize each close with pending local
  appends/syncs ... daemon gating alone is insufficient"): Revoke == nil now
  means only "no reply byte will leave". It does not mean "no command of the
  old epoch is still in the service". NFS5 (855) must not take Revoke's nil
  as the close of the writer domain. Today only Grant shows the second fact
  (ErrNotClosed), and there is no query for it. Record this for 855, or add
  a predicate such as Authority.Quiesced().
- TestSecondHandleOfRenameAndLinkStale: correct and not tautological (R3 and
  R3b killed). Argument order for LINK (file, then dir) and the RENAME
  name skip are right.
- Round-1 non-blocking items: all addressed (reading of the rule, 655 DRC
  rule, allocation wording, functions split to at most 50 lines, origin/main
  0bbb681 merged).
- origin/main has moved on since (83a79eb). Merge it again before the final
  push.

Verdict: BLOCKED
```

## Appendix: probe (not committed)

Copy it to `internal/nfsfront/zz_probe_r2_test.go` (Linux; it uses
`receiveQueue` from `recvqueue_linux_test.go`). `PROBE_N` sets the READ size
(default 64 KiB).

```go
package nfsfront

import (
	"bytes"
	"context"
	"net"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// probeSetup: rig under auth, a file of n bytes, a stalled raw conn.
func probeSetup(t *testing.T, n int) (*rig, *opHold, *Authority, []byte, fsapi.Cred) {
	g := &opHold{}
	auth := NewAuthority()
	auth.drain = 2 * time.Second
	if err := auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	r := newAuthRig(t, auth, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g })
	c := r.dial()
	root := c.mnt("/")
	_, fh := c.create(root, "f", createGuarded, 0o644)
	if st, _, _, _ := c.write(fh, 0, bytes.Repeat([]byte("o"), n), stableFileSync); st != nfs3OK {
		t.Fatal(st)
	}
	return r, g, auth, fh, fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())}
}

func sendRead(t *testing.T, conn net.Conn, cred fsapi.Cred, fh []byte, n int) {
	a := fhArgs(fh)
	a.uint64(0)
	a.uint32(uint32(n))
	if err := nfs4Send(conn, 1, progNFS, procRead, cred, a.b); err != nil {
		t.Fatal(err)
	}
}

func readAll(conn net.Conn) int {
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	total := 0
	buf := make([]byte, 4096)
	for {
		k, err := conn.Read(buf)
		total += k
		if err != nil {
			return total
		}
	}
}

// Variant A: client half-closes after a READ; server closes gracefully
// before Revoke; buffered old reply bytes still flow after "closed".
func TestProbeHalfCloseLeaksAfterClosed(t *testing.T) {
	n := probeN()
	r, _, auth, fh, cred := probeSetup(t, n)
	conn := smallDial(t, r.addr)
	defer conn.Close()
	sendRead(t, conn, cred, fh, n)
	_ = conn.(*net.TCPConn).CloseWrite()
	time.Sleep(300 * time.Millisecond)
	queued := receiveQueue(t, conn)
	if err := auth.Revoke(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := readAll(conn)
	t.Logf("queued before Revoke %d, received in total %d (reply ~%d)", queued, got, n+100)
	if got > queued {
		t.Errorf("LEAK: %d old reply bytes reached the client after closed", got-queued)
	}
}

// Variant B: READ reply buffered (write returned), pipelined GETATTR held in
// the service, Revoke, release: the drop closes the conn gracefully.
func TestProbePipelinedDropLeaksAfterClosed(t *testing.T) {
	n := probeN()
	leaks := 0
	for i := 0; i < 10; i++ {
		r, g, auth, fh, cred := probeSetup(t, n)
		conn := smallDial(t, r.addr)
		release := g.holdNext(t, fsapi.Lookup)
		sendRead(t, conn, cred, fh, n)
		if err := nfs4Send(conn, 2, progNFS, procLookup, cred, lookupArgs(rootOf(t, r))); err != nil {
			t.Fatal(err)
		}
		g.waitHeld(t)
		time.Sleep(200 * time.Millisecond)
		queued := receiveQueue(t, conn)
		done := make(chan error, 1)
		go func() { done <- auth.Revoke(context.Background()) }()
		time.Sleep(100 * time.Millisecond)
		release()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		got := readAll(conn)
		t.Logf("run %d: queued before Revoke %d, received %d", i, queued, got)
		if got > queued {
			leaks++
		}
		conn.Close()
	}
	if leaks > 0 {
		t.Errorf("LEAK in %d of 10 runs: old reply bytes reached the client after closed", leaks)
	}
}

func probeN() int { n, _ := strconv.Atoi(os.Getenv("PROBE_N")); if n == 0 { n = 64 << 10 }; return n }

func smallDial(t *testing.T, addr string) net.Conn {
	d := net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
		return c.Control(func(fd uintptr) { _ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, 4096) })
	}}
	conn, err := d.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

func rootOf(t *testing.T, r *rig) []byte { return r.dial().mnt("/") }

func lookupArgs(dir []byte) []byte { e := fhArgs(dir); e.opaque([]byte("f")); return e.b }
```

---

# Round 1 report (for reference)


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
