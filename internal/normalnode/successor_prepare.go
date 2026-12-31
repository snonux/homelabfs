package normalnode

// What a node of the pair does under the successor before the commit (I3, task ad5; docs/spec/Takeover/21-a-node-that-comes-back.md, "Before
// the commit"). From I4 on the volume has no other authority than this one, and the next takeover reads three things of this disk: the join
// record of the launch that the successor names, what the successor begins with, and a frame of that launch in its journal. If one is missing,
// the disk looks like one that lost it, and nobody passes over that. So all three are there before I4, and no rule has to tell the two apart.
//
// None of it is a right: the authority is in no etcd yet, this node goes on under the old one, and the epoch was reserved for this
// attempt alone. If the attempt ends without the commit, nobody ever reads them again.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"golang.org/x/sys/unix"
)

// preparation is what newReport hands to a report for I3; a test of the report alone has none.
type preparation struct {
	does func(ctx context.Context, next record.NormalAuthority, hash record.Hash, view *nextview.View) error
	did  func(ctx context.Context, next record.NormalAuthority, hash record.Hash) error // errUnprepared if something is not there; it writes nothing
}

var errUnprepared = errors.New("what this node prepared for the successor before the commit is not there")

func (n *Node) preparation(j *SharedJournals, journal record.UUID) *preparation {
	self := n.repl.local
	own := func(a record.NormalAuthority) record.OriginStream {
		v := a.Volumes[0]
		return record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: self.Node, Journal: journal}
	}
	return &preparation{
		does: func(ctx context.Context, next record.NormalAuthority, hash record.Hash, view *nextview.View) error {
			if err := n.join(ctx, next, hash); err != nil { // before the frame, as every frame of a launch is behind its record
				return err
			}
			if view != nil {
				if _, err := n.saveBase(ctx, hash, &succession{hash: hash, view: view}); err != nil {
					return err
				}
			}
			return j.begin(ctx, own(next), self)
		},
		did: func(ctx context.Context, next record.NormalAuthority, hash record.Hash) error {
			if err := n.takeover.fence.mayHaveRights(hash); err != nil {
				return fmt.Errorf("%w: %w", errUnprepared, err)
			}
			if on, _ := next.Runs(); on { // what it begins with is beside the seals (nodeReport.prepares)
			} else if ok, err := n.takeover.successors.hasBase(hash); err != nil {
				return err
			} else if !ok {
				return fmt.Errorf("%w: %s", errUnprepared, n.takeover.successors.BasePath(hash))
			}
			opened, err := j.openedWithin(ctx, own(next))
			if err == nil && (opened == nil || opened.Next() == 1) {
				err = fmt.Errorf("%w: a frame of this launch under the successor", errUnprepared)
			}
			return err
		},
	}
}

// begin gives stream its first frame, synced, if it has none.
func (s *SharedJournals) begin(ctx context.Context, stream record.OriginStream, self record.Launch) error {
	j, err := s.Journal(ctx, stream)
	if err != nil {
		return err
	}
	return j.Exclusive(ctx, func() error {
		if j.Next() != 1 {
			return nil
		}
		raw, err := record.EncodeNormal(receiver.OpeningOf(stream, self, s.limits))
		if err == nil {
			_, err = j.Append(ctx, raw)
		}
		return err
	})
}

// prepares does what stands above for next, or, without writes, wants to find it.
func (r *nodeReport) prepares(ctx context.Context, b bothDisks, next record.NormalAuthority, q record.ReportInstall) error {
	hash := q.Manifest.Successor
	if r.ahead == nil {
		return nil
	}
	on, err := r.withRuns()
	if err != nil {
		return err
	}
	err = r.ahead.did(ctx, next, hash)
	if err == nil && on {
		err = r.evidenceThere(ctx)
	}
	switch {
	case !errors.Is(err, errUnprepared):
		return err
	case !q.Writes:
		return endsHere("no-successor", err)
	}
	if on {
		if _, err := r.runsUnder(ctx, b, q.Survey, next, q.Recovery); err != nil { // with the evidence of M2, or the attempt ends here
			return err
		}
		return storeEnd(r.ahead.does(ctx, next, hash, nil))
	}
	view, err := r.viewUnder(ctx, b, q.Survey, next, q.Recovery)
	if err != nil {
		return err
	}
	return storeEnd(r.ahead.does(ctx, next, hash, view))
}

// hasBase says whether a base of that successor is there, by its name.
func (s *SuccessorFiles) hasBase(successor record.Hash) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	info, err := os.Lstat(s.BasePath(successor))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil && info.Mode().IsRegular(), err
}

// holds says whether the file name has exactly raw.
func holds(name string, raw []byte) (same bool, err error) {
	fd, err := unix.Open(name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() { err = errors.Join(err, f.Close()) }()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(raw)) {
		return false, err
	}
	part := make([]byte, 1<<20)
	for len(raw) > 0 {
		n, err := io.ReadFull(f, part[:min(len(part), len(raw))])
		if err != nil || !bytes.Equal(part[:n], raw[:n]) {
			return false, err
		}
		raw = raw[n:]
	}
	return true, nil
}
