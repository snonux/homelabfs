package daemoncli

import (
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// Task tg5: with all_origin_nameless_end a save by rename in three real daemons ends the
// file that it replaces, for both clients, and A's checkpoint says so. Without it the
// replaced file stays readable by its ID.
func TestNamelessEndInDaemons(t *testing.T) {
	for _, on := range []bool{true, false} {
		t.Run(fmt.Sprint(on), func(t *testing.T) {
			s := newCheckpointCluster(t)
			for m := range s.configs {
				s.configs[m].AllOriginRetirement, s.configs[m].AllOriginNamelessEnd = true, on
				writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
			}
			s.run(everyFourSlots())
			root := s.root(2)
			old := s.must(2, createCommand(root, "document")).Attr.Object
			s.must(1, fsapi.Command{Operation: fsapi.Write, Object: old, Data: []byte("old")})
			fresh := s.must(2, createCommand(root, ".tmp")).Attr.Object
			s.must(2, fsapi.Command{Operation: fsapi.Write, Object: fresh, Data: []byte("new")})
			s.must(2, fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: ".tmp", Destination: root, DestinationMount: root.Home, NewName: "document"})
			for _, m := range []int{1, 2} {
				if got := s.must(m, fsapi.Command{Operation: fsapi.Read, Object: fresh, Size: 8}).Data; string(got) != "new" {
					t.Fatalf("daemon %d reads %q", m, got)
				}
				want := fsapi.OK
				if on {
					want = fsapi.NotFound
				}
				if r, _ := s.call(m, clientRoot, fsapi.Command{Operation: fsapi.Read, Object: old, Size: 8}); r.Code != want {
					t.Fatalf("daemon %d reads the replaced file: %v, want %v", m, r.Code, want)
				}
			}
			s.must(1, createCommand(s.root(1), "after"))
			s.await("a checkpoint", func() bool { o := s.checkpoints(0); return o.Published > 0 && o.Err == nil })
			s.stop()
			if _, b := s.latest(0); b.NamelessEnd() != on {
				t.Fatalf("the checkpoint says %v", b.NamelessEnd())
			}
		})
	}
}

// A daemon reads the key only when it starts, and a restarted A refuses its authority for the
// data on its disk. If the key was changed meanwhile, the log and the status of A say so;
// with the key as it was, neither does. No file changes.
func TestNamelessKeyChangedOverARestart(t *testing.T) {
	const key = "all_origin_nameless_end"
	for on, state := range map[bool]string{true: "MISSING(" + key + ")", false: "REFUSED(" + key + ")"} {
		t.Run(fmt.Sprint("made with ", on), func(t *testing.T) {
			s := newCheckpointCluster(t)
			set := func(on bool) {
				for m := range s.configs {
					s.configs[m].AllOriginRetirement, s.configs[m].AllOriginNamelessEnd = true, on
					writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
				}
			}
			set(on)
			s.run(everyFourSlots())
			for n := range 6 {
				s.must(1+n%2, createCommand(s.root(1+n%2), fmt.Sprint("file ", n)))
			}
			s.await("a checkpoint", func() bool { o := s.checkpoints(0); return o.Published > 0 && o.Err == nil })
			s.stop()
			s.reboot(func(int, string) {})
			before := s.journalFiles(0)
			for _, now := range []bool{!on, on} {
				set(now)
				s.start(everyFourSlots())
				if now != on { // the second start finds the authority file
					s.install(0, 1)
				}
				s.refuses(0, "origin-v3", "closure-v3")
				said := strings.Contains(s.logs[0].String(), key)
				if now == on {
					// The status has nothing to say then, as of any A without an authority.
					response, err := admin.Call(t.Context(), filepath.Join(s.configs[0].ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "replication-lag"})
					if said || err == nil || response.ReplicationLag != nil || response.Error != "replication lag unavailable" {
						t.Errorf("the key as it was: the log names it %v, the status is %+v, %v", said, response, err)
					}
				} else if l := s.ledger(0); !said || l == nil || l.State != state {
					t.Errorf("the key changed: the log names it %v, the status is %+v, want %s", said, l, state)
				}
				s.stop()
			}
			if !maps.Equal(before, s.journalFiles(0)) {
				t.Fatal("the restarted A changed its files")
			}
		})
	}
}
