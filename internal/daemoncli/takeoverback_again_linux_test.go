//go:build linux

package daemoncli

// A node that came back behind a takeover and is started again and again, before the next takeover and in the middle of it (task ad5, T14;
// findings H1, H2 and M1 of its review).

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/approvals"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// The base comes behind the authority, and A takes it without a new start. Its daemon is started once more in the same guest, and B is lost.
// The command is refused before anybody stops, as no broker can stop that guest while A is in it. So the broker stops it, and it starts again.
// The operator has to say that the broker recorded that.
// As the second takeover then waits for a person, the guest of A starts once more: that attempt is over, and the next one ends.
func TestTheNodeThatCameBackStartsAgain(t *testing.T) {
	l := newWholeLab(t)
	second, copied := l.comesBack()
	p := l.p
	named := []string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[1].NodeID, "--authority", hexHash(second)}
	plan := func() []string { return planNamesOf(l.plan(0, named...).Blocks) }
	l.brings(copied[0])
	p.startsOnCopy(0)
	p.await("A under the successor", func() bool { return l.follows(second) })
	if got := plan(); !slices.Contains(got, takeover.BlockNoBase) {
		t.Errorf("without the base the plan of A has %v", got)
	}
	l.brings(copied[1])
	p.await("A with the base", func() bool { return len(plan()) == 0 })

	l.again(0)
	p.await("A under the successor, in the same guest", func() bool { return l.follows(second) })
	p.must(2, createCommand(p.root(2), "with A back"))
	for _, m := range []int{1, 2} {
		p.await("the copy of daemon "+itoa(m)+" at A", func() bool { return p.behind(m, 0) == 0 })
	}

	l.mu.Lock()
	l.at, l.lost = 0, l.node(1)
	l.mu.Unlock()
	l.stopOne(1)
	var r admin.TakeoverReply
	p.await("the refusal", func() bool {
		r, _, _ = l.give(0, "takeover-start", named...)
		return len(r.Refused) == 1 && r.Refused[0].Name == takeover.BlockCannotFence
	})
	if r.Attempt != "" || l.controller(0) != nil && l.controller(0).Reserved {
		t.Fatalf("%+v", r)
	}
	begins := func(args ...string) {
		t.Helper()
		p.await("a command that is taken", func() bool { // behind a start A knows its journals only a moment later
			var err error
			r, _, err = l.give(0, "takeover-start", append(slices.Clone(named), args...)...)
			return err == nil && r.Attempt != ""
		})
	}
	l.again(10)
	p.await("A under the successor, in a new guest", func() bool { return l.follows(second) })
	p.await("the refusal without a word about the stop of its guest before", func() bool {
		r, _, _ = l.give(0, "takeover-start", named...)
		return len(r.Refused) == 1 && r.Refused[0].Name == takeover.BlockCannotFence && strings.Contains(r.Refused[0].Reason, takeover.NoRecordedStop)
	})
	begins("--stops-recorded")
	p.await("the ask for a person", func() bool { return l.controller(0).Approval != nil })
	l.again(11)
	begins("--stops-recorded", "--supersede", r.Attempt)
	l.approvesEach(r.Attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	p.await("a write at A", func() bool {
		_, err := p.call(0, clientRoot, createCommand(p.root(0), "of the third authority"))
		return err == nil || errors.Is(err, fsapi.Exists)
	})
	for _, name := range []string{"of1", "of2", "of the second authority", "with A back"} {
		if _, err := p.call(0, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: p.root(0), Name: name, Unreferenced: true}); err != nil {
			t.Errorf("%s at A: %v", name, err)
		}
	}
}

// again starts the daemon of A again: in the same guest, or in the next one, before which the broker stopped the guest and recorded it.
func (l *wholeLab) again(guest byte) {
	l.t.Helper()
	l.stopOne(0)
	if guest > 0 {
		l.recorded(0, guest, l.node(1), l.node(2))
	}
	l.p.startsOnCopy(0)
}

// recorded is the broker that stops the guest of node m and records it, and the host that starts it again as guest.
func (l *wholeLab) recorded(m int, guest byte, owner, partner record.UUID) {
	l.t.Helper()
	got, err := l.p.ctl.GetGrant(l.t.Context(), uuidN(7))
	if err != nil {
		l.t.Fatal(err)
	}
	h := got.Grant.History
	members := []record.UUID{l.node(0), l.node(1), l.node(2)}
	slices.SortFunc(members, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	l.mu.Lock()
	l.rig.Fence(l.node(m), record.Authority{Volume: uuidN(7), Generation: h.Generation, Configuration: h.Configuration, Epoch: h.Epoch, Owner: owner, Partner: partner,
		Members: members, CoordinatorTerm: h.CoordinatorTerm, OwnerIncarnation: uuidN(91), PartnerIncarnation: uuidN(92)})
	l.rig.Boot(l.node(m), guest, true)
	l.mu.Unlock()
	l.boots(m, l.configs[m].AllOriginTakeoverGuestLaunch)
}

// approvesEach writes each approval that the controller asks for, until it is past C3.
func (l *wholeLab) approvesEach(attempt string) {
	l.t.Helper()
	id, err := fsapi.ParseUUID(attempt)
	if err != nil {
		l.t.Fatal(err)
	}
	did := map[string]bool{}
	for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		c := l.controller(l.at)
		if c.Over || c.Step != "C3" && len(did) > 0 {
			return
		}
		want := c.Approval
		if want == nil || did[want.File] {
			continue
		}
		did[want.File] = true
		if want.Stop && want.Node != l.lost.String() { // of an earlier guest of the pair the broker is only asked what it recorded
			l.t.Fatalf("a person is asked to let a guest of node %s be stopped, and %s is lost: %+v", want.Node, l.lost, *want)
		}
		l.mu.Lock()
		var target codec.Target
		for i := range 3 {
			for n := range byte(12) {
				g := l.rig.Guest(l.node(i)).Target
				g.Launch = exclusiontest.Launch(l.node(i), n)
				if x := approvals.TargetOf(g); x.Launch == want.Launch && x.Node == want.Node {
					target = g
				}
			}
		}
		run, err := l.rig.Run(l.t.Context(), id, target)
		l.mu.Unlock()
		raw, e := json.Marshal(approvals.Approval{Version: 1, Attempt: attempt, Number: want.Number, Run: run.String(), PlanSHA256: hex.EncodeToString(exclusiontest.PlanDigest[:]),
			Target: approvals.Target{VM: want.VM, Node: want.Node, Incarnation: want.Incarnation, Launch: want.Launch}})
		name := filepath.Join(l.dirs[l.at], want.File)
		if err = errors.Join(err, e, os.WriteFile(name+".new", raw, 0o600), os.Rename(name+".new", name)); err != nil {
			l.t.Fatal(err)
		}
	}
	l.t.Fatalf("%+v", l.controller(l.at))
}

// C dies as its takeover waits for a person, and starts again in a new guest. The new command there ends the takeover, and the pair serves: B
// had a session with the launch of C before, and has to take the one that the successor names.
func TestTheControllerStartsAgainInATakeover(t *testing.T) {
	l := newWholeLab(t)
	l.stopOne(0)
	first := l.begins(2)
	l.waitsForAPerson()
	l.stopOne(2)
	l.recorded(2, 10, l.node(0), l.node(1))
	l.startOne(2, l.opts())
	var attempt string
	l.p.await("a command that is taken", func() bool { // behind a start C knows its journals only a moment later
		r, _, err := l.give(2, "takeover-start", append(l.named(), "--stops-recorded", "--supersede", first)...)
		attempt = r.Attempt
		return err == nil && attempt != ""
	})
	l.approvesEach(attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	if _, hash, _ := l.serves[2].node.Replication().InstalledAuthority(); !l.serves[2].node.Replication().PairWasReady(hash) {
		t.Fatal("C says FINISHED, and was not READY with B yet")
	}
	l.p.await("the pair READY", func() bool {
		return l.serves[1].node.Replication().Ready() == nil && l.serves[2].node.Replication().Ready() == nil
	})
	l.p.await("a write at C", func() bool {
		_, err := l.p.call(2, clientRoot, createCommand(l.p.root(2), "of the second authority"))
		return err == nil || errors.Is(err, fsapi.Exists)
	})
	for _, name := range []string{"of1", "of2"} {
		if _, err := l.p.call(2, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: l.p.root(2), Name: name, Unreferenced: true}); err != nil {
			t.Errorf("%s at C: %v", name, err)
		}
	}
}
