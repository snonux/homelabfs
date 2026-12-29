//go:build linux

package daemoncli

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// attemptPoints is everything that a controller at m does for one attempt, in its order: each record of its two logs, with its
// bytes on the disk (ready) and then with its name (written), and each ask. The daemon first is asked before the other one.
func attemptPoints(m, first int) (all []string) {
	one, other := "here", "there"
	if m != first {
		one, other = other, one
	}
	write := func(records ...string) {
		for _, r := range records {
			all = append(all, r+" ready", r+" written")
		}
	}
	ask := func(what string) {
		if all = append(all, what+" asked"); strings.HasSuffix(what, "there") {
			all = append(all, what+" sent")
		}
		all = append(all, what+" answered")
	}
	write("step 1", "volume 1")        // the header, and the volume is its own
	write("step 2", "ask 1", "step 3") // D1: the intent, what it found, done
	write("step 4", "ask 2", "step 5") // D2: the intent; behind the transaction the reservation; done
	write("step 6", "ask 3")           // D3 at the first node: the intent in each log
	ask("D3 " + one)
	write("ask 4", "step 7") // its answer, done
	write("step 8", "ask 5")
	ask("D3 " + other)
	write("ask 6", "step 9")
	write("step 10", "ask 7")
	ask("D4 " + one)
	write("ask 8", "step 11")
	write("step 12", "ask 9")
	ask("D4 " + other)
	write("ask 10", "step 13")
	write("step 14", "step 15") // D5
	return all
}

func nameOf(m int) string { return [...]string{"A", "B", "C"}[m] }

// The list of points is the whole of what the controller does, at B and at C. Whoever adds a record or an ask to an attempt
// finds here that the proof needs it too.
func TestTakeoverPointsAreAll(t *testing.T) {
	for _, m := range []int{1, 2} {
		t.Run(nameOf(m), func(t *testing.T) {
			t.Parallel()
			s := newSeat(t, seatPlan{m: m, point: nowhere})
			s.stopOne(0)
			if r, _, err := s.start(m); err != nil {
				t.Fatal(r, err)
			}
			s.comesTo(m, "D5", func(c *admin.TakeoverController) bool { return c.Over && !c.Runs })
			if got, want := s.points(), attemptPoints(m, 1); !slices.Equal(got, want) {
				t.Fatalf("the controller came to\n%s\nand the proof has\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

// The daemon of the controller is killed with kill -9 at every point. What is on its disk then says what an operator is told by
// its next launch: whether there is an attempt, and which nodes may have stopped. After an end at C the next command there comes
// to D5. After an end at B there is none, at no node, and every command says so.
func TestTakeoverControllerKilled(t *testing.T) {
	for _, m := range []int{2, 1} {
		for _, point := range attemptPoints(m, 1) {
			t.Run(nameOf(m)+"/"+point, func(t *testing.T) {
				t.Parallel()
				killedSeat(t, m, 1, point)
			})
		}
	}
	// The other order: while one node has stopped and the other one has not, it matters which one it is.
	for _, m := range []int{2, 1} {
		points := attemptPoints(m, 2)
		for _, point := range points[slices.Index(points, "ask 3 written"):slices.Index(points, "ask 5 written")] {
			t.Run(nameOf(m)+", C first/"+point, func(t *testing.T) {
				t.Parallel()
				killedSeat(t, m, 2, point)
			})
		}
	}
}

func killedSeat(t *testing.T, m, first int, point string) {
	s := newSeat(t, seatPlan{m: m, point: point, first: first})
	s.stopOne(0)
	r, _, err := s.start(m)
	s.dies(point)
	points := attemptPoints(m, first)
	behind := func(p string) bool { return slices.Index(points, point) >= slices.Index(points, p) }

	c := s.controller(m)
	var stopped []string
	for i, p := range map[int]string{first: "ask 3 written", 3 - first: "ask 5 written"} {
		if behind(p) {
			stopped = append(stopped, s.configs[i].NodeID)
		}
	}
	slices.Sort(stopped)
	if !slices.Equal(c.Stopped, stopped) || c.Runs || (s.reserved(m) != "") != behind("ask 2 ready") {
		t.Fatalf("%+v, want stopped %v; reserved %q", c, stopped, s.reserved(m))
	}
	s.honest()
	var live []string
	if !behind("volume 1 written") {
		if c.State != "NO_ATTEMPT" || !errors.Is(err, admin.ErrTakeoverUnknown) {
			t.Fatalf("%+v; the command: %+v, %v", c, r, err)
		}
	} else {
		if live = append(live, c.Attempt); c.State != "NEEDS_OPERATOR(controller-restarted)" || c.Attempt == "" || !c.Over || !strings.Contains(c.Needs, "at no node") {
			t.Fatalf("%+v", c)
		}
		if err != nil && !errors.Is(err, admin.ErrTakeoverUnknown) || err == nil && r.Attempt != c.Attempt {
			t.Fatalf("the command: %+v, %v", r, err)
		}
	}
	if m == 1 {
		s.noWayOn(live...)
		return
	}
	s.goesOn(live...)
}

// A command at C that takes the place of an attempt, killed at each record that it writes before its own D1. Both nodes have
// stopped, and that is what the status has to say at each of these points.
func TestTakeoverNextCommandKilled(t *testing.T) {
	for _, point := range []string{"2: step 1 ready", "2: step 1 written", "volume 2 ready", "volume 2 written", "volume 3 ready", "volume 3 written", "ask 11 ready", "ask 11 written"} {
		t.Run(point, func(t *testing.T) {
			t.Parallel()
			s := newSeat(t, seatPlan{m: 2, point: point})
			s.stopOne(0)
			r, _, err := s.start(2)
			if err != nil {
				t.Fatal(r, err)
			}
			first := r.Attempt
			s.atD5(first)
			if r, _, err := s.start(2, "--supersede", first); !errors.Is(err, admin.ErrTakeoverUnknown) {
				t.Fatal(r, err)
			}
			s.dies(point)
			c := s.controller(2)
			if len(c.Stopped) != 2 || c.State != "NEEDS_OPERATOR(controller-restarted)" || !c.Over {
				t.Errorf("%+v", c)
			}
			s.honest()
			live := []string{first}
			if c.Attempt != "" && c.Attempt != first {
				live = append(live, c.Attempt)
			}
			s.goesOn(live...)
		})
	}
}
