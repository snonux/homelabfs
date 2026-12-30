package daemoncli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Every node of a lab mount says what it has on its disk and what it knows of its host, B too.
// Only A says the used bytes, and they are what a write is refused for.
func TestLabReportThreeDaemons(t *testing.T) {
	fastDisk(t)
	x := startLabMounts(t)
	said := func(m int) (n admin.NFS) {
		t.Helper()
		if err := x.answer(m, "nfs-status", &n); err != nil {
			t.Fatalf("daemon %d: %v", m, err)
		}
		return n
	}
	var history [3]uint64
	for m, c := range x.configs {
		x.await("the answers of the disk", func() bool {
			n := said(m)
			return n.DiskBytes != nil && n.Host != nil && n.Host.FSFreeBytes != nil
		})
		n := said(m)
		h := n.Host
		if len(h.BootID) != 32 || h.BootID != bootID() || h.MemoryBytes < 1<<20 || h.MemoryPeakBytes < 1<<20 || *h.FSTotalBytes < *h.FSFreeBytes || *h.FSFreeBytes == 0 || *h.FSAgeSeconds > 60 {
			t.Errorf("daemon %d: %+v", m, h)
		}
		if n.HistoryDiskBytes == nil || *n.HistoryDiskBytes == 0 || *n.DiskBytes == 0 || *n.DiskAgeSeconds > 60 {
			t.Fatalf("daemon %d: %+v", m, n.Usage)
		}
		if (n.UsedBytes != nil) != (m == 0) {
			t.Errorf("daemon %d says used bytes: %v", m, n.UsedBytes)
		}
		history[m] = *n.HistoryDiskBytes
		// What else the control directory gets is no history.
		if err := os.WriteFile(filepath.Join(c.ControlDir, "other"), bytes.Repeat([]byte("x"), 1<<20), 0o600); err != nil {
			t.Fatal(err)
		}
		x.await("a look at the new file", func() bool { return *said(m).DiskBytes >= *n.DiskBytes+1<<20 })
		if got := *said(m).HistoryDiskBytes; got >= history[m]+1<<20 {
			t.Errorf("daemon %d counts the file as history: %d", m, got)
		}
	}

	limit := uint64(said(0).LogicalBytes)
	used := *said(0).UsedBytes
	file := x.create(2, "file")
	const chunk = 8 << 10
	data := bytes.Repeat([]byte("y"), chunk)
	for n := 0; ; n++ {
		st, _ := x.nfs(n%2*2, 7, opaque(be32(be32(be32(be32(opaque(nil, file), 0), uint32(n*chunk)), chunk), 2), data))
		now := *said(0).UsedBytes
		if st == 28 { // NFS3ERR_NOSPC
			if now != used || now+chunk+4096 < limit {
				t.Errorf("no space for %d bytes with %d of %d used, and %d before", chunk, now, limit, used)
			}
			break
		}
		if st != 0 || now < used+chunk || now > limit {
			t.Fatalf("WRITE %d: %d, %d used and %d before, limit %d", n, st, now, used, limit)
		}
		used = now
	}
	for _, m := range []int{0, 1, 2} {
		x.await("the history of the writes", func() bool { return *said(m).HistoryDiskBytes >= history[m]+4*chunk })
	}
	if n := said(2); n.UsedBytes != nil {
		t.Errorf("C says used bytes: %d", *n.UsedBytes)
	}

	x.stop()
	for m, s := range x.serves {
		select {
		case <-s.admin.self.done:
		default:
			t.Errorf("daemon %d ended and still asks its disk", m)
		}
	}
	for id, stack := range goroutines() {
		if strings.Contains(stack, "askDisk") {
			t.Errorf("goroutine %s is left:\n%s", id, stack)
		}
	}
}

// Before it has an authority a node knows its disk and its host, and no used bytes. Without the
// admin socket nobody can ask, and nothing looks at the disk.
func TestLabReportBeforeTheAuthority(t *testing.T) {
	fastDisk(t)
	x := newLabMounts(t)
	s := startSolo(t, x.serveCluster, 0, retentionServeOptions, func(*Config) {})
	var n admin.NFS
	x.await("the disk", func() bool {
		if err := x.answer(0, "nfs-status", &n); err != nil {
			t.Fatal(err)
		}
		return n.DiskBytes != nil && n.Host.FSFreeBytes != nil
	})
	if n.UsedBytes != nil || s.admin.self == nil {
		t.Errorf("%+v", n.Usage)
	}
	c := x.configs[1]
	c.AllOriginAdmin = false
	if r := s.lab.report(c); r != nil {
		r.close()
		t.Error("a report that nobody can ask for")
	}
	if r := (*labNFS)(nil).report(x.configs[0]); r != nil {
		r.close()
		t.Error("a report without a lab mount")
	}
}

// A disk that hangs delays neither the answer nor, for long, the end.
func TestLabReportOfAHungDisk(t *testing.T) {
	hang := make(chan struct{})
	l := &labNFS{space: func(context.Context) (vfs.Space, error) { <-hang; return vfs.Space{}, os.ErrClosed }}
	c := Config{ControlDir: t.TempDir(), AllOriginAdmin: true, AllOriginNFSLabMount: true}
	r := l.report(c)
	begin := time.Now()
	if h := r.host(); h == nil || h.FSFreeBytes != nil || h.BootID != bootID() || r.usage().UsedBytes != nil {
		t.Errorf("%+v", h)
	}
	if took := time.Since(begin); took > 5*time.Second {
		t.Errorf("the answer took %s", took)
	}
	r.close()
	if took := time.Since(begin); took > 30*time.Second {
		t.Errorf("the end took %s", took)
	}
	close(hang)
	<-r.done
}
