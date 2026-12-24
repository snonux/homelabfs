package daemoncli

import (
	"fmt"
	"testing"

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
