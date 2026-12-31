package exclusion_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// What the node of a daemon that was started again in its guest says counts for exactly the launches that the join records have in that
// guest. Nothing else is over by it: with any difference C3 waits as if nobody had said it.
func TestTheNodeSaysThatItsDaemonBeforeIsOver(t *testing.T) {
	older := launch(nodeC, 88)
	newCommand := takeover.NewCommand + id(nodeC).String()
	for what, x := range map[string]struct {
		run  func(*bench, *exclusion.Run)
		said func(*bench, *exclusion.Run) error
		want string
	}{
		"it says so":                   {want: ""},
		"it says it of another launch": {said: func(_ *bench, r *exclusion.Run) error { r.Daemon = launch(nodeC, 89); return nil }, want: newCommand},
		"it says it in another guest":  {said: func(_ *bench, r *exclusion.Run) error { r.Guest.Launch.Launch = id(97); return nil }, want: newCommand},
		"it does not say it":           {said: func(_ *bench, r *exclusion.Run) error { *r = exclusion.Run{}; return nil }, want: newCommand},
		"it does not answer":           {said: func(*bench, *exclusion.Run) error { return errAway }, want: "discovery"},
		"the launch had a view":        {run: func(_ *bench, r *exclusion.Run) { r.Views = []exclusion.View{{ID: viewOne}} }, want: newCommand},
		"it was in a guest that ended too": {run: func(_ *bench, r *exclusion.Run) {
			r.Guest.Launch = codec.NodeLaunch{Node: id(nodeC), Incarnation: id(96), Launch: id(97)}
		}, want: takeover.NoRecordedStop + id(nodeC).String()},
		"it is of the node that is lost": {run: func(b *bench, r *exclusion.Run) { r.Daemon, r.Guest = launch(nodeA, 88), target(b, nodeA) }, want: ""},
	} {
		t.Run(what, func(t *testing.T) {
			b := newBench(t)
			r := exclusion.Run{Daemon: older, Guest: target(b, nodeC)}
			if x.run != nil {
				x.run(b, &r)
			}
			b.runs = append(b.runs, r)
			var asked []record.UUID
			b.attach = func(c *exclusion.Config) {
				c.Ended = func(_ context.Context, _ record.NormalAuthority, node record.UUID) ([]exclusion.Run, error) {
					asked = append(asked, node)
					s := r
					if x.said != nil {
						if err := x.said(b, &s); err != nil {
							return nil, err
						}
					}
					return []exclusion.Run{s}, nil
				}
			}
			b.open()
			pair := [2]record.Launch{daemonB, daemonC}
			if err := b.exc.Look(t.Context(), b.auth, pair); takeover.WaitReason(err) != x.want || (err == nil) != (x.want == "") {
				t.Fatalf("%v, want %q", err, x.want)
			}
			got, err := b.exc.Ended(t.Context(), b.auth, pair)
			if want := x.want == "" && r.Daemon == older; slices.Contains(got, older) != want || len(got) > 1 || !want && len(got) > 0 || errors.Is(err, errAway) != (x.want == "discovery") {
				t.Fatal(got, err)
			}
			if slices.Contains(asked, id(nodeA)) || slices.Contains(asked, id(nodeB)) {
				t.Fatal("asked", asked)
			}
		})
	}
}

// The launch that granted is never over by the word of a later one, also where its node stays and B is lost: nobody but it knew what it granted.
func TestASequencerIsNotOverByTheWordOfItsNode(t *testing.T) {
	b := newBench(t)
	later := launch(nodeA, 90)
	b.runs = append(b.runs, exclusion.Run{Daemon: later, Guest: target(b, nodeA)})
	b.attach = func(c *exclusion.Config) {
		c.Ended = func(context.Context, record.NormalAuthority, record.UUID) ([]exclusion.Run, error) {
			return b.runs[:1], nil
		}
	}
	b.open()
	if got, err := b.exc.Ended(t.Context(), b.auth, [2]record.Launch{later, daemonC}); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
}
