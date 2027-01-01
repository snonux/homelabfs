package daemoncli

import (
	"encoding/binary"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9d5, slice 6c3: what a daemon says about A's ledger, and the room it has for it.

// Each level is told once for a view, a jump over several in one line, and a new view
// starts anew.
func TestLedgerLevels(t *testing.T) {
	var l ledgerLog
	at := func(view fsapi.UUID, ids, objects int) int {
		return l.reached(view, logicalview.LedgerUse{IDs: ids, Objects: objects, Limit: 1000})
	}
	var told []int
	for n := range 1001 {
		for range 2 {
			if level := at(uuidN(1), n, 0); level != 0 {
				if level*10 != n {
					t.Errorf("%d %% told at %d of 1000", level, n)
				}
				told = append(told, level)
			}
		}
	}
	if !slices.Equal(told, []int{50, 75, 90, 95, 100}) {
		t.Fatalf("told %v", told)
	}
	if got := []int{at(uuidN(1), 1000, 0), at(uuidN(2), 499, 0), at(uuidN(2), 0, 920), at(uuidN(2), 940, 0), at(uuidN(2), 950, 0)}; !slices.Equal(got, []int{0, 0, 90, 0, 95}) {
		t.Fatalf("a new view tells %v", got)
	}
	// What counts falls once the nodes have their answers: a second filling is told again, a use that only goes up and down is not.
	if got := []int{at(uuidN(2), 260, 0), at(uuidN(2), 760, 0), at(uuidN(2), 249, 0), at(uuidN(2), 499, 0), at(uuidN(2), 760, 0)}; !slices.Equal(got, []int{0, 0, 0, 0, 75}) {
		t.Fatalf("a second filling tells %v", got)
	}
}

// ledger is what the admin socket of daemon m says about the ledger, or nil.
func (s *catchUpCluster) ledger(m int) *admin.Ledger {
	s.t.Helper()
	response, err := admin.Call(s.t.Context(), filepath.Join(s.configs[m].ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "replication-lag"})
	if err != nil || response.ReplicationLag == nil {
		s.t.Fatalf("daemon %d: %+v %v", m, response, err)
	}
	return response.ReplicationLag.Ledger
}

// The way on is a new volume, or with one ID for each launch the next view, and the log has to say the right one.
func TestLedgerMessageNamesTheWayOn(t *testing.T) {
	for _, level := range []int{50, 100} {
		old, renewed := ledgerMessage(logicalview.LedgerUse{}, level), ledgerMessage(logicalview.LedgerUse{Renewed: true}, level)
		if strings.Contains(old, "room again") || !strings.Contains(renewed, "takeover") || !strings.Contains(renewed, "room again") {
			t.Errorf("%d: %q and %q", level, old, renewed)
		}
	}
}

// Three real daemons with the key and a ledger of 12 entries: it fills up, every write
// is refused then, reads go on, and log and status say so. Without the key neither says
// anything and the same writes go on.
func TestLedgerFullInRealDaemons(t *testing.T) {
	const limit = 12
	for _, on := range []bool{true, false} {
		t.Run(fmt.Sprint(on), func(t *testing.T) {
			s := newCheckpointCluster(t)
			for m := range s.configs {
				s.configs[m].AllOriginRetirement = on
				writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
			}
			opts, given := everyFourSlots(), 0
			opts.assemble = func(_ Config, _ *vfs.OS, r *normalnode.ReplicationConfig) {
				if given = r.Roles.Limits.Ledger; on {
					r.Roles.Limits.Ledger = limit
				}
			}
			s.run(opts)
			if want := map[bool]int{true: ledgerLimit}[on]; given != want {
				t.Fatalf("the daemon's ledger takes %d, want %d", given, want)
			}
			file := s.must(2, createCommand(s.root(2), "file")).Attr.Object
			write := func(n int) fsapi.Errno {
				r, _ := s.call(1+n%2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(fmt.Sprintf("%02d", n))})
				return r.Code // which is the error too
			}
			for n := 2; n <= limit; n++ {
				if code := write(n); code != fsapi.OK {
					t.Fatalf("write %d: %v", n, code)
				}
			}
			if code := write(limit); (code == fsapi.NoSpace) != on || !on && code != fsapi.OK {
				t.Fatalf("a write more: %v", code)
			}
			if got := s.must(1, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 8}).Data; string(got) != fmt.Sprint(limit) {
				t.Fatalf("B reads %q", got)
			}
			if !on {
				if s.ledger(0) != nil || strings.Contains(s.logs[0].String(), "ledger") {
					t.Fatal("a word about the ledger without the key")
				}
				return
			}
			s.await("the last line", func() bool { return strings.Contains(s.logs[0].String(), ledgerFull) })
			if n := strings.Count(s.logs[0].String(), "ledger of operation IDs"); n > len(ledgerLevels) {
				t.Errorf("%d lines", n)
			}
			if l := s.ledger(0); l == nil || l.State != "STOPPED(ledger-full)" || l.IDs != limit || l.Limit != limit || s.ledger(1) != nil {
				t.Fatalf("status %+v", l)
			}
		})
	}
}

// A checkpoint of a real daemon whose ledger is full to the daemon's limit can be opened
// under the daemon's own limits and budget, with the answers table counted beside it.
func TestFullLedgerFitsTheDaemonsBudget(t *testing.T) {
	s := newCheckpointCluster(t)
	s.run(everyFourSlots())
	for n := range 8 {
		s.must(1+n%2, createCommand(s.root(1+n%2), fmt.Sprint(n)))
	}
	s.await("a checkpoint", func() bool { return s.checkpoints(0).Published >= 1 })
	s.stop()
	_, b := s.latest(0)
	id := func(n uint64) (u fsapi.UUID) {
		for i := range u {
			u[i] = 0xff
		}
		binary.BigEndian.PutUint64(u[:], n*0x9e3779b97f4a7c15|1<<63)
		return u
	}
	state := &b.State
	for n := uint64(1); len(state.Identities) < ledgerLimit; n++ {
		state.Identities = append(state.Identities, logicalview.RecoveryIdentity{ID: id(n), State: 3})
	}
	for n := uint64(1); len(state.Used) < ledgerLimit; n++ {
		object := fsapi.ObjectID{Home: b.Volume, Allocation: id(n)}
		state.Used = append(state.Used, object)
		state.Allocations = append(state.Allocations, logicalview.RecoveryAllocation{Object: object, Claim: id(n)})
	}
	roles, err := serveRoles(nil)
	if err == nil {
		err = retirementRoles(roles)
	}
	if err != nil {
		t.Fatal(err)
	}
	config := logicalview.Config{Authority: s.auth, Baseline: []storage.Snapshot{b.Snapshot}, Budget: roles.Budget, Verifier: everyPhase{}, Limits: roles.Limits}
	view, err := b.Restore(t.Context(), config, nil)
	if err != nil {
		t.Fatal(err)
	}
	if u := view.Ledger(); u.Percent() != 100 || !errors.Is(view.AskLedger(id(5)), fsapi.Stale) || !errors.Is(view.AskLedger(uuidN(99)), fsapi.NoSpace) {
		t.Fatalf("%+v", u)
	}
	t.Logf("in use: %+v", roles.Budget.Usage().Used)
}
