package sequencer_test

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// reviewSeeds is the SHA-256 of what 60 random histories of a Machine without runs
// let anybody see. Recorded with this very file on 0cd7dd01, the main commit before
// r15 slice 4a.
const reviewSeeds = "bb6a99ea021d7a8f5c3ea3f3331ad12dc2dcd29a34d6f905fd632e97d1e00bfd"

type randomHistory struct {
	*transcript
	r        *rand.Rand
	source   *fullSource
	op       byte
	ops      []record.UUID
	from     []record.Launch
	grants   int // sent so far
	phase    int // 0 no slot, 1 granted, 2 chosen
	who      record.Launch
	barriers int // sent so far
	open     bool
	choice   sequencer.Choice
}

func (h *randomHistory) launch() record.Launch {
	return []record.Launch{launchA, launchO1, launchO2}[h.r.IntN(3)]
}

func reviewSession(l record.Launch) record.UUID { return uid(l.Node[15] + 200) }

func (h *randomHistory) submit() {
	if h.op == 60 {
		return
	}
	h.op++
	l, f := h.launch(), h.f
	c := truncate(int64(h.r.IntN(9)))
	if h.r.IntN(6) == 0 {
		c.Object.Allocation = uid(99) // refused by the plan
	}
	c.Mount = volume
	id := uid(100 + h.op)
	if len(h.ops) > 0 && h.r.IntN(10) == 0 {
		id = h.ops[h.r.IntN(len(h.ops))] // the same operation again
	}
	wire := record.Request{Operation: id, Origin: f.stream(l.Node), Credentials: record.Credentials{UID: owner.UID, GID: owner.GID, Groups: owner.Groups},
		Document: record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, ID: record.RequestID{Session: fsapi.SessionID{Principal: fsapi.Principal{Realm: uid(60), Subject: "u"}, Anchor: volume, Nonce: uid(61)}, Number: uint64(h.op)},
			NamespaceVolume: volume, View: uid(41)}}}
	h.ops, h.from = append(h.ops, id), append(h.from, l)
	h.did("submit", id, f.machine.Submit(sequencer.Request{Wire: wire, Launch: l, Command: c, Cred: owner, Session: reviewSession(l)}))
}

func (h *randomHistory) look() {
	if n := h.f.net.count("grant"); n > h.grants && h.phase == 0 {
		h.phase, h.who = 1, h.f.net.last(h.t, "grant").to
		h.grants = n
	}
	h.grants = h.f.net.count("grant")
	if n := len(h.f.net.barriers); n > h.barriers {
		h.open = true
	}
	h.barriers = len(h.f.net.barriers)
}

func (h *randomHistory) stepOnce() {
	f, trouble := h.f, h.r.IntN(8)
	switch {
	case trouble == 0:
		f.net.fail = true
	case trouble == 1:
		f.flaky.fail = func(record.NormalRef) bool { return true }
	case trouble == 2 && h.source != nil:
		h.source.full = true
	}
	h.step()
	f.net.fail, f.flaky.fail = false, nil
	if h.source != nil {
		h.source.full = false
	}
	if trouble == 0 {
		h.did("resend", nil, f.machine.Resend(h.t.Context()))
	}
	h.look()
}

func (h *randomHistory) origins() {
	f, ctx := h.f, h.t.Context()
	switch {
	case h.phase == 1:
		o := f.origin(h.who)
		o.stage()
		h.choice = o.choose(h.r.IntN(5) != 0)
		h.did("choose", nil, f.machine.Choose(ctx, h.choice))
		h.phase = 2
	case h.phase == 2:
		h.did("choose again", nil, f.machine.Choose(ctx, h.choice))
		p := f.origin(h.who).protect()
		h.did("protect", nil, f.machine.Protect(ctx, p))
		h.did("protect again", nil, f.machine.Protect(ctx, p))
		h.phase = 0
	case h.open:
		b := f.net.barriers[len(f.net.barriers)-1]
		h.did("complete", nil, f.machine.CompleteBarrier(ctx, f.origin(b.to).barrier(b.operation)))
		h.open = false
	}
}

func (h *randomHistory) act() {
	f, ctx := h.f, h.t.Context()
	switch n := h.r.IntN(24); {
	case n < 6:
		h.submit()
	case n < 12:
		h.stepOnce()
	case n < 17:
		h.origins()
	case n == 17 && h.op < 60:
		h.op++
		l := h.launch()
		h.did("barrier", nil, f.machine.SubmitBarrier(sequencer.BarrierRequest{Operation: uid(100 + h.op), Origin: f.stream(l.Node), Launch: l, Scope: sequencer.FileSync}))
		h.ops, h.from = append(h.ops, uid(100+h.op)), append(h.from, l)
	case n == 18 && len(h.ops) > 0:
		i := h.r.IntN(len(h.ops))
		h.did("cancel", f.machine.Cancel(f.stream(h.from[i].Node), h.ops[i]), nil)
		h.did("cancel barrier", f.machine.CancelBarrier(f.stream(h.from[i].Node), h.ops[i]), nil)
	case n == 19:
		h.did("withdraw", nil, f.machine.Withdraw(reviewSession(h.launch())))
	case n == 20:
		transfer, err := f.machine.ExportTransfer(ctx)
		h.did("export", transfer, err)
	case n == 21 && h.r.IntN(3) == 0:
		err := f.machine.DenyQueued(ctx, fsapi.Unavailable)
		slices.SortFunc(f.net.sent[h.sent:], func(a, b message) int { // it answers in the order of a map
			return bytes.Compare(a.reply.Operation[:], b.reply.Operation[:])
		})
		h.did("deny queued", nil, err)
	case n == 22:
		denied, err := f.machine.DenyWaiting(ctx)
		h.did("deny waiting", denied, err)
	default:
		h.did("resend", nil, f.machine.Resend(ctx))
		h.look()
	}
}

// Review of r15 slice 4a: the recorded history of the slice is one history. These are
// 60 more, with refusals, declines, lost replies, a full stream, a failing store,
// sessions that end, cancels, barriers and an export at any point.
func TestReviewRandomHistoriesAreTheOnesBefore(t *testing.T) {
	sum := sha256.New()
	slots, lines := 0, 0
	kinds := map[string]int{}
	for seed := range uint64(60) {
		s := &transcript{t: t}
		s.part(fmt.Sprint("seed ", seed), func() {
			h := &randomHistory{transcript: s, r: rand.New(rand.NewPCG(seed, 4))} //nolint:gosec // a seeded history
			if seed%2 == 1 {
				h.source = &fullSource{}
				s.f.shared = newAllocator(t, s.f, h.source)
				s.f.rebuildMachine(s.f.shared)
			}
			for range 150 {
				h.act()
			}
			slots += s.f.net.count("published")
			if h.source == nil { // the end: an append in doubt
				s.f.ledger.fail = true
				for range 5 {
					h.submit()
					s.step()
				}
			}
		})
		text := s.out.String()
		for _, word := range []string{"kind 2", "kind 3", "kind 4", "kind 5", "kind 6", "error", "poisoned", "no room"} {
			kinds[word] += strings.Count(text, word)
		}
		lines += strings.Count(text, "\n")
		sum.Write([]byte(text))
	}
	got := fmt.Sprintf("%x", sum.Sum(nil))
	t.Logf("%d lines, %d slots published, %v", lines, slots, kinds)
	if got != reviewSeeds {
		t.Fatalf("the histories sum to %s, on the commit before the slice to %s", got, reviewSeeds)
	}
}
