package daemoncli

import (
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// An intact normal frame can belong to another volume even when every
// component of its containing directory names the local unit.
func TestReviewM15ForeignFrame(t *testing.T) {
	for _, copyTree := range []bool{false, true} {
		t.Run(map[bool]string{false: "origin", true: "replica"}[copyTree], func(t *testing.T) {
			s := newServeCluster(t)
			first := startSolo(t, s, 0, defaultServeOptions, func(*Config) {})
			stream := record.OriginStream{
				Cluster: uuidN(1), Volume: uuidN(7), Generation: uuidN(31), Configuration: uuidN(32),
				Epoch: 1, Origin: first.node.Identity().Node, Journal: first.roles.Journal,
			}
			closeSolo(t, first)
			c := s.configs[0]
			root := filepath.Join(c.ControlDir, "normal-journal")
			if copyTree {
				stream.Origin = uuidN(80)
			}
			foreign := stream
			foreign.Volume = uuidN(61)
			raw := restartCopyFrame(t, foreign, 1, 71)
			if copyTree {
				placeRestartCopy(t, root, stream, raw, "complete")
			} else {
				dir := filepath.Join(root, segment.OriginDirectory(stream))
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, segment.FrameName(1)), raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			checkInventoryRefusal(t, c, "FOREIGN")
		})
	}
}
