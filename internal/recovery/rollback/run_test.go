package rollback

import (
	"bytes"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/recovery/loss"
)

func TestARollbackGoesToItsEnd(t *testing.T) {
	w := newWorld(t)
	a := w.approved(w.in)
	steps := []Step{}
	at := map[Step]int{}
	var answers [][]byte
	for {
		p, err := w.goes(a, nil, answers...)
		if err != nil {
			t.Fatal(err)
		}
		if p.Committed {
			break
		}
		again, err := w.goes(a, nil)
		if err != nil || len(again.Waits) != len(p.Waits) {
			t.Fatalf("the same call again: %+v, %v", again, err)
		}
		steps, answers = append(steps, p.Waits[0].Step), nil
		for _, x := range p.Waits {
			at[x.Step]++
			answers = append(answers, w.does(x.Order))
		}
	}
	if len(steps) != 5 || at[StepShut] != 3 || at[StepView] != 2 || at[StepRecord] != 2 || at[StepRetire] != 3 || at[StepAuthority] != 3 {
		t.Fatalf("%v, %v", steps, at)
	}
	w.over(a)
	if p, err := w.goes(a, nil); err != nil || !p.Committed || p.Reached != loss.L7Installed {
		t.Fatalf("once more: %+v, %v", p, err)
	}
}

// The machine dies before and behind each durable write and each transaction, and the next call goes on.
func TestARollbackThatDiesGoesOn(t *testing.T) {
	die := errors.New("the machine has died")
	for n := 1; ; n++ {
		w := newWorld(t)
		a := w.approved(w.in)
		count, where := 0, ""
		_, err := w.ends(a, func(point string) error {
			if count++; count == n {
				where = point
				return die
			}
			if count > n {
				t.Fatalf("it went on behind %s with %s", where, point)
			}
			return nil
		})
		if where == "" {
			if err != nil || n < 100 {
				t.Fatalf("after %d points: %v", n-1, err)
			}
			t.Logf("%d points", n-1)
			return
		}
		if !errors.Is(err, die) {
			t.Fatalf("%s: %v", where, err)
		}
		if _, err := w.ends(a, nil); err != nil {
			t.Fatalf("behind %s: %v", where, err)
		}
		w.over(a)
	}
}

// No answer to a transaction says nothing about it.
func TestALostAnswerOfEtcd(t *testing.T) {
	for _, point := range []string{"L2 before", "L7 before"} {
		for name, lose := range map[string]func(*world){"the answer": func(w *world) { w.etcd.LoseNextCommitReply() }, "the request": func(w *world) { w.memory.SetQuorum(false) }} {
			t.Run(point+", "+name, func(t *testing.T) {
				w := newWorld(t)
				a := w.approved(w.in)
				_, err := w.ends(a, func(p string) error {
					if p == point {
						lose(w)
					}
					return nil
				})
				if name == "the request" {
					wants(t, "without a quorum", err, coord.ErrUnavailable)
					w.memory.SetQuorum(true)
					_, err = w.ends(a, nil)
				}
				if err != nil {
					t.Fatal(err)
				}
				w.over(a)
			})
		}
	}
}

// Whatever was changed since the approval, or belongs to another rollback, is refused, and etcd stays as it was.
func TestARunTakesOnlyWhatWasApproved(t *testing.T) {
	w := newWorld(t)
	a := w.approved(w.in)
	other := w.in
	other.Transition = id(61)
	b := w.approved(other)
	before := must[coord.Snapshot](t)(w.etcd.GetPolicy(t.Context()))
	refused := func(name string, change func(x *Approved)) {
		t.Helper()
		x := a
		change(&x)
		if _, err := w.goes(x, nil); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	flip := func(raw []byte) []byte {
		raw = bytes.Clone(raw)
		raw[len(raw)/2] ^= 1
		return raw
	}
	all := func() {
		t.Helper()
		refused("another plan", func(x *Approved) { x.Plan = b.Plan })
		refused("another plan with its terms", func(x *Approved) { x.Planned = b.Planned })
		refused("a changed plan", func(x *Approved) { x.Plan = bytes.Replace(x.Plan, []byte(id(41).String()), []byte(id(49).String()), 1) })
		refused("other terms", func(x *Approved) { x.Terms = b.Terms })
		refused("changed terms", func(x *Approved) { x.Terms = flip(x.Terms) })
		refused("another report", func(x *Approved) { x.Evidence = flip(x.Evidence) })
		refused("the approval of another plan", func(x *Approved) { x.Approval = b.Approval })
		refused("no approval", func(x *Approved) { x.Approval = nil })
		refused("another view", func(x *Approved) { x.View = newOtherView(t, w) })
	}
	all()
	if now := must[coord.Snapshot](t)(w.etcd.GetPolicy(t.Context())); now.Revision != before.Revision {
		t.Fatal("a refusal wrote to etcd")
	}
	p := must[Progress](t)(w.goes(a, nil))
	all()
	refused("another approved plan in the directory", func(x *Approved) { *x = b })

	answers := map[string]func(*Answer){
		"another order": func(x *Answer) { x.Order[3] ^= 1 }, "another step": func(x *Answer) { x.Step = StepRetire }, "another node": func(x *Answer) { x.Node = id(3) },
		"another transition": func(x *Answer) { x.By = id(61) }, "nothing read back": func(x *Answer) { x.What = [32]byte{} },
	}
	good := w.does(p.Waits[0].Order)
	for name, change := range answers {
		x := must[Answer](t)(DecodeAnswer(good))
		change(&x)
		_, err := w.goes(a, nil, must[[]byte](t)(x.Encode()))
		wants(t, "an answer of "+name, err, ErrAnswer)
	}
	_, err := w.goes(a, nil, flip(good))
	wants(t, "a damaged answer", err, ErrPaper)
	for p.Waits[0].Step == StepShut {
		var shut [][]byte
		for _, x := range p.Waits {
			shut = append(shut, w.does(x.Order))
		}
		p = must[Progress](t)(w.goes(a, nil, shut...))
	}
	x := must[Answer](t)(DecodeAnswer(w.does(p.Waits[0].Order)))
	x.What[0] ^= 1
	_, err = w.goes(a, nil, must[[]byte](t)(x.Encode()))
	wants(t, "an answer that read other files back", err, ErrAnswer)
	if _, err := w.ends(a, nil); err != nil {
		t.Fatal(err)
	}
	w.over(a)
}

// A rollback that is given up before its commit is followed by one that supersedes it. The old directories are shut once, and the new ones of the
// first are old ones for the second.
func TestARollbackBeginsAgain(t *testing.T) {
	for _, stop := range []string{"L2 behind", string(StepView), string(StepRecord), string(StepRetire), "L7 before", "L7 behind"} {
		t.Run(stop, func(t *testing.T) {
			w := newWorld(t)
			first := w.approved(w.in)
			w.stopsAt(first, stop)
			w.abandons()
			w.in = w.input(id(62), id(60))
			second := w.approved(w.in)
			if p := lossOf(t, second); len(p.Preserve) != 3 {
				t.Fatalf("%+v", p)
			}
			lost := w.dir
			w.dir += "-2"
			_, err := w.ends(second, nil)
			if err != nil {
				t.Fatal(err)
			}
			w.over(second)
			w.dir = lost
			if stop != "L7 behind" {
				_, err := w.goes(first, nil)
				wants(t, "the first one goes on", err, ErrBeginAgain)
			}
		})
	}
}

// Without its name nobody can make a plan beside a rollback that runs, whether etcd or only a mark knows it.
func TestAnotherRollbackHasToBeNamed(t *testing.T) {
	w := newWorld(t)
	early := w.memory.SaveRevision()
	w.stopsAt(w.approved(w.in), string(StepView))
	w.abandons()
	_, err := MakePlan(t.Context(), w.etcd, w.input(id(62)))
	wants(t, "a hold", err, coord.ErrLossHold)
	if err := w.memory.RestoreRevision(early); err != nil {
		t.Fatal(err)
	}
	if _, err = MakePlan(t.Context(), w.etcd, w.input(id(62))); !errors.Is(err, ErrNoPlan) {
		t.Fatalf("a mark: %v", err)
	}
	a := w.approved(w.input(id(62), id(60)))
	w.dir += "-2"
	if _, err := w.ends(a, nil); err != nil {
		t.Fatal(err)
	}
	w.over(a)
}

// etcd is put back to a state from before L2. The run says so and changes nothing, whatever it has reached.
func TestEtcdFromBeforeTheReservation(t *testing.T) {
	for _, stop := range []string{"L2 behind", string(StepView), string(StepAuthority), "L7 before", "L7 behind"} {
		t.Run(stop, func(t *testing.T) {
			w := newWorld(t)
			early := w.memory.SaveRevision()
			a := w.approved(w.in)
			w.stopsAt(a, stop)
			if err := w.memory.RestoreRevision(early); err != nil {
				t.Fatal(err)
			}
			_, err := w.goes(a, nil)
			if stop == "L2 behind" { // the log does not know that etcd ever answered, so L2 is made again
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			wants(t, "the run", err, ErrBeginAgain)
			if _, err := w.etcd.GetRollback(t.Context(), id(60)); !errors.Is(err, coord.ErrNotFound) {
				t.Fatal(err)
			}
		})
	}
}
