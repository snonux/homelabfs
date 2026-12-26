package daemoncli

// Independent review of ad5 T6 slice 6j, part 23: the sessions, the look and the log of a daemon with the key.

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/secevent"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Attack 3: one node opens session after session and never reads a reply, while another one asks. The other one is
// answered each time, one session of the first is served in the end, and the daemon ends cleanly.
func TestReviewT66jManySessionsHideNobody(t *testing.T) {
	s := newServeCluster(t)
	s.logs[0] = &syncBuffer{}
	opts := takeoverOptions()
	opts.timeout, opts.grants = time.Minute, nil
	serve, stop := runSolo(t, s, 0, opts, takeoverKeys(t, newEtcdPKI(t), closedEndpoint(t)))
	s.serves[0] = serve
	quiet, err := openSession(t.Context(), t, newAsker(t, s, 2, uuidN(78)), serve)
	if err != nil {
		t.Fatal(err)
	}
	me := record.Launch{Node: nodeOfConfig(t, s.configs[2]), Incarnation: uuidN(78)}
	var last *transport.TakeoverSession
	for i := range 12 {
		peer := newAsker(t, s, 1, uuidN(byte(100+i%2)))
		if last, err = openSession(t.Context(), t, peer, serve); err != nil {
			t.Fatal(err)
		}
		for name := byte(1); name <= 4; name++ { // it may be replaced or refused meanwhile
			_ = last.Send(t.Context(), record.Hash{1}, uuidN(3), stepAsk(serve, name))
		}
		reply, err := askOn(t.Context(), quiet, me, uuidN(3), stepAsk(serve, byte(i+1)))
		if said, ok := reply.(record.StepRefusal); err != nil || !ok || !strings.HasPrefix(said.Name(), "NOT_YET") {
			t.Fatalf("round %d: %+v, %v", i, reply, err)
		}
		if i%2 == 0 {
			_ = peer.Close()
		}
	}
	s.await("at most a session for each peer", func() bool {
		return bytes.Count(allGoroutines(), []byte("participant.(*Sessions).Serve(")) <= 2
	})
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(allGoroutines(), []byte("participant.(*Sessions).Serve(")) {
		t.Fatal("a session is served behind the end")
	}
}

// Attack 2: a name of the registry of a running daemon becomes a pipe that nobody writes. Each look refuses, no
// read stays behind at it, and the daemon ends cleanly.
func TestReviewT66jARegistryThatIsAPipe(t *testing.T) {
	s := newServeCluster(t)
	f := gateFixture(t, s, 1)
	f.Enroll()
	opts := takeoverOptions()
	opts.timeout, opts.guard = time.Minute, readableGuard(3)
	var barred func() error
	opts.assemble = func(_ Config, _ *vfs.OS, r *normalnode.ReplicationConfig) { barred = r.Takeover.Barred }
	takeover, policy := takeoverKeys(t, newEtcdPKI(t), closedEndpoint(t)), writePolicy(t, ew1Policy(), 0o600)
	_, stop := runSolo(t, s, 0, opts, func(c *Config) { takeover(c); emergencyControlKeys(policy, f.BindingFile)(c) })
	if err := barred(); err != nil {
		t.Fatal(err)
	}
	current := filepath.Join(f.Binding.HostStore, registry.CurrentName)
	if err := errors.Join(os.Remove(current), syscall.Mkfifo(current, 0o600)); err != nil {
		t.Fatal(err)
	}
	var all sync.WaitGroup
	for range 4 {
		all.Go(func() {
			if err := barred(); err == nil || errors.Is(err, hostreg.ErrSlowLook) {
				t.Errorf("a pipe in place of the registry: %v", err)
			}
		})
	}
	all.Wait()
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// Attack 2: a registry that is put back as a whole, as from a snapshot, hides an emergency that this very process saw.
// Shows: the look remembers nothing, also not that it has refused once.
func TestReviewT66jShowsALookForgetsAnEmergency(t *testing.T) {
	s := newServeCluster(t)
	f := gateFixture(t, s, 1)
	f.Enroll()
	in, err := hostreg.Open(t.Context(), f.Binding, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close() })
	still := in.StillNormal(time.Minute)
	copies := map[string]string{}
	for _, dir := range []string{f.Binding.HostStore, f.Binding.AuditStore} {
		copies[dir] = dir + ".snapshot"
		if err := os.CopyFS(copies[dir], os.DirFS(dir)); err != nil {
			t.Fatal(err)
		}
	}
	f.Intent()
	if err := still(); !errors.Is(err, hostreg.ErrEmergency) {
		t.Fatal(err)
	}
	for dir, snapshot := range copies {
		if err := errors.Join(os.Rename(dir, dir+".emergency"), os.Rename(snapshot, dir), privateTree(dir)); err != nil {
			t.Fatal(err)
		}
	}
	if err := still(); err != nil {
		t.Fatalf("the finding is gone: %v", err)
	}
}

func privateTree(dir string) error {
	return filepath.WalkDir(dir, func(name string, d os.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir():
			return os.Chmod(name, 0o700)
		}
		return os.Chmod(name, 0o600)
	})
}

// Attack 6: a node floods the log with one kind of bad message, and one of another kind of the same reason is among
// them. The count has it, and the line shows only the last one. Another node and another reason are never hidden.
func TestReviewT66jShowsWhatAFloodHides(t *testing.T) {
	var out syncBuffer
	l := newSecurityLog(slog.New(slog.NewTextHandler(&out, nil)))
	one := secevent.Event{Reason: secevent.TakeoverAskRefused, Peer: uuidN(2), PeerIncarnation: uuidN(9)}
	other := secevent.Event{Reason: secevent.TakeoverAskRefused, Peer: uuidN(3), PeerIncarnation: uuidN(8)}
	l.record(one)
	l.record(other)
	for range 100000 {
		l.record(secevent.Event{Reason: secevent.TakeoverAskRefused, Peer: uuidN(2), PeerIncarnation: uuidN(7)})
	}
	l.tell()
	said := out.String()
	if !strings.Contains(said, "new=100001 total=100001") || !strings.Contains(said, other.String()) {
		t.Fatal(said)
	}
	if strings.Contains(said, one.String()) {
		t.Fatal("the finding is gone")
	}
}

func nodeOfConfig(t *testing.T, c Config) (id record.UUID) {
	t.Helper()
	id, err := fsapi.ParseUUID(c.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	return id
}
