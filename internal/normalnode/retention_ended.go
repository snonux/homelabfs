package normalnode

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The journals and copies of the authorities before the one that runs (docs/spec/Transactions/13-what-goes-behind-a-start.md,
// item 4). Once the nodes agreed on a start inside the running authority, no recovery reads them: it begins there
// or later. So each goes as a whole, below the same start as a trim. Its directory is moved into the
// reclaim directory in one step, so no reader ever finds a part of a journal, and is emptied there.
//
// Before the first one of an authority goes, a mark says so. A recovery that was handed no start would else take the
// missing journals for a loss.

const endedTrash = "over-"

func markOfEnded(hash record.Hash) string { return segment.EndedMark + fmt.Sprintf("%x", hash[:]) }

// In a mark are the volumes of its authority: a recovery passes over the journals of a volume that is not its own, and
// so over what is left of them. The last line is a sum over the mark's name and the lines before.
const endedHead = "ended\n"

func endedMark(name string, volumes []record.UUID) []byte {
	out := []byte(endedHead)
	for _, v := range volumes {
		out = append(out, v.String()+"\n"...)
	}
	return fmt.Appendf(out, "%x\n", sha256.Sum256(append([]byte(name+"\n"), out...)))
}

// endedVolumes reads the endedMark of name, and returns nothing for anything else.
func endedVolumes(name string, raw []byte) (out []record.UUID) {
	const sum = 2*sha256.Size + 1
	text, ok := strings.CutPrefix(string(raw[:max(0, len(raw)-sum)]), endedHead)
	for line := range strings.Lines(text) {
		v, err := fsapi.ParseUUID(strings.TrimSuffix(line, "\n"))
		if err != nil {
			return nil
		}
		out = append(out, v)
	}
	if !ok || !slices.Equal(endedMark(name, out), raw) {
		return nil
	}
	return out
}

// removeEnded is one pass over the journals of the authorities that are over.
func (c *CatchUp) removeEnded(ctx context.Context, r *catchUpRound) error {
	runs := c.roles.runs
	if r.ended || runs == nil || runs.starts == nil || runs.starts.takeovers == nil {
		return nil
	}
	g := r.trims
	ctx, release, err := g.repl.lease.take(ctx)
	if err != nil {
		return err
	}
	defer release()
	a, hash, generation, err := g.installed()
	if err != nil {
		return err
	}
	if err := emptyTrash(ctx, c.journals.backend); err != nil {
		return err
	}
	if at, ok := runs.starts.store.Agreed(); !ok || at.Authority != hash {
		return nil // before the record of the takeover is read, which can be large
	}
	took, ok, err := runs.starts.takeovers.Load(ctx, hash)
	if err != nil || !ok {
		return err
	}
	var ended []endedStream
	for _, before := range took.Predecessors {
		of, err := c.endedStreams(ctx, before, a)
		if err != nil {
			return err
		}
		ended = append(ended, of...)
	}
	ended = slices.DeleteFunc(ended, func(e endedStream) bool { return r.stays[e.stream] })
	if len(ended) == 0 {
		r.ended = true
		return nil
	}
	lease, err := g.o.Leases.Acquire(ctx, g.o.Stream.Volume)
	if err != nil {
		return err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultReleaseTimeout)
		defer cancel()
		_ = lease.Release(ctx)
	}()
	t := &gcTrim{g: g, authority: a, hash: hash, generation: generation, lease: lease, ev: lease.Evidence()}
	if t.ev.start == nil {
		return nil // a published checkpoint says nothing of them
	}
	if err := t.begins(t.ev.start); errors.Is(err, errTrimNoStart) {
		return nil // nobody agreed on a start of this authority yet
	} else if err != nil {
		return err
	}
	pins, err := t.pinsOfEnded()
	if err != nil {
		return err
	}
	if start, _, ok, err := t.start.store.LoadDigest(ctx, t.start.at.Digest); err != nil || !ok || start == nil {
		return errors.Join(fmt.Errorf("retention: the start %x that lets the earlier journals go cannot be read here", t.start.at.Digest[:4]), err)
	}
	gone := map[record.OriginStream]bool{}
	var bad []error // of own journals that cannot be judged: they stay, and hold no other one
	for _, e := range ended {
		if slices.ContainsFunc(pins, func(p retention.Pin) bool { return p.Stream == e.stream || p.Stream == (record.OriginStream{}) }) {
			continue // the next pass asks again
		}
		if !e.copy {
			stays, err := g.holdsRecords(ctx, c.journals.limits, e.stream)
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			if err != nil {
				bad = append(bad, fmt.Errorf("the journal %s of an authority that is over cannot be read whole, and stays: %w", e.stream.Journal, err))
				continue
			}
			if stays {
				if r.stays == nil {
					r.stays = map[record.OriginStream]bool{}
				}
				r.stays[e.stream] = true
				continue
			}
		}
		if _, _, now, ok := g.repl.installedAt(); !ok || now != generation || ctx.Err() != nil {
			return errors.Join(errRetentionReinstalled, context.Cause(ctx))
		}
		if err := g.floorOpen(a); err != nil {
			return err
		}
		if err := e.moveAway(context.WithoutCancel(ctx), c.journals.backend); err != nil {
			return err
		}
		gone[e.stream] = true
	}
	if len(gone) == 0 {
		return errors.Join(bad...)
	}
	err = emptyTrash(ctx, c.journals.backend)
	_, ierr := retention.RetireIntentsOf(ctx, c.journals.backend, reclaimDirectory, func(s record.OriginStream) bool { return gone[s] })
	return errors.Join(append(bad, err, ierr)...)
}

// pinsOfEnded are all pins of the survey, which has to be whole. A window keeps every journal: it says how much of one
// has to stay beyond what is needed, and of these nothing is.
func (t *gcTrim) pinsOfEnded() ([]retention.Pin, error) {
	for _, c := range append([]retention.Category{retention.CategoryReplica, retention.CategoryCheckpoint, retention.CategoryMembership}, retention.PinCategories...) {
		if !slices.Contains(t.ev.Surveyed, c) {
			return nil, fmt.Errorf("retention: %v was not surveyed, so the earlier journals stay", c)
		}
	}
	if t.ev.Holds == nil {
		return nil, errors.New("retention: no recovery hold source, so the earlier journals stay")
	}
	holds, err := t.ev.Holds.RecoveryHolds(t.g.o.Stream.Volume)
	if err != nil {
		return nil, err
	}
	v := slices.IndexFunc(t.authority.Volumes, func(v record.NormalVolume) bool { return v.Volume == t.g.o.Stream.Volume })
	if v < 0 {
		return nil, errors.New("retention: volume not in the installed authority")
	}
	for _, node := range t.authority.Volumes[v].Replicas {
		if !slices.Contains(t.authority.Admitted, node) {
			return nil, fmt.Errorf("retention: node %s has a copy of the volume and no part in the agreed start, so the earlier journals stay", node)
		}
	}
	pins := append(slices.Clone(t.ev.Pins), holds...)
	if t.g.o.WindowFrames > 0 {
		pins = append(pins, retention.Pin{Category: retention.CategoryWindow, ID: "window"})
	}
	return pins, nil
}

// holdsRecords reports whether an own journal has what the next lifetime reads back from it and no start has: a replica
// policy, or a record of the snapshot barrier that is not in the node's book (ownEvidencePins).
func (g *retentionGC) holdsRecords(ctx context.Context, limits segment.OriginLimits, stream record.OriginStream) (bool, error) {
	policy := false
	var records []record.NormalRef
	err := segment.ScanOriginSource(ctx, g.o.Backend, stream, limits, func(ref record.NormalRef, _ []byte) error {
		switch {
		case ref.Kind == record.NormalReplicaPolicyKind:
			policy = true
		case record.NormalSnapshotBarrierKind <= ref.Kind && ref.Kind <= record.NormalBackupReleaseKind:
			records = append(records, ref)
		}
		return nil
	})
	if err != nil || policy || len(records) == 0 {
		return policy, err
	}
	return g.o.Records == nil || g.o.Records.Durable(ctx, records) < len(records), nil
}

// endedStream is the directory of one stream of an authority that is over.
type endedStream struct {
	stream record.OriginStream
	hash   record.Hash
	copy   bool
	// volumes are all of that authority.
	volumes []record.UUID
}

func (e endedStream) directory() string {
	if e.copy {
		return "replica-v3/" + strings.TrimPrefix(segment.OriginDirectory(e.stream), "origin-v3/")
	}
	return segment.OriginDirectory(e.stream)
}

// endedStreams are this node's journals and copies under before, an authority that a followed. What was set aside of
// them stays, for the operator.
func (c *CatchUp) endedStreams(ctx context.Context, before, a record.NormalAuthority) (out []endedStream, err error) {
	hash, err := record.NormalAuthorityHash(before)
	if err != nil {
		return nil, err
	}
	var volumes []record.UUID
	for _, v := range before.Volumes {
		volumes = append(volumes, v.Volume)
	}
	for _, v := range before.Volumes {
		if !slices.ContainsFunc(a.Volumes, func(now record.NormalVolume) bool { return now.Volume == v.Volume && now.Epoch > v.Epoch }) {
			continue
		}
		for _, node := range before.Admitted {
			e := endedStream{hash: hash, volumes: volumes, copy: node != c.self.Node, stream: record.OriginStream{Cluster: before.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: node}}
			names, err := journalNames(ctx, c.journals.backend, path.Dir(e.directory()))
			if err != nil {
				return nil, err
			}
			for _, name := range names {
				id, err := fsapi.ParseUUID(name)
				if err != nil || id.String() != name {
					return nil, fmt.Errorf("normalnode: %s/%s is not a journal stream", path.Dir(e.directory()), name)
				}
				of := e
				of.stream.Journal = id
				out = append(out, of)
			}
		}
	}
	return out, nil
}

// moveAway takes the directory out of its tree, behind the mark.
func (e endedStream) moveAway(ctx context.Context, b segment.Backend) error {
	mark := markOfEnded(e.hash)
	if _, err := b.Stat(ctx, mark); errors.Is(err, fs.ErrNotExist) {
		if err := vfs.PublishFile(ctx, b, reclaimDirectory+"/ended.tmp", mark, endedMark(mark, e.volumes), nil); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if err := b.SyncDir(ctx, reclaimDirectory); err != nil { // an earlier start may have died before that
		return err
	}
	from := e.directory()
	if err := b.Rename(ctx, from, fmt.Sprintf("%s/%s%x", reclaimDirectory, endedTrash, sha256.Sum256([]byte(from)))); err != nil {
		return err
	}
	return errors.Join(b.SyncDir(ctx, reclaimDirectory), b.SyncDir(ctx, path.Dir(from)))
}

// emptyTrash removes what was moved away, also by an earlier start.
func emptyTrash(ctx context.Context, b segment.Backend) error {
	entries, err := readEntries(ctx, b, reclaimDirectory)
	if err != nil {
		return err
	}
	for _, e := range entries {
		dir := reclaimDirectory + "/" + e.Name
		if !e.Info.Mode.IsDir() || !strings.HasPrefix(e.Name, endedTrash) {
			continue
		}
		files, err := readEntries(ctx, b, dir)
		if err != nil {
			return err
		}
		for _, f := range files {
			if err := b.Unlink(ctx, dir+"/"+f.Name); err != nil {
				return err
			}
		}
		if err := b.SyncDir(ctx, dir); err != nil {
			return err
		}
		if r, ok := b.(interface {
			Rmdir(ctx context.Context, name string) error
		}); ok { // else an empty directory stays, as each lifetime leaves some
			if err := r.Rmdir(ctx, dir); err != nil {
				return err
			}
		}
	}
	return b.SyncDir(ctx, reclaimDirectory)
}
