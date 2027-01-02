package olddir

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

func sha(raw []byte) record.Hash { return sha256.Sum256(raw) }

type journals struct {
	streams  []rollback.StatedStream        // as the directories say, and then with the last frame
	anchored map[record.OriginStream]uint64 // the first frame that a trim left, unless a resync began the copy there
	archived map[record.OriginStream][]span
	aside    map[record.OriginStream]bool             // there is a tree of it with what was set aside
	last     map[record.OriginStream]record.NormalRef // the last frame of each in an archive
	stores   []string                                 // each directory of closure checkpoints
	base     map[string][]byte                        // the baselines, until the manifest of each is known
	of       map[string]record.ClosureCheckpoint
}

type span struct{ first, last uint64 }

func newJournals() journals {
	return journals{anchored: map[record.OriginStream]uint64{}, archived: map[record.OriginStream][]span{}, aside: map[record.OriginStream]bool{}, last: map[record.OriginStream]record.NormalRef{}, base: map[string][]byte{}, of: map[string]record.ClosureCheckpoint{}}
}

func (r *reader) readJournals() error {
	root := filepath.Join(r.h.d.Control, journalName)
	entries, err := os.ReadDir(root)
	if err != nil {
		return unread(root, err)
	}
	if len(entries) == 0 {
		return unread(root, errors.New("it is empty, and a daemon of this node ran. Is its dataset mounted?"))
	}
	for _, e := range entries {
		letGo := strings.HasPrefix(e.Name(), "snapshot-let-go-") && strings.HasSuffix(e.Name(), ".log")
		if tornwitness.IsTree(e.Name()) != e.IsDir() || !e.IsDir() && !letGo {
			return unread(filepath.Join(root, e.Name()), errors.New("this version does not know the name in the journal root"))
		}
	}
	err = filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return unread(name, err)
		}
		in, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return r.directory(in)
		}
		return r.journalFile(in, name)
	})
	if err != nil {
		return err
	}
	for i := range r.journals.streams {
		if err := r.stream(&r.journals.streams[i]); err != nil {
			return err
		}
	}
	r.s.Streams = r.journals.streams
	slices.SortFunc(r.s.Streams, func(x, y rollback.StatedStream) int { return cmp.Compare(directoryOf(x), directoryOf(y)) })
	return errors.Join(r.checkpoints(), r.whole())
}

func directoryOf(s rollback.StatedStream) string {
	if s.Copy {
		return receiver.CopyDirectory(s.Stream)
	}
	return segment.OriginDirectory(s.Stream)
}

// streamOf gives the journal or the copy whose directory in is. Other trees have directories of the same form, for what was set aside.
func streamOf(in string) (s rollback.StatedStream, mine, ok bool) {
	stream, ok := tornwitness.StreamOfDirectory(in)
	s = rollback.StatedStream{Stream: stream, Copy: strings.HasPrefix(in, "replica-v3/")}
	return s, ok && directoryOf(s) == in, ok
}

func (r *reader) directory(in string) error {
	if s, mine, ok := streamOf(in); ok {
		r.named.value(s.Stream)
		if mine && (s.Stream.Origin == r.h.d.Node) == s.Copy {
			return unread(in, errors.New("a journal of this node among the copies, or one of another node among its own"))
		}
		if mine {
			r.journals.streams = append(r.journals.streams, s)
		} else {
			r.journals.aside[s.Stream] = true
		}
	}
	if parts := strings.Split(in, "/"); len(parts) == 3 && parts[0] == closurestore.Root {
		r.journals.stores = append(r.journals.stores, in)
	}
	return nil
}

func (r *reader) journalFile(in, name string) error {
	as, dir, base := journalName+"/"+in, path.Dir(in), path.Base(in)
	if _, mine, _ := streamOf(dir); mine {
		return r.note(as, name) // stream reads it in its place
	}
	if dir == tornwitness.BirthTree {
		if text, ok := strings.CutPrefix(base, tornwitness.BirthLaunch); ok {
			id, err := fsapi.ParseUUID(text)
			if err == nil {
				err = r.launched(name, id)
			}
			if err != nil {
				return unread(name, err)
			}
		}
		return r.note(as, name)
	}
	raw, err := r.read(&r.files, as, name)
	if err != nil {
		return err
	}
	if text, ok := strings.CutPrefix(in, segment.EndedMark); ok {
		h, err := hex.DecodeString(text)
		if err != nil || len(h) != len(record.Hash{}) {
			return unread(name, errors.New("it is no mark of an authority whose journals went"))
		}
		r.s.Cleared = append(r.s.Cleared, record.Hash(h))
		return nil
	}
	if strings.HasPrefix(in, closurestore.Root+"/") {
		if err := r.checkpointFile(in, base, raw); err != nil {
			return unread(name, err)
		}
		return nil
	}
	// What was set aside, and spool files. A whole frame there counts, and only a name of one promises that it is whole.
	if _, err := r.named.frame(raw); err != nil && (strings.HasSuffix(base, ".frame") || strings.HasSuffix(base, ".hfsn")) {
		return unread(name, err)
	}
	return nil
}

// checkpointFile takes a file of the closure checkpoints. A copy of a damaged one and a file that never got its name are only counted.
func (r *reader) checkpointFile(in, base string, raw []byte) error {
	id, isArtifact := strings.CutPrefix(base, "artifact-")
	if isArtifact {
		if sum := sha(raw); hex.EncodeToString(sum[:]) != id {
			return errors.New("it is not what its name says")
		}
	}
	switch {
	case strings.HasPrefix(base, "manifest-"):
		m, err := record.DecodeClosureCheckpoint(raw)
		if err != nil {
			return err
		}
		r.named.value(m)
		r.journals.of[path.Dir(in)+"/artifact-"+hex.EncodeToString(m.Baseline.SHA256[:])] = m
	case isArtifact && closurestore.IsArchive(raw):
		var out error
		stream, i, err := closurestore.ArchiveFrames(raw, func(ref record.NormalRef, frame []byte) error {
			if ref.Sequence > r.journals.last[ref.Stream].Sequence {
				r.journals.last[ref.Stream] = ref
			}
			out = errors.Join(out, r.frame(in, frame))
			return out
		})
		r.journals.archived[stream] = append(r.journals.archived[stream], span{i.First, i.Last})
		return err
	case isArtifact && baseline.IsClaims(raw):
		return baseline.ClaimsOf(raw, func(c logicalview.Claim) error { r.named.value(c); return nil })
	case isArtifact && baseline.IsBaseline(raw):
		r.journals.base[in] = raw
	case isArtifact:
		m, err := record.DecodeMixedClosureCheckpoint(raw)
		if err != nil {
			return fmt.Errorf("an artifact of an unknown form: %w", err)
		}
		r.named.value(m)
	}
	return nil
}

// frame takes a frame of a journal or of an archive of one.
func (r *reader) frame(name string, raw []byte) error {
	f, err := r.named.frame(raw)
	if err == nil && f.Creator.Node == r.h.d.Node {
		err = r.launched(name, f.Creator.Incarnation)
	}
	return err
}

// checkpoints reads each baseline with the manifest that names it. One without a manifest is of a publication that did not end.
func (r *reader) checkpoints() error {
	for in, raw := range r.journals.base {
		m, ok := r.journals.of[in]
		if !ok {
			continue
		}
		b, err := baseline.Decode(m, raw)
		if err != nil {
			return unread(in, err)
		}
		r.named.value(b.Cut)
		r.named.value(b.State)
	}
	for _, dir := range r.journals.stores {
		parts := strings.Split(dir, "/")
		c, err := fsapi.ParseUUID(parts[1])
		closure, err2 := fsapi.ParseUUID(parts[2])
		if err = errors.Join(err, err2); err == nil {
			_, _, err = closurestore.ReadCurrent(r.ctx, r.h.journal, c, closure) // only the store can say that the one that counts is gone
		}
		if err != nil {
			return unread(dir, err)
		}
	}
	return nil
}

// stream reads one journal or copy whole.
func (r *reader) stream(s *rollback.StatedStream) error {
	dir := directoryOf(*s)
	look := segment.LookAtOriginSource
	if s.Copy {
		look = receiver.LookAtCopy
	}
	src, _, err := look(r.ctx, r.h.journal, s.Stream, segment.OriginLimits{})
	if err != nil {
		return unread(dir, err)
	}
	if _, err := src.EachBack(r.ctx, func(raw []byte, _ record.NormalRef) (bool, error) { return true, r.frame(dir, raw) }); err != nil {
		return unread(dir, err)
	}
	if s.Last, err = src.LastFrame(r.ctx); err != nil {
		return unread(dir, err)
	}
	for _, a := range src.Anchors() {
		r.named.value(a.Ref)
		if last := r.journals.last[s.Stream]; s.Last == nil && a.First > 1 { // all of it was trimmed
			if last.Sequence != a.First-1 {
				return unread(dir, fmt.Errorf("it begins behind frame %d and has none, and no archive here has that one", a.First-1))
			}
			s.Last = &last
		}
		r.journals.anchored[s.Stream] = a.First
		if a.Basis == segment.AnchorResync {
			delete(r.journals.anchored, s.Stream)
		}
	}
	return nil
}

// whole wants each frame that a trim took in an archive here, or below a checkpoint here. It also wants the own journals to be as long as
// the checkpoints say, or they were set back.
func (r *reader) whole() error {
	for stream, first := range r.journals.anchored {
		next := uint64(1)
		spans := r.journals.archived[stream]
		slices.SortFunc(spans, func(x, y span) int { return cmp.Compare(x.first, y.first) })
		for _, in := range spans {
			if in.first <= next {
				next = max(next, in.last+1)
			}
		}
		if next < first && r.named.covered[stream]+1 < first {
			return unread(segment.OriginDirectory(stream), fmt.Errorf("the frames from %d to %d were trimmed, and neither an archive nor a checkpoint here has them", next, first-1))
		}
	}
	for _, s := range r.journals.streams {
		end := uint64(0)
		if s.Last != nil {
			end = s.Last.Sequence
		}
		if through := r.named.covered[s.Stream]; !s.Copy && end < through {
			return unread(directoryOf(s), fmt.Errorf("it ends with frame %d, and a checkpoint here has it up to %d: it was set back", end, through))
		}
	}
	return nil
}

func byBytes(x, y record.UUID) int { return bytes.Compare(x[:], y[:]) }

// own wants each journal of which something here names a frame that a launch of this directory wrote. One of a launch that is not of this directory was
// on a disk that is lost. So was one of a launch that disk-fill recorded on a new disk, if it found nothing of the journal at the other nodes: a promise
// names the last frame of its node, and that can be one that nobody else ever got. The statement says so for the plan, which
// finds such a journal as a copy of another node too (planning.written).
func (r *reader) own() error {
	lost, brought, err := cluster.FilledLost(r.h.d.Control)
	if err != nil {
		return unread(r.h.d.Control, err)
	}
	if len(lost) > 0 {
		r.s.Filled = &rollback.StatedFill{Launches: slices.SortedFunc(maps.Keys(lost), byBytes)}
		for b := range brought {
			r.s.Filled.Journals = append(r.s.Filled.Journals, rollback.StatedBrought{Authority: b.Authority, Journal: b.Journal})
		}
		slices.SortFunc(r.s.Filled.Journals, func(x, y rollback.StatedBrought) int {
			return cmp.Or(bytes.Compare(x.Authority[:], y.Authority[:]), byBytes(x.Journal, y.Journal))
		})
	}
	for stream, last := range r.named.written {
		if r.s.Filled.Lacks(last.Creator.Incarnation, stream, r.authorityOf) {
			continue
		}
		if stream.Origin != r.h.d.Node || !r.launches[last.Creator.Incarnation] || r.journals.aside[stream] || r.cleared(stream) ||
			slices.ContainsFunc(r.s.Streams, func(s rollback.StatedStream) bool { return s.Stream == stream }) {
			continue
		}
		return unread(segment.OriginDirectory(stream), fmt.Errorf("this node wrote it, something here names its frame %d, and it is gone", last.Sequence))
	}
	return nil
}

func (r *reader) authorityOf(hash record.Hash) *record.NormalAuthority {
	for _, raw := range r.s.Authorities {
		a, err := record.DecodeNormalAuthority(raw)
		if err != nil {
			continue // authorityData has read it
		}
		if h, err := record.NormalAuthorityHash(a); err == nil && h == hash {
			return &a
		}
	}
	return nil
}

func (r *reader) cleared(stream record.OriginStream) bool {
	for _, raw := range r.s.Authorities {
		a, err := record.DecodeNormalAuthority(raw)
		if err != nil {
			continue // authorityData has read it
		}
		if h, err := record.NormalAuthorityHash(a); err == nil && slices.Contains(r.s.Cleared, h) && rollback.Wrote(a, stream) {
			return true
		}
	}
	return false
}
