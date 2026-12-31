package normalnode

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Two edges of LabMount.earlier (review of 250b3c90e). The history of x lacks the call of C in w, as one that begins above it does.
func reviewA1Edges(t *testing.T) (start *runStart, done func(gone bool) *doubt) {
	t.Helper()
	x := newPowerWorld(t, 77001, vfs.Lose)
	if !x.begin() {
		t.Fatal("dark")
	}
	x.asksOfC("three")
	x.cut(true)
	start, err := x.recoverOthers()
	if err != nil {
		t.Fatal(err)
	}
	return start, func(gone bool) *doubt {
		w := newPowerWorld(t, 77002, vfs.Lose)
		if !w.begin() {
			t.Fatal("dark")
		}
		id := w.asksOfC("four")
		if _, effect := w.toldC(id); !effect {
			t.Fatal("not done")
		}
		o, err := w.nodes[roleC].r.Origin()
		if err != nil {
			t.Fatal(err)
		}
		if gone {
			o.ForgetAnswered() // as Client.run does between the end of a call and its wait for the etcd gate
		}
		return &doubt{operation: id, hash: record.Hash{8}, origin: o, done: gone}
	}
}

// A second takeover comes between becameOf's look at the authority and earlier's look at the succession. The change was done.
func TestReviewA1TheAuthorityChangesWithinTheLook(t *testing.T) {
	start, call := reviewA1Edges(t)
	d := call(false)
	seen, now := record.Hash{9}, record.Hash{10}
	r := &Replication{authority: &record.NormalAuthority{}, hash: now, roles: &roleState{}}
	r.roles.inherited.Store(&succession{hash: now, before: []record.Hash{seen, d.hash}, runs: &inheritedRuns{start: start}})
	m := &LabMount{client: &Client{ctx: t.Context(), repl: r}}
	if _, found, err := m.earlier(seen, d); !found && err == nil {
		r, _ := toldBy(fsapi.Command{Operation: fsapi.Mkdir}, nextview.Answer{}, found)
		t.Errorf("a change that was done is said to be never done, without an error: its client hears %v and does it again", r.Code)
	}
}

// The gate of C closed for good behind the end of the change (doubts with done), so the origin has forgotten it.
func TestReviewA1DoneAndForgottenBelowTheStart(t *testing.T) {
	start, call := reviewA1Edges(t)
	d := call(true)
	now := record.Hash{9}
	r := &Replication{authority: &record.NormalAuthority{}, hash: now, roles: &roleState{}}
	r.roles.inherited.Store(&succession{hash: now, before: []record.Hash{d.hash}, runs: &inheritedRuns{start: start}})
	m := &LabMount{client: &Client{ctx: t.Context(), repl: r}}
	told, known := m.becameOf(fsapi.Cred{}, fsapi.Command{Operation: fsapi.Mkdir}, d)
	_, _, err := m.earlier(now, d)
	t.Logf("a change that was done, below the start: the client hears %v, known %v (%v)", told.Code, known, err)
	if told.Code == fsapi.Unavailable || errors.Is(err, errNotTold) {
		t.Error("it is asked again")
	}
}
