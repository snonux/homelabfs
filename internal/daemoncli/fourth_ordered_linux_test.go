//go:build linux

package daemoncli

import (
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// fourOrdered are four daemons that form by the operator's commands and a real etcd (docs/design/Fourth-node.md, slice 2).
// They have no clients: a node's own request stands for a write.
type fourOrdered struct {
	*orderedFirst
	e     *evidenceCluster
	names byte
	boot  int
}

func formFour(t *testing.T) *fourOrdered {
	t.Helper()
	x := startFour(t)
	x.must(ordered(x.fromConfigs()))
	x.form()
	x.formed()
	return x
}

func startFour(t *testing.T) *fourOrdered {
	t.Helper()
	x := &fourOrdered{orderedFirst: unstartedFirstOf(t, 4), boot: 7}
	x.startAll(func(_ int, c *Config, o *serveOptions) {
		c.AllOriginNFSLab, c.AllOriginNFSLabMount, c.AllOriginNFSLabRestart, c.AllOriginClientIO = false, false, false, false
		c.AllOriginNFSLabListen, c.AllOriginNFSLabClient = "", ""
		d := x.etcd.client(coord.Daemon)
		o.orderedRequests, o.activations, o.grants = true, d, d
	})
	return x
}

func (x *fourOrdered) formed() {
	x.t.Helper()
	a, err := readAuthority(x.dst)
	if err != nil {
		x.t.Fatal(err)
	}
	x.e = &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: x.serveCluster, auth: a}, patience: 20 * time.Second}
}

// creates lets node m make a file.
func (x *fourOrdered) creates(m int) {
	x.t.Helper()
	b, _, err := x.serves[m].roles.Committed.(normalnode.EmptyBaseline).BaselineFor(x.t.Context(), x.e.auth)
	if err != nil {
		x.t.Fatal(err)
	}
	x.names++
	create := record.Create{Parent: b.Image.Root, Name: "f" + itoa(int(x.names)), Object: fsapi.ObjectID{Home: b.Image.Root.Home, Allocation: uuidN(140 + x.names)}, Exclusive: true, RequestedMode: 0o600}
	if _, st := sendDeliveredIntent(x.t, x.e, m, record.Intent{Kind: 1, Arguments: create}); st.State != origin.Replied || st.NoEffect || st.Grant == nil {
		x.t.Fatalf("a file of node %d: %+v", m, st)
	}
}

// goes stops node m, and waits until A has seen it.
func (x *fourOrdered) goes(m int) {
	x.t.Helper()
	old := x.serves[m].node.Identity()
	x.stopOne(m)
	r := x.serves[0].node.Replication()
	x.await("A sees node "+itoa(m)+" gone", func() bool { _, ok := r.SessionWith(old.Node); return !ok })
}

func (x *fourOrdered) again(m int) {
	x.t.Helper()
	x.boot++
	o, d, boot := x.opts, x.etcd.client(coord.Daemon), x.boot
	o.grants, o.activations, o.restart, o.orderedPublished = d, d, true, true
	o.replicaBoot = func() string { return fmt.Sprintf("%032x", boot) }
	x.startOne(m, o)
}

// From the files of four hosts. Nobody serves before D has given its word too, and then each of them does.
func TestFourNodesFormInOrder(t *testing.T) {
	x := startFour(t)
	for m, c := range x.configs {
		x.must(ordered(identify(configName(c), x.files[m])))
	}
	x.refused(ordered(fromIdentities(x.files[:3], x.dst)), "unsupported format 4")
	x.must(ordered(fromIdentities(x.files, x.dst)))
	x.registers()
	installFirst(t, x.serveCluster, x.dst)
	carryOrderedRecords(t, x.serveCluster, "attestation")
	three := *x.serveCluster
	three.serves = three.serves[:3]
	carryOrderedRecords(t, &three, "receipt")
	x.formed()
	serving := func() (n int) {
		for _, serve := range x.serves {
			if st, known := serve.node.Readiness().Status(x.e.auth.Closure); known && st.Phase == recovery.Serving {
				n++
			}
		}
		return n
	}
	time.Sleep(300 * time.Millisecond)
	if n := serving(); n != 0 {
		t.Fatalf("%d nodes serve without the word of D", n)
	}
	carryOrderedRecords(t, x.serveCluster, "receipt")
	x.await("the ordered formation", func() bool { return x.allReady() && serving() == 4 })
	for _, m := range []int{3, 2, 3} {
		x.creates(m)
	}
	checkOrderedFloors(t, x.serveCluster, x.etcd.client(coord.Daemon))
}

// The return by the ordered port is for three nodes: its seal knows no second origin. With four the node that starts again stays out, with its
// journal as it was, and the others go on.
func TestTheFourthNodeDoesNotReturnByTheOrderedPort(t *testing.T) {
	x := formFour(t)
	x.creates(3)
	x.creates(2)
	stream, old := x.e.streamOf(3), x.serves[3].node.Identity()
	had := len(x.e.frames(x.serves[3].journal, stream))
	x.goes(3)
	x.again(3)
	d := x.serves[3]
	x.await("D waits", func() bool {
		st, known := d.node.Readiness().Status(x.e.auth.Closure)
		return known && st.Hold == recovery.Waiting
	})
	x.creates(2)
	if st, _ := d.node.Readiness().Status(x.e.auth.Closure); st.Readiness().ServingReady || d.node.Replication().Ready() == nil {
		t.Errorf("D serves: %+v", st)
	}
	if pin, ok := x.serves[0].node.Replication().Authorizer().Expected(old.Node); !ok || pin.Incarnation != old.Incarnation {
		t.Errorf("A expects %+v of D", pin)
	}
	if now := len(x.e.frames(d.journal, stream)); now != had {
		t.Errorf("D's journal has %d frames, had %d", now, had)
	}
}
