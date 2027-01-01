package daemoncli

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Task 9d5, slice 2a, over loopback and real journals: C loses its connection or
// stops while it writes, and B goes on. Which message is lost is up to the
// timing here; every single one is in normalnode (client_holder_test.go).

// answer runs a create at daemon m in the background.
func (s *catchUpCluster) answer(m int, parent fsapi.ObjectID, name string) <-chan error {
	out := make(chan error, 1)
	command := createCommand(parent, name)
	command.Mount = uuidN(7)
	request := fsapi.NewRequest(clientRoot)
	if err := s.serves[m].node.Client().Dispatch(s.t.Context(), request, command); err != nil {
		out <- err
		return out
	}
	go func() {
		r, err := request.Completion().Wait(s.t.Context())
		if err == nil && r.Code != fsapi.OK {
			err = r.Code
		}
		out <- err
	}()
	return out
}

// again creates name at daemon m, and repeats what was certainly not done.
func (s *catchUpCluster) again(m int, parent fsapi.ObjectID, name string) {
	s.t.Helper()
	s.await(name, func() bool {
		_, err := s.call(m, clientRoot, createCommand(parent, name))
		if err != nil && !errors.Is(err, fsapi.Unavailable) {
			s.t.Fatalf("%s: %v; A: %v", name, err, s.serves[0].node.Carrier().LastError())
		}
		return err == nil
	})
}

func (s *catchUpCluster) exists(parent fsapi.ObjectID, name string) bool {
	s.t.Helper()
	// Without a mount nothing keeps an idle connection open (docs/spec/Transport.md), so a session of these tests ends after
	// the read timeout and a read says UNAVAILABLE until the next one is up. A read has no effect: it is asked again.
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		_, err := s.call(1, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: parent, Name: name, Unreferenced: true})
		if errors.Is(err, fsapi.Unavailable) && time.Now().Before(end) {
			continue
		}
		if err != nil && !errors.Is(err, fsapi.NotFound) {
			s.t.Fatalf("lookup of %s: %v", name, err)
		}
		return err == nil
	}
}

func TestClientIOHolderLosesItsConnection(t *testing.T) {
	s := newClientCluster(t)
	s.run(retentionServeOptions)
	root := s.root(2)
	s.must(2, createCommand(root, "first"))
	id := s.serves[0].node.Identity()
	var done, doubt int
	for round := range 8 {
		name := fmt.Sprintf("cut%d", round)
		answer := s.answer(2, root, name)
		time.Sleep(time.Duration(round) * 700 * time.Microsecond)
		if err := s.serves[2].node.Transport().ExpectIncarnation(id.Node, id.Incarnation); err != nil {
			t.Fatal(err)
		}
		err := <-answer
		s.again(1, root, "b-"+name)
		s.again(2, root, "c-"+name)
		switch exists := s.exists(root, name); {
		case err == nil && exists:
			done++
		case errors.Is(err, fsapi.IO):
			doubt++
		case errors.Is(err, fsapi.Unavailable) && !exists:
		default:
			t.Fatalf("round %d: %v, exists %v", round, err, exists)
		}
	}
	t.Logf("%d done, %d in doubt", done, doubt)
	if err := s.serves[0].node.Replication().SlotWait(); err != nil {
		t.Fatal(err)
	}
}

func TestClientIOHolderStopsCleanly(t *testing.T) {
	s := newClientCluster(t)
	s.run(retentionServeOptions)
	root := s.root(2)
	s.must(2, createCommand(root, "first"))
	answer := s.answer(2, root, "last")
	s.stopOne(2)
	err := <-answer
	s.again(1, root, "of-b")
	if exists := s.exists(root, "last"); exists != (err == nil) || err != nil && !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("the last write: %v, exists %v", err, exists)
	}
}
