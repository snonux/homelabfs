//go:build linux

package daemoncli

import (
	"bufio"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// cutsIn asks for a set and has cut take the power as soon as VM m writes the first file of the start that the set needs. So the set is asked for, and
// its cut is not taken. What the disks have of it then, looksAt tells once they are there again.
func (r *vmRollback) cutsIn(id byte, m int, cut func()) *evidenceSet {
	t := r.t
	t.Helper()
	time.Sleep(10 * time.Second) // the starts that the changes before asked for are made
	starts := r.dir + "/control/transactions/starts"
	c := r.vm(t.Context(), "ssh", r.names[m], "n=$(ls -R "+starts+"); echo looks; for i in $(jot 4000); do [ \"$(ls -R "+starts+")\" = \"$n\" ] || { echo now; exit 0; }; done; echo never")
	out, err := c.StdoutPipe()
	if err == nil {
		err = c.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(out)
	says := func(want string) {
		t.Helper()
		if !lines.Scan() || lines.Text() != want {
			t.Fatalf("%s says %q and not %q: %v", r.names[m], lines.Text(), want, lines.Err())
		}
	}
	says("looks")
	set, asked, began := r.set(id), make(chan struct{}), time.Now()
	go func() {
		defer close(asked)
		_, err := r.barrier(set.id, vmDeadlines)
		t.Logf("the answer to the request: %v", err)
	}()
	says("now")
	cut()
	t.Logf("the power went %v after the request of the set", time.Since(began).Round(time.Second/10))
	<-asked
	_, _ = io.Copy(io.Discard, out)
	_ = c.Wait() // its VM is off
	return set
}

// looksAt says what VM m has of set.
func (r *vmRollback) looksAt(set record.UUID, m int) {
	r.t.Helper()
	phases, _, _, _ := r.phases(m, set)
	r.t.Logf("%s has the phases %v of set %s, and these starts:\n%s", r.names[m], phases, set, r.on(m, nil, "ls -lT "+r.dir+"/control/transactions/starts/*; date"))
	if slices.Contains(phases, vmCaptured[2]) {
		r.t.Errorf("%s has the release of a set that was cut", r.names[m])
	}
}

// The power goes within the cut of a snapshot set of a volume with transactions (or3; docs/spec/Transactions/24-a-set-with-transactions.md): first that of A,
// and C takes the volume over. The set ends, each transaction is there, and the next set is whole. Then that of all three nodes within the next cut. No
// cold start is there for such a volume, so it goes back to the set that was packed, from three disks that have a part of a start.
func TestLabRollbackSetCutThreeVMs(t *testing.T) {
	r, inSet := newVMRollbackWith(t, func(c *Config) { withTransactionsInstead(0, c) }, func(*vmRollback, int) {}, func(r *vmRollback) { r.moves(0, 1, "a1", "moved") })
	x := r.x
	r.moves(0, 2, "moved", "behind-the-set")
	r.same()
	x.newGuests()

	first := r.cutsIn(0xc2, 0, func() { x.gone[0] = true; x.host("cut", 0) })
	r.on(3, nil, "umount -f -l "+r.a)
	r.a = r.c // nobody mounts at A any more
	r.looksAt(first.id, 1)
	during := r.writing(r.c, "during")
	x.finishes(x.begins(""), func() {})
	during.next()
	r.leads = 1
	if st := r.phase(first.id, "ABORTED"); *st.Outcome != "INCOMPLETE" || *st.AbortReason != "restart" || st.Pinned { // no CUT, so no pins
		t.Fatalf("%+v: %s, %s", st, *st.Outcome, *st.AbortReason)
	}
	r.same()
	r.moves(1, 3, "behind-the-set", "behind-the-cut")
	r.write(r.c, "k5")
	r.same()
	t.Log("B ended the set whose cut A did not finish, and decides transactions")

	x.comesBack(0)
	r.looksAt(first.id, 0)
	r.e.auth = x.successor()
	whole := r.set(0xc3)
	r.started(whole.id, vmDeadlines)
	acks := r.hold(whole, r.phase(whole.id, "HELD"), 0, 1, 2)
	if err := r.acknowledge(whole, slices.Concat(acks[0], acks[1], acks[2])...); err != nil {
		t.Fatal(err)
	}
	if st := r.phase(whole.id, "RELEASED"); *st.Outcome != "CAPTURED" {
		t.Fatalf("%+v", st)
	}
	r.discardAs(whole.id, "CAPTURED") // a volume keeps two sets, and the packed one is among them
	t.Log("the next set is whole")

	r.moves(1, 4, "behind-the-cut", "moved-last")
	r.write(r.c, "k6")
	r.holds()
	last := r.cutsIn(0xc4, 1, func() {
		x.gone = [3]bool{true, true, true}
		if err := x.fences.PowerCut(); err != nil {
			t.Error(err)
		}
	})
	for m := range r.configs {
		x.rises(m)
	}
	if t.Failed() {
		t.FailNow()
	}
	for m := range r.configs {
		x.until("the status of "+x.names[m], func() error { _, err := x.lag(m); return err })
		r.looksAt(last.id, m)
	}
	x.at, x.lost, x.next = 0, 1, 2
	for _, more := range []string{"", " --cold"} {
		out, err := r.try(0, nil, r.program()+"takeover-start"+x.named()+more)
		if err == nil {
			t.Fatalf("a takeover begins: %s", out)
		}
		t.Logf("takeover-start%s: %s", more, strings.TrimSpace(string(out)))
	}

	r.stops()
	origin := r.dir
	x.at, x.lost, x.next, r.leads = 2, 0, 1, 0
	r.fresh(0x61)
	r.rolls("first", " ")
	r.serves(inSet)
	r.kept(origin)
	r.write(r.a, "k7")
	r.moves(0, 1, "moved", "moved-again")
	r.write(r.c, "k8")
	r.same()
	t.Log("the volume went back to the set that was packed, and goes on with transactions")
}
