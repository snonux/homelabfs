package daemoncli

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

// Task sk5 (CN4 of docs/design/Canary-plan.md): what one round of the canary's
// paced workload (tools/lab/canary-client.py) costs of the history's limit
// "operations", measured against nfs-serve with the client of these tests.
//
// No kernel client is used: the calls below are the ones a Linux NFSv3 client
// is assumed to send for the round's system calls. The cost of each call is
// measured by itself too, so that another mapping can be added up from the
// table that TestCanaryRoundHistoryCost logs.

// canaryRoundBudget is the plan's limit for one round (step 3, "Watching").
// The plan's sum for 24 hours rests on it; a round over it lowers the pace.
const canaryRoundBudget = 25

// canaryCheckRoundBudget is the plan's limit for a round with the periodic
// full check, one in twelve: the check reads the ledger and every kept file,
// and the release of those handles is paid for 300 s later. The review's
// sample was 28 operations (TestReviewCanaryKernelRound, 2026-12-24).
const canaryCheckRoundBudget = 40

// canaryIdleSurcharge is what a round costs more at the real pace: between two
// rounds the front end releases the handles it kept (300 s idle), and the next
// round pays for that and opens them again. TestCanaryRoundAfterIdleRelease
// measured 16 operations a round against 10 without a wait (2026-12-24).
const canaryIdleSurcharge = 6

// canaryKeep is how many data files the workload keeps (KEEP in canary-client.py).
const canaryKeep = 8

// nfs3 sends one NFSv3 call that must answer NFS3_OK and returns what follows the status.
func (c *rpcClient) nfs3(t *testing.T, what string, proc uint32, args []byte) []byte {
	t.Helper()
	_ = c.conn.SetDeadline(time.Now().Add(30 * time.Second))
	body, err := c.call(100003, 3, proc, args)
	if err != nil || len(body) < 4 || binary.BigEndian.Uint32(body) != 0 {
		t.Fatalf("%s: %v %x", what, err, body)
	}
	return body[4:]
}

func dirop(dir []byte, name string) []byte { return opaque(opaque(nil, dir), []byte(name)) }

// handleAt reads a file handle that is announced by a "follows" word.
func handleAt(t *testing.T, what string, body []byte) []byte {
	t.Helper()
	if len(body) < 8 || binary.BigEndian.Uint32(body) != 1 || len(body) < 8+int(binary.BigEndian.Uint32(body[4:])) {
		t.Fatalf("%s: no handle in %x", what, body)
	}
	return bytes.Clone(body[8 : 8+binary.BigEndian.Uint32(body[4:])])
}

func (c *rpcClient) lookup(t *testing.T, dir []byte, name string) []byte {
	t.Helper()
	body := c.nfs3(t, "LOOKUP "+name, 3, dirop(dir, name))
	return handleAt(t, "LOOKUP "+name, append(be32(nil, 1), body...)) // LOOKUP's handle always follows
}

// createExclusive is what open(O_CREAT|O_EXCL) sends: CREATE with a verifier,
// then SETATTR with the mode, because an exclusive CREATE carries no attributes.
func (c *rpcClient) createExclusive(t *testing.T, dir []byte, name string, verifier uint64) []byte {
	t.Helper()
	args := binary.BigEndian.AppendUint64(be32(dirop(dir, name), 2), verifier)
	fh := handleAt(t, "CREATE "+name, c.nfs3(t, "CREATE "+name, 8, args))
	c.setMode(t, fh, 0o600)
	return fh
}

// createUnchecked is what open(O_CREAT) without O_EXCL sends.
func (c *rpcClient) createUnchecked(t *testing.T, dir []byte, name string) []byte {
	t.Helper()
	args := be32(be32(be32(dirop(dir, name), 0), 1), 0o600)
	for range 5 { // no uid, gid, size, atime, mtime
		args = be32(args, 0)
	}
	return handleAt(t, "CREATE "+name, c.nfs3(t, "CREATE "+name, 8, args))
}

func (c *rpcClient) setMode(t *testing.T, fh []byte, mode uint32) {
	t.Helper()
	args := be32(be32(opaque(nil, fh), 1), mode)
	for range 6 { // no uid, gid, size, atime, mtime, guard
		args = be32(args, 0)
	}
	c.nfs3(t, "SETATTR", 2, args)
}

// write sends WRITE; stable is 0 UNSTABLE or 2 FILE_SYNC.
func (c *rpcClient) write(t *testing.T, fh []byte, offset uint64, data []byte, stable uint32) {
	t.Helper()
	args := be32(be32(binary.BigEndian.AppendUint64(opaque(nil, fh), offset), uint32(len(data))), stable)
	c.nfs3(t, "WRITE", 7, opaque(args, data))
}

func (c *rpcClient) commit(t *testing.T, fh []byte) {
	t.Helper()
	c.nfs3(t, "COMMIT", 21, be32(binary.BigEndian.AppendUint64(opaque(nil, fh), 0), 0))
}

// read returns the bytes of READ.
func (c *rpcClient) read(t *testing.T, fh []byte, offset uint64, count uint32) []byte {
	t.Helper()
	body := c.nfs3(t, "READ", 6, be32(binary.BigEndian.AppendUint64(opaque(nil, fh), offset), count))
	if binary.BigEndian.Uint32(body) == 1 {
		body = body[84:] // fattr3
	}
	n := binary.BigEndian.Uint32(body[4:]) // count; then eof and the opaque's length
	return body[16 : 16+n]
}

func (c *rpcClient) rename(t *testing.T, dir []byte, from, to string) {
	t.Helper()
	c.nfs3(t, "RENAME "+from, 14, append(dirop(dir, from), dirop(dir, to)...))
}

func (c *rpcClient) remove(t *testing.T, dir []byte, name string) {
	t.Helper()
	c.nfs3(t, "REMOVE "+name, 12, dirop(dir, name))
}

// canaryRig is one nfs-serve with the metrics key and a client.
type canaryRig struct {
	t      *testing.T
	c      Config
	client *rpcClient
	root   []byte
	ledger []byte // handle of the ledger file
	size   uint64 // of the ledger
}

func newCanaryRig(t *testing.T) *canaryRig {
	t.Helper()
	withTestLoopback(t)
	c, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	withRawKey(t, file, "metrics", true)
	_, stop := startNFSServe(t, file)
	client := dialRPC(t, c.NFSListen)
	r := &canaryRig{t: t, c: c, client: client, root: client.mountRoot(t)}
	t.Cleanup(func() {
		_ = client.conn.Close()
		if err := stop(); err != nil {
			t.Error("stop:", err)
		}
	})
	return r
}

// operations is the use of the history's limit "operations" and its limits.
func (r *canaryRig) operations() admin.HistoryLimit {
	r.t.Helper()
	reply, err := admin.Call(r.t.Context(), socketPath(r.c), admin.Request{Version: 1, Operation: "status"})
	if err != nil || reply.Status == nil || len(reply.Status.Volumes) != 1 || reply.Status.Volumes[0].History == nil {
		r.t.Fatalf("status: %v %+v", err, reply)
	}
	for _, l := range reply.Status.Volumes[0].History.Limits {
		if l.Name == "operations" {
			return l
		}
	}
	r.t.Fatal("the status names no limit operations")
	return admin.HistoryLimit{}
}

// cost is what fn adds to the use of "operations".
func (r *canaryRig) cost(fn func()) int64 {
	r.t.Helper()
	before := r.operations().Use
	fn()
	return r.operations().Use - before
}

func canaryData(n int) []byte { return bytes.Repeat([]byte(fmt.Sprintf("%07d\n", n)), 512) } // 4 KiB

func canaryName(n int) string { return fmt.Sprintf("f-%06d", n) }

// round sends the calls of round n. fileSync is how the client makes a small
// write durable: one WRITE with FILE_SYNC, or WRITE UNSTABLE and COMMIT.
// reopen has the ledger opened anew, as after its cached handle went idle.
func (r *canaryRig) round(n int, fileSync, reopen bool) {
	t, c := r.t, r.client
	t.Helper()
	durable := func(fh []byte, offset uint64, data []byte) {
		if fileSync {
			c.write(t, fh, offset, data, 2)
			return
		}
		c.write(t, fh, offset, data, 0)
		c.commit(t, fh)
	}
	if r.ledger == nil {
		r.ledger = c.createUnchecked(t, r.root, "ledger")
	}
	if reopen { // a changed mode makes the front end release its handle and open again
		c.setMode(t, r.ledger, 0o600+uint32(n%2)*0o040)
	}
	line := []byte(fmt.Sprintf("%d %s %064x %064x %064x\n", n, canaryName(n), n, n-1, n))
	durable(r.ledger, r.size, line) // open(O_APPEND), write, fsync
	r.size += uint64(len(line))
	tmp := fmt.Sprintf("tmp-%06d", n)
	fh := c.createExclusive(t, r.root, tmp, uint64(n)) // open(O_CREAT|O_EXCL)
	durable(fh, 0, canaryData(n))                      // write, fsync
	c.rename(t, r.root, tmp, canaryName(n))
	if n > canaryKeep {
		c.remove(t, r.root, canaryName(n-canaryKeep)) // the oldest
	}
	if n > 1 { // one older file, read as O_DIRECT does: from the server
		old := c.lookup(t, r.root, canaryName(n-1))
		if got := c.read(t, old, 0, 4096); !bytes.Equal(got, canaryData(n-1)) {
			t.Fatalf("round %d read %d other bytes of %s", n, len(got), canaryName(n-1))
		}
	}
}

// measureRounds returns the largest and the mean cost of rounds first to last.
func (r *canaryRig) measureRounds(first, last int, fileSync, reopen bool) (worst int64, mean float64) {
	r.t.Helper()
	var sum int64
	for n := first; n <= last; n++ {
		c := r.cost(func() { r.round(n, fileSync, reopen) })
		worst, sum = max(worst, c), sum+c
	}
	return worst, float64(sum) / float64(last-first+1)
}

// callCosts is the cost of every call of the round by itself, as a table.
func (r *canaryRig) callCosts() string {
	t, c, root := r.t, r.client, r.root
	var probe []byte
	calls := []struct {
		name string
		fn   func()
	}{
		{"CREATE unchecked", func() { probe = c.createUnchecked(t, root, "probe") }},
		{"CREATE exclusive + SETATTR", func() { _ = c.createExclusive(t, root, "probe-x", 7) }},
		{"WRITE unstable, first of a file", func() { c.write(t, probe, 0, canaryData(0), 0) }},
		{"COMMIT", func() { c.commit(t, probe) }},
		{"WRITE unstable", func() { c.write(t, probe, 4096, canaryData(0), 0) }},
		{"WRITE file_sync", func() { c.write(t, probe, 8192, canaryData(0), 2) }},
		{"SETATTR mode", func() { c.setMode(t, probe, 0o640) }},
		{"WRITE file_sync after the mode changed", func() { c.write(t, probe, 0, canaryData(0), 2) }},
		{"LOOKUP", func() { _ = c.lookup(t, root, "probe") }},
		{"READ, first of a file", func() { _ = c.read(t, probe, 0, 4096) }},
		{"READ", func() { _ = c.read(t, probe, 4096, 4096) }},
		{"RENAME", func() { c.rename(t, root, "probe", "probe-2") }},
		{"REMOVE of a written and read file", func() { c.remove(t, root, "probe-2") }},
		{"REMOVE of an empty file", func() { c.remove(t, root, "probe-x") }},
	}
	var table strings.Builder
	for _, call := range calls {
		fmt.Fprintf(&table, "\n%3d  %s", r.cost(call.fn), call.name)
	}
	return table.String()
}

// TestCanaryRoundHistoryCost measures the round without a wait between rounds
// and holds it, with the surcharge of the real pace, to the plan's budget. It logs
// the cost of every call by itself and of the round in its variants;
// docs/design/Canary-plan.md ("CN4 as built") carries the numbers.
func TestCanaryRoundHistoryCost(t *testing.T) {
	r := newCanaryRig(t)
	limit := r.operations()
	if limit.Limit != 16384 {
		t.Fatalf("the plan counts with 16,384 operations, the volume has %+v", limit)
	}
	t.Logf("operations: use %d after the start, growth limit %d, limit %d", limit.Use, limit.GrowthLimit, limit.Limit)
	t.Log("cost of one call in operations:", r.callCosts())
	n := 0
	for _, v := range []struct {
		name             string
		fileSync, reopen bool
	}{
		{"WRITE file_sync", true, false},
		{"WRITE unstable + COMMIT", false, false},
		{"WRITE file_sync, ledger opened anew", true, true},
		{"WRITE unstable + COMMIT, ledger opened anew", false, true},
	} {
		worst, mean := r.measureRounds(n+1, n+20, v.fileSync, v.reopen)
		n += 20
		t.Logf("round, %s: at most %d, mean %.2f operations (20 rounds)", v.name, worst, mean)
		if worst+canaryIdleSurcharge > canaryRoundBudget {
			t.Errorf("round, %s: %d operations and %d for idle handles, the plan's budget is %d: lower the pace or change the plan",
				v.name, worst, canaryIdleSurcharge, canaryRoundBudget)
		}
	}
	after := r.operations()
	t.Logf("operations after %d rounds: %d (%.1f%% of %d)", n, after.Use, 100*float64(after.Use)/float64(after.Limit), after.Limit)
}

// TestCanaryRoundAfterIdleRelease waits between rounds until the front end
// has released its idle handles (300 s), as the 5-minute pace does. The first
// eight rounds come without a wait, so that the later ones remove a file as
// every round of a day does. It takes 17 minutes and runs only with
// HFS_CANARY_IDLE=1; the quick test above gets a reopened ledger by a changed
// mode, which is not the same: the plan carries both numbers.
func TestCanaryRoundAfterIdleRelease(t *testing.T) {
	if os.Getenv("HFS_CANARY_IDLE") != "1" {
		t.Skip("17 minutes; set HFS_CANARY_IDLE=1")
	}
	r := newCanaryRig(t)
	worst, mean := r.measureRounds(1, canaryKeep, false, false)
	t.Logf("rounds 1 to %d without a wait: at most %d, mean %.2f operations", canaryKeep, worst, mean)
	for n := canaryKeep + 1; n <= canaryKeep+3; n++ {
		idle := r.cost(func() { time.Sleep(335 * time.Second) })
		c := r.cost(func() { r.round(n, n%2 == 0, false) })
		t.Logf("round %d (file_sync %v) after 335 s without a call (%d operations): %d operations", n, n%2 == 0, idle, c)
		if c+idle > canaryRoundBudget || c+idle > 10+canaryIdleSurcharge {
			t.Errorf("round %d: %d operations, budget %d, and the quick test counts with %d", n, c+idle, canaryRoundBudget, 10+canaryIdleSurcharge)
		}
	}
}
