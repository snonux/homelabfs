package normalnode

import (
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/vfs"
)

// older lets the journal of stream on disk end at frame last, as in an older state of that disk.
func (w *cutWorld) older(disk *vfs.Simulator, stream record.OriginStream, last uint64) {
	w.t.Helper()
	var lost []string
	w.files(disk, segment.OriginDirectory(stream), func(name string) bool {
		n := fileNumber(name)
		if strings.HasSuffix(name, ".hfsn") && n > last || strings.HasSuffix(name, ".seal") && (n+1)*4 > last {
			lost = append(lost, name)
		}
		return false
	}, nil)
	for _, name := range lost {
		if err := disk.Unlink(w.t.Context(), name); err != nil {
			w.t.Fatal(err)
		}
	}
}

// names6e2 are the names in the image of a recovery.
func names6e2(s *runStart) (out []string) {
	for _, e := range s.history.Images()[0].Image.Entries {
		out = append(out, e.Name)
	}
	slices.Sort(out)
	return out
}

// knowsNoLater takes from the store of starts of node m, which is closed, the notes of agreement behind the start last.
func (w *cutWorld) knowsNoLater(m int, last record.Hash) {
	w.t.Helper()
	for {
		s, err := keepstore.OpenStarts(w.t.Context(), w.disks[m], "starts", keepstore.StartLimits{Images: w.images()})
		if err != nil {
			w.t.Fatal(err)
		}
		at, ok := s.Agreed()
		_ = s.Close()
		if !ok {
			w.t.Fatal("it never knew that start")
		}
		if at.Digest == last {
			return
		}
		var notes []string
		w.files(w.disks[m], "starts/agreed", func(name string) bool {
			notes = append(notes, name)
			return false
		}, nil)
		if err := w.disks[m].Unlink(w.t.Context(), slices.Max(notes)); err != nil {
			w.t.Fatal(err)
		}
	}
}
