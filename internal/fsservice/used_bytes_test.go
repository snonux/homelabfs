package fsservice

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// wantUsed holds the reported sum against STATFS and against a count of the store.
func wantUsed(f *fixture, when string) {
	f.t.Helper()
	got, known := f.service.UsedBytes()
	totals, err := f.service.applied.Store.VerifyIndex(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	if c := f.ok(fsapi.Command{Operation: fsapi.Statfs}).Capacity; !known || got != c.Bytes-c.BytesFree || got != totals.Bytes.Lo {
		f.t.Fatalf("%s: used %d (%v), statfs %d, counted %d", when, got, known, c.Bytes-c.BytesFree, totals.Bytes.Lo)
	}
}

func TestUsedBytesFollowsEveryCommand(t *testing.T) {
	if n, known := (&Service{}).UsedBytes(); known || n != 0 {
		t.Fatalf("a service that never counted says %d", n)
	}
	f := &fixture{t: t, backend: "os", counter: 20000, base: t.TempDir()}
	setupIn(t, f)
	largeVolume(&f.c)
	f.c.Reclamation = localPolicy(t, f)
	f.start()
	wantUsed(f, "after the start")
	before, _ := f.service.UsedBytes()
	h := f.create(f.c.Storage.Root, "kept").Handle
	f.ok(fsapi.Command{Operation: fsapi.Write, Handle: h, Data: make([]byte, 5000)})
	wantUsed(f, "a write")
	if n, _ := f.service.UsedBytes(); n != before+5000 {
		t.Fatalf("5000 bytes more than %d are %d", before, n)
	}
	f.ok(fsapi.Command{Operation: fsapi.Truncate, Handle: h, Size: 1200})
	wantUsed(f, "a truncate")
	historyWorkload(f, func(name string) { wantUsed(f, name) })
	want, _ := f.service.UsedBytes()

	// A start counts again, also when nothing closed the volume before.
	k := f.killed(false)
	k.start()
	defer func() { _ = k.service.Close() }()
	wantUsed(k, "after a kill")
	if n, _ := k.service.UsedBytes(); n != want {
		t.Fatalf("%d bytes before the kill, %d after it", want, n)
	}
}

// The sum costs no allocation and, without a new frame, not even the store's lock.
func TestUsedBytesIsCheap(t *testing.T) {
	f := setup(t, "sim")
	f.start()
	s := f.service
	if n := testing.AllocsPerRun(100, func() { s.usedAt = 0; s.publishUsed() }); n != 0 {
		t.Fatalf("a publication allocates %v times", n)
	}
	store := s.applied.Store
	s.applied.Store = nil // a use would panic
	s.publishUsed()
	s.applied.Store = store
}
