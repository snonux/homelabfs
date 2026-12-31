package zfshold_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/snapshot/zfshold"
	"git.buetow.org/homelabfs/internal/snapshot/zfshold/zfsmodel"
)

const (
	node, other = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	volume      = "77777777-7777-4777-8777-777777777777"
	set         = "55555555-5555-4555-8555-555555555555"
	tag         = "hfs_canary_7_" + set
	journal     = "hfs0/journal/hfs-run-7/x"
)

var checkpoint = strings.Repeat("0c", 32)

func key(role string) zfshold.Key { return zfshold.Key{Set: set, Node: node, Role: role} }

// bench is one node with its three datasets, and a held barrier.
type bench struct {
	t     *testing.T
	pool  *zfsmodel.Pool
	host  zfshold.Host
	r     zfshold.Request
	store zfshold.Dir
	// the daemon: roles whose directory it does not have open, and what the look
	// into a snapshot says
	elsewhere map[string]bool
	inside    func(role, dir string) error
}

func (b *bench) Uses(_ context.Context, role string) error {
	if b.elsewhere[role] {
		return errors.New("the daemon has another one open")
	}
	return nil
}

func (b *bench) Inside(_ context.Context, role, dir string) error {
	if want := "/snapshots/" + role + "/" + tag; dir != want {
		return fmt.Errorf("looked into %s, not %s", dir, want)
	}
	if b.inside != nil {
		return b.inside(role, dir)
	}
	return nil
}

func newBench(t *testing.T) *bench {
	b := &bench{t: t, pool: &zfsmodel.Pool{Datasets: map[string]*zfsmodel.Dataset{}}, store: zfshold.Dir(t.TempDir())}
	b.host = zfshold.Host{ZFS: b.pool.Run, MountOf: b.pool.MountOf}
	c, v, base := checkpoint, volume, t.TempDir()
	b.r = zfshold.Request{Daemon: b, AllowlistSHA256: strings.Repeat("0a", 32), Set: set, Node: node, Volume: volume, Holder: "tool", Dirs: map[string]string{},
		Allowlist: admin.SnapshotAllowlist{Run: other, RunK: "7", PlanSHA256: strings.Repeat("03", 32), HoldPrefix: "hfs_canary_7_"},
		Status:    admin.SnapshotBarrierStatus{Set: set, AllowlistSHA256: strings.Repeat("0a", 32), Phase: "HELD", Step: "B4", Pinned: true, CheckpointSHA256: &c}}
	for i, role := range []string{"control", "data", "journal"} {
		name, dir, guid := "hfs0/"+role+"/hfs-run-7/x", filepath.Join(base, role), []string{"100", "101", "102"}[i]
		e := admin.SnapshotAllowlistEntry{Node: node, Host: "hfs-test0", Dataset: name, DatasetGUID: guid, Role: role, Children: []string{}, EncryptionRoot: "hfs0", KeyID: "k"}
		if role != "control" {
			e.Volume = &v
		}
		b.pool.Datasets[name] = &zfsmodel.Dataset{GUID: guid, EncryptionRoot: "hfs0", Dir: dir, Snapshots: "/snapshots/" + role}
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		b.r.Dirs[role] = dir
		b.r.Allowlist.Entries = append(b.r.Allowlist.Entries, e)
		b.r.Status.Waiting = append(b.r.Status.Waiting, admin.SnapshotWaiting{Node: node, Dataset: name})
	}
	return b
}

func (b *bench) hold() ([]zfshold.Component, error) { return b.host.Hold(b.t.Context(), b.r, b.store) }

// refused checks that the tool says why and gives no ack for role.
func (b *bench) refused(want, role string) {
	b.t.Helper()
	got, err := b.hold()
	if err == nil || !strings.Contains(err.Error(), want) || got != nil {
		b.t.Fatalf("want %q, got %v, %d components", want, err, len(got))
	}
	if _, err := os.Stat(b.store.AckFile(key(role))); !os.IsNotExist(err) {
		b.t.Fatalf("an ack of %s was left: %v", role, err)
	}
}

// Every ack says what ZFS reported after the hold, and binds the manifest entry.
func TestHoldAcknowledgesWhatZFSReports(t *testing.T) {
	b := newBench(t)
	got, err := b.hold()
	if err != nil || len(got) != 3 || b.pool.Changes() != 6 {
		t.Fatalf("%d components, %d changes: %v", len(got), b.pool.Changes(), err)
	}
	for i, c := range got {
		e, err := snapshot.DecodeStorageEntry(c.Entry)
		if err != nil {
			t.Fatal(err)
		}
		ack, err := admin.DecodeSnapshotHoldAck(c.Ack)
		if err != nil {
			t.Fatal(err)
		}
		d, err := snapshot.StorageEntryDigest(e)
		if err != nil {
			t.Fatal(err)
		}
		guid, txg := []string{"9001", "9002", "9003"}[i], []string{"1", "2", "3"}[i]
		if ack.EntrySHA256 != hex.EncodeToString(d[:]) || ack.Snapshot != c.Dataset+"@"+tag || ack.HoldTag != tag || ack.Holder != "tool" ||
			ack.SnapshotGUID != guid || ack.CreateTXG != txg || e.SnapshotGUID != guid || e.ReferencedBytes != "4096" || e.Role != c.Role {
			t.Fatalf("ack %+v of entry %+v", ack, e)
		}
		for file, want := range map[string][]byte{b.store.EntryFile(c.Key): c.Entry, b.store.AckFile(c.Key): c.Ack} {
			if raw, err := os.ReadFile(file); err != nil || !bytes.Equal(raw, want) {
				t.Fatalf("%s: %q %v", file, raw, err)
			}
		}
	}
}

// Whatever call fails, before or after its effect, no ack leaves for that
// dataset, and the next run ends with one snapshot and one hold for each.
func TestHoldAgainAfterEveryFailure(t *testing.T) {
	clean := newBench(t)
	if _, err := clean.hold(); err != nil {
		t.Fatal(err)
	}
	calls := len(clean.pool.Calls)
	for n := range calls {
		for _, after := range []bool{false, true} {
			b, at, broken := newBench(t), 0, errors.New("the pool does not answer")
			fail := func([]string) error {
				if at++; at == n+1 {
					return broken
				}
				return nil
			}
			if after {
				b.pool.After = fail
			} else {
				b.pool.Before = fail
			}
			if got, err := b.hold(); !errors.Is(err, broken) || got != nil {
				t.Fatalf("call %d: %v", n, err)
			}
			first := map[string][]byte{}
			for _, role := range []string{"control", "data", "journal"} {
				if raw, err := os.ReadFile(b.store.AckFile(key(role))); err == nil {
					first[role] = raw // may have been sent
				}
			}
			got, err := b.hold()
			if err != nil || len(got) != 3 || b.pool.Changes() != 6 {
				t.Fatalf("call %d (after %v) again: %d changes: %v", n, after, b.pool.Changes(), err)
			}
			for _, c := range got {
				if raw, ok := first[c.Role]; ok && !bytes.Equal(raw, c.Ack) {
					t.Fatalf("call %d: a second, different ack for %s", n, c.Role)
				}
			}
		}
	}
}

// The barrier refuses a second, different ack. "written" changes when somebody
// destroys an older snapshot; the ack does not.
func TestHoldRepeatsTheSameAck(t *testing.T) {
	b := newBench(t)
	first, err := b.hold()
	if err != nil {
		t.Fatal(err)
	}
	b.pool.SetWritten(journal+"@"+tag, "8192")
	again, err := b.hold()
	if err != nil || b.pool.Changes() != 6 {
		t.Fatalf("%d changes: %v", b.pool.Changes(), err)
	}
	for i := range first {
		if !bytes.Equal(first[i].Ack, again[i].Ack) || !bytes.Equal(first[i].Entry, again[i].Entry) {
			t.Fatalf("%s changed", first[i].Dataset)
		}
	}
	// Destroyed by force and taken again: another snapshot must not pass as the first.
	b.pool.Forget(journal + "@" + tag)
	if _, err := b.hold(); err == nil || !strings.Contains(err.Error(), "about another snapshot") {
		t.Fatalf("a replaced snapshot: %v", err)
	}
}

// What is wrong with any dataset is found before the first snapshot.
func TestHoldChecksEveryDatasetFirst(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*bench)
		want   string
	}{
		"not mounted":       {func(b *bench) { b.pool.Datasets[journal].Dir = "" }, "a snapshot would miss its data"},
		"another guid":      {func(b *bench) { b.pool.Datasets[journal].GUID = "7" }, "it is another dataset"},
		"another key":       {func(b *bench) { b.pool.Datasets[journal].EncryptionRoot = "-" }, "encryption root"},
		"gone":              {func(b *bench) { delete(b.pool.Datasets, journal) }, "does not exist"},
		"a dataset below":   {func(b *bench) { b.pool.Datasets[journal+"/more"] = &zfsmodel.Dataset{} }, "would not hold"},
		"not held":          {func(b *bench) { b.r.Status.Phase = "PINNED" }, "not HELD"},
		"released":          {func(b *bench) { b.r.Status.Phase = "RELEASED" }, "not HELD"},
		"another set":       {func(b *bench) { b.r.Status.Set = other }, "the status is about set"},
		"no checkpoint":     {func(b *bench) { b.r.Status.CheckpointSHA256 = nil }, "no pinned checkpoint"},
		"not pinned":        {func(b *bench) { b.r.Status.Pinned = false }, "no pinned checkpoint"},
		"no name":           {func(b *bench) { b.r.Holder = "" }, "no name"},
		"another node":      {func(b *bench) { b.r.Node = other }, "no dataset of node"},
		"another volume":    {func(b *bench) { b.r.Volume = other }, "this node serves"},
		"two of a role":     {func(b *bench) { b.r.Allowlist.Entries[2].Role = "data" }, "two data datasets"},
		"volume parent":     {func(b *bench) { b.r.Allowlist.Entries[1].Role = "volume-parent" }, "not supported"},
		"another allowlist": {func(b *bench) { b.r.AllowlistSHA256 = strings.Repeat("0b", 32) }, "was requested with the allowlist"},
		"no digests":        {func(b *bench) { b.r.AllowlistSHA256, b.r.Status.AllowlistSHA256 = "", "" }, "was requested with the allowlist"},
		"no daemon":         {func(b *bench) { b.r.Daemon = nil }, "no daemon to ask"},
		"mounted over":      {func(b *bench) { b.elsewhere = map[string]bool{"journal": true} }, "has another one open"},
		"a mount below":     {func(b *bench) { b.pool.Datasets[journal].Below = []string{"/node/journal/x"} }, "is mounted below"},
		"below control": {func(b *bench) {
			b.pool.Datasets["hfs0/control/hfs-run-7/x"].Below = []string{b.r.Dirs["journal"], "/node/control/x"}
		}, "/node/control/x is mounted below"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			c.change(b)
			b.refused(c.want, "control")
			if n := b.pool.Changes(); n != 0 {
				t.Fatalf("%d changes", n)
			}
		})
	}
}

// A snapshot with the set's name that was not taken for this checkpoint, for
// example by hand before the cut, gets neither a hold nor an ack.
func TestHoldRefusesAForeignSnapshot(t *testing.T) {
	marks := func(c string) map[string]string {
		return map[string]string{"homelabfs:run": other, "homelabfs:plan": strings.Repeat("03", 32), "homelabfs:set": set, "homelabfs:checkpoint": c}
	}
	for name, change := range map[string]func(*bench){
		"no marks":           func(b *bench) { b.pool.Add(journal+"@"+tag, nil) },
		"another checkpoint": func(b *bench) { b.pool.Add(journal+"@"+tag, marks(strings.Repeat("0d", 32))) },
		"inherited marks": func(b *bench) {
			b.pool.Datasets[journal].Properties = marks(checkpoint)
			b.pool.Add(journal+"@"+tag, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			change(b)
			b.refused("not taken by this tool", "journal")
			if held, err := b.pool.Run(t.Context(), "holds", "-H", journal+"@"+tag); err != nil || len(held) != 0 {
				t.Fatalf("holds %q %v", held, err)
			}
		})
	}
}

// Success of "zfs hold" is not enough: the hold must be there afterwards. And a
// dataset that was unmounted while its snapshot was taken is found.
func TestHoldLooksAgain(t *testing.T) {
	b := newBench(t)
	b.host.ZFS = func(ctx context.Context, args ...string) ([]byte, error) {
		if args[0] == "hold" {
			return nil, nil
		}
		return b.pool.Run(ctx, args...)
	}
	b.refused("does not report the hold", "control")

	b = newBench(t)
	b.pool.After = func(args []string) error {
		if args[0] == "snapshot" && strings.HasPrefix(args[len(args)-1], journal) {
			b.pool.Datasets[journal].Dir = ""
		}
		return nil
	}
	b.refused("a snapshot would miss its data", "journal")

	b = newBench(t)
	b.pool.Datasets["hfs0/control/hfs-run-7/x"].Below = []string{b.r.Dirs["journal"]} // as it should be
	b.inside = func(role, _ string) error {
		if role == "journal" {
			return errors.New("it has no checkpoint")
		}
		return nil
	}
	b.refused("the held snapshot: it has no checkpoint", "journal")

	b = newBench(t)
	b.host.MountOf = func(dir string) (zfshold.Mount, error) {
		m, err := b.pool.MountOf(dir)
		if strings.HasPrefix(dir, "/snapshots/") {
			m.Dataset = journal // the directory below .zfs, with nothing mounted
		}
		return m, err
	}
	b.refused("shows \""+journal+"\"", "control")
}

// No ack leaves whose entry is not durable.
func TestHoldWithoutItsStore(t *testing.T) {
	b := newBench(t)
	b.store = zfshold.Dir(t.TempDir() + "/absent")
	if got, err := b.hold(); err == nil || got != nil {
		t.Fatalf("%v %v", got, err)
	}
	b.store = zfshold.Dir(t.TempDir())
	if err := os.WriteFile(b.store.AckFile(key("control")), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := b.hold(); err == nil || !strings.Contains(err.Error(), "left alone") || got != nil {
		t.Fatalf("%v %v", got, err)
	}
	if err := os.WriteFile(b.store.EntryFile(key("data")), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(b.store.AckFile(key("control")))
	if got, err := b.hold(); err == nil || !strings.Contains(err.Error(), "the saved entry") || got != nil {
		t.Fatalf("%v %v", got, err)
	}
}

// A reader gets only the snapshot that the entry describes, held and mounted.
func TestKeptIsTheHeldSnapshotOfTheEntry(t *testing.T) {
	b := newBench(t)
	got, err := b.hold()
	if err != nil {
		t.Fatal(err)
	}
	e, err := snapshot.DecodeStorageEntry(got[0].Entry)
	if err != nil {
		t.Fatal(err)
	}
	live := b.r.Dirs[e.Role]
	d := b.pool.Datasets[e.Dataset]
	if _, err := b.host.Kept(t.Context(), e, live); err == nil {
		t.Error("a snapshot that cannot be read passed")
	}
	d.Snapshots = filepath.Join(t.TempDir(), "snapshot")
	kept := filepath.Join(d.Snapshots, tag)
	if err := os.MkdirAll(kept, 0o700); err != nil {
		t.Fatal(err)
	}
	if dir, err := b.host.Kept(t.Context(), e, live); err != nil || dir != kept {
		t.Fatalf("%s, %v", dir, err)
	}
	refused := func(what, says string, e snapshot.StorageEntry, h zfshold.Host) {
		t.Helper()
		if _, err := h.Kept(t.Context(), e, live); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v", what, err)
		}
	}
	other := e
	other.SnapshotGUID = "1"
	refused("another snapshot of that name", "another snapshot", other, b.host)
	other = e
	other.CreateTXG += "1"
	refused("another txg", "another snapshot", other, b.host)
	other = e
	other.Snapshot = e.Dataset + "@daily"
	refused("another name", "none of the hold tool", other, b.host)
	refused("no mount of it", "shows", e, zfshold.Host{ZFS: b.pool.Run, MountOf: func(dir string) (zfshold.Mount, error) {
		if dir == kept {
			return zfshold.Mount{Dataset: e.Dataset}, nil
		}
		return b.pool.MountOf(dir)
	}})
	refused("no hold", "no hold", e, zfshold.Host{MountOf: b.pool.MountOf, ZFS: func(ctx context.Context, args ...string) ([]byte, error) {
		if args[0] == "holds" {
			return nil, nil
		}
		return b.pool.Run(ctx, args...)
	}})
	d.Dir = ""
	refused("an unmounted dataset", "not on", e, b.host)
}
