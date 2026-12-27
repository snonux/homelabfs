package daemoncli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// Attacks of the durability review of all_origin_snapshot_checkpoints (9b5).

// reviewSubmit sends the create of name through node's origin and does not wait.
func (e *evidenceCluster) reviewSubmit(node int, name string, id byte) (*origin.Origin, record.UUID) {
	e.t.Helper()
	o, err := e.serves[node].node.Replication().Origin()
	if err != nil {
		e.t.Fatal(err)
	}
	op, err := freshID()
	if err != nil {
		e.t.Fatal(err)
	}
	root, stream := e.rootObject(), e.streamOf(node)
	doc := record.InternalRequest{Version: 1, NamespaceVolume: stream.Volume, View: e.serves[0].roles.PermissionView,
		ID: record.RequestID{Session: fsapi.SessionID{Principal: fsapi.Principal{Realm: uuidN(0x95), Subject: "test"}, Anchor: stream.Volume, Nonce: op}, Number: 1},
		Intent: record.Intent{Kind: 1, Arguments: record.Create{Parent: root, Name: name, Exclusive: true, RequestedMode: 0600,
			Object: fsapi.ObjectID{Home: root.Home, Allocation: uuidN(id)}}}}
	if _, err := o.Submit(e.t.Context(), record.Request{Operation: op, Origin: stream, Document: record.RequestDocument{Class: 2, Internal: &doc}}); err != nil {
		e.t.Fatalf("node %d, %s: %v", node, name, err)
	}
	return o, op
}

// reviewEnd waits d for the end of op.
func (e *evidenceCluster) reviewEnd(o *origin.Origin, op record.UUID, d time.Duration) (origin.Status, error) {
	ctx, cancel := context.WithTimeout(e.t.Context(), d)
	defer cancel()
	st, err := o.Wait(ctx, op)
	if err != nil {
		st, _ = o.Status(op)
	}
	return st, err
}

// reviewHeld asks for a barrier with short deadlines and returns the phase it gets to.
func (e *evidenceCluster) reviewHeld(id byte) (phase string) {
	e.t.Helper()
	e.deadlines.GateMS, e.deadlines.CutMS, e.deadlines.HoldMS = 3000, 3000, 3000
	set := uuidN(id)
	if _, err := e.request(0, set, e.auth); err != nil {
		e.t.Fatalf("barrier: %v", err)
	}
	e.await("HELD or the end", func() bool {
		r, err := e.status(0, set)
		if err != nil || r.Status == nil {
			return false
		}
		if phase = r.Status.Phase; r.Status.AbortReason != nil {
			phase += "(" + *r.Status.AbortReason + ")"
		}
		return phase == "HELD" || r.Status.Outcome != nil
	})
	return phase
}

// A's memory role must not refuse a write after its grant: the slot would stay open
// for ever, with every other write behind it, no gate would drain any more, and no new
// authority takes the disks. A volume that is full says so before the grant.
func TestReviewSnapshotCheckpointsFillTheVolume(t *testing.T) {
	e := checkpointingCluster(t, time.Hour, func(int, *Config) {})
	e.buildAllowlist()
	done := 0
	for ; done < 70; done++ {
		o, op := e.reviewSubmit(1, fmt.Sprintf("f%d", done), byte(0x60+done))
		st, err := e.reviewEnd(o, op, 5*time.Second)
		if err != nil {
			t.Errorf("write %d has no end: %v; granted %v, A logs\n%s", done+1, err, st.Grant != nil, e.logs[0])
			break
		}
		if st.Denied != nil && st.Grant == nil {
			t.Logf("write %d refused before a grant: %+v", done+1, st.Denied)
			break
		}
	}
	t.Logf("%d writes acknowledged", done)
	if phase := e.reviewHeld(0x73); phase != "HELD" {
		t.Errorf("a barrier over the acknowledged data ends %s", phase)
	}
}

// A volume that nobody wrote takes the next authority after a restart: neither the
// reserve nor a refused barrier may leave a file that counts as earlier data.
func TestReviewSnapshotCheckpointsRestartUnwritten(t *testing.T) {
	e := checkpointingCluster(t, 20*time.Millisecond, func(int, *Config) {})
	e.buildAllowlist()
	if _, err := e.request(0, uuidN(0x74), e.auth); err == nil {
		t.Fatal("accepted")
	}
	e.await("passes", func() bool { return e.observed().Passes > 3 })
	s := &catchUpCluster{serveCluster: e.serveCluster}
	s.reboot(func(int, string) {})
	s.start(checkpointingOptions(20 * time.Millisecond))
	e.auth = s.install(0, 1)
	e.await("a new authority", s.allReady)
	e.awaitAdmission(0)
	e.written(1, "first", 0xb1, []byte("x"))
}

// C loses its session behind a request and returns: what it had in doubt must end, or
// the volume stands still for good, since no new authority takes the disks ("Not
// done" 16).
func TestReviewSnapshotCheckpointsSessionLostInDoubt(t *testing.T) {
	for _, granted := range []bool{false, true} {
		t.Run(fmt.Sprintf("granted=%v", granted), func(t *testing.T) { reviewSessionLost(t, granted) })
	}
}

func reviewSessionLost(t *testing.T, granted bool) {
	e := checkpointingCluster(t, time.Hour, func(int, *Config) {})
	e.buildAllowlist()
	e.written(1, "kept", 0xb1, []byte("acknowledged"))
	var o *origin.Origin
	fell := 0
	for i := range 40 { // until one that a cut fell into does not end
		var op record.UUID
		o, op = e.reviewSubmit(2, fmt.Sprintf("c%d", i), byte(0xc0+i))
		session := e.sessionOf(2, 0)
		for end := time.Now().Add(time.Second); granted && time.Now().Before(end); {
			if st, ok := o.Status(op); ok && st.Grant != nil {
				break
			}
		}
		e.cut(2, 0)
		if st, ok := o.Status(op); ok && st.State != origin.Replied {
			fell++
		}
		e.next(2, 0, session)
		e.await("three daemons READY", e.allReady)
		if st, err := e.reviewEnd(o, op, time.Second); err != nil {
			t.Logf("cut %d fell into a write: state %v, granted %v: %v", i, st.State, st.Grant != nil, err)
			break
		}
	}
	if t.Logf("%d of 40 cuts fell into a write", fell); fell == 0 {
		t.Error("no cut fell into a write")
	}
	time.Sleep(time.Second)
	if err := o.Blocked(); err != nil {
		t.Errorf("C's origin stays gated on a READY session: %v", err)
	}
	b, op := e.reviewSubmit(1, "other", 0xf0)
	if st, err := e.reviewEnd(b, op, 8*time.Second); err != nil {
		t.Errorf("B's write waits behind it: granted %v: %v", st.Grant != nil, err)
	}
	if phase := e.reviewHeld(0x75); phase != "HELD" {
		t.Errorf("a barrier over the acknowledged data ends %s", phase)
	}
}

// C has all_origin_client_io where A and B have the producer. Each key alone says that
// every node has it. C's word that it looked is the same under both, so A cannot tell;
// it must not serve C's clients, whose cancel and resend it does not know.
func TestReviewSnapshotCheckpointsBesideAClientNode(t *testing.T) {
	e := checkpointingCluster(t, time.Hour, func(i int, c *Config) {
		if i == 2 {
			c.AllOriginSnapshotHolder, c.AllOriginSnapshotCheckpoints, c.AllOriginClientIO = "", false, true
		}
	})
	s := &catchUpCluster{serveCluster: e.serveCluster}
	done := make(chan error, 1)
	go func() {
		_, err := s.call(2, fsapi.Cred{}, createCommand(e.rootObject(), "from-a-client"))
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("A with the producer acknowledged a client's write of C")
		}
		t.Logf("C's client: %v", err)
	case <-time.After(10 * time.Second):
		t.Error("C's client waits without end")
	}
}

// The keys that load beside the producer's also start, and a start that fails behind the
// opened store gives everything back: the next start of the same directory works.
func TestReviewSnapshotCheckpointsStartsAndFailedStart(t *testing.T) {
	for name, edit := range map[string]func(*Config){
		"placement":   func(c *Config) { c.AllOriginPlacement = true },
		"readiness":   func(c *Config) { c.AllOriginReadiness = true },
		"accept loss": func(c *Config) { c.AllOriginAcceptLoss = true },
	} {
		t.Run(name, func(t *testing.T) {
			s := newServeCluster(t)
			serve := startSolo(t, s, 0, retentionServeOptions, func(c *Config) { withSnapshotCheckpoints(c); edit(c) })
			if _, ok := serve.node.CheckpointObservation(); !ok {
				t.Fatal("no producer")
			}
			closeSolo(t, serve)
		})
	}
	s := newServeCluster(t)
	c := s.configs[0]
	withSnapshotCheckpoints(&c)
	if err := os.WriteFile(c.AllOriginAuthority, []byte("no authority"), 0o600); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if serve, err := startReplicationServe(t.Context(), c, log, retentionServeOptions); err == nil {
		closeSolo(t, serve)
		t.Fatal("started with a damaged authority file")
	}
	if err := os.Remove(c.AllOriginAuthority); err != nil {
		t.Fatal(err)
	}
	serve, err := startReplicationServe(t.Context(), c, log, retentionServeOptions)
	if err != nil {
		t.Fatalf("after a failed start: %v", err)
	}
	closeSolo(t, serve)
}
