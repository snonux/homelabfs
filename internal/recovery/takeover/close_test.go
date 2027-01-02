package takeover

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

const atC2 = "WAITING(exclusion-not-built)"

var eightAsks = append(slices.Clone(fourAsks), "33@3", "33@4", "34@3", "34@4")

// closing is a world whose controllers go on behind D5. Each look at what was selected last finds a
// later certificate, as the sender's copy can grow: a promise that is built twice has other bytes.
func closing(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	n := uint64(0)
	w.close = &CloseConfig{Selected: func(_ context.Context, a record.NormalAuthority, v, _ record.UUID) (record.NormalRef, bool, error) {
		n++
		if v != id(volume) || a.Closure != id(23) {
			t.Errorf("asked for volume %v of closure %v", v, a.Closure)
		}
		return frame(launch(nodeA, lifeA), record.NormalSelectionKind, n), true, nil
	}}
	return w
}

// sent are the promises that the nodes were asked with, each once.
func (w *world) sent(attempt record.UUID) (out [][]byte) {
	for _, x := range w.asked {
		if x.attempt == attempt && sendsPromise(x.step) && !slices.ContainsFunc(out, func(b []byte) bool { return bytes.Equal(b, x.promise) }) {
			out = append(out, x.promise)
		}
	}
	return out
}

// intents are the digests that the INTENTs of an attempt name, by step and node.
func intents(t *testing.T, disk *vfstest.Cut, attempt record.UUID, by record.Launch) map[string]record.Hash {
	t.Helper()
	store, err := transition.NewStore(disk, id(theCluster))
	if err != nil {
		t.Fatal(err)
	}
	l, err := store.Load(t.Context(), attempt, by)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]record.Hash{}
	for _, r := range l.Records() {
		if r.Type != transition.TypeIntent || !sendsPromise(r.Step) {
			continue
		}
		if len(r.Evidence) != 1 || r.Evidence[0].Class != transition.ClassBytes {
			t.Fatalf("an intent that names no bytes: %+v", r)
		}
		out[string([]byte{byte(r.Step), r.Instance[15]})] = r.Evidence[0].Digest
	}
	return out
}

// asksOnDisk is every byte of the records of an attempt in the log of the asks.
func asksOnDisk(t *testing.T, disk *vfstest.Cut, attempt record.UUID) (all []byte) {
	t.Helper()
	dir := participant.AskDirectory + "/" + id(theCluster).String() + "/" + attempt.String()
	d, err := disk.OpenDir(t.Context(), dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	for {
		page, err := d.ReadDir(t.Context(), vfs.MaxReadDir)
		for _, e := range page {
			if strings.HasSuffix(e.Name, ".tmp") {
				continue
			}
			f, err := disk.Open(t.Context(), dir+"/"+e.Name, os.O_RDONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			b := make([]byte, e.Info.Size)
			if n, err := f.ReadAt(t.Context(), b, 0); n != len(b) {
				t.Fatal(err)
			}
			all = append(all, b...)
		}
		if errors.Is(err, io.EOF) {
			return all
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// Both nodes keep one promise, what D1 and D2 make it, and close their rights. C3 is not begun, and nothing
// more comes of it.
func TestToC2AndNoFurther(t *testing.T) {
	for _, self := range []record.Launch{launch(nodeB, lifeB), launch(nodeC, lifeC)} {
		w := closing(t)
		s := w.sit(self, newDisk(t, 1, vfs.Lose, vfs.Lose))
		a := s.start(w.command())
		if got := s.run(a); got != atC2 {
			t.Fatal(got)
		}
		if got := w.steps(a.ID()); !slices.Equal(got, eightAsks) {
			t.Fatalf("asks: %v", got)
		}
		sent := w.sent(a.ID())
		if len(sent) != 1 {
			t.Fatalf("%d promises", len(sent))
		}
		p, err := record.DecodeTransitionPromise(sent[0])
		if err != nil || p.Transition != a.ID() || p.PredecessorAuthority != w.hash || p.RegistryRevision != 1 || p.Epoch != 2 || p.Term != 2 || len(p.Exclusions) != 1 || p.Exclusions[0].Kind != record.NormalSelectionKind {
			t.Fatalf("%+v %v", p, err)
		}
		named := intents(t, s.disk, a.ID(), self)
		for _, h := range named {
			if h != sha256.Sum256(sent[0]) {
				t.Fatal("an intent names other bytes")
			}
		}
		if len(named) != 4 {
			t.Fatalf("%d intents", len(named))
		}
		for _, r := range a.log.Records() {
			if r.Step > participant.StepRights || r.Type == transition.TypeFinished {
				t.Fatalf("a record behind C2: %+v", r)
			}
			if frames := slices.DeleteFunc(slices.Clone(r.Evidence), func(e transition.Evidence) bool { return e.Class != transition.ClassFrame }); r.Type == transition.TypeComplete && (len(frames) == 1) != (r.Step == participant.StepRights) {
				t.Fatalf("%+v", r)
			}
		}
		if got := s.run(a); got != atC2 || len(w.asked) != 8 {
			t.Fatalf("again: %s, %d asks", got, len(w.asked))
		}
	}
}

// Without a selected slot no promise can be built, so nothing is reserved and nobody is stopped.
func TestNoTakeoverWithoutASelectedSlot(t *testing.T) {
	w := closing(t)
	var ok bool
	var bad error
	w.close.Selected = func(context.Context, record.NormalAuthority, record.UUID, record.UUID) (record.NormalRef, bool, error) {
		return frame(launch(nodeA, lifeA), record.NormalSelectionKind, 3), ok, bad
	}
	s := w.atC()
	if _, err := s.Start(t.Context(), w.command()); !slices.Equal(names(err), []string{BlockNoSelected}) {
		t.Fatal(err)
	}
	ok, bad = true, errors.New("a journal is damaged")
	if _, err := s.Start(t.Context(), w.command()); !slices.Equal(names(err), []string{BlockDiscovery}) {
		t.Fatal(err)
	}
	bad = nil
	a := s.start(w.command())
	ok = false
	if got := s.run(a); got != BlockNoSelected || len(w.asked) != 0 {
		t.Fatal(got, w.asked)
	}
	if by, _ := w.reservedBy(); by.Valid() {
		t.Fatal("reserved")
	}
}

// What cannot be read when the promise is built is waited for. A frame that is no certificate builds none.
func TestThePromiseWaitsForItsCertificate(t *testing.T) {
	w := closing(t)
	s, calls := w.atC(), 0
	certificate := frame(launch(nodeA, lifeA), record.NormalSelectionKind, 3)
	w.close.Selected = func(context.Context, record.NormalAuthority, record.UUID, record.UUID) (record.NormalRef, bool, error) {
		switch calls++; calls { // after the start, D1 and D5
		case 4:
			return record.NormalRef{}, false, errors.New("the disk")
		case 5:
			return record.NormalRef{}, false, nil
		case 6:
			return frame(launch(nodeA, lifeA), record.NormalGrantKind, 3), true, nil
		}
		return certificate, true, nil
	}
	a := s.start(w.command())
	if at, err := a.Run(t.Context()); err == nil || at.Over || calls != 6 || len(w.asked) != 4 {
		t.Fatalf("%v %v, %d calls, %d asks", at, err, calls, len(w.asked))
	}
	if got := s.run(a); got != atC2 {
		t.Fatal(got)
	}
}

// One node has a floor above the promise, or another promise at the same counters. The attempt ends with the reason
// in its log. The other node keeps the promise and nobody is asked for C2. Nobody needs to look only if
// etcd says that another attempt has the volume.
func TestAHigherPromiseAtOneNode(t *testing.T) {
	other := record.TransitionPromise{Transition: id(200), RegistryRevision: 1, Epoch: 2, Term: 2, Exclusions: []record.NormalRef{frame(launch(nodeA, lifeA), record.NormalSelectionKind, 3)}}
	for what, x := range map[string]struct {
		outcome participant.Outcome
		taken   bool
		want    string
		person  bool
	}{
		"a higher floor":                    {participant.Superseded, false, "SUPERSEDED(floor-above:5:5)", true},
		"a higher floor of another attempt": {participant.Superseded, true, "SUPERSEDED(" + participant.AskReservedElse + ")", false},
		"another promise":                   {participant.Conflict, false, "QUARANTINED(conflict-with:" + id(200).String() + ")", true},
	} {
		w := closing(t)
		s := w.atB()
		a := s.start(w.command())
		w.nodes[id(nodeC)].reply = func(r participant.Request) any {
			if r.Key.Code != participant.StepPromise {
				return nil
			}
			if x.taken {
				w.other([]record.UUID{a.ID()})
			}
			res := participant.Result{Predecessor: w.hash, Promise: r.Closes[0].Promise, Outcome: x.outcome}
			if x.outcome == participant.Superseded {
				res.Epoch, res.Term = 5, 5
			} else {
				p := other
				p.PredecessorAuthority = w.hash
				res.Existing, _ = record.EncodeTransitionPromise(p)
			}
			raw, err := participant.EncodeAnswer(participant.Answer{Cluster: r.Cluster, Key: r.Key, Launch: r.To, Request: digest(r), Results: []participant.Result{res}})
			if err != nil {
				t.Error(err)
			}
			return raw
		}
		at, err := a.Run(t.Context())
		if err != nil || at.Name() != x.want || at.Person != x.person || !slices.Equal(w.steps(a.ID()), eightAsks[:6]) {
			t.Errorf("%s: %v %v after %v", what, at, err, w.steps(a.ID()))
		}
		all, err := s.asks.Attempts()
		if err != nil || all[0].End == nil || standOf(a.ID(), *all[0].End).Name() != x.want || all[0].End.Node != id(nodeC) {
			t.Errorf("%s: the log says %+v %v", what, all, err)
		}
	}
}

// A node whose daemon was started again before C1, C2 or their answers. What the old launch answered closes that
// one only. The pair of the attempt is over, so it goes no further, whoever hands an answer on.
func TestANodeStartsAgainInTheClose(t *testing.T) {
	for _, step := range []uint16{participant.StepPromise, participant.StepRights} {
		for _, handed := range []bool{false, true} {
			w := closing(t)
			s := w.atB()
			c := w.nodes[id(nodeC)]
			c.reply = func(r participant.Request) any {
				if r.Key.Code != step {
					return nil
				}
				var raw any = record.StepRefusal{Verdict: record.StepOtherLaunch}
				if handed {
					raw = c.answer(t, r)
				}
				return raw
			}
			w.nodes[id(nodeB)].onAsk = func(r participant.Request) {
				if r.Key.Code == step {
					c.facts.By = launch(nodeC, 77) // it has the disk of the launch before
				}
			}
			a := s.start(w.command())
			if got := s.run(a); got != "NEEDS_OPERATOR(other-launch:"+id(nodeC).String()+")" {
				t.Fatalf("step %d, handed on %v: %s", step, handed, got)
			}
			if n := len(w.steps(a.ID())); n != map[uint16]int{participant.StepPromise: 6, participant.StepRights: 8}[step] {
				t.Fatalf("step %d: %d asks", step, n)
			}
		}
	}
}

// A C2 that names no frame completes nothing (C5), and it is not asked for again.
func TestNoLastFrameCompletesNothing(t *testing.T) {
	w := closing(t)
	s := w.atB()
	w.nodes[id(nodeC)].bare = true
	a := s.start(w.command())
	if got := s.run(a); got != "NEEDS_OPERATOR(no-last-frame:"+id(nodeC).String()+")" || len(w.asked) != 8 {
		t.Fatal(got, len(w.asked))
	}
	for _, r := range a.log.Records() {
		if r.Type == transition.TypeComplete && r.Step == participant.StepRights && *r.Instance == id(nodeC) {
			t.Fatalf("%+v", r)
		}
	}
}

// The process of the controller ends before each write to its disk, with and without the power. Whatever
// INTENT is there, the bytes that it names are there too, and they are the only ones that anybody was sent. The next
// launch sends nothing of the old attempt, and a new command comes to C2.
func TestTheCloseEndsAtEveryWrite(t *testing.T) {
	for _, loss := range []struct {
		power       bool
		data, names vfs.LossMode
	}{{false, vfs.Keep, vfs.Keep}, {true, vfs.Lose, vfs.Lose}, {true, vfs.Tear, vfs.Random}, {true, vfs.Keep, vfs.Lose}} {
		promised, bytesOnly := 0, 0
		for at := 0; ; at++ {
			w := closing(t)
			disk := newDisk(t, uint64(at+1), loss.data, loss.names)
			s := w.sit(launch(nodeC, lifeC), disk)
			disk.Left, disk.Part = at, 1
			a, err := s.Start(t.Context(), w.command())
			if err == nil {
				_, err = a.Run(t.Context())
			}
			if disk.Hit != (err != nil) {
				t.Fatalf("%+v at %d: %v", loss, at, err)
			}
			if !disk.Hit {
				break
			}
			disk.Left = -1
			_ = s.asks.Close()
			if loss.power {
				disk.Crash()
			}
			w.nodes[id(nodeC)].facts.By = launch(nodeC, 90)
			next := w.sit(launch(nodeC, 90), disk)
			asks := len(w.asked)
			if a != nil && asks >= 4 {
				stored, named, sent := asksOnDisk(t, disk, a.ID()), intents(t, disk, a.ID(), launch(nodeC, 90)), w.sent(a.ID())
				if len(sent) > 1 || len(sent) == 1 && (len(named) == 0 || !bytes.Contains(stored, sent[0])) {
					t.Fatalf("%+v at %d: %d promises were sent, and %d intents", loss, at, len(sent), len(named))
				}
				for _, h := range named {
					if promised++; !holds(stored, h, sampleOf(w, a.ID())) {
						t.Fatalf("%+v at %d: an intent names bytes that are not there", loss, at)
					}
				}
				if len(named) == 0 && bytes.Contains(stored, sampleOf(w, a.ID())[:48]) {
					bytesOnly++
				}
			}
			next.comesTo(atC2, "next process")
			if len(w.asked) != asks+8 {
				t.Fatalf("%+v at %d: %d asks for the new attempt", loss, at, len(w.asked)-asks)
			}
			_ = next.asks.Close()
		}
		if promised < 40 || bytesOnly == 0 {
			t.Fatalf("%+v: %d intents with a promise, and %d ends between the bytes and the first", loss, promised, bytesOnly)
		}
	}
}

// sampleOf is a promise of the attempt as the controller builds it: all of them are of one length, and
// begin with the attempt and the authority.
func sampleOf(w *world, attempt record.UUID) []byte {
	b, err := record.EncodeTransitionPromise(record.TransitionPromise{Transition: attempt, PredecessorAuthority: w.hash, RegistryRevision: 1, Epoch: 2, Term: 2,
		Exclusions: []record.NormalRef{frame(launch(nodeA, lifeA), record.NormalSelectionKind, 1)}})
	if err != nil {
		w.t.Fatal(err)
	}
	return b
}

// holds: somewhere in b there is a promise like the sample that has the digest.
func holds(b []byte, h record.Hash, sample []byte) bool {
	for {
		i := bytes.Index(b, sample[:48])
		if i < 0 || i+len(sample) > len(b) {
			return false
		}
		if sha256.Sum256(b[i:i+len(sample)]) == h {
			return true
		}
		b = b[i+1:]
	}
}

// One write fails and the process lives. The attempt comes to C2 with one promise, though a new
// one would have other bytes each time.
func TestOneWriteOfTheCloseFails(t *testing.T) {
	for part := range 3 {
		promised := 0
		for at := 0; ; at++ {
			w := closing(t)
			s := w.atB()
			s.disk.Left, s.disk.Part = at, part
			a, err := s.Start(t.Context(), w.command())
			if err == nil {
				_, err = a.Run(t.Context())
			}
			if !s.disk.Hit {
				if err != nil {
					t.Fatal(err)
				}
				break
			}
			s.disk.Left = -1
			if a == nil {
				continue
			}
			if len(w.sent(a.ID())) > 0 {
				promised++
			}
			if got := s.run(a); got != atC2 {
				t.Fatalf("write %d, part %d: %s", at, part, got)
			}
			if by, epoch := w.reservedBy(); by != a.ID() || epoch != 2 || len(w.sent(a.ID())) != 1 {
				t.Fatalf("write %d: %v has epoch %d, and %d promises were sent", at, by, epoch, len(w.sent(a.ID())))
			}
		}
		if promised < 10 {
			t.Fatalf("only %d writes failed behind the promise", promised)
		}
	}
}

// The bytes that the INTENT names are gone or are other ones: nothing more is sent, and nothing is built again.
func TestMissingPromiseBytesAreQuarantined(t *testing.T) {
	for what, change := range map[string]func(*vfstest.Cut, string){
		"gone": func(d *vfstest.Cut, name string) { _ = d.Unlink(context.Background(), name) },
		"other": func(d *vfstest.Cut, name string) {
			f, err := d.Open(context.Background(), name, os.O_WRONLY, 0)
			if err == nil {
				_, err = f.WriteAt(context.Background(), []byte{0xff}, 90)
			}
			if err != nil {
				panic(err)
			}
		},
	} {
		w := closing(t)
		s := w.atB()
		a := s.start(w.command())
		w.nodes[id(nodeC)].onAsk = func(r participant.Request) {
			if r.Key.Code == participant.StepPromise { // the ninth record is the answer of B to C1
				change(s.disk, participant.AskDirectory+"/"+id(theCluster).String()+"/"+a.ID().String()+"/"+promiseRecord(t, s.disk, a.ID()))
				s.disk.Left = 0
			}
		}
		if _, err := a.Run(t.Context()); err == nil {
			t.Fatal(what, "no error")
		}
		s.disk.Left, w.nodes[id(nodeC)].onAsk = -1, nil
		asks := len(w.asked)
		for range 2 {
			if got := s.run(a); got != "QUARANTINED(ask-log-damaged)" || len(w.asked) != asks {
				t.Fatalf("%s: %s, %d asks more", what, got, len(w.asked)-asks)
			}
		}
	}
}

// A log of the asks without the promise, beside an INTENT that names one, as after a person moved a damaged
// directory away: no other promise is built.
func TestNoPromiseIsBuiltTwice(t *testing.T) {
	w := closing(t)
	s := w.atB()
	a := s.start(w.command())
	if got := s.run(a); got != atC2 {
		t.Fatal(got)
	}
	asked, _, err := s.asked(a.ID())
	if err != nil {
		t.Fatal(err)
	}
	other := w.sit(s.self, newDisk(t, 3, vfs.Lose, vfs.Lose))
	if err := errors.Join(other.asks.Found(t.Context(), a.ID(), asked.Found), other.asks.Reserved(t.Context(), a.ID(), *asked.Reserved)); err != nil {
		t.Fatal(err)
	}
	a.c = other.Controller
	st, _ := transition.StepByCode(participant.StepPromise)
	node := id(nodeC)
	if got, err := (closer{discoverer{a}}).StoredBytes(t.Context(), transition.Request{Attempt: a.ID(), Step: st, Instance: &node}); !errors.Is(err, transition.ErrBytes) {
		t.Fatal(got, err)
	}
}

// promiseRecord is the file of the log of the asks that has the promise and no request.
func promiseRecord(t *testing.T, disk *vfstest.Cut, attempt record.UUID) string {
	t.Helper()
	dir := participant.AskDirectory + "/" + id(theCluster).String() + "/" + attempt.String()
	for n := 1; n < 20; n++ {
		name := fmt.Sprintf("a%020d.hfsnask", n)
		f, err := disk.Open(t.Context(), dir+"/"+name, os.O_RDONLY, 0)
		if err != nil {
			t.Fatal(name, err)
		}
		b := make([]byte, 4096)
		k, _ := f.ReadAt(t.Context(), b, 0)
		if k > 97 && b[96] == 8 { // the kind of the record
			return name
		}
	}
	t.Fatal("no promise in the log")
	return ""
}

// Etcd goes away at each call, comes back later, or names another attempt from then on. Never is a promise sent for an
// attempt that etcd did not have right before.
func TestEtcdChangesInTheClose(t *testing.T) {
	for _, taken := range []bool{false, true} {
		for at := 1; ; at++ {
			w := closing(t)
			s := w.atB()
			a := s.start(w.command())
			calls, asks := 0, -1
			s.client.before = func(string) {
				if calls++; calls != at {
					return
				}
				if by, _ := w.reservedByNow(); taken && by == a.ID() {
					asks = len(w.asked)
					w.other([]record.UUID{a.ID()})
				} else if !taken {
					w.etcd.SetQuorum(false)
				}
			}
			s.clock.onWait = func(n int) { w.etcd.SetQuorum(n%3 == 0) }
			got := s.run(a)
			w.etcd.SetQuorum(true)
			if calls < at {
				if got != atC2 || at < 30 {
					t.Fatalf("%d calls: %s", calls, got)
				}
				break
			}
			if !taken && (got != atC2 || !slices.Equal(w.steps(a.ID()), eightAsks)) {
				t.Fatalf("call %d: %s after %v", at, got, w.steps(a.ID()))
			}
			if taken && asks >= 0 && (!strings.HasPrefix(got, "SUPERSEDED(") && got != "NEEDS_OPERATOR("+BlockAttempt+")" || len(w.steps(a.ID())) > asks) {
				t.Fatalf("call %d: %s, and %d asks after another attempt had the volume", at, got, len(w.steps(a.ID()))-asks)
			}
		}
	}
}

// comesTo is a new command that names every attempt that has the volume.
func (s *seat) comesTo(want, where string) *Attempt {
	s.w.t.Helper()
	cmd := s.w.command()
	last, ok, err := s.Last(s.w.t.Context(), id(volume))
	if err != nil {
		s.w.t.Fatalf("%s: %v", where, err)
	}
	if ok {
		cmd.Supersedes = append(cmd.Supersedes, last.Attempt)
	}
	if by, _ := s.w.reservedBy(); by.Valid() && !slices.Contains(cmd.Supersedes, by) {
		cmd.Supersedes = append(cmd.Supersedes, by)
	}
	a, err := s.Start(s.w.t.Context(), cmd)
	if err != nil {
		s.w.t.Fatalf("%s: naming %v: %v", where, cmd.Supersedes, err)
	}
	if got := s.run(a); got != want {
		s.w.t.Fatalf("%s: the next command: %s", where, got)
	}
	return a
}

// A controller that is not told to close is made as before, and one without what a promise needs is not made.
func TestTheCloseHasToBeAskedFor(t *testing.T) {
	w := closing(t)
	s := w.atB()
	cfg := s.cfg
	cfg.Close = &CloseConfig{}
	if _, err := New(cfg); err == nil {
		t.Fatal("a controller that can build no promise")
	}
}
