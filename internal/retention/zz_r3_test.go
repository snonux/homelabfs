package retention

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Reviewer's model, round 3: many slots open at once in every role, the
// recipient's included; checkpoints of two foreign streams that pin this one;
// at most three anchors, compacted after a trim as the loop does.
type r3 struct {
	*slotModel
	slots   []*openSlot
	exp     int
	lie     int
	hold    bool
	last    [2]uint64 // newest checkpoint of each foreign stream
	used    [2]int    // checkpoints since the last freeing trim
	compact bool
	first   int // refused first acceptances
	anchors int
}

func (m *r3) app(b []byte) error { _, err := m.src.Append(m.ctx, b); return err }

func (m *r3) must(b []byte, why string) {
	m.t.Helper()
	if err := m.app(b); err != nil {
		m.t.Fatalf("%s refused at %d: %v %+v %+v", why, nextSequence(m.src), err, m.src.Reserve(), m.src.Instances())
	}
}

func (m *r3) checkpoint(i int) {
	m.t.Helper()
	about := trimStream
	about.Origin = uid(byte(0x61 + i))
	seq := nextSequence(m.src)
	m.must(m.frames.encode(trimStream, seq, trimSelf, record.NormalFrontier{Stream: about}), fmt.Sprintf("checkpoint %d of stream %d", m.used[i]+1, i))
	m.last[i] = seq
	m.used[i]++
}

func (m *r3) step(i int, why string) {
	o := m.slots[i]
	k := 0
	if m.role == roleSequencer && len(o.owed) >= 2 && o.owed[0] == "selection" && m.r.IntN(3) == 0 {
		k = 1
	}
	o.owed[0], o.owed[k] = o.owed[k], o.owed[0]
	b := m.encode(o)
	m.must(b, why+" "+o.owed[0])
	m.wrote(i, b)
}

func (m *r3) encode(o *openSlot) []byte {
	top := m.frames.serial
	m.frames.serial = o.slot.Serial
	b := m.frames.next(o, nextSequence(m.src))
	m.frames.serial = top
	return b
}

func (m *r3) wrote(i int, b []byte) {
	o := m.slots[i]
	o.last, o.owed = mustRef(m.t, b), o.owed[1:]
	if len(o.owed) == 0 {
		m.slots = slices.Delete(m.slots, i, i+1)
	}
}

func (m *r3) open(size int) bool {
	switch m.role {
	case roleOrigin:
		if m.src.ExpectGrants(m.exp+m.lie+1) != nil {
			return false
		}
		m.exp++
		return true
	case roleRecipient:
		o := m.frames.grant(m.role, 5000+m.frames.serial, size)
		if m.r.IntN(4) == 0 {
			o.owed = o.owed[1:] // DECLINE
		}
		b := m.encode(o)
		if err := m.app(b); err != nil {
			if !errors.Is(err, segment.ErrNoRoom) {
				m.t.Fatal(err)
			}
			m.first++
			m.frames.serial--
			return false
		}
		m.slots = append(m.slots, o)
		m.wrote(len(m.slots)-1, b)
		return true
	}
	o := m.frames.grant(m.role, nextSequence(m.src), size)
	if m.r.IntN(4) == 0 && m.role == roleSequencer {
		o.owed = o.owed[1:]
	}
	if m.app(o.raw) != nil {
		m.frames.serial--
		return false
	}
	m.slots = append(m.slots, o)
	return true
}

func (m *r3) arrive(size int) {
	m.exp--
	m.slots = append(m.slots, m.frames.grant(m.role, 5000+m.frames.serial, size))
	m.step(len(m.slots)-1, "announced")
}

func (m *r3) trimNow() int {
	for _, o := range m.slots {
		if len(o.owed) != 1 || o.owed[0] != "kept" {
			return 0
		}
	}
	at := nextSequence(m.src)
	if !m.hold {
		m.leases.cover = min(at-1, m.last[0]-1, m.last[1]-1)
	}
	if m.leases.cover == 0 {
		return 0
	}
	m.leases.next = byte(m.trims)%0x60 + 1
	m.trims++
	res, err := m.trim()
	if errors.Is(err, ErrAnchors) {
		m.anchors++
		if m.compact {
			m.t.Fatalf("anchor bound reached with compaction: %+v", m.src.Anchors())
		}
		return 0
	}
	if err != nil && !errors.Is(err, ErrNotDischarged) && !errors.Is(err, segment.ErrLimit) {
		m.t.Fatal(err)
	}
	if res.Changed {
		if err := m.src.Reopen(m.ctx); err != nil {
			m.t.Fatal(err)
		}
		if m.compact {
			if _, err := m.src.CompactAnchors(m.ctx); err != nil {
				m.t.Fatal(err)
			}
		}
	}
	for _, name := range m.intents() {
		if err := m.sim.Unlink(m.ctx, trimIntentDir+"/"+name); err != nil {
			m.t.Fatal(err)
		}
	}
	m.hold = len(res.Reclaimed) == 0 && (m.hold && errors.Is(err, ErrNotDischarged) || nextSequence(m.src) != at)
	if len(res.Reclaimed) > 0 {
		m.used = [2]int{}
		if ins := m.src.Instances(); ins[0].First > min(m.last[0], m.last[1]) {
			m.t.Fatal("a pinned checkpoint was freed")
		}
	}
	return len(res.Reclaimed)
}

func (m *r3) finishAll(size func() int) {
	for len(m.slots) > 0 || m.exp > 0 {
		switch x := m.r.IntN(6); {
		case x == 0:
			_ = m.app(trimFrame(m.t, nextSequence(m.src)))
		case x == 1 && m.exp > 0 || len(m.slots) == 0:
			m.arrive(size())
		case x == 2:
			if i := m.r.IntN(2); m.used[i] < 2 {
				m.checkpoint(i)
			}
		default:
			m.step(m.r.IntN(len(m.slots)), "owed")
		}
	}
}

func r3Env(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return v
	}
	return def
}

func TestR3Model(t *testing.T) {
	drains, fulls, opened, roles, refusedFirst, anchorStops, skipped := 0, 0, 0, [4]int{}, 0, 0, 0
	compact := os.Getenv("R3NOCOMPACT") == ""
	for s := range uint64(r3Env("R3N", 400)) {
		seed := uint64(r3Env("R3S", 0)) + s
		r := rand.New(rand.NewPCG(seed, 78))
		role := slotRole(r.IntN(4))
		limit := segment.OriginLimits{Instance: segment.Limits{Segments: 8 + r.IntN(40)}, Instances: 3 + r.IntN(6), Anchors: 3}
		size := func() int { return 1 + r.IntN(900) }
		if role != roleOrigin && r.IntN(2) == 0 {
			limit.Instance.Bytes = int64(24+r.IntN(200)) << 10
			if r.IntN(2) == 0 {
				size = func() int { return 1 + r.IntN(18_000) }
			}
		}
		t.Run(fmt.Sprintf("%d role %d %+v", seed, role, limit), func(t *testing.T) {
			m := &r3{slotModel: newSlotModel(t, r, role, limit), compact: compact}
			both := []record.UUID{uid(0x61), uid(0x62)}
			if m.src.ReserveRelease(m.ctx, both) != nil {
				skipped++
				return
			}
			m.must(trimFrame(t, 1), "first frame")
			m.checkpoint(0)
			m.checkpoint(1)
			m.used = [2]int{}
			if m.src.Reserve().NoCheckpoints {
				t.Fatal("started with too small limits")
			}
			roles[role]++
			for range 140 {
				switch x := r.IntN(27); {
				case x < 6:
					_ = m.app(trimFrame(t, nextSequence(m.src)))
				case x < 11 && len(m.slots)+m.exp < 7:
					if m.open(size()) {
						opened++
					}
				case x < 16 && len(m.slots) > 0:
					m.step(r.IntN(len(m.slots)), "owed")
				case x < 17 && m.exp > 0:
					m.arrive(size())
				case x < 18 && role == roleOrigin:
					n := r.IntN(3)
					if m.src.ExpectGrants(m.exp+n) == nil {
						m.lie = n
					}
				case x < 20:
					m.blockers = nil
					if r.IntN(2) == 0 {
						m.blockers = []record.Launch{trimReplica}
					}
					m.trimNow()
				case x == 20 && m.exp == 0:
					if r.IntN(2) == 0 {
						m.sim.Crash()
					}
					var err error
					if m.src, err = segment.OpenRollingOriginSource(m.ctx, m.sim, trimStream, m.limit); err != nil {
						t.Fatal(err)
					}
					m.lie = 0
					if err := m.src.ReserveRelease(m.ctx, both); err != nil {
						t.Fatal(err)
					}
				case x == 26:
					m.src.ExpectPeers([][]record.UUID{nil, {}, both[:1], both, append([]record.UUID{uid(0x63)}, both...)}[r.IntN(5)])
				case x < 25:
					if i := r.IntN(2); m.used[i] < 3 {
						m.checkpoint(i)
					}
				case x == 25:
					full := m.src.Reserve().Full
					m.finishAll(size)
					m.src.ExpectPeers(both)
					if role == roleOrigin {
						if err := m.src.ExpectGrants(0); err != nil {
							t.Fatal(err)
						}
						m.lie = 0
					}
					m.blockers = nil
					drains++
					if full {
						fulls++
					}
					for range 6 {
						for i := range 2 {
							// As Receiver.behind on a full stream.
							if ins := m.src.Instances(); len(ins) > 1 && m.last[i] <= ins[0].Last {
								m.checkpoint(i)
							}
						}
						m.trimNow()
					}
					if m.src.Admits(trimFrame(t, nextSequence(m.src))) != nil {
						t.Fatalf("no new work after trims: %+v %+v last %v used %v hold %v anchors %+v", m.src.Reserve(), m.src.Instances(), m.last, m.used, m.hold, len(m.src.Anchors()))
					}
				}
			}
			refusedFirst += m.first
			anchorStops += m.anchors
		})
		if t.Failed() {
			break
		}
	}
	t.Logf("drains %d, from full %d, opened %d, streams per role %v, skipped %d, refused first acceptances %d, stops at the anchor bound %d", drains, fulls, opened, roles, skipped, refusedFirst, anchorStops)
}
