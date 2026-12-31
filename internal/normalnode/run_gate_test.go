package normalnode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/vfs"
)

type phaseBytes int64

func (b *phaseBytes) RunBytes() int64 { return int64(*b) }
func (b *phaseBytes) Head() *record.SelectedRef {
	return &record.SelectedRef{Slot: record.OrderedSlot{Serial: 7}}
}

// The gate refuses by name what has no room at B, in the view or on the disk, and a
// refusal holds nothing back. What a run holds is not there for what can wait.
func TestRunGateRefusesByName(t *testing.T) {
	g := newGateWorld(t)
	cl, err := g.a.roles.closureFor(g.a.hash)
	if err != nil {
		t.Fatal(err)
	}
	var held phaseBytes
	var space vfs.Space
	gate, err := NewRunGate(RunGateConfig{View: cl.view, Machine: &held, Limits: simLimits, Space: func(context.Context) (vfs.Space, error) { return space, nil }})
	if err != nil {
		t.Fatal(err)
	}
	run := origintxn.RunRequest{Slots: 10, Bytes: 1 << 20, Transaction: true, Partner: true}
	need := uint64(10*sequencer.FramesPerSlot*floorFrameDisk + 1<<20)
	floor := gate.disk.floor()
	space.Free = floor + need
	enter := func(r origintxn.RunRequest, want error) {
		t.Helper()
		ok, err := gate.Enter(r)
		if ok != (want == nil) || !errors.Is(err, want) || !errors.Is(gate.Refused(), want) {
			t.Fatalf("%v, %v, status %v, want %v", ok, err, gate.Refused(), want)
		}
		if want != nil && gate.disk.floor() != floor {
			t.Fatalf("a refused run holds %d back", gate.disk.floor()-floor)
		}
	}
	enter(run, nil)
	if gate.disk.floor() != floor+need || gate.disk.kept() != floor/2+need {
		t.Fatalf("the run holds %d back", gate.disk.floor()-floor)
	}
	gate.Leave(run)
	if gate.disk.floor() != floor {
		t.Fatal("the run's end gives nothing back")
	}
	space.Free--
	enter(run, fsapi.NoSpace)
	space.Free++
	remote := run
	remote.Remote = true
	enter(remote, fsapi.Unsupported)
	tight := func(want uint64) {
		t.Helper()
		if got := gate.tight.Load(); got != want {
			t.Fatalf("with %d bytes at B a start is wanted at %d, not %d", held, got, want)
		}
	}
	tight(0)
	held = phaseMemory - 1<<20 + 1
	enter(run, fsapi.NoSpace)
	tight(7)
	later := true
	gate.c.Later = func() bool { return later } // a start may still give room
	enter(run, fsapi.Unavailable)
	later = false
	enter(run, fsapi.NoSpace)
	held, later = 0, true
	huge := run
	huge.Bytes = phaseMemory + 1
	enter(huge, fsapi.NoSpace) // no start helps
	gate.c.Later, held = nil, phaseMemory-1<<20
	enter(run, nil)
	gate.Leave(run)
	tight(7)
	held = phaseMemory / 2
	enter(run, nil)
	gate.Leave(run)
	tight(0)
	space.Free = 0
	enter(origintxn.RunRequest{Remote: true}, nil) // it writes nothing
	space.Free = floor + need
	if err := cl.view.Close(); err != nil {
		t.Fatal(err)
	}
	enter(run, fsapi.Unavailable)
	for name, c := range map[string]RunGateConfig{"no view": {Machine: &held}, "no machine": {View: cl.view},
		"a domain that the view lacks": {View: cl.view, Machine: &held, Domains: []RunDomain{{Domain: logicalview.Domain{ID: id(1)}, Clean: func(context.Context) error { return nil }}}}} {
		if _, err := NewRunGate(c); !errors.Is(err, fsapi.Invalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A trim of an own stream stops before the oldest certificate that B lacks, and goes on
// once B has it.
func TestTheTrimLeavesWhatBLacks(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	f.leases.mu.Lock() // no pass gets a lease before the stop is there
	n := f.start(t)
	stop, _ := n.repl.order.certificates.Stop(func(record.UUID) record.OriginStream { return deliveryStream(id(2)) })
	stop(map[record.UUID]uint64{id(3): 5})
	f.leases.mu.Unlock()
	if o := waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 }); o.Through != 3 {
		t.Fatalf("trimmed to %d", o.Through)
	}
	if o := morePasses(t, n, 3); o.Trims != 1 {
		t.Fatalf("%d trims beside the stop", o.Trims)
	}
	stop(nil)
	if o := waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 2 }); o.Through != 6 {
		t.Fatalf("trimmed to %d", o.Through)
	}
}

// Each Machine sets the stop of its own streams only.
func TestTwoMachinesStopTheirOwnStreams(t *testing.T) {
	var c CertificateStop
	of := func(epoch uint64) func(record.UUID) record.OriginStream {
		return func(v record.UUID) record.OriginStream { return record.OriginStream{Volume: v, Epoch: epoch} }
	}
	old, release := c.Stop(of(1))
	next, _ := c.Stop(of(2))
	old(map[record.UUID]uint64{id(1): 3, id(2): 4})
	next(map[record.UUID]uint64{id(1): 9})
	old(map[record.UUID]uint64{id(2): 6})
	want := func(when string, first uint64) {
		t.Helper()
		for _, x := range []struct {
			stream record.OriginStream
			from   uint64
		}{{of(1)(id(1)), 0}, {of(1)(id(2)), first}, {of(2)(id(1)), 9}, {of(2)(id(2)), 0}} {
			pins := c.pins(x.stream)
			if len(pins) > 1 || (len(pins) == 1) != (x.from > 0) || len(pins) == 1 && (pins[0].From != x.from || pins[0].Stream != x.stream) {
				t.Errorf("%s, %v: %+v, want %d", when, x.stream, pins, x.from)
			}
		}
	}
	want("both", 6)
	release()
	want("the first one released", 0)
	old(map[record.UUID]uint64{id(1): 1, id(2): 1}) // the End of that authority may still have a word of B
	want("and it speaks again", 0)
}

// Only a frame below the trim, or another one in its place, is gone for good.
func TestACertificateIsGoneOnlyWithProof(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	ref := func(n uint64) record.NormalRef {
		r, err := record.NormalReference(f.frames[n])
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	src := f.src
	j := JournalCertificates{Journal: func(s record.OriginStream) *segment.OriginSource {
		if s != deliveryStream(id(2)) {
			return nil
		}
		return src
	}}
	read := func(r record.NormalRef, want []byte, gone bool) {
		t.Helper()
		if raw, err := j.Certificate(r); !bytes.Equal(raw, want) || (err == nil) != (want != nil) || errors.Is(err, sequencer.ErrCertificateGone) != gone {
			t.Fatalf("frame %d: %d bytes, %v, want gone %v", r.Sequence, len(raw), err, gone)
		}
	}
	first, fifth := ref(1), ref(5)
	read(first, f.frames[1], false)
	other := fifth
	other.SHA256[0]++
	read(other, nil, true)
	later := fifth
	later.Sequence = 40
	read(later, nil, false) // nothing is there yet: that is no proof
	foreign := fifth
	foreign.Stream.Epoch++
	read(foreign, nil, false)
	n := f.start(t)
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	read(first, nil, true)
	read(ref(7), f.frames[7], false)
}

// A second install of one authority gets the same roles of B, and nobody else can make them.
func TestBsRolesAreKeptByAuthority(t *testing.T) {
	w, _ := newCarrierWorld(t, 3, false)
	var kept KeptPartners
	r := admission.Resources{Bytes: 64 << 20, Operations: 4096, OwnerRAM: 64 << 20, Dependencies: 64 << 20}
	b := w.nodes[roleB].launch
	build := func(a record.NormalAuthority, baseline byte) (*KeptPartner, error) {
		return kept.For(memory.Config{Self: b, Authority: a, Baseline: sha256.Sum256([]byte{baseline}),
			Limits: admission.Limits{Global: r, PerPeer: r, PerVolume: r}}, bytes.NewReader(bytes.Repeat([]byte{7}, 16)), func() {})
	}
	one, err := build(w.authority, 1)
	if err != nil || one.Known().Lost {
		t.Fatalf("%+v, %v", one, err)
	}
	again, err := build(w.authority, 1)
	if err != nil || again != one || again.Known().Lost {
		t.Fatalf("the same authority again: %v, lost %v", err, again.Known().Lost)
	}
	if _, err := build(w.authority, 2); !errors.Is(err, origintxn.ErrRole) || one.Known().Lost {
		t.Fatalf("another baseline: %v", err)
	}
	next := w.authority
	next.RegistryRevision++
	if two, err := build(next, 1); err != nil || two == one || two.Known().Lost {
		t.Fatalf("the next authority: %v", err)
	}
	if last, err := build(w.authority, 1); err != nil || last != one {
		t.Fatalf("the first one again: %v", err)
	}
}
