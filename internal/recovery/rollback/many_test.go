package rollback

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// A volume goes back to its first set also behind as many takeovers as it can have, each with its fence. etcd names every authority that ended, and a
// takeover behind it finds the restored one.
func TestARollbackBehindAllTakeovers(t *testing.T) {
	w := newWorld(t)
	pair := [2]record.Launch{w.set.OwnerPartner, {Node: id(4), Incarnation: id(33)}}
	last, ends := w.set, []record.Hash{hashOf(t, w.set)}
	for i := range record.MaxSeenLineage {
		attempt, fence := id(0), record.Hash{}
		binary.BigEndian.PutUint16(attempt[12:], uint16(i+1)) //nolint:gosec // 256 at most
		copy(fence[:], attempt[:])
		last = w.takesBy(attempt, []record.Hash{fence}, last, pair[i%2], pair[1-i%2], 0, 1, 2)
		ends = append(ends, hashOf(t, last))
	}
	w.top(1, hashOf(t, last), 4)
	a := w.approved(w.input(id(60)))
	if s := must[Summary](t)(Summarize(a.Planned)); s.Slots != 12-cutSlot+4 {
		t.Errorf("%d slots are lost", s.Slots)
	}
	must[Progress](t)(w.ends(a, nil))
	w.over(a)
	now := must[coord.ActivationRecord](t)(w.etcd.GetActivation(t.Context(), id(5))).Activation
	if len(now.Lineage) != len(ends)+1 {
		t.Errorf("etcd names %d authorities that ended, and not %d and the seed", len(now.Lineage), len(ends))
	}
	b := must[*bound](t)(bind(a.Plan, a.Terms, a.View))
	w.takes(99, b.next, b.next.OwnerPartner, record.Launch{Node: id(4), Incarnation: w.fresh[2].launch.Incarnation})
}

// Also what ended attempts left is ended, up to what etcd takes, and one more is refused by its number.
func TestTheMostAuthoritiesOfARollback(t *testing.T) {
	w := newWorld(t)
	s := &w.old[2].statement
	for i := 1; i < coord.MaxRolledBack; i++ {
		a := w.takenOver(2)
		a.FenceLineage = []record.Hash{{0xee, byte(i), byte(i >> 8)}}
		s.Authorities = append(s.Authorities, bytesOf(t, a))
	}
	a := w.approved(w.input(id(60)))
	must[Progress](t)(w.ends(a, nil))
	w.over(a)

	w = newWorld(t)
	w.old[2].statement.Authorities = append(s.Authorities, bytesOf(t, w.takenOver(3)))
	if _, err := MakePlan(t.Context(), w.etcd, w.input(id(60))); !errors.Is(err, fsapi.Unsupported) || !strings.Contains(err.Error(), fmt.Sprintf("%d authorities", coord.MaxRolledBack+1)) {
		t.Errorf("one more: %v", err)
	}
}
