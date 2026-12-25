package daemoncli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// fastDisk shortens the pauses between two questions to the disk in one test.
func fastDisk(t *testing.T) {
	t.Helper()
	oldFS, oldLook := fsPeriod, lookPeriod
	fsPeriod, lookPeriod = 10*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { fsPeriod, lookPeriod = oldFS, oldLook })
}

func nfsStatus(t *testing.T, file string) (n admin.NFS, raw string) {
	t.Helper()
	raw, err := runCLI(t, "nfs-status", "--config", file)
	if err != nil {
		t.Fatal(err, raw)
	}
	if err := json.Unmarshal([]byte(raw), &n); err != nil {
		t.Fatal(err)
	}
	return n, raw
}

// The daemon says the same use in nfs-status and metrics, and in nfs-status what it knows of
// its host. Everything old comes first and in the old order.
func TestSelfReportOfNFSServe(t *testing.T) {
	withTestLoopback(t)
	fastSampler(t)
	fastDisk(t)
	c, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	withRawKey(t, file, "metrics", true)
	_, stop := startNFSServe(t, file)
	var n admin.NFS
	var raw string
	awaitCLI(t, "the answers of the disk", func() bool {
		n, raw = nfsStatus(t, file)
		return n.DiskBytes != nil && n.OldWorkspacesKept != nil && n.Host != nil && n.Host.FSFreeBytes != nil && n.BinarySHA256 != ""
	})
	order := []string{"enabled", "listen", "client", "max_connections", "logical_bytes", "epoch", "serving", "domain_closed", "open_connections", "accepted_connections",
		"refused_connections", "limited_connections", "calls", "jukebox_replies", "dropped_replies", "leaked_references", "root_file_id", "binary_sha256",
		"used_bytes", "disk_bytes", "history_disk_bytes", "disk_age_seconds", "reserve_bytes", "old_workspaces_removed", "old_workspaces_kept", "host"}
	d, at := json.NewDecoder(strings.NewReader(raw)), 0
	_, _ = d.Token()
	for d.More() {
		key, err := d.Token()
		if err != nil || at == len(order) || key != order[at] {
			t.Fatalf("member %d is %v, want %q: %s", at, key, order[at:], raw)
		}
		at++
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			t.Fatal(err)
		}
	}
	if at != len(order) {
		t.Fatalf("no %q", order[at:])
	}
	h := n.Host
	if n.UsedBytes == nil || *n.UsedBytes > uint64(c.NFSLogicalBytes) || *n.HistoryDiskBytes == 0 || *h.FSTotalBytes < *h.FSFreeBytes || *h.FSFreeBytes == 0 ||
		len(h.BootID) != 32 || h.BootID != bootID() || h.MemoryBytes < 1<<20 || h.MemoryPeakBytes < 1<<20 {
		t.Errorf("%s", raw)
	}
	awaitCLI(t, "the use in the metrics", func() bool {
		dir := textfileDir(t)
		if out, err := runCLI(t, "metrics", "--config", file, "--textfile", dir); err != nil {
			t.Fatal(err, out)
		}
		text := readTextfile(t, dir, c)
		return strings.Contains(text, "\nhomelabfs_used_bytes{") && strings.Contains(text, "\nhomelabfs_history_disk_bytes{") && strings.Contains(text, "\nhomelabfs_disk_age_seconds{")
	})
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// Without nfs-status and metrics nobody can ask, and nothing looks at the disk.
func TestNoSelfReportByDefault(t *testing.T) {
	c, _ := nfsFixture(t, func(*Config) {})
	local, err := openLocal(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	a, err := startAdmin(t.Context(), c, local, nil)
	if err != nil {
		t.Fatal(errors.Join(err, local.close()))
	}
	if a.self != nil || local.self.usage() != (admin.Usage{}) || local.self.host() != nil {
		t.Error("a report that nobody asked for")
	}
	if err := errors.Join(a.close(), local.close()); err != nil {
		t.Error(err)
	}
}

// The look counts what the volume wrote, the history apart, and the workspaces of earlier
// starts too, but reads those only once.
func TestDiskLook(t *testing.T) {
	c, _ := nfsFixture(t, func(*Config) {})
	open := func() *localService {
		local, err := openLocal(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		return local
	}
	first := open()
	info := first.service.FrontendInfo()
	before, err := newDiskLook(c, first).take(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	made := send(t, first, fsapi.Command{Operation: fsapi.Create, Parent: info.Root, Name: "a", Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
	data := make([]byte, 512<<10)
	for i := range data {
		data[i] = byte(i * i >> 7)
	}
	for at := 0; at < len(data); at += 64 << 10 {
		send(t, first, fsapi.Command{Operation: fsapi.Write, Handle: made.Handle, Offset: int64(at), Data: data[at : at+64<<10]})
	}
	if err := first.close(); err != nil {
		t.Fatal(err)
	}
	second := open()
	defer func() {
		if err := second.close(); err != nil {
			t.Error(err)
		}
	}()
	look := newDiskLook(c, second)
	after, err := look.take(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// The first workspace has the file still, the second has it again.
	if after.history < before.history+uint64(len(data)) || after.data < before.data+2*uint64(len(data)) {
		t.Errorf("before %+v, after %+v", before, after)
	}
	all, err := diskBytes(t.Context(), c.VolumeDir, "")
	if sum := after.data + after.history; err != nil || sum > all || all-sum > 64<<10 {
		t.Errorf("%d in the volume's directory, %+v counted, %v", all, after, err)
	}
	must := func(name string, size int) {
		if err := os.WriteFile(name, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	must(filepath.Join(filepath.Dir(first.paths[2]), "late"), 1<<20)
	if again, err := look.take(t.Context()); err != nil || again.data != after.data {
		t.Errorf("an earlier workspace was read again: %+v, %v", again, err)
	}
	must(filepath.Join(filepath.Dir(second.paths[2]), "late"), 1<<20)
	if again, err := look.take(t.Context()); err != nil || again.data < after.data+1<<20 {
		t.Errorf("the present workspace was not read again: %+v, %v", again, err)
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := look.take(ended); !errors.Is(err, context.Canceled) {
		t.Errorf("a look that nobody waits for goes on: %v", err)
	}
}

// A disk that hangs, or refuses, leaves the last answer, which ages; it delays no question
// and not the end for long.
func TestSelfReportOfAHungDisk(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := &selfReport{cancel: cancel, done: make(chan struct{})}
	fastDisk(t)
	hang, count := make(chan struct{}), atomic.Int32{}
	defer func() { close(hang); <-r.done }()
	go r.askDisk(ctx, func(context.Context) (vfs.Space, error) {
		switch count.Add(1) {
		case 1:
			return vfs.Space{Total: 10, Free: 4}, nil
		case 2:
			return vfs.Space{Total: 99}, errors.New("refused")
		}
		<-hang
		return vfs.Space{}, errors.New("late")
	}, func(context.Context) (diskUse, error) { return diskUse{1, 2}, errors.New("refused") })
	awaitCLI(t, "the question that hangs", func() bool { return count.Load() == 3 })
	first := r.fs.Load()
	if first.value != (vfs.Space{Total: 10, Free: 4}) || r.disk.Load() != nil {
		t.Fatalf("%+v", first)
	}
	r.fs.Store(&aged[vfs.Space]{first.at.Add(-time.Hour), first.value})
	if h := r.host(); *h.FSFreeBytes != 4 || *h.FSAgeSeconds < 3600 {
		t.Errorf("%+v", h)
	}
	if begin := time.Now(); true {
		r.close()
		if took := time.Since(begin); took < time.Second || took > 30*time.Second {
			t.Errorf("the end took %s", took)
		}
	}
	(*selfReport)(nil).close()
}
