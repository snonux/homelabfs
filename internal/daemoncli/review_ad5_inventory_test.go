package daemoncli

// Attacks of the review of fence-statement (docs/reviews/REVIEW-mb5-inventory.md, "The commands that write it"). A test named ...Shows...
// holds what the code does today: turn it round with the cure.

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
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

// Finding 1. A daemon that runs and has no socket is taken for one that is off, and the file of now for what it loaded: one that was
// started before all_origin_admin came into its configuration, or one that is starting or stopping.
func TestReviewInventoryShowsADaemonWithoutASocketCountsAsOff(t *testing.T) {
	look, c := reviewGuest(t)
	if err := look.daemon(t.Context(), c, "of a file that no daemon loaded"); err != nil {
		t.Fatalf("cured? %v", err)
	}
}

// Finding 1 again: a refused connection. FreeBSD gives it for a daemon that lives and whose queue is full. Linux gives it only for a dead
// socket, so this one is dead, and the lock says that a daemon runs.
func TestReviewInventoryShowsARefusedConnectionCountsAsOff(t *testing.T) {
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
	if err := look.daemon(t.Context(), c, "of a file that no daemon loaded"); err != nil {
		t.Fatalf("cured? %v", err)
	}
}

// Finding 3. The answer does not say of which volume the daemon is, so one daemon answers for each configuration with its control_dir.
// The controls: another file and another launch are refused.
func TestReviewInventoryShowsOneDaemonAnswersForAnotherVolume(t *testing.T) {
	look, c := reviewGuest(t)
	is := look.target
	loaded := admin.TakeoverLoaded{ClusterSHA256: "file", VM: is.VM.String(), GuestIncarnation: is.Launch.Incarnation.String(), GuestLaunch: is.Launch.Launch.String()}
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
	if err := look.daemon(t.Context(), c, "file"); err != nil {
		t.Fatal(err)
	}
	other := c
	other.VolumeID = uuidN(6).String()
	if err := look.daemon(t.Context(), other, "file"); err != nil {
		t.Fatalf("cured? %v", err)
	}
	if err := look.daemon(t.Context(), c, "another"); err == nil || !strings.Contains(err.Error(), "another static cluster file") {
		t.Error(err)
	}
	look.target.Launch.Launch = record.UUID(uuidN(7))
	if err := look.daemon(t.Context(), c, "file"); err == nil || !strings.Contains(err.Error(), "another launch") {
		t.Error(err)
	}
}
