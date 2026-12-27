package daemoncli

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Real requests and barriers over C's session. A forwarded command
// here enters at C just after decoding, before admission.
type originLab struct {
	*catchUpCluster
	c          *normalnode.LabOrigin
	remote     record.ControlHeader
	root, file fsapi.ObjectID
}

func startOriginLab(t *testing.T) *originLab {
	t.Helper()
	s := newClientCluster(t)
	opts := retentionServeOptions
	opts.assemble = func(_ Config, _ *vfs.OS, r *normalnode.ReplicationConfig) {
		r.Client.Numbered, r.Client.Barriers, r.Client.LabNFS = true, true, true
		r.Client.ReplyTimeout = 12 * time.Second
	}
	s.run(opts)
	c := s.serves[2].node
	gate, err := c.Client().LabOrigin()
	if err != nil {
		t.Fatal(err)
	}
	cl, h, ok := c.Replication().InstalledAuthority()
	id, live := c.Replication().SessionWith(s.auth.Sequencer.Node)
	if !ok || !live {
		t.Fatal("missing C session")
	}
	local := record.Launch{Node: c.Identity().Node, Incarnation: c.Identity().Incarnation}
	hdr := record.ControlHeader{Sender: s.auth.Sequencer, Receiver: local, Closure: cl, Authority: h, Session: id}
	return &originLab{catchUpCluster: s, c: gate, remote: hdr, root: s.root(2)}
}

func (l *originLab) issue(at normalnode.LabStep, q fsapi.Command) fsapi.Result {
	l.t.Helper()
	q.Mount = l.root.Home
	got := l.c.Call(l.t.Context(), at, clientRoot, q)
	if got.Code != fsapi.OK {
		l.t.Fatalf("RPC %d step %d op %d: %v", at.XID, at.Step, q.Operation, got.Code)
	}
	return got
}

func labCommand(xid, step uint32, h record.ControlHeader) normalnode.LabStep {
	return normalnode.LabStep{XID: xid, Step: step, ID: uuidN(byte(xid*10 + step)), From: h}
}

func (l *originLab) publish(xid uint32, h record.ControlHeader, q fsapi.Command) fsapi.Result {
	l.t.Helper()
	start, end := labCommand(xid, 1, h), labCommand(xid, 2, h)
	got := l.issue(start, q)
	if l.c.Observe(start) == nil {
		l.t.Fatal("mutation released before Sync")
	}
	barrier := fsapi.Command{Operation: fsapi.Sync, Object: q.Object, Durability: fsapi.FileDurability}
	if q.Operation == fsapi.Create {
		barrier.Object, barrier.Durability = q.Parent, fsapi.DirectoryDurability
	}
	l.issue(end, barrier)
	if l.c.Observe(start) == nil || l.c.Observe(end) != nil || l.c.Observe(end) == nil {
		l.t.Fatal("wrong observation")
	}
	return got
}

func (l *originLab) readBack(xid uint32, h record.ControlHeader, want []byte) {
	l.t.Helper()
	at := labCommand(xid, 1, h)
	got := l.issue(at, fsapi.Command{Operation: fsapi.Read, Object: l.file, Size: 128})
	if !bytes.Equal(got.Data, want) || got.Count != int64(len(want)) {
		l.t.Fatalf("read %q want %q", got.Data, want)
	}
	other := fsapi.Command{Operation: fsapi.Write, Mount: l.root.Home, Object: l.file, Data: []byte("blocked")}
	if out := l.c.Call(l.t.Context(), labCommand(xid+1, 1, record.ControlHeader{}), clientRoot, other); out.Code != fsapi.Invalid {
		l.t.Fatal("mutation passed an unobserved reply")
	}
	if err := l.c.Observe(at); err != nil {
		l.t.Fatal(err)
	}
}

func TestLabOriginBothEndpoints(t *testing.T) {
	l := startOriginLab(t)
	var local record.ControlHeader
	l.file = l.publish(1, local, createCommand(l.root, "volume")).Attr.Object
	a := l.serves[0].node.Replication()
	for i, data := range []string{"from C", "from A", "next C", "next A"} {
		if i == 2 {
			l.stopOne(1)
			l.await("B gone", func() bool { _, ok := a.SessionWith(l.auth.OwnerPartner.Node); return !ok })
			if a.OwnerOriginReady() == nil || a.Ready() != nil {
				t.Fatal("wrong availability without B")
			}
		}
		write, read := local, l.remote
		if i%2 != 0 {
			write, read = read, write
		}
		xid := uint32(2 + i*2)
		l.publish(xid, write, fsapi.Command{Operation: fsapi.Write, Object: l.file, Data: []byte(data)})
		l.readBack(xid+1, read, []byte(data))
	}
	own := l.own(2)
	l.stop()
	var cuts []uint64
	for _, raw := range l.framesOf(2, own) {
		f, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		if b, ok := f.Payload.(record.NormalBarrier); ok {
			if len(b.Cuts) != 1 || b.Cuts[0].Selected.Slot.Serial != uint64(len(cuts)+1) {
				t.Fatalf("barrier %v", b.Cuts)
			}
			cuts = append(cuts, b.Cuts[0].Selected.Slot.Serial)
		}
	}
	if len(cuts) != 5 {
		t.Fatalf("durable cuts %v", cuts)
	}
}

func TestLabOriginBoundOnce(t *testing.T) {
	l := startOriginLab(t)
	for i, s := range l.serves {
		client := s.node.Client()
		if _, err := client.LabOrigin(); i != 2 && err == nil {
			t.Fatalf("daemon %d is not C", i)
		}
		q := createCommand(l.root, "outside")
		q.Mount = l.root.Home
		if err := client.Dispatch(t.Context(), fsapi.NewRequest(clientRoot), q); !errors.Is(err, fsapi.Unsupported) {
			t.Fatal(err)
		}
		if err := client.DispatchNumbered(t.Context(), fsapi.NewRequest(clientRoot), fsapi.TransactionID{}, q); !errors.Is(err, fsapi.Unsupported) {
			t.Fatal(err)
		}
	}
	at := labCommand(1, 1, l.remote)
	q := createCommand(l.root, "only")
	q.Mount = l.root.Home
	wrong := at
	wrong.From.Session = uuidN(101)
	if l.c.Call(t.Context(), wrong, clientRoot, q).Code != fsapi.Invalid {
		t.Fatal("wrong session")
	}
	l.publish(1, l.remote, q)
	if l.c.Call(t.Context(), at, clientRoot, q).Code != fsapi.Invalid {
		t.Fatal("repeated XID")
	}
	l.stopOne(0)
	r := l.serves[2].node.Replication()
	l.await("lost A", func() bool { _, ok := r.SessionWith(l.auth.Sequencer.Node); return !ok })
	if _, err := l.serves[2].node.Client().LabOrigin(); !errors.Is(err, fsapi.Stale) {
		t.Fatal(err)
	}
	if l.c.Call(t.Context(), labCommand(2, 1, l.remote), clientRoot, q).Code != fsapi.IO {
		t.Fatal("lost authority")
	}
}
