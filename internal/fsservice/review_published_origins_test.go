package fsservice

import (
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

func reviewGrantEffect(t *testing.T, f *logicalFixture, node fsapi.UUID, p Planned) origintxn.Effect {
	t.Helper()
	e := f.commit(p, node)
	result, err := record.DecodeNormal(e.Result)
	if err != nil {
		t.Fatal(err)
	}
	ref := result.Payload.(record.NormalResult).Grant
	frame, err := record.DecodeNormal(f.verifier.retained[ref])
	if err != nil {
		t.Fatal(err)
	}
	g := frame.Payload.(record.NormalGrant)
	w := &origintxn.OwnWrite{Authority: g.Slot.Authority, Serial: g.Slot.Serial, Grant: ref, Operation: frame.Operation, Commit: true, Volume: g.Origin.Volume, Mutation: g.Mutation, Origin: g.OriginLaunch}
	if g.OriginLaunch == f.config.Authority.Sequencer {
		return origintxn.Effect{Own: w}
	}
	return origintxn.Effect{Other: w}
}

// C creates the object, the sequencer writes it, and another origin
// changes its mode. Every receipt must still match the settled view.
func TestConfirmPublishedOrigins(t *testing.T) {
	f := newLogicalFixture(t)
	cred := logicalCred()
	create := f.plan(cred, fsapi.Command{Operation: fsapi.Create, Parent: f.local.c.Storage.Root, Name: "across", Mode: 0o640,
		Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
	first := reviewGrantEffect(t, f, uid(11), create)
	id := create.Operation.Object
	opened := f.observe(cred, fsapi.Command{Operation: fsapi.Open, Object: id, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}})
	write := f.plan(cred, fsapi.Command{Operation: fsapi.Write, Handle: opened.Handle, Data: []byte("original")})
	second := reviewGrantEffect(t, f, f.config.Authority.Sequencer.Node, write)
	mode := uint16(0o600)
	change := f.plan(cred, fsapi.Command{Operation: fsapi.Setattr, Object: id, Attributes: fsapi.Attributes{Mode: &mode}})
	third := reviewGrantEffect(t, f, uid(9), change)
	if first.Other == nil || second.Own == nil || third.Other == nil {
		t.Fatal("wrong origins")
	}
	state, err := f.view.CheckpointState(t.Context(), *f.view.Frontiers().Visible)
	if err != nil {
		t.Fatal(err)
	}
	h := TransactionHistory{images: slices.Clone(f.config.Baseline)}
	in := TransactionRecovery{MaxBytes: f.config.Limits.MaxSnapshotBytes}
	if err := h.replayEffects(t.Context(), in, []origintxn.Effect{first, second, third}, publishedReplay); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(h.images, state.Versions[0].Images) {
		t.Fatalf("replayed image differs, receipts %v (published %v)", h.images[0].Image.Receipts, state.Versions[0].Images[0].Image.Receipts)
	}
}
