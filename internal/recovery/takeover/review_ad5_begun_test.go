package takeover

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Both disks show the beginning from message at on, at either node. Up to the last answer about the holdings that ends the attempt; no
// survey is closed over it that asked later, whichever step the controller is in.
func TestReviewT15BegunAtEachMessage(t *testing.T) {
	for _, x := range [][2]byte{{nodeC, nodeB}, {nodeB, nodeC}} {
		found, passed := 0, 0
		for at := 1; ; at++ {
			d := surveyed3(t)
			lastHolds, set := 0, false
			d.before = func(q *ReportCall) error {
				if d.sent >= at && !set {
					set = true
					of := d.papers[id(x[1])]
					stream := streamOf(of.self)
					d.papers[id(x[0])].began = []record.BegunFrame{{Stream: stream, Sequence: 90, Kind: record.NormalChoiceKind}}
				}
				if q.Ask.What == record.ReportHolds && q.Ask.To.Node == id(x[0]) {
					lastHolds = d.sent
				}
				return nil
			}
			s := d.atC()
			a := s.start(d.command())
			got := s.stops(a)
			if d.sent < at {
				break
			}
			switch {
			case strings.HasPrefix(got, "QUARANTINED(conflict:"), got == "WAITING(evidence:S5)": // the second: S5 was done, and its check asks again
				found++
			case lastHolds >= at:
				t.Fatalf("message %d: asked at %d, and %s", at, lastHolds, got)
			default:
				passed++
			}
		}
		if found < 5 || passed == 0 {
			t.Fatalf("%d found, %d passed", found, passed)
		}
	}
}

// The controller ends at each write, with its power, and starts again. The beginning is there from the start of the second one on: no
// attempt that was not beyond the activation comes past it.
func TestReviewT15BegunBehindAControllerThatStartsAgain(t *testing.T) {
	late := 0
	for at := 60; ; at++ {
		d := surveyed3(t)
		disk := newDisk(t, uint64(at), vfs.Tear, vfs.Random)
		s := d.sit(launch(nodeC, lifeC), disk)
		disk.Left, disk.Part = at, 1
		a, err := s.Start(t.Context(), d.command())
		if err == nil {
			_, err = a.Run(t.Context())
		}
		if !disk.Hit {
			if err != nil {
				t.Fatal(err)
			}
			break
		}
		before := d.sent
		disk.Left = -1
		_ = s.asks.Close()
		disk.Crash()
		d.again(nodeC, 90)
		b := d.papers[id(nodeB)]
		d.papers[id(nodeC)].began = []record.BegunFrame{{Stream: streamOf(b.self), Sequence: 90, Kind: record.NormalChoiceKind}}
		if by, _ := d.activated(); by == a.ID() {
			continue // S5 was before it
		}
		next := d.sit(launch(nodeC, 90), disk)
		cmd := d.command()
		cmd.Supersedes = []record.UUID{a.ID()}
		n := next.start(cmd)
		if got := next.run(n); !strings.HasPrefix(got, "QUARANTINED(conflict:") {
			t.Fatalf("write %d: %s (%s)", at, got, n.detail)
		}
		if slices.ContainsFunc(n.log.Records(), func(r transition.Record) bool { return r.Type == transition.TypeComplete && r.Step == codeS5 }) {
			t.Fatalf("write %d: S5 is complete", at)
		}
		if before > 0 {
			late++
		}
		_ = next.asks.Close()
	}
	if late < 15 {
		t.Fatalf("only %d writes in the survey", late)
	}
}
