package normalnode

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/sim"
)

// mix6f1 are sessions of one client over a below world, whose slots come behind writes that A's view gives up.
type mix6f1 struct {
	*cutWorld
	sessions []mixed6f1
	file     int // the script's next step
	retired  int // turns below a start that made room
	log      []string
}

type mixed6f1 struct {
	id           fsapi.SessionID
	issued, over uint64
}

func (w *mix6f1) well(what string) {
	w.t.Helper()
	w.log = append(w.log, what)
	if err := w.closure().runs.service.Err(); err != nil {
		w.t.Fatalf("the service behind %s: %v", strings.Join(w.log, ", "), err)
	}
}

func (w *mix6f1) request(id fsapi.SessionID) fsapi.SessionRequest {
	w.t.Helper()
	q, err := fsapi.NewSessionRequest(id, roleOwner)
	if err != nil {
		w.t.Fatal(err)
	}
	return q
}

func (w *mix6f1) open() {
	w.t.Helper()
	id := w.session
	id.Nonce = sim.UUID(w.seed, fmt.Sprintf("nonce of the mix %d", len(w.log)))
	if s, ok := ask(w.powerWorld, w.closure().runs.service.RegisterSession(w.request(id))); !ok || s.State != fsapi.SessionReady {
		w.t.Fatalf("a session behind %s: %+v, %v", strings.Join(w.log, ", "), s, w.closure().runs.service.Err())
	}
	w.sessions = append(w.sessions, mixed6f1{id: id})
	w.well("open")
}

func (w *mix6f1) move(i int) {
	w.t.Helper()
	x := &w.sessions[i]
	x.issued++
	step := script[w.file%len(script)]
	w.session = x.id
	out, ok := ask(w.powerWorld, w.rename(x.issued, step[0], step[1]))
	if !ok || out.State != fsapi.Committed {
		w.t.Fatalf("a transaction of session %d behind %s: %+v, %v", i, strings.Join(w.log, ", "), out, w.closure().runs.service.Err())
	}
	w.file++
	w.well(fmt.Sprint("move ", i))
	if got := w.names(); got != step[1] {
		w.t.Fatalf("behind %s: %q, not %q", strings.Join(w.log, ", "), got, step[1])
	}
}

func (w *mix6f1) retire(i int, end bool) {
	w.t.Helper()
	x := &w.sessions[i]
	if x.issued == x.over && !end {
		return
	}
	q, err := fsapi.NewRetirementRequest(w.request(x.id), x.issued, end)
	if err != nil {
		w.t.Fatal(err)
	}
	s, ok := ask(w.powerWorld, w.closure().runs.service.RetireSession(q))
	if !ok || s.RetiredThrough != x.issued || s.State != map[bool]fsapi.SessionState{false: fsapi.SessionReady, true: fsapi.SessionClosed}[end] {
		w.t.Fatalf("retirement of session %d (end %v) behind %s: %+v", i, end, strings.Join(w.log, ", "), s)
	}
	x.over = x.issued
	w.well(fmt.Sprintf("retire %d %v", i, end))
	if end {
		w.sessions = append(w.sessions[:i], w.sessions[i+1:]...)
	}
}

// declined is an own write that A's origin declines: an ordinary slot with NO_EFFECT.
func (w *mix6f1) declined() {
	w.t.Helper()
	w.a.handsOver.Store(false)
	w.beforeGrant = func(x ownWrite) { _, _ = x.origin.Cancel(w.t.Context(), x.operation) }
	x, granted := w.own(fmt.Sprint("declined ", len(w.log)))
	w.beforeGrant = nil
	w.net.settle()
	if s := x.told(); !granted || !s.NoEffect {
		w.t.Fatalf("the declined write: granted %v, %v, %+v", granted, x.err, s)
	}
	w.a.handsOver.Store(true)
	w.well("declined")
}

func (w *mix6f1) writes(n int) {
	w.t.Helper()
	for range n {
		before := len(w.closure().view.Claims())
		w.more()
		w.roomy()
		if len(w.closure().view.Claims()) < before+2 {
			w.retired++
		}
	}
	w.well(fmt.Sprint("writes ", n))
}

// roomy is room(5), and says what holds the view if there is none.
func (w *mix6f1) roomy() {
	w.t.Helper()
	n := 0
	w.until("room in A's view", func() bool {
		if n++; n > 400 {
			s, cl := w.svc[roleA].current().starts, w.closure()
			at, _ := w.stores[roleA].Agreed()
			last, _ := w.stores[roleA].Last()
			newest, _ := cl.published.Newest()
			w.mu.Lock()
			defer w.mu.Unlock()
			w.t.Fatalf("no room behind %s: %d claims, newest %d, last start %d, agreed %d, retired %d, stuck %v %v, broken %v, lack %d, held %d; %s", strings.Join(w.log, ", "), len(cl.view.Claims()),
				newest.Slot.Serial, last.Serial, at.Serial, s.retired, s.stuck.Load(), s.holds.Load(), s.broken, s.lack, len(cl.recipient.Settled()), strings.Join(slices.Compact(w.reports[roleA]), "\n"))
		}
		return len(w.closure().view.Claims()) <= 5
	})
}

// recovers holds a recovery from the starts against the full replay.
func (w *mix6f1) recovers() {
	w.t.Helper()
	w.stop2()
	w.cut(true)
	got, whole := w.recovered()
	sameHistory(w.t, strings.Join(w.log, ", "), got, whole)
}

func newMix6f1(t *testing.T, seed uint64) *mix6f1 {
	w := &mix6f1{cutWorld: newBelowWorld(t, seed, 10)}
	w.serve()
	w.readyChecked()
	return w
}

// One declined write below the start. No start names a declined write (origintxn.Recovered.used), so that is no
// contradiction: the view gives the slot up with the others, and the starts go on.
func TestReview6f1ADeclinedWriteBelowAStart(t *testing.T) {
	w := newMix6f1(t, 7311)
	w.writes(2)
	w.declined()
	w.writes(6)
	if err := w.svc[roleA].current().starts.broken; err != nil {
		t.Fatal(err)
	}
	w.recovers()
}

// Sessions that begin behind a write, behind a retired one and behind a declined slot, with a floor, a close and
// transactions whose claims come directly behind each kind of slot, and with turns below a start between all of them.
func TestReview6f1SessionsAboveWhatTheViewGaveUp(t *testing.T) {
	w := newMix6f1(t, 7310)
	w.writes(1)
	w.open() // with the affinity
	w.writes(6)
	w.move(0)
	w.writes(6)
	w.open()
	w.writes(6)
	w.declined()
	w.move(1)
	w.writes(6)
	w.retire(0, false)
	w.declined()
	w.move(0)
	w.writes(6)
	w.retire(0, true)
	w.writes(6)
	w.declined()
	w.open()
	w.writes(6)
	w.move(1)
	w.declined()
	w.writes(6)
	w.move(0)
	w.retire(0, true)
	w.move(0)
	if w.retired < 5 {
		t.Fatalf("%d turns made room", w.retired)
	}
	w.recovers()
}

// The same in a random order.
func TestReview6f1RandomSessionsAboveWhatTheViewGaveUp(t *testing.T) {
	for seed := range uint64(2) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			w, r := newMix6f1(t, 7320+seed), rand.New(rand.NewPCG(seed, 6))
			for range 30 {
				i := 0
				if len(w.sessions) > 0 {
					i = r.IntN(len(w.sessions))
				}
				switch n := r.IntN(12); {
				case n < 4:
					w.writes(1 + r.IntN(4))
				case n < 6:
					w.declined()
					w.roomy()
				case len(w.sessions) == 0 || n < 7 && len(w.sessions) < 4:
					w.open()
				case n < 10:
					w.move(i)
					w.roomy()
				case n < 11:
					w.retire(i, false)
				default:
					w.retire(i, true)
				}
			}
			t.Logf("%d turns made room; %s", w.retired, strings.Join(w.log, ", "))
			w.recovers()
		})
	}
}
