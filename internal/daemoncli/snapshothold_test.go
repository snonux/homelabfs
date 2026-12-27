package daemoncli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/snapshot/restore"
	"git.buetow.org/homelabfs/internal/snapshot/zfshold"
	"git.buetow.org/homelabfs/internal/snapshot/zfshold/zfsmodel"
)

// useHoldHost puts another storage under "snapshot hold" for one test.
func useHoldHost(t *testing.T, h zfshold.Host) {
	old := holdHost
	holdHost = h
	t.Cleanup(func() { holdHost = old })
}

// modelStorage gives every allowlisted dataset of e a place in a model of ZFS.
// Its snapshots keep the bytes that the directory has at that moment.
func modelStorage(t *testing.T, e *evidenceCluster, s *evidenceSet) *zfsmodel.Pool {
	t.Helper()
	pool := &zfsmodel.Pool{Datasets: map[string]*zfsmodel.Dataset{}}
	entries, seen := map[string]admin.SnapshotAllowlistEntry{}, t.TempDir()
	for _, x := range e.allow.Entries {
		pool.Datasets[x.Dataset] = &zfsmodel.Dataset{Snapshots: filepath.Join(seen, entryDir(x)), GUID: x.DatasetGUID, EncryptionRoot: x.EncryptionRoot, Dir: roleDir(e.configs[e.daemonOf(x.Node)], x.Role)}
		entries[x.Dataset] = x
		if x.Role == "data" { // the mount point; replication-serve does not make one
			if err := os.MkdirAll(pool.Datasets[x.Dataset].Dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	pool.Taken = func(dataset, name string) error {
		x := entries[dataset]
		_, tag, _ := strings.Cut(name, "@")
		for _, to := range []string{filepath.Join(s.dir, entryDir(x)), filepath.Join(seen, entryDir(x), tag)} { // the received one, and the one below .zfs
			copyTree(t, roleDir(e.configs[e.daemonOf(x.Node)], x.Role), to, x.Role == "control")
		}
		return nil
	}
	useHoldHost(t, zfshold.Host{ZFS: pool.Run, MountOf: pool.MountOf})
	return pool
}

// holdFiles are what an operator carries between the hosts.
type holdFiles struct{ allow, status, out string }

func (s *evidenceSet) holdFiles() holdFiles {
	t := s.e.t
	t.Helper()
	allow, err := admin.EncodeSnapshotAllowlist(s.e.allow)
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.e.snapshotCommand(0, "status", "--set", s.id.String())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	return holdFiles{allow: s.e.file("allow.json", allow), status: s.e.file("status.json", raw), out: t.TempDir()}
}

// holdAt runs "snapshot hold" on the host of daemon m and returns what it
// printed. The sequencer's own host asks its socket for the status.
func (s *evidenceSet) holdAt(m int, f holdFiles) ([]heldComponent, error) {
	args := []string{"snapshot", "hold", "--config", configName(s.e.configs[m]), "--set", s.id.String(), "--allowlist", f.allow, "--out", f.out}
	if m != 0 && f.status != "" {
		args = append(args, "--status", f.status)
	}
	var out, stderr bytes.Buffer
	err := Run(s.e.t.Context(), args, &out, &stderr)
	var held []heldComponent
	for d := json.NewDecoder(&out); d.More(); {
		var h heldComponent
		if err := d.Decode(&h); err != nil {
			return nil, err
		}
		held = append(held, h)
	}
	return held, err
}

// acknowledge sends the acks of a host to the sequencer and keeps the entries
// for the manifest.
func (s *evidenceSet) acknowledge(held []heldComponent) {
	t := s.e.t
	t.Helper()
	for _, h := range held {
		raw, err := os.ReadFile(h.Entry)
		if err != nil {
			t.Fatal(err)
		}
		entry, err := snapshot.DecodeStorageEntry(raw)
		if err != nil {
			t.Fatal(err)
		}
		s.entries[h.Dataset] = &entry
		if _, err := s.e.snapshotCommand(0, "hold-ack", "--set", s.id.String(), "--ack", h.Ack); err != nil {
			t.Fatal(err)
		}
	}
}

func (s *evidenceSet) heldEverywhere(f holdFiles) {
	t := s.e.t
	t.Helper()
	for m := range s.e.configs {
		held, err := s.holdAt(m, f)
		if err != nil || len(held) != 3 {
			t.Fatalf("host %d: %+v %v", m, held, err)
		}
		s.acknowledge(held)
	}
	if st := s.e.awaitPhase(s.id, "RELEASED"); *st.Outcome != "CAPTURED" || !st.Pinned {
		t.Fatalf("%+v", st)
	}
}

// restoredAll restores the whole closure from the held snapshots and compares
// it byte for byte.
func (s *evidenceSet) restoredAll() {
	t := s.e.t
	t.Helper()
	target, out, err := s.restored(0)
	if err != nil || out.Route != restore.RouteRollback || len(out.Nodes) != 3 {
		t.Fatalf("%+v %v", out, err)
	}
	s.compare(target, map[string]string{"from-b": "written by B"}, 3000)
}

// A whole barrier whose acks come from the hold tool on every host. While one
// host cannot hold its data, the barrier waits and nothing counts as captured.
func TestSnapshotHoldCommand(t *testing.T) {
	e := newEvidenceCluster(t, 0)
	e.write()
	s := e.set(0x51)
	pool := modelStorage(t, e, s)
	e.hold(s.id, e.auth)
	f := s.holdFiles()

	journalOfB := e.allow.Entries[0]
	for _, x := range e.allow.Entries {
		if x.Node == e.configs[1].NodeID && x.Role == "journal" {
			journalOfB = x
		}
	}
	mounted := pool.Datasets[journalOfB.Dataset].Dir
	pool.Datasets[journalOfB.Dataset].Dir = ""
	if held, err := s.holdAt(1, f); err == nil || !strings.Contains(err.Error(), "would miss its data") || held != nil || pool.Changes() != 0 {
		t.Fatalf("an unmounted journal: %+v %v", held, err)
	}
	if st, err := e.status(0, s.id); err != nil || st.Status.Phase != "HELD" || len(st.Status.Waiting) != 9 {
		t.Fatalf("%+v %v", st, err)
	}
	pool.Datasets[journalOfB.Dataset].Dir = mounted
	s.refusedInputs(f)
	s.heldEverywhere(f)
	s.restoredAll()

	// After the release writes go on, so the same command takes nothing more.
	if _, err := s.holdAt(0, f); err == nil || !strings.Contains(err.Error(), "not HELD") {
		t.Fatalf("after the release: %v", err)
	}
}

// refusedInputs are mistakes of the operator while the barrier is held, and a
// snapshot that lacks the set's checkpoint.
func (s *evidenceSet) refusedInputs(f holdFiles) {
	t, e := s.e.t, s.e
	t.Helper()
	inside, silent := f, f
	inside.out, silent.status = e.configs[1].ControlDir, ""
	for want, g := range map[string]holdFiles{"which is to be snapshotted": inside, "give its status with --status": silent} {
		if held, err := s.holdAt(1, g); err == nil || !strings.Contains(err.Error(), want) || held != nil {
			t.Fatalf("want %q: %+v %v", want, held, err)
		}
	}
	other := strings.Repeat("0e", 32)
	d := &holdDaemon{c: e.configs[0], set: s.id.String(), allow: e.allow, checkpoint: &other}
	for want, dir := range map[string]string{"its checkpoint is": d.journal(), "it has no checkpoint": t.TempDir()} {
		if err := d.Inside(t.Context(), "journal", dir); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("want %q: %v", want, err)
		}
	}
	if err := d.Inside(t.Context(), "control", e.configs[1].ControlDir); err == nil || !strings.Contains(err.Error(), "not this node's") {
		t.Fatalf("the control directory of another node: %v", err)
	}
}

// Without the key the command changes nothing.
func TestSnapshotHoldRefuses(t *testing.T) {
	pool := &zfsmodel.Pool{}
	useHoldHost(t, zfshold.Host{ZFS: pool.Run, MountOf: pool.MountOf})
	s := newServeCluster(t)
	c := s.configs[0]
	err := Run(t.Context(), []string{"snapshot", "hold", "--config", configName(c), "--set", uuidN(0x51).String(), "--allowlist", "/absent", "--out", t.TempDir(), "--status", "/absent"}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "off by default") {
		t.Fatalf("without the key: %v", err)
	}
	if len(pool.Calls) != 0 {
		t.Fatalf("zfs was called: %q", pool.Calls)
	}
}

// TestZFSHoldBarrier is TestSnapshotHoldCommand on real ZFS: three daemons on
// one FreeBSD machine, each with a dataset for its control, journal and data
// directory, one barrier, and a restore from the nine held snapshots. It runs
// as root and only when HFS_ZFS_HOLD names a disposable pool:
//
//	for a in 0.2 1.20 1.21 1.22; do ifconfig lo0 alias 127.0.$a/32; done
//	HFS_ZFS_HOLD=hfsdata0 ./daemoncli.test -test.run '^TestZFSHoldBarrier$' -test.v
//
// It destroys nothing. The datasets stay, unmounted, below POOL/ROLE/hfs-run-7.
func TestZFSHoldBarrier(t *testing.T) {
	pool := os.Getenv("HFS_ZFS_HOLD")
	if pool == "" {
		t.Skip("HFS_ZFS_HOLD names no pool")
	}
	e := preparedRoomCluster(t, 0, false)
	e.limit, e.patience = 5*time.Minute, 5*time.Minute // the machine may be emulated
	names := realDatasets(t, e, pool)
	e.begin(nil)
	e.awaitAdmission(0)
	for i, x := range e.allow.Entries {
		x.Dataset = names[x.Node][x.Role]
		x.DatasetGUID = strings.TrimSpace(zfs(t, "get", "-Hp", "-o", "value", "guid", x.Dataset))
		x.EncryptionRoot = strings.TrimSpace(zfs(t, "get", "-Hp", "-o", "value", "encryptionroot", x.Dataset))
		e.allow.Entries[i] = x
	}
	for _, c := range e.configs {
		for role, name := range names[c.NodeID] {
			if at, err := zfshold.MountOf(roleDir(c, role)); err != nil || at.Dataset != name || at.Root != roleDir(c, role) {
				t.Fatalf("%s is on %+v, not on %s: %v", roleDir(c, role), at, name, err)
			}
		}
	}
	e.write()
	s := e.set(0x51)
	e.hold(s.id, e.auth)
	begin := time.Now()
	f := s.holdFiles()
	mountedOver(t, s, names)
	s.heldEverywhere(f)
	t.Logf("nine datasets were held and acknowledged %v after HELD", time.Since(begin).Round(time.Millisecond))

	tag := e.allow.HoldPrefix + s.id.String()
	for _, x := range e.allow.Entries {
		at := roleDir(e.configs[e.daemonOf(x.Node)], x.Role)
		copyTree(t, filepath.Join(at, ".zfs", "snapshot", tag), filepath.Join(s.dir, entryDir(x)), x.Role == "control")
		if out, err := exec.CommandContext(t.Context(), "zfs", "destroy", x.Dataset+"@"+tag).CombinedOutput(); err == nil {
			t.Fatalf("the hold did not keep %s: %s", x.Dataset, out)
		}
	}
	s.restoredAll()
}

// mountedOver mounts another dataset over the journal that daemon 2 has open, and
// one below the volume directory of daemon 1. The tool must see both.
func mountedOver(t *testing.T, s *evidenceSet, names map[string]map[string]string) {
	t.Helper()
	d := &holdDaemon{c: s.e.configs[2], set: s.id.String(), allow: s.e.allow}
	over := names[d.c.NodeID]["journal"] + "-over"
	zfs(t, "create", "-o", "mountpoint="+d.journal(), over)
	if err := d.Uses(t.Context(), "journal"); err == nil || !strings.Contains(err.Error(), "another directory open") {
		t.Fatalf("a dataset mounted over the open journal: %v", err)
	}
	zfs(t, "umount", over)
	if err := d.Uses(t.Context(), "journal"); err != nil {
		t.Fatal(err)
	}
	volume := s.e.configs[1].VolumeDir
	below := names[d.c.NodeID]["data"] + "-below"
	zfs(t, "create", "-o", "mountpoint="+filepath.Join(volume, "below"), below)
	if at, err := zfshold.MountOf(volume); err != nil || len(at.Below) != 1 || at.Below[0] != filepath.Join(volume, "below") {
		t.Fatalf("a mount below the volume: %+v %v", at, err)
	}
	zfs(t, "umount", below)
}

// realDatasets puts the control, journal and data directory of every daemon on
// a dataset of its own, before the daemons start.
func realDatasets(t *testing.T, e *evidenceCluster, pool string) map[string]map[string]string {
	t.Helper()
	stamp := time.Now().UTC().Format("20060102-150405")
	names := map[string]map[string]string{}
	for m, c := range e.configs {
		names[c.NodeID] = map[string]string{}
		before := c.ControlDir + ".before"
		if err := os.Rename(c.ControlDir, before); err != nil {
			t.Fatal(err)
		}
		for _, role := range []string{"control", "journal", "data"} { // the journal's mount point is in the control directory
			parent, dir := pool+"/"+role+"/hfs-run-7", roleDir(c, role)
			zfs(t, "create", "-p", "-o", "mountpoint=none", parent)
			name := parent + "/" + stamp + "-" + string(rune('a'+m))
			zfs(t, "create", "-o", "mountpoint="+dir, name)
			names[c.NodeID][role] = name
			if err := os.Chmod(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { // the last mounted goes first; -f, as an A that published keeps files open (serveCluster.published)
				if out, err := exec.Command("zfs", "umount", "-f", name).CombinedOutput(); err != nil {
					t.Errorf("umount %s: %v: %s", name, err, out)
				}
			})
			if role == "control" {
				if out, err := exec.CommandContext(t.Context(), "cp", "-Rp", before+"/.", dir).CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
			}
		}
	}
	return names
}
