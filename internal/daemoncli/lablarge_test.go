package daemoncli

import (
	"bytes"
	"runtime"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/logicalview"
)

func withLabLarge(c *Config) { c.AllOriginNFSLabLarge = true }

// The key changes only the room of A's view and its budget. Without it a node has the limits
// that it always had.
func TestLabLargeLimits(t *testing.T) {
	want := logicalview.Limits{MaxSnapshotBytes: 64 << 10, MaxClaimBytes: 64 << 10, Versions: 64, Claims: 64, Handles: 256, Readers: 8, Dependencies: 64, Identities: 128}
	r, err := serveRoles(nil)
	if err != nil || r.Limits != want {
		t.Fatalf("%+v, %v", r.Limits, err)
	}
	small := r.Budget.Limits()
	if err := largeRoles(r); err != nil {
		t.Fatal(err)
	}
	want.MaxSnapshotBytes, want.Versions, want.Claims, want.Identities, want.Dependencies = 512<<10, 256, 256, 1024, 128
	if large := r.Budget.Limits(); r.Limits != want || large.Global.Bytes <= small.Global.Bytes || large.Global.Operations != small.Global.Operations {
		t.Fatalf("%+v, %+v", r.Limits, large)
	}
	c := newServeCluster(t).configs[0]
	withLabMount(&c, "127.0.0.1:20490")
	for want, set := range map[int64]func(*Config){64 << 10: func(*Config) {}, 512 << 10: withLabLarge} {
		set(&c)
		if l, err := labNFSSettingsOf(c); err != nil || l.bytes != want {
			t.Fatalf("%+v, %v; want %d", l, err, want)
		}
		c.AllOriginNFSLabLarge = false
	}
}

func (x *labMounts) writeAt(m int, file []byte, off int, data []byte) uint32 {
	x.t.Helper()
	args := be32(be32(opaque(nil, file), 0), uint32(off))
	st, _ := x.nfs(m, 7, opaque(be32(be32(args, uint32(len(data))), 2), data))
	return st
}

// fill writes file from both ends until the volume has had that many changes, and returns
// its content. Each write is synced.
func (x *labMounts) fill(file []byte, changes int) (content []byte) {
	x.t.Helper()
	n := 2 // C's own first change and the CREATE
	for ; n < 26; n++ {
		data := bytes.Repeat([]byte{byte(n)}, labIOBytes)
		if st := x.writeAt(n%2*2, file, len(content), data); st != 0 {
			x.t.Fatalf("WRITE %d: %d", n, st)
		}
		content = append(content, data...)
	}
	for ; n < changes; n++ {
		if st := x.writeAt(n%2*2, file, n, []byte{byte(n)}); st != 0 {
			x.t.Fatalf("WRITE %d: %d", n, st)
		}
		content[n] = byte(n)
	}
	return content
}

// Three daemons with the key take 255 changes and more than 64 KiB, and refuse the next change
// as a full disk. All of it can still be read, and every node, B too, can say what it holds.
func TestLabLargeThreeDaemons(t *testing.T) {
	x := startLabMounts(t, withReplicaInspect, withLabLarge)
	file := x.create(0, "file")
	content := x.fill(file, 255)
	writeAt := func(m, off int, data []byte) uint32 { return x.writeAt(m, file, off, data) }
	for _, m := range []int{0, 2} {
		if st := writeAt(m, 0, []byte("x")); st != 28 {
			t.Errorf("a change too many at daemon %d: %d", m, st)
		}
		if st, got := x.read(m, file); st != 0 || got != string(content[:4096]) {
			t.Errorf("READ at daemon %d: %d", m, st)
		}
		if a := x.answers(m); !a.nfs.Serving || a.nfs.LogicalBytes != 512<<10 {
			t.Errorf("daemon %d: %+v", m, a.nfs)
		}
	}
	first := ""
	for m := range x.configs {
		got, err := x.inspect(m, "255")
		if err != nil || got.Objects != 2 || got.Bytes != uint64(len(content)) || first != "" && got.Digest != first {
			t.Errorf("daemon %d: %+v, %v; want %s", m, got, err, first)
		}
		first = got.Digest
	}
	for m := range x.configs {
		if strings.Contains(x.logs[m].String(), labOver) {
			t.Errorf("daemon %d ended the run", m)
		}
	}
	var s runtime.MemStats
	runtime.ReadMemStats(&s)
	t.Logf("three daemons: %d MiB of heap in use, %d MiB from the system", s.HeapInuse>>20, s.Sys>>20)
}
