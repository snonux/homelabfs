package participant

import (
	"errors"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The place of the steps, and who goes first (T6 slice 6i-3, C39, task ad5;
// docs/spec/Takeover/16-the-steps-at-a-serving-node.md).

// The place is taken at once or not at all. Whoever finds it taken hears at once by which attempt and
// step, and since when: the same request again, another step, another attempt.
func TestBusyAtOnce(t *testing.T) {
	etcd := nine()
	root, _, door := asked(t, etcd)
	hangs, let := make(chan struct{}), make(chan struct{})
	root.set(func(n int, _, _ string) error {
		if n == 1 {
			close(hangs)
			<-let
		}
		return nil
	})
	first, told := requestTo(t, StepGate, launch(nodeA, life1)), make(chan error, 1)
	go func() { _, err := askDoor(t, door, first); told <- err }()
	<-hangs
	time.Sleep(20 * time.Millisecond)
	for _, r := range []Request{first, requestTo(t, StepRights, launch(nodeA, life1))} {
		err := within(t, "an ask beside another", func() error { _, err := askDoor(t, door, r); return err })
		body, ok := Refused{Err: err}.Reply(askOf(r))
		if !ok || body.Name() != "BUSY" || body.Waiting < 20 || body.Waiting > 60_000 || !strings.Contains(body.Detail, first.Key.Attempt.String()) || !strings.Contains(body.Detail, "step 19") {
			t.Errorf("%+v, %v", body, err)
		}
	}
	close(let)
	if err := <-told; err != nil {
		t.Fatal(err)
	}
	if _, err := askDoor(t, door, first); err != nil {
		t.Fatal(err)
	}
}

// besideAStep is a door that three installs came to while a step ran: x and y, which can be tried again,
// and one that has no chance. The step has ended, and its answer is stored.
func besideAStep(t *testing.T) (door *Door, ask Request, x, y record.Hash) {
	t.Helper()
	x, y = record.Hash{1}, record.Hash{2}
	calls := 0
	_, _, door = behindDoor(t, func() error {
		if calls++; calls == 3 { // after the step, before its answer goes out
			for _, by := range []record.Hash{x, {}, y} {
				if _, err := door.Shut(by); !errors.Is(err, ErrAsked) || errors.Is(err, ErrOtherInstall) {
					t.Errorf("an install beside a step: %v", err)
				}
			}
		}
		return nil
	})
	ask = requestTo(t, StepGate, launch(nodeA, life1))
	if _, err := askDoor(t, door, ask); err != nil {
		t.Fatal(err)
	}
	return door, ask, x, y
}

// An install that waits goes before every ask, also one for a stored answer, until it had its turn. It
// takes only its own mark along, but if it installed there is no step left to go before.
func TestAnInstallThatWaitsGoesFirst(t *testing.T) {
	for _, installed := range []bool{false, true} {
		door, ask, x, y := besideAStep(t)
		later := requestTo(t, StepPreserve, launch(nodeA, life1))
		busy := func(because string) {
			t.Helper()
			for _, r := range []Request{ask, later} {
				_, err := askDoor(t, door, r)
				if body, ok := (Refused{Err: err}).Reply(askOf(r)); !ok || body.Name() != "BUSY" || !strings.Contains(body.Detail, because) {
					t.Fatalf("%s: %+v, %v", because, body, err)
				}
			}
		}
		busy("waits and goes first")
		done, err := door.Shut(x)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := door.Shut(record.Hash{3}); !errors.Is(err, ErrOtherInstall) || errors.Is(err, ErrAsked) {
			t.Fatalf("beside another install: %v", err)
		}
		busy("being installed")
		if done(installed); installed {
			if _, err := askDoor(t, door, ask); !errors.Is(err, ErrNoSteps) {
				t.Fatal(err)
			}
			continue
		}
		busy("that of 0200000000000000")
		if done, err = door.Shut(y); err != nil {
			t.Fatal(err)
		}
		done(false)
		for _, r := range []Request{ask, later} { // that of the third install left no mark
			if _, err := askDoor(t, door, r); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// An install that is refused before it comes to the door takes its own mark back, and no other.
func TestAnInstallThatGivesUp(t *testing.T) {
	door, ask, x, y := besideAStep(t)
	for _, by := range []record.Hash{x, y} {
		if _, err := askDoor(t, door, ask); !errors.Is(err, ErrInstalling) {
			t.Fatal(err)
		}
		door.GiveUp(by)
	}
	if _, err := askDoor(t, door, ask); err != nil {
		t.Fatal(err)
	}
}

// A mark goes by itself if nobody repeats the install, and a repeat keeps it, with the time of the first.
func TestAMarkThatNobodyRepeats(t *testing.T) {
	door, ask, x, _ := besideAStep(t)
	if door.place.markFor != door.limit {
		t.Fatal(door.place.markFor)
	}
	if door.KeepMarks(time.Second); door.place.markFor != door.limit {
		t.Fatal("shorter than an ask")
	}
	if door.KeepMarks(time.Hour); door.place.markFor != time.Hour {
		t.Fatal(door.place.markFor)
	}
	first := door.place.marks[waiter{by: x}].first
	door.place.markFor = 50 * time.Millisecond
	clear(door.place.marks)
	leave, err := door.place.enter(ask.Key)
	if err != nil {
		t.Fatal(err)
	}
	door.place.marks[waiter{by: x}] = mark{first, first}
	if _, err := door.Shut(x); !errors.Is(err, ErrAsked) {
		t.Fatal(err)
	}
	if m := door.place.marks[waiter{by: x}]; m.first != first || !m.until.After(first) || time.Until(m.until) > 50*time.Millisecond {
		t.Fatalf("%+v", m)
	}
	leave()
	time.Sleep(time.Until(door.place.marks[waiter{by: x}].until))
	if _, err := askDoor(t, door, ask); err != nil {
		t.Fatalf("a mark that nobody repeats: %v", err)
	}
	if len(door.place.marks) != 0 {
		t.Fatal("it is still there")
	}
}

// C77: a request that no message can carry is not copied, and its answer is the one of a node that would
// have looked at it. The largest that fits is copied whole.
func TestARequestLargerThanAMessage(t *testing.T) {
	root, _, door := behindDoor(t, noEmergency)
	r := sized(t, requestTo(t, StepRights, launch(nodeA, life1)), 4096, 4096)
	calls := root.n
	if _, err := askDoor(t, door, r); root.n != calls {
		t.Fatal("it was looked at")
	} else {
		refusedAs(t, r, err, "NEVER(answer-too-large)")
	}
	fits := record.MaxStepCloses - 4 - 2*(len(record.Hash{})+4)
	for extra := range 2 {
		r.Closes[0].Promise, r.Closes[1].Promise = make([]byte, 7), make([]byte, fits-7+extra)
		own, err := r.own()
		if (err != nil) != (extra == 1) {
			t.Fatalf("%d bytes more than fit: %v", extra, err)
		}
		if err == nil && (own.digest() != r.digest() || &own.Closes[0] == &r.Closes[0] || &own.Closes[1].Promise[0] == &r.Closes[1].Promise[0]) {
			t.Fatal("not a copy")
		}
	}
}
