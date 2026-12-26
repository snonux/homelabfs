package daemoncli

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

type reviewWriteGuard struct {
	space             atomic.Uint32
	refuse            atomic.Bool
	attempts, retired atomic.Int32
}

func (g *reviewWriteGuard) Check(ctx context.Context, c logicalview.Check) error {
	if err := (clientTrust{}).Check(ctx, c); err != nil {
		return err
	}
	switch c.Phase {
	case logicalview.HandleAdmission:
		g.attempts.Add(1)
		if g.refuse.Load() {
			return fsapi.Permission
		}
	case logicalview.HandleRetirement:
		g.retired.Add(1)
	}
	return nil
}

func (g *reviewWriteGuard) configure(r *normalnode.ReplicationConfig) {
	r.Roles.Trust = g
	r.Roles.Limits.Handles = 1
	r.Checkpoints.Space = func(context.Context) (vfs.Space, error) {
		switch g.space.Load() {
		case 1:
			return vfs.Space{Total: 1 << 40, Free: 1}, nil
		case 2:
			return vfs.Space{}, errors.New("space unavailable")
		}
		return vfs.Space{Total: 1 << 40, Free: 1 << 40}, nil
	}
}

func reviewGatedWrite(t *testing.T, e *evidenceCluster, node int, uid uint32, off uint64, want fsapi.Errno) {
	t.Helper()
	o, err := e.serves[node].node.Replication().Origin()
	if err != nil {
		t.Fatal(err)
	}
	op, err := freshID()
	if err != nil {
		t.Fatal(err)
	}
	stream := e.streamOf(node)
	session := fsapi.SessionID{Principal: fsapi.Principal{Realm: uuidN(0x82), Subject: "review"}, Anchor: stream.Volume, Nonce: op}
	doc := record.InternalRequest{Version: 1, NamespaceVolume: stream.Volume, View: e.serves[0].roles.PermissionView,
		ID:     record.RequestID{Session: session, Number: 1},
		Intent: record.Intent{Kind: 8, Arguments: record.Write{Object: evidenceFile, Offset: off, Data: []byte{0xab}}}}
	q := record.Request{Operation: op, Origin: stream, Document: record.RequestDocument{Class: 2, Internal: &doc},
		Credentials: record.Credentials{UID: uid, GID: uid}}
	ctx, cancel := context.WithTimeout(t.Context(), e.patience)
	defer cancel()
	if _, err := o.Submit(ctx, q); err != nil {
		t.Fatal(err)
	}
	st, err := o.Wait(ctx, op)
	if err != nil {
		t.Fatal(err)
	}
	if want == fsapi.OK {
		if st.State != origin.Replied || st.NoEffect || st.Grant == nil {
			t.Fatalf("write at %d: %+v", off, st)
		}
		return
	}
	if st.Grant != nil || st.Denied == nil || st.Denied.Code != uint16(want) {
		t.Fatalf("write at %d wanted %v, got %+v", off, want, st)
	}
	e.await("observer received write denial", func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.replies[op].Code == uint16(want)
	})
}

// An explicit decoder and ExactRequests alone cannot open a temporary handle.
func TestReviewGatedWriteOptIn(t *testing.T) {
	reviewGatedWrite(t, internalRequestCluster(t), 1, 0, 0, fsapi.Stale)
}

// One handle available. A previous successful owner write must confer no
// rights on a different caller. Refusals must leave no serial or file change.
func TestReviewGatedWriteRefusals(t *testing.T) {
	g := &reviewWriteGuard{}
	e := deliveredSetup(t, nil, true, g.configure)
	reviewGatedWrite(t, e, 1, 0, 0, fsapi.OK)
	reviewGatedWrite(t, e, 1, 41, 1, fsapi.Permission)
	g.space.Store(1)
	reviewGatedWrite(t, e, 2, 0, 2, fsapi.NoSpace)
	g.space.Store(2)
	reviewGatedWrite(t, e, 1, 0, 3, fsapi.Unavailable)
	if g.attempts.Load() != 1 || g.retired.Load() != 1 {
		t.Fatal("permission or space denial reached handle admission, or first handle was not retired")
	}
	g.space.Store(0)
	g.refuse.Store(true)
	reviewGatedWrite(t, e, 2, 0, 4, fsapi.Permission)
	g.refuse.Store(false)
	reviewGatedWrite(t, e, 2, 0, 5, fsapi.OK)
	if g.attempts.Load() != 3 || g.retired.Load() != 2 {
		t.Fatal("expected one refused and two admitted and retired write handles")
	}
	for i, srv := range e.serves {
		if srv.node.Client() != nil {
			t.Fatalf("node %d started a client", i)
		}
	}
	m, raw := captureDelivered(t, e, 0x79)
	b, err := baseline.Decode(m, raw)
	want := bytes.Repeat([]byte{7}, 5000)
	want[0], want[5] = 0xab, 0xab
	if err != nil || m.Cut.Slot.Serial != 2 || len(b.Snapshot.Data) != 1 || !bytes.Equal(b.Snapshot.Data[0], want) {
		t.Fatalf("wanted only two authorized writes in cut, serial %d, decode %v", m.Cut.Slot.Serial, err)
	}
}
