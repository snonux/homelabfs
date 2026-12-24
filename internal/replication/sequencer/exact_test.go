package sequencer_test

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// With Config.Exact a plan that is not the requested mutation, byte for byte, is
// denied before the grant, and the next request gets the slot.
func TestExactDeniesAnotherPlan(t *testing.T) {
	set := record.Intent{Kind: 9, Arguments: record.Truncate{Object: file, Size: 3}}
	mode := uint16(0o600)
	for name, asked := range map[string]record.Intent{
		"nothing":           {},
		"another operation": {Kind: 10, Arguments: record.Setattr{Object: file, Mask: 1, Mode: &mode}},
		"another object":    {Kind: 9, Arguments: record.Truncate{Object: root, Size: 3}},
		"another argument":  {Kind: 9, Arguments: record.Truncate{Object: file, Size: 4}},
		"kind and type":     {Kind: 9, Arguments: record.Setattr{Object: file, Mask: 1, Mode: &mode}},
		"selected metadata": {Kind: 9, Arguments: set.Arguments, SelectedMetadata: []record.ObjectEdit{{Object: file}}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.exact = true
			f.rebuildMachine(f.ledger)
			f.intent = &asked
			want := fsapi.Unavailable
			if name == "kind and type" {
				want = fsapi.Invalid // no canonical form: a new look cures nothing
			}
			f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
			f.intent = &set
			f.submit(launchO2, 2, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
			next := f.ledger.Next()
			if e := f.step(sequencer.Denied); e.Code != want {
				t.Fatalf("denied with %v", e.Code)
			}
			if r := f.net.last(t, "reply"); r.to != launchO1 || r.reply.Code != uint16(want) || r.reply.Grant != nil {
				t.Fatalf("reply %+v", r)
			}
			if f.net.count("grant") != 0 || f.ledger.Next() != next {
				t.Fatal("the denied request left something")
			}
			if e := f.step(sequencer.Granted); e.Slot.Serial != 1 {
				t.Fatalf("next grant %+v", e)
			}
			f.origin(launchO2).complete(true)
		})
	}
}

// refuses is a planner that refuses everything with code.
type refuses struct{ code fsapi.Errno }

func (r refuses) Plan(context.Context, *logicalview.Observation, fsapi.Cred, fsapi.Command, fsapi.UUID, fsapi.ObjectID) (fsservice.Planned, error) {
	return fsservice.Planned{}, r.code
}

// Every final errno of the planner ends its request, also the two that the wire
// has no code for. One that did not would keep the head of the closure, and no
// other request of any node would ever get a turn.
func TestEveryRefusalFreesTheHead(t *testing.T) {
	for _, code := range fsapi.Errnos() {
		want := code
		switch code {
		case fsapi.OK, fsapi.Interrupted, fsapi.WouldBlock:
			continue // no planner's answer to a mutation; planned again
		case fsapi.TooManyLinks:
			want = fsapi.NoSpace
		case fsapi.NameTooLong:
			want = fsapi.Invalid
		}
		f := newFixture(t)
		f.refuses = refuses{code}
		f.rebuildMachine(f.ledger)
		f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
		if e, err := f.machine.Step(t.Context()); err != nil || e.Kind != sequencer.Denied || e.Code != want {
			t.Errorf("%v: %+v, %v", code, e, err)
		}
		hash, err := record.NormalAuthorityHash(f.authority)
		if err != nil {
			t.Fatal(err)
		}
		header := record.ControlHeader{Authority: hash, Closure: f.authority.Closure, Sender: launchA, Receiver: launchO1, Session: uid(70)}
		if _, err := record.EncodeControl(record.NormalControl{Header: header, Payload: f.net.last(t, "reply").reply}); err != nil {
			t.Errorf("%v: the reply cannot be sent: %v", code, err)
		}
		if e, err := f.machine.Step(t.Context()); err != nil || e.Kind != sequencer.Idle {
			t.Errorf("%v holds the head: %+v, %v", code, e, err)
		}
	}
}
