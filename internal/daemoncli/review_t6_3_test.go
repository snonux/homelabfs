package daemoncli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/transport"
)

// A node with acknowledged data on its disk took a promise before it stopped.
// Its next launch, with the key, is asked for everything that a daemon serves: by a program of
// its guest, by its peers and by its admin socket. The other two run on under the old authority.
func TestReviewT63AHeldNodeServesNothing(t *testing.T) {
	t.Run("A", func(t *testing.T) { heldServesNothing(t, 0) })
	t.Run("the node of the guest", func(t *testing.T) { heldServesNothing(t, 2) })
}

func heldServesNothing(t *testing.T, m int) {
	s := newClientCluster(t)
	s.run(retentionServeOptions)
	root := s.root(2)
	file := s.must(2, createCommand(root, "f"))
	hash, err := record.NormalAuthorityHash(s.auth)
	if err != nil {
		t.Fatal(err)
	}
	v := s.auth.Volumes[0]
	p := record.TransitionPromise{Transition: uuidN(90), PredecessorAuthority: hash, RegistryRevision: 1, Epoch: 5, Term: 5, Exclusions: []record.NormalRef{{
		Stream:   record.OriginStream{Cluster: s.auth.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: s.auth.Admitted[0], Journal: uuidN(6)},
		Sequence: 1, Creator: record.Launch{Node: s.auth.Admitted[0], Incarnation: uuidN(30)}, Kind: record.NormalCloseKind, SHA256: record.Hash{2}}}}
	if r, err := s.serves[m].node.Promises().Promise(t.Context(), s.auth, p, noGrants{}); err != nil || r.Outcome != promise.Accepted {
		t.Fatal(r, err)
	}
	s.stopOne(m)
	// A published, so its directory stays locked for this process: go on with a copy.
	c := s.configs[m]
	from, authority := c.ControlDir, c.AllOriginAuthority
	base := shortBase(t)
	c.ControlDir, c.VolumeDir, c.Mountpoint = filepath.Join(base, "control"), filepath.Join(base, "volume"), filepath.Join(base, "mount")
	c.AllOriginAuthority = filepath.Join(c.ControlDir, "authority")
	if err := os.Mkdir(c.Mountpoint, 0o700); err != nil {
		t.Fatal(err)
	}
	copyControl(t, from, c.ControlDir)
	raw, err := os.ReadFile(authority)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.AllOriginAuthority, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	takeoverKeys(t, newEtcdPKI(t), closedEndpoint(t))(&c) // no daemon with it gets READY yet, so only now
	s.configs[m] = c
	writeAllOrigin(t, configName(c), c)
	opts := takeoverOptions()
	before := s.journalFiles(m)
	s.startOne(m, opts)
	awaitHeld(t, c, "held", func(h *admin.NotInstalled) bool { return h != nil && h.Reason == normalnode.HeldClosed })
	held := func() {
		t.Helper()
		if h, ok := s.serves[m].node.Held(); !ok || h.Reason != normalnode.HeldClosed || s.serves[m].node.Replication().Installed() {
			t.Fatalf("the hold is gone: %v %+v", ok, h)
		}
	}

	// The guest.
	if r, err := s.serves[m].node.Client().Root(); err == nil {
		t.Errorf("a root: %v", r)
	}
	for op := fsapi.Operation(0); op < 64; op++ {
		for _, object := range []fsapi.ObjectID{root, file.Attr.Object, {}} {
			command := fsapi.Command{Operation: op, Object: object, Parent: root, Name: "f", Mode: 0o644, Handle: file.Handle, Size: 10, Mount: uuidN(7)}
			request := fsapi.NewRequest(clientRoot)
			if err := s.serves[m].node.Client().Dispatch(t.Context(), request, command); err != nil {
				continue
			}
			r, err := request.Completion().Wait(t.Context())
			if err == nil && r.Code == fsapi.OK {
				t.Errorf("operation %d of the guest was served: %+v", op, r)
			}
		}
	}
	held()

	// The peers: both dial it, under the authority that they still have.
	for peer := range s.serves {
		if peer == m {
			continue
		}
		e := s.serves[peer].node.Transport()
		addr, err := s.serves[peer].peerAddress(s.serves[m].node.Identity().Node)
		if err != nil {
			t.Fatal(err)
		}
		for _, class := range []transport.Class{transport.Control, transport.Live} {
			if conn, err := e.Dial(t.Context(), s.serves[m].node.Identity().Node, addr, class); err == nil {
				t.Errorf("daemon %d has a session of class %v", peer, class)
				_ = conn.Close()
			}
		}
		if _, ok := s.serves[m].node.Replication().SessionWith(s.serves[peer].node.Identity().Node); ok {
			t.Errorf("a session with daemon %d", peer)
		}
	}
	held()

	// The admin socket.
	for _, op := range []string{"status", "readiness", "replication-lag", "transition", "placement", "snapshot-create", "snapshot-list", "backup-release", "test-fault"} {
		r, err := admin.Call(t.Context(), filepath.Join(c.ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: op})
		t.Logf("%s: %v, readiness %+v", op, err, r.Readiness)
	}
	time.Sleep(300 * time.Millisecond) // some ticks
	held()
	after := s.journalFiles(m)
	if names := changed(before, after); len(names) != 0 {
		t.Errorf("the journals of a held node changed: %v", names)
	}
	s.stopOne(m)
}

// The order of a shutdown: a read that is under way when the clients are closed. The start's
// context has ended by then, so that no new client is opened behind the Close.
func TestReviewT63NoClientAfterClose(t *testing.T) {
	c, _ := loadTakeover(t, func(*Config) {})
	takeoverKeys(t, newEtcdPKI(t), closedEndpoint(t))(&c)
	opts := takeoverOptions()
	ctx, cancel := context.WithCancel(t.Context())
	g, err := openTakeoverGrants(ctx, c, uuidN(1), opts)
	if err != nil {
		t.Fatal(err)
	}
	first := g.client
	done := make(chan error, 1)
	go func() { _, err := g.GetGrant(t.Context(), uuidN(7)); done <- err }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	if err := <-done; err == nil {
		t.Fatal("answered")
	}
	if g.client != first {
		t.Error("a new client after the end of the daemon")
	}
	if err := g.Close(); err != nil && !strings.Contains(err.Error(), "canceled") {
		t.Fatal(err)
	}
}
