package fsservice

import (
	"bytes"
	"maps"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

func reviewReplayInput(t *testing.T) (TransactionRecovery, int, int, int) {
	t.Helper()
	in, stream, j := replayJournal(t)
	in.Evidence.ReplayArchive = true
	in.Evidence.Journals[j].Frames = in.Evidence.Journals[j].Frames[4:]
	if _, err := RecoverTransactions(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	for i, w := range in.Evidence.Witnesses {
		if w.Authority != in.Evidence.Checkpoint.Manifest.Authority || w.Disk.Node != stream.Origin {
			continue
		}
		for k, end := range w.Disk.Ends {
			if end.Stream == stream && end.Through >= 7 {
				return in, j, i, k
			}
		}
	}
	t.Fatal("missing original sealed end")
	return in, 0, 0, 0
}

// Keep both sources intact. A complete copy of the bytes does not
// compensate for an ambiguous or incomplete own-disk witness.
func TestReviewR15ReplayWitness(t *testing.T) {
	in, _, i, k := reviewReplayInput(t)
	for name, edit := range map[string]func(*origintxn.Witness, *selection.End){
		"other authority": func(w *origintxn.Witness, _ *selection.End) { w.Authority[0] ^= 1 },
		"other node":      func(w *origintxn.Witness, _ *selection.End) { w.Disk.Node[0] ^= 1 },
		"marked":          func(w *origintxn.Witness, _ *selection.End) { w.Disk.Mark = "lost" },
		"unread":          func(w *origintxn.Witness, _ *selection.End) { w.Disk.Unread = "unread" },
		"other journal":   func(_ *origintxn.Witness, e *selection.End) { e.Stream.Journal[0] ^= 1 },
		"trimmed":         func(_ *origintxn.Witness, e *selection.End) { e.First = 2 },
		"duplicate end": func(w *origintxn.Witness, e *selection.End) {
			w.Disk.Ends = append(w.Disk.Ends, *e)
		},
		"prefix hole with same count": func(_ *origintxn.Witness, e *selection.End) {
			e.Frames[e.Through+1] = e.Frames[2]
			delete(e.Frames, 2)
		},
		"different suffix before last": func(_ *origintxn.Witness, e *selection.End) {
			ref := e.Frames[6]
			ref.SHA256[0] ^= 1
			e.Frames[6] = ref
		},
	} {
		t.Run(name, func(t *testing.T) {
			trial := in
			trial.Evidence.Witnesses = slices.Clone(in.Evidence.Witnesses)
			w := &trial.Evidence.Witnesses[i]
			w.Disk.Ends = slices.Clone(w.Disk.Ends)
			e := &w.Disk.Ends[k]
			e.Frames = maps.Clone(e.Frames)
			edit(w, e)
			requireArchiveRefusal(t, trial)
		})
	}
	trial := in
	trial.Evidence.Witnesses = append(slices.Clone(in.Evidence.Witnesses), in.Evidence.Witnesses[i])
	requireArchiveRefusal(t, trial)
}

func TestReviewR15ReplayBeyondPrefix(t *testing.T) {
	in, j, i, k := reviewReplayInput(t)
	end := in.Evidence.Witnesses[i].Disk.Ends[k]
	t.Run("changed artifact wholly within suffix", func(t *testing.T) {
		for _, a := range in.Evidence.Checkpoint.Manifest.Archive {
			if a.Stream != end.Stream || a.First <= in.Evidence.ArchiveThrough[end.Stream] {
				continue
			}
			trial := in
			trial.Evidence.Archives = maps.Clone(in.Evidence.Archives)
			raw := bytes.Clone(trial.Evidence.Archives[a.Artifact])
			raw[len(raw)-1] ^= 1
			trial.Evidence.Archives[a.Artifact] = raw
			requireArchiveRefusal(t, trial)
			return
		}
		t.Fatal("missing archive beyond prefix")
	})
	t.Run("absent origin journal", func(t *testing.T) {
		trial := in
		trial.Evidence.Journals = slices.Delete(slices.Clone(in.Evidence.Journals), j, j+1)
		requireArchiveRefusal(t, trial)
	})
	t.Run("only final suffix frame absent", func(t *testing.T) {
		trial := in
		trial.Evidence.Journals = slices.Clone(in.Evidence.Journals)
		frames := slices.Clone(in.Evidence.Journals[j].Frames)
		last := slices.IndexFunc(frames, func(raw []byte) bool {
			ref, err := record.NormalReference(raw)
			return err == nil && ref == end.Frames[end.Through]
		})
		if last < 0 {
			t.Fatal("missing final frame in fixture")
		}
		trial.Evidence.Journals[j].Frames = slices.Delete(frames, last, last+1)
		requireArchiveRefusal(t, trial)
	})
}
