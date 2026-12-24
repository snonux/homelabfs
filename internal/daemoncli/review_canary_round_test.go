package daemoncli

import (
	"encoding/binary"
	"os"
	"testing"
	"time"
)

// Review of task sk5 (CN4): the calls that the author's round leaves out.

// kernelRound sends round n as the source of Linux' NFSv3 client suggests, not measured on Rocky:
// GETATTR and ACCESS at each open, the ledger's WRITE from the start of its last page, an exclusive
// CREATE whose SETATTR sets the times too, and an O_DIRECT read with the tool's 64 KiB buffer
// until it gets nothing.
func (r *canaryRig) kernelRound(n int) {
	t, c := r.t, r.client
	t.Helper()
	look := func(fh []byte) {
		c.nfs3(t, "GETATTR", 1, opaque(nil, fh))
		c.nfs3(t, "ACCESS", 4, be32(opaque(nil, fh), 0x3f))
	}
	look(r.root)
	if r.ledger == nil {
		r.ledger = c.createUnchecked(t, r.root, "ledger")
	}
	look(r.ledger)
	page := r.size &^ 4095
	r.size += 212
	c.write(t, r.ledger, page, make([]byte, r.size-page), 2)

	tmp := "tmp-" + canaryName(n)
	verifier := binary.BigEndian.AppendUint64(be32(dirop(r.root, tmp), 2), uint64(n))
	fh := handleAt(t, "CREATE", c.nfs3(t, "CREATE", 8, verifier))
	// mode; no uid, gid, size; atime and mtime to the server's time; no guard
	args := be32(be32(opaque(nil, fh), 1), 0o600)
	for _, word := range []uint32{0, 0, 0, 1, 1, 0} {
		args = be32(args, word)
	}
	c.nfs3(t, "SETATTR", 2, args)
	c.write(t, fh, 0, canaryData(n), 2)
	c.rename(t, r.root, tmp, canaryName(n))
	if n > canaryKeep {
		c.remove(t, r.root, canaryName(n-canaryKeep))
	}
	if n > 1 {
		r.readWhole(n - 1)
	}
}

func (r *canaryRig) readWhole(n int) {
	r.t.Helper()
	fh := r.client.lookup(r.t, r.root, canaryName(n))
	r.client.nfs3(r.t, "GETATTR", 1, opaque(nil, fh))
	r.client.read(r.t, fh, 0, 64<<10)
	r.client.read(r.t, fh, 4096, 64<<10)
}

// check reads what `check` reads: the directory, the ledger, every kept file.
func (r *canaryRig) check(last int) {
	r.t.Helper()
	args := binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(opaque(nil, r.root), 0), 0)
	r.client.nfs3(r.t, "READDIRPLUS", 17, be32(be32(args, 8192), 32768))
	r.client.read(r.t, r.ledger, 0, 64<<10)
	for n := last - canaryKeep + 1; n <= last; n++ {
		r.readWhole(n)
	}
}

func TestReviewCanaryKernelRound(t *testing.T) {
	r := newCanaryRig(t)
	var worst int64
	for n := 1; n <= 40; n++ {
		worst = max(worst, r.cost(func() { r.kernelRound(n) }))
	}
	checks := r.cost(func() { r.check(40) })
	again := r.cost(func() { r.check(40) })
	t.Logf("a round costs at most %d operations; a check %d, a second one at once %d", worst, checks, again)
	if worst+canaryIdleSurcharge > canaryRoundBudget {
		t.Errorf("%d operations and %d for idle handles, the budget is %d", worst, canaryIdleSurcharge, canaryRoundBudget)
	}
	if os.Getenv("HFS_CANARY_IDLE") != "1" {
		return // the rest takes 11 minutes
	}
	idle := r.cost(func() { time.Sleep(335 * time.Second) })
	round := r.cost(func() { r.kernelRound(41); r.check(41) })
	release := r.cost(func() { time.Sleep(335 * time.Second) })
	t.Logf("the idle release after the checks %d operations; a round with a check %d, its release %d", idle, round, release)
	// The review found 28 here, over the 25 of a plain round: the plan now counts a round with a check by itself.
	if round+release > canaryCheckRoundBudget {
		t.Errorf("a round with a check costs %d operations, the plan's budget for it is %d", round+release, canaryCheckRoundBudget)
	}
}
