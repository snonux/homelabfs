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
// bytes on the disk (ready) and then with its name (written), and each ask. B is asked before C.
func attemptPoints(m int) (all []string) {
	b, c := "here", "there"
	if m == 2 {
		b, c = c, b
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
	write("step 6", "ask 3")           // D3 at B: the intent in each log
	ask("D3 " + b)
	write("ask 4", "step 7") // its answer, done
	write("step 8", "ask 5")
	ask("D3 " + c)
	write("ask 6", "step 9")
	write("step 10", "ask 7")
	ask("D4 " + b)
	write("ask 8", "step 11")
	write("step 12", "ask 9")
	ask("D4 " + c)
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
			s := newSeat(t, m, nowhere, false)
			s.stopOne(0)
			if r, _, err := s.start(m); err != nil {
				t.Fatal(r, err)
			}
			s.comesTo(m, "D5", func(c *admin.TakeoverController) bool { return c.Over && !c.Runs })
			if got, want := s.points(), attemptPoints(m); !slices.Equal(got, want) {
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
		for _, point := range attemptPoints(m) {
			t.Run(nameOf(m)+"/"+point, func(t *testing.T) {
				t.Parallel()
				killedSeat(t, m, point)
			})
		}
	}
}

func killedSeat(t *testing.T, m int, point string) {
	s := newSeat(t, m, point, false)
	s.stopOne(0)
	r, _, err := s.start(m)
	s.dies(point)
	points := attemptPoints(m)
	behind := func(p string) bool { return slices.Index(points, point) >= slices.Index(points, p) }

	c := s.controller(m)
	var stopped []string
	for i, p := range map[int]string{1: "ask 3 written", 2: "ask 5 written"} {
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
