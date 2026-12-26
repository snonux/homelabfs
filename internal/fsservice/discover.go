package fsservice

import (
	"context"
	"io"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// heldJournal is one complete reading of the journal without an error, in memory: the start chooses
// its selection from these frames and replays the same ones, so the disk is not asked twice (task
// 6m5). It is an apply.EntrySource that lets go of each frame it hands on. The replay keeps every
// frame as the applied history in any case (apply.Result), so holding them here from the choice to
// the replay adds nothing to what a start holds at its most.
type heldJournal struct{ entries []segment.Entry }

func (h *heldJournal) Next(ctx context.Context) (segment.Entry, error) {
	if err := ctx.Err(); err != nil {
		return segment.Entry{}, err
	}
	if len(h.entries) == 0 {
		return segment.Entry{}, io.EOF
	}
	e := h.entries[0]
	h.entries[0] = segment.Entry{}
	h.entries = h.entries[1:]
	return e, nil
}

// readHeld fills h with a verified reading of the whole retained journal. After an error h is empty.
// see gets each frame before the ones after it are verified: what it gathers counts only without an
// error, and its own error ends the holding, not the verification (segment.ReadVerified).
func (s *Service) readHeld(ctx context.Context, h *heldJournal, see func(segment.Entry) error) error {
	err := segment.ReadVerified(ctx, s.config.Source, s.config.Stream, s.recovery(), s.firstFrame(), func(e segment.Entry) error {
		if err := see(e); err != nil {
			h.entries = nil
			return err
		}
		h.entries = append(h.entries, e)
		return nil
	})
	if err != nil {
		h.entries = nil
	}
	return err
}

// release is a HANDLE_RELEASE that the journal has.
type release struct {
	object fsapi.ObjectID
	ref    record.FrameRef
}

// discovery is what the first reading of a start gathers for the choice of the selection.
type discovery struct {
	selected apply.Selection
	releases []release
	frames   int
	bytes    int64
}

// discover reads the whole journal, fills what the service knows of it and chooses the selection. It
// returns the frames for the replay of just that.
func (s *Service) discover(ctx context.Context) (*heldJournal, error) {
	d := discovery{selected: apply.Selection{Proof: []byte("disposable-local-validation-v1"), Anchor: s.anchor}}
	held := &heldJournal{}
	if err := s.readHeld(ctx, held, func(e segment.Entry) error { return s.see(&d, e) }); err != nil {
		return nil, s.tornHelp(err)
	}
	if len(d.selected.Effects) == 0 {
		return nil, fsapi.Invalid
	}
	s.observedSource = d.selected.Through.Position
	if s.config.Validation != nil {
		s.selection = d.selected
	} else {
		s.selection = cloneSelection(s.config.Selection)
	}
	effects := make(map[record.FrameRef]bool, len(s.selection.Effects))
	for _, ref := range s.selection.Effects {
		effects[ref] = true
	}
	for _, r := range d.releases {
		if effects[r.ref] {
			s.releases[r.object] = append(s.releases[r.object], r.ref)
		}
	}
	return held, nil
}

// see is discover's step for one frame. It changes only s, which serves nothing yet and is thrown
// away if the reading fails.
func (s *Service) see(d *discovery, e segment.Entry) error {
	d.frames++
	d.bytes += int64(len(e.Bytes))
	s.prepared.see(e)
	s.disk.see(e.Record.Payload)
	if d.frames > s.config.Apply.MaxFrames || d.bytes > s.config.Apply.MaxBytes {
		return fsapi.NoSpace
	}
	s.ids[e.Record.Header.Operation] = true
	if r, ok := s.reserved[e.Record.Header.Operation]; ok {
		r.journaled = true
		s.reserved[e.Record.Header.Operation] = r
	}
	selected := &d.selected
	selected.Through = e.Reference
	switch p := e.Record.Payload.(type) {
	case record.VolumeInit:
		s.allocations[p.Root] = true
		selected.Effects = append(selected.Effects, e.Reference)
	case record.Mutation:
		s.sawObjects(p.Redo)
	case record.Prepared:
		s.sawObjects(p.Operation.Redo)
	case record.HandleRelease:
		d.releases = append(d.releases, release{p.Object, e.Reference})
		selected.Effects = append(selected.Effects, e.Reference)
	case record.Commit, record.HandlePin, record.Reclaim:
		selected.Effects = append(selected.Effects, e.Reference)
	}
	return nil
}

// sawObjects notes the objects that a mutation makes.
func (s *Service) sawObjects(r record.Redo) {
	for _, o := range r.Objects {
		if o.ExpectedRevision == 0 {
			s.allocations[o.Object] = true
		}
	}
}
