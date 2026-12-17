# Review round 3 for task 755 (NFS4: handles, not-serving, fencing)

Reviewed commit `38126e4` on `claude/nfs4-authority-revocation-xpktv1`
(fix commit `8e54f8a`, merge of origin/main `814d794`). Only the round-2
blocker and the observer's additions were checked. Host: `vm` (cloud
container). There is no `ask` CLI and no crap-check script in the cloud, so
neither was run (not a blocker). The round-1 report is in this branch's
history (`fb11b8c`). The round-2 report is `ad26e4d` on
`claude/task-755-review-round-2-ezvgp0`.

```text
Review round 3 for task 755
Checks run:
- go build ./... : ok; go vet ./internal/nfsfront/ ./cmd/hfs-nfs1-dev/ : ok; gofmt -l : clean
- go test -count=1 ./internal/nfsfront/... ./cmd/hfs-nfs1-dev/ : ok (15.5 s, 0.003 s)
- go test -race -count=1 -timeout 60m ./internal/nfsfront/... ./cmd/hfs-nfs1-dev/ : ok (63.1 s, 1.0 s)
- python3 tools/docs/check_readme_size.py : OK (105 lines, 5352 bytes)
- python3 tools/docs/check_doc_size.py : OK; tools/docs/doc_index.py check : OK
- Tests lost: none against merge base 814d794 or against 3c39743 (comm of Test/Fuzz names).
- Round-2 appendix probe, both variants (half close, pipelined drop): PASS 5 of 5 runs
  (4096 queued, 4096 received). The round-2 blocker is fixed as reported.
- Mutants (separate worktree):
  M1 = G1 serveConn defer closes gracefully -> killed (TestConnEndHalfClose, ReadError, WriteDeadline, PipelinedDrop)
  M2 = G2 Server.Close closes gracefully -> killed (TestConnEndServerClose)
  M3 Quiesced ignores active -> killed (TestRevokeBoundedWhileServiceCallRuns)
  M4 Quiesced ignores serving -> survived (no test asks Quiesced while serving)
  M5 serveConn detaches before the reset -> survived (the ordering claim is untested)
  M6 current() ignores the epoch -> survived; equivalent (Grant waits for active == 0)
- New probes (scratch, not committed; sources in the appendix):
  P1 two concurrent resetConn on one socket: the second returns while the
     socket is still open in 66 of 200 runs.
  P2 Revoke racing Server.Close with an old READ reply in the send buffer:
     bytes arrive after Revoke returned in 1 of 40 runs, in 5 of 6 batches
     (e.g. "queued 4096, received 8192"; once 24576).
  With resetConn behind a per-connection sync.Once (every caller waits for
  the one close), P1 passes and P2 shows no leak in 6 x 40 runs.
- crap-check: not available in the cloud (not run).

BLOCKING:
1. internal/nfsfront/server.go:225-234 (resetConn) and authority.go:118-127
   (reset), with the claims at server.go:227-229, authority.go:118-119,
   authority.go:29-31 and docs/NFS4-result.md:46-51 ("Go's Close returns
   only after close(2) has run, so once a reset returns nothing more of that
   socket can leave"). That holds only for the first Close of a socket.
   poll.FD.Close returns errClosing at once when another Close already
   started (increfAndClose fails) and does not wait on csema. A socket is
   reset from up to three places: serveConn's defer, Server.Close and
   Revoke's reset. Revoke's reset still finds the connection, because
   detach runs after the reset. If one of the other two started the close
   first, Revoke's resetConn returns while the socket is still open. That
   lasts until the last reference drops (the serveConn goroutine blocked in
   Read must wake first). Linger 0 is already set, but until close(2) runs
   the kernel still sends buffered bytes of an old reply as soon as the
   client reads. So bytes of an old-epoch reply can leave after Revoke
   reported closed. This is the observer's criterion that round 2 was about.
   It happens in practice whenever Revoke overlaps a shutdown
   (Server.Close) or a connection that is ending by itself.
   How to see it: P1 and P2 in the appendix (copy them to
   internal/nfsfront/ next to the round-2 probe file, which they use; Linux).
   P2: 1 of 40 runs, so loop it.
   Fix: make every caller of the reset wait until close(2) has run. For
   example, keep a sync.Once per served connection (in the attach record or
   a small wrapper) and call it from all three places. sync.Once.Do blocks
   concurrent callers until the first returns. Add P1 (or a deterministic
   form of it) as a test that fails on 38126e4. Then correct the four claims.

NON-BLOCKING:
- Accept-refused connections (admission, slot limit, s.closed branch) keep a
  graceful close. That is safe: they are never attached, never reach
  serveConn and never carry a reply byte.
- The list in NFS4-result.md section 6 covers the connection ends that
  exist. Paths it does not name:
  a) A panic in a handler: there is no recover, so the process dies and the
     kernel closes every socket gracefully, flushing buffered replies. That
     is process death, not Revoke, but say in section 6 that fencing then
     rests on the lease, not on "closed".
  b) Revoke with a cancelled ctx only shortens the drain; reset is the same.
  c) The listener closing ends no served connection.
  d) Grant during a drain: if the last old call finishes and Grant(n+1)
     wins the lock before Revoke wakes, Revoke then resets the new epoch's
     connections. That is safe (current() rejects old epochs, and the new
     replies are only cut), but Revoke then reports "closed" after a Grant.
     Name it, and test it if NFS5 can race the two.
  e) The read-deadline gap is stated correctly.
- Quiesced() is race-free (one mutex, same fields as Grant). Two notes for
  855: it is already true in Revoke's active == 0 path before reset() has
  run, so NFS5 must require "Revoke returned and Quiesced()", not Quiesced()
  alone. Say "as well" in that order, as NFS4-result.md:57 nearly does. M4
  shows no test asks Quiesced() while serving; add one assert.
- M5: the comment "the reset runs before detach, so the connection stays
  attached until its socket is gone" has no test. After the BLOCKING fix it
  matters less, but a test would pin it.
- M6 is equivalent: the epoch compare in current() is defence in depth.
  Keep it.
- cutWait / sending removed: right, given the BLOCKING fix. With the fix,
  "a returned reset means close(2) ran" holds for every caller.
- README NFS4 line: "tested in Go only" undersells it. The orchestrator ran
  tools/lab/nfs4-authority.sh with a real kernel client (RESULT ALL STEPS
  PASS on round 1 and 2). That is not a false safety claim, so not blocking.
  The rewrapped zq3 line in README is over 80 columns; cosmetic.
- Index.md has the NFS4-result.md line. README stays a lean index (105
  lines).

Verdict: BLOCKED
```

## Appendix: probes (not committed)

Both use helpers from the round-2 appendix probe (`probeSetup`, `sendRead`,
`readAll`, `smallDial`) and `receiveQueue` (Linux). P2's rig cleanup logs
"use of closed network connection" because the probe already closed the
server; only the "after closed" lines count.

```go
// P1: zz_probe_r3_test.go
package nfsfront

import (
	"net"
	"syscall"
	"testing"
	"time"
)

// A second concurrent resetConn returns before close(2) ran.
func TestProbeSecondResetReturnsEarly(t *testing.T) {
	early := 0
	const runs = 200
	for i := 0; i < runs; i++ {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		cli, _ := net.Dial("tcp", l.Addr().String())
		srv, _ := l.Accept()
		l.Close()
		var rawfd int
		rc, _ := srv.(*net.TCPConn).SyscallConn()
		_ = rc.Control(func(fd uintptr) { rawfd = int(fd) })
		// C: a reply write blocked on a stalled reader (holds a reference).
		go func() { _, _ = srv.Write(make([]byte, 64<<20)) }()
		time.Sleep(20 * time.Millisecond)
		go resetConn(srv) // A: e.g. Server.Close or serveConn's defer
		time.Sleep(time.Duration(i%3) * time.Microsecond)
		resetConn(srv) // B: Revoke's reset
		var st syscall.Stat_t
		if syscall.Fstat(rawfd, &st) == nil && st.Mode&syscall.S_IFMT == syscall.S_IFSOCK {
			early++
		}
		time.Sleep(5 * time.Millisecond)
		cli.Close()
	}
	t.Logf("second resetConn returned while the socket was still open: %d of %d", early, runs)
	if early > 0 {
		t.Errorf("resetConn returned before close(2) in %d of %d runs", early, runs)
	}
}

// P2: zz_probe_r3b_test.go

// Revoke racing Server.Close while a READ reply write is blocked on a
// stalled reader: does any byte arrive after Revoke reported closed?
func TestProbeRevokeRacesServerClose(t *testing.T) {
	leaks := 0
	const runs = 40
	for i := 0; i < runs; i++ {
		n := 64 << 10
		r, _, auth, fh, cred := probeSetup(t, n)
		auth.drain = time.Millisecond
		conn := smallDial(t, r.addr)
		sendRead(t, conn, cred, fh, n)
		time.Sleep(100 * time.Millisecond)
		queued := receiveQueue(t, conn)
		go func() { _ = r.srv.Close() }()
		time.Sleep(time.Duration(i%5) * 10 * time.Microsecond)
		_ = auth.Revoke(context.Background())
		got := readAll(conn)
		if got > queued {
			leaks++
			t.Logf("run %d: queued %d, received %d after closed", i, queued, got)
		}
		conn.Close()
	}
	if leaks > 0 {
		t.Errorf("bytes after closed in %d of %d runs", leaks, runs)
	}
}
```
