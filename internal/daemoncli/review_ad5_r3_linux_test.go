//go:build linux

package daemoncli

// Attacks of the review of the cures (task ad5; docs/reviews/REVIEW-ad5-t13.md, "The cures"). A test with Shows in its name
// passes while the finding is there.

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
)

// B's directory has the name of another formation. The status of each daemon says its own, and the builder reads that very
// status, but it compares nothing: identities, file, etcd and installs all pass, and only then no node takes the records of
// the others. The cluster ID and the three launches are spent.
func TestReviewR3ShowsTwoFormationsGetOneFile(t *testing.T) {
	x := newTakeoverFirst(t, func(m int, _ *Config, o *serveOptions) {
		if m == 1 {
			o.formationDir = filepath.Join(filepath.Dir(o.formationDir), uuidN(102).String())
			if err := os.Mkdir(o.formationDir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
	})
	if a, b := x.says(0), x.says(1); a.ID == b.ID {
		t.Fatal("the test tests nothing")
	}
	x.build()
	x.registers()
	installFirst(t, x.serveCluster, x.dst)
	carryOrderedRecords(t, x.serveCluster, "attestation")
	x.saysAll("this launch never forms: changed or foreign formation record", 0, 1, 2)
	if nodes := x.serving(); len(nodes) != 0 {
		t.Fatalf("daemons %v tell SERVING", nodes)
	}
}

// C alone has no all_origin_etcd_gate. The builder takes the three, they form and serve. No takeover can ever begin
// (NO_ETCD_GATE), and the way that the refusal names, the key from the next start on, is none: a node that starts again is no
// member of such a cluster any more.
func TestReviewR3ShowsAClusterThatNoTakeoverTakesIsFormed(t *testing.T) {
	x := newTakeoverFirst(t, func(m int, c *Config, _ *serveOptions) { c.AllOriginEtcdGate = m != 2 })
	x.build()
	x.registers()
	installFirst(t, x.serveCluster, x.dst)
	carryOrderedRecords(t, x.serveCluster, "attestation")
	carryOrderedRecords(t, x.serveCluster, "receipt")
	x.await("the ordered formation", func() bool { return x.allReady() && len(x.serving()) == 3 })
	if x.serves[2].etcdGate != nil {
		t.Fatal("C has the gate")
	}
}

// etcd goes away, comes back and goes away again in the middle of the formation, and two sessions of A are cut. No node ends its
// one try for it, nobody serves meanwhile, and the three form once all is there.
func TestReviewR3AnOutageOfEtcdInTheFormation(t *testing.T) {
	x := newTakeoverFirst(t, func(int, *Config, *serveOptions) {})
	x.build()
	x.registers()
	installFirst(t, x.serveCluster, x.dst)
	x.saysAll(".attestation.json", 0, 1, 2)
	x.etcd.stop(0)
	carryOrderedRecords(t, x.serveCluster, "attestation")
	time.Sleep(300 * time.Millisecond)
	for m := range x.serves {
		if f := x.says(m); f.Formed || strings.Contains(f.Waits, "never forms") {
			t.Fatalf("daemon %d: %+v", m, f)
		}
	}
	x.etcd.start(0)
	x.saysAll(".receipt.json", 0, 1, 2)
	x.etcd.stop(0)
	carryOrderedRecords(t, x.serveCluster, "receipt")
	time.Sleep(300 * time.Millisecond)
	if nodes := x.serving(); len(nodes) != 0 {
		t.Fatalf("daemons %v tell SERVING without etcd", nodes)
	}
	x.etcd.start(0)
	x.await("the ordered formation", func() bool { return x.allReady() && len(x.serving()) == 3 })
	for m := range x.serves {
		x.await("the etcd gate", func() bool { return x.serves[m].etcdGate.keeper.Status().State == etcdgate.Open })
	}
}

// Three people give etcd-accept at the three nodes at one moment, again and again, while etcd goes away once more and the
// clients write. The commands ask each other's nodes and none waits for another. Once each was taken all gates are open, and each write that
// was acknowledged is in the journals.
func TestReviewR3ThreePeopleAcceptAtOnce(t *testing.T) {
	l := newGateLab(t).open()
	l.oldCopy()
	for m := range l.serves {
		l.await("why daemon "+itoa(m)+" stays closed", func() bool { return strings.Contains(l.gate(m).Waits, "etcd-accept") })
	}
	at := l.shows(2)
	accept := func(m int) string {
		var out bytes.Buffer
		_ = Run(t.Context(), []string{"etcd-accept", "--config", configName(l.configs[m]), "--volume", l.configs[m].VolumeID, "--etcd", at.Etcd, "--revision", itoa(int(at.Revision))}, &out, io.Discard)
		return out.String()
	}
	since := time.Now()
	for round := range 4 {
		var all sync.WaitGroup
		for m := range l.serves {
			all.Go(func() { accept(m) })
			all.Go(func() { accept(m) })
		}
		if round == 1 {
			l.e.stop(0)
			l.e.start(0)
		}
		all.Wait()
	}
	if took := time.Since(since); took > 40*time.Second {
		t.Fatalf("the commands waited for each other: %v", took)
	}
	for m := range l.serves { // two that meet refuse each other (NODE_DID_NOT_SAY), so one after the other now
		l.await("daemon "+itoa(m)+" to accept", func() bool { return strings.Contains(accept(m), etcdgate.NotWaiting) })
	}
	l.all(etcdgate.Open)
	l.moves(1)
	l.moves(2)
	l.kept()
}
