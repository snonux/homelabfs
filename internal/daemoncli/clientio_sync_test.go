package daemoncli

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Use the daemon's real sessions, journal and write floor. Only the test
// selects the barrier path. The file writer and the caller of Sync differ.
func TestClientSyncOverSockets(t *testing.T) {
	s := newClientCluster(t)
	opts := retentionServeOptions
	opts.assemble = func(_ Config, _ *vfs.OS, r *normalnode.ReplicationConfig) {
		r.Client.Barriers = true
	}
	s.run(opts)
	file := s.must(1, createCommand(s.root(1), "before")).Attr.Object
	s.must(1, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("durable")})
	writer, caller, through := s.own(1), s.own(2), s.lastResult(1)
	s.must(2, fsapi.Command{Operation: fsapi.Sync, Object: file, Durability: fsapi.FileDurability})
	s.must(1, createCommand(s.root(1), "after"))
	s.stop()
	for _, raw := range s.framesOf(2, caller) {
		f, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		if b, ok := f.Payload.(record.NormalBarrier); ok {
			if len(b.Cuts) != 1 || b.Cuts[0].Selected.Slot.Serial != 2 {
				t.Fatal("wrong cut")
			}
			for _, src := range b.Sources {
				if src.Stream == writer && through > 0 && src.Through == through {
					return
				}
			}
		}
	}
	t.Fatal("caller's journal does not cover the writer's durable result")
}
