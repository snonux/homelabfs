package sequencer_test

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// pair is the mixed closure with a real B (origintxn.Partners), whose words the test
// carries to A, and with doubles for what A's Machine is handed: the reader of its
// streams, the stop of their trim, and the clock.
type pair struct {
	*mixed
	b        *origintxn.Partner
	partners origintxn.Partners
	told     []origintxn.OrderKnown // what a B said on its own
	made     byte
	count    int // of writes
	now      time.Time
	stop     map[record.UUID]uint64
	reads    int
	lost     bool // A's older certificates cannot be read
	full     *fullable
}

// fullable is A's stream that can have no room for a grant.
type fullable struct {
	*roomLedger
	full bool
}

func (l *fullable) Admits([]byte) error {
	if l.full {
		return segment.ErrNoRoom
	}
	return nil
}

func (p *pair) Certificate(ref record.NormalRef) ([]byte, error) {
	p.reads++
	raw, ok := p.frames.Frame(ref)
	if p.lost || !ok {
		return nil, fsapi.IO
	}
	return raw, nil
}

func newPair(t *testing.T) *pair {
	t.Helper()
	p := &pair{now: time.Unix(1000, 0), full: &fullable{}}
	p.mixed = newMixedWith(t, func(m *sequencer.Machine, ledgers map[record.UUID]sequencer.Ledger) error {
		return m.AllowRunsWith(t, sequencer.RunInputs{Ledgers: ledgers, Certificates: p, Now: func() time.Time { return p.now },
			Stop: func(first map[record.UUID]uint64) { p.stop = first }})
	}, p.full)
	p.real = map[record.Launch]*memory.Recipient{}
	order, err := memory.NewOneOrder(launchA, p.authority, p.config(launchA).Baseline, p.machine.Last)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.mem[launchA].Share(order, p.config(launchA).Baseline); err != nil {
		t.Fatal(err)
	}
	c := p.config(launchA)
	c.OneOrder = order
	if p.real[launchA], err = memory.New(c); err != nil {
		t.Fatal(err)
	}
	p.makeB()
	return p
}

func (p *pair) config(l record.Launch) memory.Config {
	r := admission.Resources{Bytes: 64 << 20, Operations: 4096, OwnerRAM: 64 << 20, Dependencies: 64 << 20}
	return memory.Config{Self: l, Authority: p.authority, Baseline: sha256.Sum256([]byte("baseline")), Limits: admission.Limits{Global: r, PerPeer: r, PerVolume: r}, Stream: mStream{p.fixture, l}}
}

// makeB builds B, again under the same launch if there was one.
func (p *pair) makeB() {
	p.t.Helper()
	p.made++
	var err error
	if p.b, err = p.partners.New(origintxn.NewStreams(launchB, p.journal), p.config(launchB), bytes.NewReader(bytes.Repeat([]byte{p.made}, 16)),
		func(k origintxn.OrderKnown) { p.told = append(p.told, k) }); err != nil {
		p.t.Fatal(err)
	}
	p.real[launchB], p.mem[launchB], p.learn = p.b.Writes(), p.b.Phases(), p.b.Learn
}

func (p *pair) says(k origintxn.OrderKnown) {
	p.t.Helper()
	if err := p.machine.PartnerSays(k); err != nil {
		p.t.Fatal(err)
	}
}

func (p *pair) word() { p.t.Helper(); p.says(p.b.Known()) }

// write is one write with an identity of its own.
func (p *pair) write(from record.Launch) {
	p.t.Helper()
	p.count++
	claim := uid(0)
	claim[0], claim[1], claim[2] = 0xc0, byte(p.count>>8), byte(p.count)
	wire := record.Request{Operation: claim, Origin: p.stream(from.Node), Credentials: record.Credentials{UID: owner.UID, GID: owner.GID, Groups: owner.Groups},
		Document: record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, ID: record.RequestID{Session: p.session, Number: uint64(p.count)}, NamespaceVolume: volume, View: uid(41)}}}
	c := truncate(int64(p.count))
	c.Mount = volume
	if err := p.machine.Submit(sequencer.Request{Wire: wire, Launch: from, Command: c, Cred: owner}); err != nil {
		p.t.Fatal(err)
	}
}

// writes makes n slots whose M is A.
func (p *pair) writes(n int) {
	p.t.Helper()
	for range n {
		p.write(launchO1)
		if e := p.stepStrict(); e.Kind != sequencer.Granted {
			p.t.Fatalf("a write of another node: %+v", e)
		}
	}
}

// catchUp gives B parts until A has none, and returns their lengths.
func (p *pair) catchUp() (parts []int) {
	p.t.Helper()
	for {
		part, err := p.machine.NextPart()
		if err != nil {
			p.t.Fatal(err)
		}
		if len(part) == 0 {
			return parts
		}
		if err := p.b.Learn(part); err != nil {
			p.t.Fatal(err)
		}
		p.word()
		parts = append(parts, len(part))
	}
}

// own is a write of A's, whose M is B: OK, or the code by which A refuses it.
func (p *pair) own() fsapi.Errno {
	p.t.Helper()
	p.write(launchA)
	e := p.stepStrict()
	switch e.Kind {
	case sequencer.Granted:
		return fsapi.OK
	case sequencer.Denied:
		return e.Code
	}
	p.t.Fatalf("a write of A's: %+v", e)
	return 0
}

// run asks for a run and says whether it began.
func (p *pair) run(want error) {
	p.t.Helper()
	if err := p.machine.RunsBlocked(); !errors.Is(err, want) || (err == nil) != (want == nil) {
		p.t.Fatalf("runs are blocked by %v, want %v", err, want)
	}
	if want == nil {
		n := len(p.chain())
		p.setup(launchA) // M is B
		p.settleStrict()
		if len(p.chain()) == n {
			p.t.Fatal("no phase slot")
		}
		return
	}
	turn, err := p.machine.SubmitRun(origintxn.RunRequest{Origin: launchO1, Volume: volume, Operations: []record.UUID{uid(91)}, Slots: 1})
	if err != nil {
		return
	}
	if e := p.stepStrict(); e.Kind != sequencer.Denied || turn.State() != origintxn.TurnRefused {
		p.t.Fatalf("a run began: %+v", e)
	}
}

func (p *pair) replies() (codes []uint16) {
	for _, m := range p.net.sent {
		if m.kind == "reply" {
			codes = append(codes, uint16(m.reply.State)<<8|m.reply.Code)
		}
	}
	return codes
}

const (
	busy        = 6 << 8
	unavailable = 2<<8 | uint16(fsapi.Unavailable)
)

// firstOf is where the trim must stop for a row that begins behind serial from.
func (p *pair) requireStop(from int) {
	p.t.Helper()
	want := map[record.UUID]uint64{}
	for _, c := range p.chain()[from:] {
		at := c.selected.Certificate
		if first, ok := want[at.Stream.Volume]; !ok || at.Sequence < first {
			want[at.Stream.Volume] = at.Sequence
		}
	}
	for v, first := range want {
		if at, ok := p.stop[v]; !ok || at > first {
			p.t.Fatalf("the trim may go to %d of %s, B lacks %d", at, v, first)
		}
	}
	if len(want) != len(p.stop) {
		p.t.Fatalf("the trim stops at %v, want %v", p.stop, want)
	}
}

// B owes an answer for more and more slots, with its word or before it. Others go on
// writing, A keeps less than maxUnseen certificates in RAM, no run begins, and A refuses
// its own writes before their grant. Once B answers, all of it works again.
func TestBOwesAnAnswer(t *testing.T) {
	for _, late := range []bool{false, true} {
		for _, n := range []int{1, sequencer.PartSlots, sequencer.MaxUnseen - 1, sequencer.MaxUnseen, sequencer.MaxUnseen + sequencer.PartSlots + 5} {
			t.Run(fmt.Sprintf("late word %v, %d slots", late, n), func(t *testing.T) {
				t.Parallel()
				p := newPair(t)
				blocked, own := error(nil), fsapi.OK
				if !late {
					p.word()
				}
				p.writes(n)
				switch {
				case late:
					blocked, own = sequencer.ErrPartner, fsapi.Unavailable
				case n >= sequencer.MaxUnseen:
					blocked, own = sequencer.ErrSilent, fsapi.Unavailable
				}
				if tail, parts := p.machine.InRAM(); tail >= sequencer.MaxUnseen || tail+parts*sequencer.PartSlots != n || p.reads != 0 {
					t.Fatalf("%d certificates and %d parts of %d slots", tail, parts, n)
				}
				if due := p.machine.Due(); due != (!late && n >= sequencer.PartSlots) {
					t.Fatalf("due %v", due)
				}
				p.requireStop(0)
				if blocked != nil {
					p.run(blocked)
					if got := p.own(); got != own {
						t.Fatalf("A's own write: %v", got)
					}
					if late {
						p.word()
					}
					parts := p.catchUp()
					for _, part := range parts {
						if part > sequencer.MaxUnseen {
							t.Fatalf("parts %v", parts)
						}
					}
					p.requireStop(n)
					if p.reads > n {
						t.Fatalf("%d certificates read back for %d slots", p.reads, n)
					}
				}
				if got := p.own(); got != fsapi.OK { // B takes it, with what A gives it
					t.Fatalf("A's own write: %v", got)
				}
				p.run(nil)
				p.writes(3)
			})
		}
	}
}

// An answer that is lost, comes twice or late, or names a slot inside a part that is no
// longer in RAM never makes A forget what B lacks.
func TestAnswersOfBMayBeLostTwiceOrLate(t *testing.T) {
	p := newPair(t)
	p.word()
	p.writes(200)
	part, err := p.machine.NextPart()
	if err != nil || len(part) != 200 {
		t.Fatal(len(part), err)
	}
	if err := p.b.Learn(part[:50]); err != nil {
		t.Fatal(err)
	}
	inside := p.b.Known()
	p.writes(sequencer.MaxUnseen)
	p.says(inside) // for A slot 50 lies inside a part now
	if tail, parts := p.machine.InRAM(); tail+parts*sequencer.PartSlots != 200+sequencer.MaxUnseen {
		t.Fatalf("an answer from inside a part left %d and %d parts", tail, parts)
	}
	for range 2 { // the first answer is lost
		if part, err = p.machine.NextPart(); err != nil {
			t.Fatal(err)
		}
		if err := p.b.Learn(part); err != nil {
			t.Fatal(err)
		}
	}
	first := p.b.Known()
	p.says(first)
	p.catchUp()
	p.writes(4)
	for _, late := range []origintxn.OrderKnown{inside, first, first} {
		p.says(late)
	}
	if tail, _ := p.machine.InRAM(); tail != 4 {
		t.Fatalf("%d certificates after late answers", tail)
	}
	if got := p.own(); got != fsapi.OK {
		t.Fatal(got)
	}
	p.run(nil)
}

// Only the installed B, for this authority, and not about slots that A never gave out.
func TestWhoseWordItIs(t *testing.T) {
	p := newPair(t)
	p.writes(2)
	last := *p.machine.Last()
	last.Slot.Serial++
	for name, change := range map[string]func(*origintxn.OrderKnown){
		"another launch":    func(k *origintxn.OrderKnown) { k.Launch.Incarnation[0] ^= 1 },
		"A":                 func(k *origintxn.OrderKnown) { k.Launch = launchA },
		"another authority": func(k *origintxn.OrderKnown) { k.Authority[0] ^= 1 },
		"no order":          func(k *origintxn.OrderKnown) { k.Order = record.UUID{} },
		"a later slot":      func(k *origintxn.OrderKnown) { k.Last = &last },
	} {
		k := p.b.Known()
		change(&k)
		if err := p.machine.PartnerSays(k); err == nil || !errors.Is(p.machine.RunsBlocked(), sequencer.ErrPartner) {
			t.Errorf("%s: %v", name, err)
		}
	}
	p.word()
	p.run(nil)
}

// B's order made again under the same launch is lost, whatever B or A still know: B says so
// at once and proves nothing. Runs and A's own writes stay off, others go on.
func TestBMakesItsOrderAgain(t *testing.T) {
	for _, n := range []int{0, 1, sequencer.MaxUnseen + 7} {
		for _, honest := range []bool{true, false} { // or it hides that it is lost
			t.Run(fmt.Sprintf("%d slots, honest %v", n, honest), func(t *testing.T) {
				t.Parallel()
				p := newPair(t)
				p.word()
				p.writes(n)
				p.makeB()
				if len(p.told) != 1 || !p.told[0].Lost {
					t.Fatalf("B told A %+v", p.told)
				}
				k := p.told[0]
				k.Lost = honest
				p.says(k)
				p.run(sequencer.ErrLost)
				if got := p.own(); got != fsapi.Unavailable {
					t.Fatalf("a slot for a B that is lost: %v", got)
				}
				if part, err := p.machine.NextPart(); len(part) != 0 || err != nil || len(p.stop) != 0 || p.machine.Due() {
					t.Fatalf("%d certificates, %v; the trim stops at %v", len(part), err, p.stop)
				}
				p.writes(3)
				if frames, err := p.b.Phases().Seal(); !errors.Is(err, origintxn.ErrLost) || frames != nil {
					t.Fatalf("%d frames, %v", len(frames), err)
				}
			})
		}
	}
}

// B is lost while a run of A's has the closure. Without a grant it is taken back, and
// others go on. After one its slot ends by name: the engine fails with it, all that is or
// comes behind gets an answer at once, and nothing more is granted.
func TestBIsLostInARun(t *testing.T) {
	for after := range 12 {
		t.Run(fmt.Sprintf("%d messages", after), func(t *testing.T) {
			p := newPair(t)
			p.word()
			p.setup(launchA)
			left := after
			p.intercept = func(origintxn.Message) bool { left--; return left < 0 }
			if _, err := p.advance(); err != nil {
				t.Fatal(err)
			}
			slots := len(p.chain())
			p.write(launchO1)
			p.submitBarrier(launchO2, 3)
			queued, err := p.machine.SubmitRun(origintxn.RunRequest{Origin: launchO1, Volume: volume, Operations: []record.UUID{uid(91)}, Slots: 1})
			if err != nil {
				t.Fatal(err)
			}
			p.b.Phases().Lose()
			p.says(p.told[0])
			if slots == 0 {
				t.Fatal("no grant went out")
			}
			if err := p.machine.Stuck(); !errors.Is(err, sequencer.ErrLost) {
				t.Fatal(err)
			}
			for range 3 {
				if e, err := p.advance(); err != nil || e.Kind != sequencer.Denied && e.Kind != sequencer.Waiting {
					t.Fatalf("%+v, %v", e, err)
				}
			}
			if err := p.seq.Err(); !errors.Is(err, sequencer.ErrLost) {
				t.Fatalf("the engine: %v", err)
			}
			if got := p.replies(); len(got) != 1 || got[0] != unavailable || len(p.net.dones) != 1 || p.net.dones[0].done.Code != fsapi.Unavailable || queued.State() != origintxn.TurnRefused {
				t.Fatalf("replies %v, barriers %+v, state %v", got, p.net.dones, queued.State())
			}
			p.write(launchO1)
			p.step(sequencer.Denied)
			p.step(sequencer.Waiting)
			if err := p.machine.SubmitBarrier(sequencer.BarrierRequest{Operation: uid(120), Origin: p.stream(launchO1.Node), Launch: launchO1, Scope: sequencer.FileSync}); !errors.Is(err, sequencer.ErrLost) {
				t.Fatalf("a barrier: %v", err)
			}
			if _, err := p.machine.SubmitRun(origintxn.RunRequest{Origin: launchO1, Volume: volume, Operations: []record.UUID{uid(92)}, Slots: 1}); !errors.Is(err, sequencer.ErrLost) {
				t.Fatalf("a run: %v", err)
			}
			if len(p.chain()) != slots {
				t.Fatal("a grant after the loss")
			}
		})
	}
}

// A first run: taken back without a grant, but not one with a decided COMMIT, whether it
// has its turn or not.
func TestBIsLostBeforeTheFirstRun(t *testing.T) {
	for _, decided := range []bool{false, true} {
		for _, turned := range []bool{false, true} {
			p := newPair(t)
			turn := p.first(decided)
			if turned {
				p.word()
				p.step(sequencer.RunStarted)
			} else {
				p.step(sequencer.Waiting)
			}
			p.write(launchO1)
			p.b.Phases().Lose()
			p.says(p.told[0])
			if !decided {
				if turn.State() != origintxn.TurnRefused {
					t.Fatalf("turned %v: state %v", turned, turn.State())
				}
				p.settleStrict()
				if len(p.chain()) != 1 {
					t.Fatal("the write behind it did not go on")
				}
				continue
			}
			p.step(sequencer.Denied)
			p.step(sequencer.Waiting)
			if got := p.replies(); len(got) != 1 || got[0] != unavailable || turn.State() == origintxn.TurnRefused {
				t.Fatalf("turned %v: replies %v, state %v", turned, got, turn.State())
			}
		}
	}
}

// An ordinary slot is open at a B whose phase role is lost. What is behind it is refused
// by name; the slot itself still ends if B's ordinary role has it.
func TestBIsLostBesideAnOrdinarySlot(t *testing.T) {
	p := newPair(t)
	p.word()
	p.write(launchA)
	p.step(sequencer.Granted)
	p.write(launchO1)
	p.b.Phases().Lose()
	p.says(p.told[0])
	p.step(sequencer.Denied)
	p.step(sequencer.Waiting)
	if !errors.Is(p.machine.Stuck(), sequencer.ErrLost) {
		t.Fatal("not stuck")
	}
	p.origin(launchA).complete(true)
	if err := p.machine.Stuck(); err != nil {
		t.Fatal(err)
	}
	p.writes(2)
	if got := p.own(); got != fsapi.Unavailable {
		t.Fatal(got)
	}
}

// The reader says that a certificate is gone: only that is for good.
func TestACertificateIsGone(t *testing.T) {
	p := newPair(t)
	p.word()
	p.writes(sequencer.MaxUnseen)
	p.machine.ReadFrom(gone{})
	if _, err := p.machine.NextPart(); !errors.Is(err, sequencer.ErrUnread) {
		t.Fatal(err)
	}
	p.run(sequencer.ErrUnread)
	if got := p.own(); got != fsapi.Unavailable || len(p.stop) != 0 {
		t.Fatalf("%v; the trim stops at %v", got, p.stop)
	}
	p.writes(1)
}

type gone struct{}

func (gone) Certificate(record.NormalRef) ([]byte, error) {
	return nil, fmt.Errorf("below the trim: %w", sequencer.ErrCertificateGone)
}

// A write whose candidate is staged finds no room at its install. It gets its answer after
// 5 s like any other, B is asked meanwhile, and nothing of it is left in the view.
func TestAStagedWriteWithoutRoomIsAnswered(t *testing.T) {
	p := newPair(t)
	p.word()
	p.writes(3)
	p.ledgers[volume].next = func() error { return segment.ErrNoRoom }
	p.write(launchO1)
	p.write(launchO2)
	for range 2 {
		if _, err := p.machine.Step(t.Context()); !errors.Is(err, segment.ErrNoRoom) {
			t.Fatal(err)
		}
	}
	if !p.machine.Due() {
		t.Fatal("B is not asked")
	}
	p.overdue(false)
	p.now = p.now.Add(sequencer.HolderWait)
	p.overdue(true)
	if got := p.replies(); len(got) != 2 || got[0] != busy || got[1] != unavailable {
		t.Fatalf("replies %v", got)
	}
	p.run(sequencer.ErrGivenUp)
	p.ledgers[volume].next = nil
	p.writes(2)
}

// The same with the real view: it is free for the next write afterwards.
func TestTheViewIsFreeAfterAStagedWriteWasRefused(t *testing.T) {
	f := newFixture(t)
	source := &blindSource{full: true}
	f.shared = newAllocator(t, f, source)
	f.rebuildMachine(f.shared)
	now := time.Unix(1, 0)
	if err := f.machine.AllowRunsWith(t, sequencer.RunInputs{Certificates: gone{}, Stop: func(map[record.UUID]uint64) {}, Now: func() time.Time { return now }}); err != nil {
		t.Fatal(err)
	}
	write := fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3}
	f.submit(launchO1, 1, write)
	if _, err := f.machine.Step(t.Context()); !errors.Is(err, segment.ErrNoRoom) {
		t.Fatal(err)
	}
	now = now.Add(sequencer.HolderWait)
	if did, err := f.machine.AnswerOverdue(t.Context()); err != nil || !did {
		t.Fatal(did, err)
	}
	source.full = false
	f.submit(launchO1, 2, write)
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(true)
}

// B is lost while a write of A's is staged and has no room: it is refused, not granted.
func TestAStagedWriteIsNotGrantedToALostB(t *testing.T) {
	p := newPair(t)
	p.word()
	p.ledgers[volume].next = func() error { return segment.ErrNoRoom }
	p.write(launchA)
	if _, err := p.machine.Step(t.Context()); !errors.Is(err, segment.ErrNoRoom) {
		t.Fatal(err)
	}
	p.b.Phases().Lose()
	p.says(p.told[0])
	p.ledgers[volume].next = nil
	p.step(sequencer.Denied)
	if got := p.replies(); len(got) != 1 || got[0] != unavailable || len(p.chain()) != 0 {
		t.Fatalf("replies %v, %d slots", got, len(p.chain()))
	}
	p.writes(1)
}

// A run that found no room makes B due, until B's next answer and no longer.
func TestARunWithoutRoomAsksBOnce(t *testing.T) {
	p := newPair(t)
	p.word()
	p.writes(3)
	p.ledgers[second].room = 0
	if _, err := p.machine.SubmitRun(origintxn.RunRequest{Origin: launchO1, Volume: second, Operations: []record.UUID{uid(91)}, Slots: 1}); err != nil {
		t.Fatal(err)
	}
	p.step(sequencer.Denied)
	if !p.machine.Due() {
		t.Fatal("B is not asked")
	}
	p.catchUp()
	p.writes(1)
	if p.machine.Due() {
		t.Fatal("B is asked again after its answer")
	}
}

// A slot is open whose copy the old B had: nothing can close it, and A says so.
func TestBMakesItsOrderAgainBesideAnOpenSlot(t *testing.T) {
	p := newPair(t)
	p.word()
	p.write(launchA)
	p.step(sequencer.Granted)
	o := p.origin(launchA)
	o.stage()
	if _, err := o.tryAccept(1, o.grant); err != nil {
		t.Fatal(err)
	}
	p.word() // of the same order: B says nothing about its last slot now
	if err := p.machine.RunsBlocked(); err != nil {
		t.Fatal(err)
	}
	p.makeB()
	p.word()
	if err := p.machine.RunsBlocked(); !errors.Is(err, sequencer.ErrLost) {
		t.Fatal(err)
	}
}

// The first word comes from an order that was made again before it: A had a slot of its
// own at the old one.
func TestTheFirstWordOfAnOrderMadeAgain(t *testing.T) {
	p := newPair(t)
	if got := p.own(); got != fsapi.OK { // the first slot needs no certificate
		t.Fatal(got)
	}
	p.makeB()
	k := p.b.Known()
	k.Lost = false // it does not even say so: A was told nothing of the old one
	p.says(k)
	p.run(sequencer.ErrLost)
}

// What A reads back must be what it wrote: neither the certificate of another slot nor
// another one for the same slot with the same predecessor.
func TestAReadsBackOnlyItsOwnCertificates(t *testing.T) {
	for name, forge := range map[string]func(*pair, []placed) []byte{
		"another slot": func(p *pair, chain []placed) []byte {
			raw, _ := p.frames.Frame(chain[6].selected.Certificate)
			return raw
		},
		"another certificate": func(p *pair, chain []placed) []byte {
			raw, _ := p.frames.Frame(chain[5].selected.Certificate)
			rec, err := record.DecodeNormal(raw)
			if err != nil {
				p.t.Fatal(err)
			}
			rec.Operation[0] ^= 1
			if raw, err = record.EncodeNormal(rec); err != nil {
				p.t.Fatal(err)
			}
			return raw
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPair(t)
			p.word()
			p.writes(sequencer.MaxUnseen)
			chain := p.chain()
			p.machine.ReadFrom(forged{p, chain[5].selected.Certificate, forge(p, chain)})
			if part, err := p.machine.NextPart(); !errors.Is(err, sequencer.ErrUnread) || part != nil {
				t.Fatalf("%d certificates, %v", len(part), err)
			}
			p.run(sequencer.ErrUnread)
			p.writes(1)
		})
	}
}

type forged struct {
	p   *pair
	at  record.NormalRef
	raw []byte
}

func (f forged) Certificate(ref record.NormalRef) ([]byte, error) {
	if ref == f.at {
		return f.raw, nil
	}
	return f.p.Certificate(ref)
}

// first submits a successor's first run to a Machine without B's word.
func (p *pair) first(decided bool) origintxn.Turn {
	p.t.Helper()
	turn, err := p.machine.SubmitRun(origintxn.RunRequest{Origin: launchA, Volume: volume, Operations: []record.UUID{uid(90)}, Slots: 1, First: true, Decided: decided, Committed: []record.TxnID{{Request: record.RequestID{Session: p.session, Number: 7}}}})
	if err != nil {
		p.t.Fatal(err)
	}
	return turn
}

func (p *pair) overdue(want bool) {
	p.t.Helper()
	if did, err := p.machine.AnswerOverdue(p.t.Context()); err != nil || did != want {
		p.t.Fatalf("answered %v, want %v: %v", did, want, err)
	}
}

// Without B's word a successor's first run waits 5 s and is taken back. Writes go on, and
// a word that comes later starts no run: the old sessions would not be before it.
func TestAFirstRunWithoutTheWordIsTakenBack(t *testing.T) {
	p := newPair(t)
	turn := p.first(false)
	p.write(launchO1)
	p.submitBarrier(launchO2, 2)
	p.overdue(false) // no step saw it wait yet
	p.step(sequencer.Waiting)
	p.now = p.now.Add(sequencer.HolderWait - 1)
	p.step(sequencer.Waiting)
	p.overdue(false)
	p.now = p.now.Add(1)
	p.overdue(true)
	if turn.State() != origintxn.TurnRefused || len(p.replies()) != 0 {
		t.Fatalf("state %v, replies %v", turn.State(), p.replies())
	}
	p.overdue(false)
	p.settleStrict()
	if len(p.chain()) != 1 || len(p.net.dones) != 1 {
		t.Fatalf("%d slots, %d barriers", len(p.chain()), len(p.net.dones))
	}
	p.word()
	p.run(sequencer.ErrTaken)
	p.requireStop(0) // only runs are off: B still gets what it lacks
	p.writes(2)
	p.catchUp()
	if got := p.own(); got != fsapi.OK || len(p.stop) != 0 {
		t.Fatalf("A's own write: %v; the trim stops at %v", got, p.stop)
	}
	p.run(sequencer.ErrTaken)
	if _, err := p.machine.SubmitRun(origintxn.RunRequest{Origin: launchO1, Volume: volume, Operations: []record.UUID{uid(92)}, Slots: 1}); !errors.Is(err, sequencer.ErrTaken) {
		t.Fatalf("a later run: %v", err)
	}
}

// With a decided COMMIT that has no protected result nothing goes before the first run,
// and nobody waits for it: each request is refused by name at once. It is never taken
// back, and starts when the word comes, however late.
func TestADecidedCommitWaitsForTheWord(t *testing.T) {
	p := newPair(t)
	unix, err := fsservice.NewUnixPermissions(uid(41))
	if err != nil {
		t.Fatal(err)
	}
	reads, err := sequencer.NewReadServer(sequencer.ReadConfig{Authority: p.authority, View: p.view, Observer: p.planner, PermissionView: uid(41), Permissions: unix, History: p.net, Unfinished: p.machine.Unfinished})
	if err != nil {
		t.Fatal(err)
	}
	read := func() error {
		_, err := reads.Serve(t.Context(), p.readRequest(record.ReadRequest{Kind: readGetattr, Object: file}))
		return err
	}
	if err := read(); !errors.Is(err, sequencer.ErrNoPublishedCut) {
		t.Fatalf("a read before it: %v", err)
	}
	turn := p.first(true)
	refused := func(why string) {
		t.Helper()
		var u *sequencer.Unfinished
		if err := p.machine.Unfinished(); !errors.As(err, &u) || !errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), why) || !strings.Contains(err.Error(), launchB.Node.String()) ||
			!strings.Contains(err.Error(), "since 1970-01-01T00:16:40Z") || !strings.Contains(err.Error(), "transaction 7 of session") || !strings.Contains(err.Error(), "an operator must install a new authority") {
			t.Fatalf("the status: %v", err)
		}
		if err := read(); !errors.As(err, &u) {
			t.Fatalf("a read: %v", err)
		}
	}
	refused("WAITING(order-word)")
	for round := range 3 {
		p.write(launchO1)
		p.write(launchA)
		p.step(sequencer.Denied)
		p.step(sequencer.Denied)
		p.step(sequencer.Waiting)
		if got := p.replies(); len(got) != 2+2*round || got[2*round] != unavailable || got[2*round+1] != unavailable {
			t.Fatalf("replies %v", got)
		}
		if err := p.machine.SubmitBarrier(sequencer.BarrierRequest{Operation: uid(120), Origin: p.stream(launchO1.Node), Launch: launchO1, Scope: sequencer.FileSync}); !errors.Is(err, fsapi.Unavailable) {
			t.Fatalf("a barrier: %v", err)
		}
		if _, err := p.machine.SubmitRun(origintxn.RunRequest{Origin: launchO1, Volume: volume, Operations: []record.UUID{uid(91)}, Slots: 1}); !errors.Is(err, sequencer.ErrPartner) {
			t.Fatalf("a run: %v", err)
		}
		p.now = p.now.Add(time.Hour)
		p.overdue(false)
	}
	if denied, err := p.machine.DenyWaiting(t.Context()); denied || err != nil || turn.State() != origintxn.TurnQueued {
		t.Fatalf("denied %v, %v, state %v", denied, err, turn.State())
	}
	p.word()
	p.step(sequencer.RunStarted)
	if turn.State() != origintxn.TurnHeld {
		t.Fatal("the first run did not begin")
	}
	refused("WAITING(resume)")
	if err := turn.End(nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(p.machine.Unfinished()); err != nil {
		t.Fatalf("after the run: %v", err)
	}
	if err := read(); !errors.Is(err, sequencer.ErrNoPublishedCut) {
		t.Fatalf("a read after it: %v", err)
	}
}

// A first run with the word that finds no room stays, and those behind it get an answer.
func TestNobodyWaitsBehindAFirstRunWithoutRoom(t *testing.T) {
	p := newPair(t)
	p.word()
	p.ledgers[second].room = 0
	turn := p.first(false)
	p.write(launchO1)
	p.step(sequencer.Waiting)
	p.now = p.now.Add(sequencer.HolderWait)
	p.overdue(true)
	if got := p.replies(); len(got) != 1 || got[0] != unavailable || turn.State() != origintxn.TurnQueued {
		t.Fatalf("replies %v, state %v", got, turn.State())
	}
	p.overdue(false)
	p.ledgers[second].room = 1 << 30
	p.step(sequencer.RunStarted)
}

// The decision on C3: with A's stream full, a B that owes too much ends the runs at once,
// one that owes little after 5 s, and one that owes nothing never. The trim goes on, each
// write gets an answer, and none waits a second time until one gets its grant.
func TestAFullStreamAnswersEverybody(t *testing.T) {
	for _, n := range []int{0, 3, sequencer.MaxUnseen} {
		for _, word := range []bool{true, false} {
			t.Run(fmt.Sprintf("B owes %d, word %v", n, word), func(t *testing.T) {
				t.Parallel()
				p := newPair(t)
				if word {
					p.word()
				}
				p.writes(n)
				p.full.full = true
				p.write(launchO1)
				p.write(launchO2)
				p.submitBarrier(launchO1, 3)
				p.step(sequencer.Waiting)
				if gone := errors.Is(p.machine.RunsBlocked(), sequencer.ErrGivenUp); gone != (n >= sequencer.MaxUnseen) || gone && len(p.stop) != 0 {
					t.Fatalf("given up %v, the trim stops at %v", gone, p.stop)
				}
				if due := p.machine.Due(); due != (word && n == 3) {
					t.Fatalf("due %v", due)
				}
				p.now = p.now.Add(sequencer.HolderWait - 1)
				p.step(sequencer.Waiting)
				p.overdue(false)
				p.now = p.now.Add(1)
				p.overdue(true)
				if got := p.replies(); len(got) != 2 || got[0] != busy || got[1] != unavailable {
					t.Fatalf("replies %v", got)
				}
				want := error(nil)
				if n > 0 {
					want = sequencer.ErrGivenUp
				} else if !word {
					want = sequencer.ErrPartner
				}
				if err := p.machine.RunsBlocked(); !errors.Is(err, want) || len(p.stop) != 0 {
					t.Fatalf("blocked by %v, want %v; the trim stops at %v", err, want, p.stop)
				}
				p.settleStrict() // the barrier
				if len(p.net.dones) != 1 {
					t.Fatal("the barrier has no answer")
				}
				p.write(launchO1) // tried once, refused at once
				p.step(sequencer.Waiting)
				p.overdue(true)
				if got := p.replies(); len(got) != 3 || got[2] != busy {
					t.Fatalf("replies %v", got)
				}
				p.full.full = false
				p.writes(2)
				p.full.full = true
				p.write(launchO1) // after a grant the time counts again
				p.step(sequencer.Waiting)
				p.overdue(false)
				p.full.full = false
				p.settleStrict()
				if n > 0 {
					p.word()
					p.run(sequencer.ErrGivenUp)
					if got := p.own(); got != fsapi.Unavailable {
						t.Fatalf("A's own write: %v", got)
					}
				}
			})
		}
	}
}

// With runs disabled nothing of this acts: a write without room waits for ever, as before.
func TestNothingIsOverdueWithRunsDisabled(t *testing.T) {
	x := newMixed(t)
	x.rebuildMachine(fullLedger{x.ledgers[volume]})
	x.write(launchO1, 1)
	for range 3 {
		x.step(sequencer.Waiting)
		if did, err := x.machine.AnswerOverdue(t.Context()); did || err != nil {
			t.Fatal(did, err)
		}
	}
	if x.machine.Due() || x.machine.RunsBlocked() != nil || x.net.count("reply") != 0 {
		t.Fatal("something acts")
	}
	if part, err := x.machine.NextPart(); part != nil || err != nil {
		t.Fatal(len(part), err)
	}
	if err := x.machine.PartnerSays(origintxn.OrderKnown{}); err == nil {
		t.Fatal("a word without runs")
	}
}

// Runs need all of their inputs.
func TestRunsNeedTheirInputs(t *testing.T) {
	for name, drop := range map[string]func(*sequencer.RunInputs){
		"reader": func(in *sequencer.RunInputs) { in.Certificates = nil },
		"stop":   func(in *sequencer.RunInputs) { in.Stop = nil },
		"clock":  func(in *sequencer.RunInputs) { in.Now = nil },
	} {
		newMixedWith(t, func(m *sequencer.Machine, ledgers map[record.UUID]sequencer.Ledger) error {
			in := sequencer.RunInputs{Ledgers: ledgers, Certificates: &pair{}, Stop: func(map[record.UUID]uint64) {}, Now: time.Now}
			drop(&in)
			if err := m.AllowRunsWith(t, in); err == nil {
				t.Errorf("runs without a %s", name)
			}
			return m.AllowRuns(t, ledgers, 0)
		})
	}
}

// Between A's selection and Protect B may name that slot, but only with A's certificate.
func TestAWordWithAnotherCertificateOfTheOpenSlot(t *testing.T) {
	p := newPair(t)
	p.write(launchA)
	p.step(sequencer.Granted)
	o := p.origin(launchA)
	o.stage()
	if err := p.machine.Choose(t.Context(), o.choose(true)); err != nil {
		t.Fatal(err)
	}
	o.protect()
	k := p.b.Known()
	last := *k.Last
	last.Certificate.SHA256[0]++
	k.Last = &last
	if err := p.machine.PartnerSays(k); !errors.Is(err, fsapi.Invalid) {
		t.Fatal(err)
	}
	p.word()
}

// B is lost beside an ordinary slot of A's: what B needs for it stays until the slot ends,
// in RAM and in A's stream, and goes then.
func TestTheRowStaysForTheOpenSlotOfALostB(t *testing.T) {
	p := newPair(t)
	p.word()
	p.writes(3)
	p.write(launchA)
	p.step(sequencer.Granted)
	p.b.Phases().Lose()
	before := maps.Clone(p.stop)
	p.says(p.told[0])
	p.says(p.told[0])
	if len(before) == 0 || !maps.Equal(before, p.stop) {
		t.Fatalf("the trim stopped at %v, and now at %v", before, p.stop)
	}
	if n, _ := p.machine.InRAM(); n != 3 || p.machine.Due() {
		t.Fatalf("%d certificates, due %v", n, p.machine.Due())
	}
	p.origin(launchA).complete(true)
	if n, _ := p.machine.InRAM(); n != 0 || len(p.stop) != 0 {
		t.Fatalf("%d certificates; the trim stops at %v", n, p.stop)
	}
	p.writes(2)
	if n, _ := p.machine.InRAM(); n != 0 || len(p.stop) != 0 {
		t.Fatalf("for nobody: %d certificates; the trim stops at %v", n, p.stop)
	}
}

// A run of another node's with later work of A's own is taken back if B is lost before
// its first grant, and one that still waits for its turn is refused.
func TestARunWithLaterWorkOfALostB(t *testing.T) {
	for _, held := range []bool{true, false} {
		p := newPair(t)
		p.word()
		p.gate.wait = true
		if !held {
			p.write(launchO1)
			p.step(sequencer.Granted)
		}
		turn, err := p.machine.SubmitRun(origintxn.RunRequest{Origin: launchO1, Volume: volume, Operations: []record.UUID{uid(91)}, Slots: 1, Partner: true})
		if err != nil {
			t.Fatal(err)
		}
		if held {
			p.step(sequencer.RunStarted)
		}
		p.b.Phases().Lose()
		p.says(p.told[0])
		if !held {
			p.origin(launchO1).complete(true)
			p.step(sequencer.Denied)
		}
		if turn.State() != origintxn.TurnRefused || p.machine.Stuck() != nil {
			t.Fatalf("held %v: state %v, %v", held, turn.State(), p.machine.Stuck())
		}
		p.count += 10
		p.writes(1)
	}
}
