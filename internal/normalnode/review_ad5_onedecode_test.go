package normalnode

// Attack of the independent review of "one decode for each frame" (docs/reviews/REVIEW-ad5-one-decode.md, task ad5): I5 and V1 read the
// disk once for each ask now. A disk that changed before the ask still ends it, before anything is kept or served.

import (
	"errors"
	"os"
	"path"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// replaces puts raw where frame ref of node i is, or takes that frame away.
func (z *activating) replaces(i int, ref record.NormalRef, raw []byte) {
	z.t.Helper()
	dir := segment.OriginDirectory(ref.Stream)
	if ref.Stream.Origin != z.at(i).self.Node {
		dir = receiver.CopyDirectory(ref.Stream)
	}
	name, disk := dir+"/"+segment.FrameName(ref.Sequence), z.nodes[i].disk
	err := disk.Unlink(z.t.Context(), name)
	if err == nil && raw != nil {
		f, also := disk.Open(z.t.Context(), name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err = also; err == nil {
			_, err = f.WriteAt(z.t.Context(), raw, 0)
			err = errors.Join(err, f.Sync(z.t.Context()), f.Close())
		}
	}
	if err = errors.Join(err, disk.SyncDir(z.t.Context(), path.Dir(name))); err != nil {
		z.t.Fatal(err)
	}
}

// last is the last frame that node i has of kind, in a copy or in a journal of its own.
func (z *activating) last(i int, kind uint16, own bool) (ref record.NormalRef, raw []byte) {
	z.t.Helper()
	d, err := z.at(i).read(z.t.Context())
	if err != nil {
		z.t.Fatal(err)
	}
	for _, j := range d.disk.Journals {
		for _, b := range j.Frames {
			at, err := record.NormalReference(b)
			if err != nil {
				z.t.Fatal(err)
			}
			if at.Kind == kind && (at.Stream.Origin == z.at(i).self.Node) == own {
				ref, raw = at, slices.Clone(b)
			}
		}
	}
	if raw == nil {
		z.t.Fatal("no frame of kind", kind)
	}
	return ref, raw
}

func TestReviewOneDecodeTheDiskChangesBeforeI5AndV1(t *testing.T) {
	later := func(raw []byte) []byte { // another whole frame of the same place
		f, err := record.DecodeNormal(raw)
		if err == nil {
			f.Observed.Seconds++
			raw, err = record.EncodeNormal(f)
		}
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	flip := func(raw []byte) []byte { raw[len(raw)/2] ^= 1; return raw }
	for name, x := range map[string]struct {
		kind uint16
		own  bool
		to   func([]byte) []byte // nil takes it away
	}{
		"other":    {record.NormalSelectionKind, false, later},
		"damaged":  {record.NormalSelectionKind, false, flip},
		"recovery": {record.NormalRecoveryKind, true, flip},
		"manifest": {record.NormalTransitionManifestKind, true, nil},
	} {
		for _, first := range []bool{true, false} { // V1 without I5 before it, and with it
			z := behindI4(t, 950)
			if !first {
				if _, err := z.active(record.ReportActivated, 0); err != nil {
					t.Fatal(err)
				}
			}
			ref, raw := z.last(0, x.kind, x.own)
			if x.to != nil {
				raw = x.to(raw)
			} else {
				raw = nil
			}
			z.replaces(0, ref, raw)
			for _, what := range []uint8{record.ReportActivated, record.ReportServe} {
				says, err := z.active(what, 0)
				if err == nil || len(z.servers[0].calls) != 0 || first && z.kept(0) != nil {
					t.Fatalf("%s, ask %d: %+v, %v, %d calls, keeps %v", name, what, says, err, len(z.servers[0].calls), z.kept(0))
				}
				t.Log(name, first, what, err)
			}
		}
	}
}
