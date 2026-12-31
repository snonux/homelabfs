package daemoncli

// Attacks of the review of fence-statement (docs/reviews/REVIEW-mb5-inventory.md, "The commands that write it"). Those of findings 1 and 3
// were turned round by their cures.

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/collateral"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// reviewGuest is a guest with one configuration, and a daemon of it that has the lock of its journal, as each has while it runs.
func reviewGuest(t *testing.T) (*guestLook, Config) {
	t.Helper()
	c, _ := fixtureConfig(t)
	lock, journal, err := openServedJournal(t.Context(), filepath.Join(c.ControlDir, "normal-journal"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = journal.Close(), lock.Close() })
	id := func(n byte) record.UUID { return record.UUID(uuidN(n)) }
	return &guestLook{target: codec.Target{VM: id(1), Launch: codec.NodeLaunch{Node: id(2), Incarnation: id(3), Launch: id(4)}}}, c
}

// Finding 1. A daemon that runs and has no socket is not off, and nobody knows what it loaded: one that was
// started before all_origin_admin came into its configuration, or one that is starting or stopping.
func TestReviewInventoryADaemonWithoutASocketIsNotOff(t *testing.T) {
	look, c := reviewGuest(t)
	if _, _, err := look.daemon(t.Context(), c); err == nil || !strings.Contains(err.Error(), "does not say what it loaded") {
		t.Fatal(err)
	}
}

// Finding 1 again: a refused connection. FreeBSD gives it for a daemon that lives and whose queue is full. Linux gives it only for a dead
// socket, so this one is dead, and the lock says that a daemon runs.
func TestReviewInventoryARefusedConnectionIsNotOff(t *testing.T) {
	look, c := reviewGuest(t)
	name := filepath.Join(c.ControlDir, serveAdminSocket)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: name, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(name, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := look.daemon(t.Context(), c); err == nil || !strings.Contains(err.Error(), "does not say what it loaded") {
		t.Fatal(err)
	}
}

// Finding 3. The answer says of which volume the daemon is, so it does not answer for each configuration with its control_dir.
// The control: another launch is refused.
func TestReviewInventoryOneDaemonAnswersForItsVolumeOnly(t *testing.T) {
	look, c := reviewGuest(t)
	is := look.target
	loaded := admin.TakeoverLoaded{Volume: c.VolumeID, ClusterSHA256: "file", VM: is.VM.String(), GuestIncarnation: is.Launch.Incarnation.String(), GuestLaunch: is.Launch.Launch.String()}
	s, err := admin.Listen(t.Context(), admin.Config{SocketPath: filepath.Join(c.ControlDir, serveAdminSocket), NodeID: c.NodeID, VolumeID: c.VolumeID, Generation: uuidN(5).String(),
		Audit:  func(context.Context, admin.Event) error { return nil },
		Status: func(context.Context) (admin.Status, error) { return admin.Status{}, nil },
		ReplicationLag: func(context.Context) (admin.ReplicationLag, error) {
			return admin.ReplicationLag{Disconnected: []string{}, Entries: []admin.LagEntry{}, Takeover: &admin.Takeover{Attempts: []admin.TakeoverAttempt{}, Loaded: &loaded}}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if got, _, err := look.daemon(t.Context(), c); err != nil || *got != loaded {
		t.Fatal(got, err)
	}
	other := c
	other.VolumeID = uuidN(6).String()
	if _, _, err := look.daemon(t.Context(), other); err == nil || !strings.Contains(err.Error(), "serves volume") {
		t.Fatal(err)
	}
	look.target.Launch.Launch = record.UUID(uuidN(7))
	if _, _, err := look.daemon(t.Context(), c); err == nil || !strings.Contains(err.Error(), "another launch") {
		t.Error(err)
	}
}

// The control of finding 1, and finding 2: without the lock it is off, and keeps every other one out until the release; and an etcd in this guest has to be named.
func TestReviewInventoryOffAndEtcdHere(t *testing.T) {
	c, _ := fixtureConfig(t)
	look := &guestLook{statement: &collateral.Statement{}}
	journal := filepath.Join(c.ControlDir, "normal-journal")
	if got, release, err := look.daemon(t.Context(), c); err != nil || got != nil || release() != nil {
		t.Fatal("one that never ran:", got, err)
	}
	if err := os.Mkdir(journal, 0o700); err != nil {
		t.Fatal(err)
	}
	got, release, err := look.daemon(t.Context(), c)
	if err != nil || got != nil {
		t.Fatal("one that is off:", got, err)
	}
	if f, err := lockJournalDir(journal, unix.LOCK_SH); err == nil {
		t.Fatal("a daemon could start", f.Close())
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	f, err := lockJournalDir(journal, unix.LOCK_SH)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	c.AllOriginEtcdEndpoints = []string{"https://192.0.2.1:2379"}
	if err := look.etcdHere(t.Context(), c); err != nil {
		t.Error(err)
	}
	c.AllOriginEtcdEndpoints = append(c.AllOriginEtcdEndpoints, "https://[::1]:2379")
	if err := look.etcdHere(t.Context(), c); err == nil || !strings.Contains(err.Error(), "--etcd-member") {
		t.Error(err)
	}
	look.statement.Guest.EtcdMembers = []string{uuidN(90).String()}
	if err := look.etcdHere(t.Context(), c); err != nil {
		t.Error(err)
	}
}
