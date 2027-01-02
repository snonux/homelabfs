package normalnode

// What a plan has to know of transactions before anything is closed (r15 slice 7d, second half;
// docs/spec/Transactions/16-the-takeover-of-a-daemon.md, items 3 and 6): how much B still has in memory alone, how large the evidence of the
// successor can get, and what no node can make that evidence of. Behind C1 each of them would keep the volume closed.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// planRuns is that of one node. The zero value is a node without transactions.
type planRuns struct {
	on    bool
	lost  bool     // this node is B's, no launch has B's memory any more, and it never came into the journal whole
	kept  ramBytes // what this node has as B and no disk has
	began int64    // the bytes of what the authority began from
	// starts are what a recovery could begin at, nil if they are not known. other are those of the other node of the pair; only a plan asks it.
	starts, other *record.FactsStarts
	// gaps are why this node could not begin at a start that it keeps, or that it would need. The zero hash is the one of the evidence.
	gaps map[record.Hash]error
	err  error // why one of them is not known
}

// ramBytes is what frames in B's memory take in its journal (keptSet.write).
type ramBytes struct {
	work  int64
	disk  uint64
	large bool // no record takes one of them
}

func (k *ramBytes) add(frame int) {
	k.large = k.large || frame > record.MaxKeptFrame
	k.work += keptFixed + int64(frame)
	k.disk += uint64(record.MaxFrame-record.MaxKeptFrame+frame) + spaceFrame //nolint:gosec // lengths
}

// keptFixed is what a record of the set counts for beside its frame.
const keptFixed = record.MaxFrame - record.MaxKeptFrame + record.ReportFrameRoom

// planRuns asks the memory and the store. It is no part of the look that a report makes: that one has the lock of the set.
func (n *Node) planRuns(ctx context.Context, a record.NormalAuthority, hash record.Hash, d *planDisk) (p planRuns) {
	on, _ := a.Runs()
	if !on || n.repl == nil || n.repl.roles == nil || n.repl.roles.cfg.runs == nil {
		return p // a node with the other setting has a block (transactionBlock)
	}
	roles := n.repl.roles
	p.on = true
	if !beginsLineage(a) {
		p.began, p.err = n.takeover.looks.kept.beganBytes(ctx, roles, hash)
	}
	if starts, gaps, err := n.takeover.looks.kept.startsOf(ctx, roles, hash, *d); err == nil {
		p.starts, p.gaps = starts, gaps
	} else if p.err == nil || errors.Is(p.err, errPlanTime) {
		p.err = err
	}
	if n.repl.local.Node != a.OwnerPartner.Node {
		return p
	}
	kept, has, err := roles.partners.keeps(ctx, hash)
	if p.kept = kept; p.err == nil || errors.Is(p.err, errPlanTime) && err != nil { // what is more than a want of time is said first
		p.err = err
	}
	// A launch that the authority names and that never had B's roles accepted nothing, and says so (KeptPartners.never).
	p.lost = err == nil && !has && !d.keptWhole && !d.hasJournals() && (n.repl.local != a.OwnerPartner || roles.partners.of(hash) != nil)
	return p
}

// beganCheck is how far the evidence that the authority began from was read, and since when.
type beganCheck struct {
	keepstore.Check
	since time.Time
}

// beganBytes is the size of what the authority hash began from. It reads all of it, as L1 will: what cannot be read there is a wait
// without an end. That this node never had it is another block (BlockNoBase).
func (k *planKept) beganBytes(ctx context.Context, roles *roleState, hash record.Hash) (int64, error) {
	kept := roles.cfg.runs.takeovers
	if kept == nil {
		return 0, nil // and ErrServeNotBuilt
	}
	s, ok := kept.(interface {
		Verify(context.Context, record.Hash, *keepstore.Check) (int64, bool, error)
	})
	if !ok {
		return 0, errors.New("the store of what the authority began from does not say whether that can be read")
	}
	if now := k.clock(); now.Sub(k.began.since) >= keptFor {
		k.began = beganCheck{since: now}
	}
	size, ok, err := s.Verify(ctx, hash, &k.began.Check)
	switch has := roles.keptRunsOf(); {
	case err != nil && ctx.Err() != nil:
		return size, errPlanTime
	case err != nil:
		return size, fmt.Errorf("%w: %w", errStoreUnread, err)
	case !ok && has != nil && *has == hash:
		return 0, fmt.Errorf("%w: it was there, and is no more", errStoreUnread)
	}
	return size, nil
}

// startsOf are the starts at which a takeover of the authority hash could begin here, and why others are not among them. It reads each one
// whole, as L1 will, and holds its cuts against the journals of d, as S5 will. Which one is asked for only the two nodes together know: the
// other one can have noted a later one.
func (k *planKept) startsOf(ctx context.Context, roles *roleState, hash record.Hash, d planDisk) (*record.FactsStarts, map[record.Hash]error, error) {
	out, gaps := &record.FactsStarts{}, map[record.Hash]error{}
	named := roles.evidence.Load()
	if named != nil && (named.authority != hash || named.start == (record.Hash{})) {
		named = nil
	}
	c := roles.cfg.runs.starts
	if c == nil {
		if out.NoBase = named != nil; out.NoBase {
			gaps[record.Hash{}] = errors.New("this node keeps no starts")
		}
		return out, gaps, nil
	}
	if now := k.clock(); now.Sub(k.startsSince) >= keptFor {
		k.starts, k.startsSince = keepstore.PartsCheck{}, now
	}
	sound := func(digest record.Hash) error {
		switch ok, err := c.store.Verify(ctx, digest, &k.starts); {
		case err != nil && ctx.Err() != nil:
			return errPlanTime
		case err == nil && !ok:
			return errors.New("it is not in the store of starts")
		default:
			return err
		}
	}
	kept, agreed, err := c.store.From(hash)
	if err != nil {
		return nil, nil, fmt.Errorf("the starts at this node: %w", err)
	}
	if named != nil && !agreed {
		if err := sound(named.start); errors.Is(err, errPlanTime) {
			return nil, nil, err
		} else if err != nil {
			out.NoBase, gaps[record.Hash{}] = true, err
		}
	}
	for i, x := range kept[:min(len(kept), record.MaxFactsStarts)] {
		at := record.AgreedStart{Serial: x.Serial, Digest: x.Digest}
		if i == 0 && agreed {
			out.Agreed = &at
		}
		err := sound(x.Digest)
		if errors.Is(err, errPlanTime) {
			return nil, nil, err
		}
		if err == nil {
			if err = d.reachesCuts(ctx, x.Sources()); errors.Is(err, errPlanTime) {
				return nil, nil, err
			}
		}
		if err != nil {
			gaps[x.Digest] = err
			continue
		}
		out.Kept = append(out.Kept, at)
	}
	return out, gaps, nil
}

// reachesCuts is whether every journal that a start cuts is here with the frame at the cut. One that was not read has a block of its own.
// The starts are asked for behind the look, so one of them can cut a frame that came since.
func (d planDisk) reachesCuts(ctx context.Context, cuts []record.SourceCut) error {
	for _, c := range cuts {
		at := func(s planStream) bool { return s.stream == c.Stream && s.first <= c.Through && s.end >= c.Through }
		if c.Last != nil && d.readsOwn(c.Stream.Origin) && !slices.ContainsFunc(d.streams, at) {
			if i := slices.IndexFunc(d.streams, func(s planStream) bool { return s.stream == c.Stream }); i >= 0 && d.streams[i].src != nil && d.streams[i].end < c.Through {
				if came, err := cameSince(ctx, d.streams[i].src, *c.Last); err != nil {
					return err
				} else if came {
					continue
				}
			}
			return fmt.Errorf("journal %s of node %s is not here at frame %d, where that start ends, as with a new disk, or one that was set back", c.Stream.Journal, c.Stream.Origin, c.Through)
		}
	}
	return nil
}

// cameSince is whether src has the frame ref now. With an error, the plan has to be made again.
func cameSince(ctx context.Context, src *segment.OriginSource, ref record.NormalRef) (bool, error) {
	_, err := src.Read(ctx, ref)
	if err == nil || onlyTheEnd(err) {
		return err == nil, late(err)
	}
	first, _, err := src.BoundsWithin(ctx)
	if err != nil {
		return false, late(err)
	}
	if ref.Sequence < first { // a trim below a later start took it
		return false, errPlanTime
	}
	return false, nil
}

// startBlocks says which start this node or the other one lacks. A plan that got no answer from the other node goes by this one alone.
func (f planFacts) startBlocks(l *planLines) {
	other, ok := f.other()
	if !ok {
		return
	}
	runs, needs := f.disk.runs, takeover.NeedsStart
	if runs.other == nil && f.disk.otherErr != nil {
		runs.other, needs = runs.starts, "make the plan again once the other node answers: it can have noted a later start. If this stays, see to the store of starts and to the journals here"
	}
	for _, gap := range takeover.StartGaps([2]record.UUID{f.self.Node, other}, runs.starts, runs.other) {
		if gap.Node == other && runs.other == runs.starts {
			continue
		}
		if why := runs.gaps[gap.Start]; gap.Node == f.self.Node && why != nil {
			gap.Why += fmt.Sprintf(" (%v)", why)
		}
		l.add(BlockTransaction, needs, "%s: behind C1 the takeover would end there, with the volume closed", gap.Why)
	}
}

// keeps is what B's memory under the authority with hash would bring into B's journal. It ends nothing. has is false if this launch has
// no roles of B, or lost what they kept.
func (k *KeptPartners) keeps(ctx context.Context, hash record.Hash) (out ramBytes, has bool, err error) {
	p := k.of(hash)
	if p == nil {
		return out, false, nil
	}
	if !p.set.mu.TryLock() {
		return out, true, nil // it is on its way into the journal, so C1 is over
	}
	defer p.set.mu.Unlock()
	if p.set.taken {
		for _, raw := range p.set.frames {
			out.add(len(raw))
		}
		if p.set.next.Place <= p.set.next.Of+1 {
			out.add(0)
		}
		return out, true, nil
	}
	if err := ctxlock.Lock(ctx, &p.lock); err != nil {
		return out, false, fmt.Errorf("what this node keeps in memory of the sequencer's work is not known: %w", late(err))
	}
	defer p.lock.Unlock()
	if has = p.Kept(out.add); !has {
		return ramBytes{}, false, nil
	}
	for _, choice := range p.receipts.choices {
		out.add(len(choice))
	}
	if out.add(0); out.large { // and the closing one
		return out, true, errors.New("this node keeps a frame in memory that no record of its journal takes")
	}
	return out, true, nil
}

// more is what the evidence of the successor has beside the work on the disks: what the authority began from, and each frame of B's memory
// twice, as it is in B's journal and once more for the journal of A. It counts against the limit of a report, which is that of the
// evidence too (maxEvidence).
func (p planRuns) more() int64 { return p.began + 2*p.kept.work }

// space is what the two files of the evidence take in the control directory: beside the seals, and in the store of takeovers.
// How much the other node brings to them is not known to one node, so it is the limit.
func (p planRuns) space() uint64 {
	if !p.on {
		return 0
	}
	return 2 * (maxEvidence + spaceFrame)
}

// journal stands in the list of the journals for what is in none. Both nodes give it the same name, so what both have counts once.
func (p planRuns) journal(a record.NormalAuthority, hash record.Hash) record.OriginStream {
	return originStream(a, a.Sequencer.Node, authorityID(hash, "what a successor is made of beside the journals"))
}

// readsOwn is whether every journal of node itself was read: for the one of B, where the end of the set would be.
func (d planDisk) readsOwn(node record.UUID) bool {
	return d.unknown == nil && !slices.ContainsFunc(d.streams, func(s planStream) bool { return s.stream.Origin == node && s.err != nil })
}

// transactionBlock is about what no successor with transactions could be made of.
func (f planFacts) transactionBlock(l *planLines) {
	d := f.disk
	switch on, _ := f.authority.Runs(); {
	case nextview.CheckRuns(f.authority, f.runs) != nil:
		l.add(BlockTransaction, "a person: both nodes have to be set as the authority says", "%v", nextview.CheckRuns(f.authority, f.runs))
		return
	case !on && d.transaction != "":
		l.add(BlockTransaction, "none: no takeover reads transactions of an authority that does not say that it has them", "a journal here has a transaction: %s", d.transaction)
		return
	case !on:
		return
	}
	if errors.Is(d.runs.err, errPlanTime) {
		l.add(BlockDiscovery, needsMoreTime, "what this authority began from, or what this node has in memory, was not read in the time")
	} else if d.runs.err != nil {
		l.add(BlockDiscovery, "see to what cannot be read; what was not read is never taken for nothing", "%v", d.runs.err)
	}
	f.startBlocks(l)
	for _, s := range d.streams {
		if s.first > 1 && under(f.authority, s.stream) && !sourcesReach(d.start, s.stream, s.first-1) {
			l.add(BlockTransaction, "a person: this node trims only below a start that it noted as agreed. See why it is not in its store", "journal %s of node %s begins at frame %d here, and no agreed start of this node covers what was before it", s.stream.Journal, s.stream.Origin, s.first)
			break
		}
	}
	if d.runs.lost && d.readsOwn(f.authority.OwnerPartner.Node) {
		l.add(BlockTransaction, fmt.Sprintf("what node %s did last, from its disk: there, with its daemon stopped, takeover-journals writes a file. Copy that beside the authority file of this node, which takes it within a minute. Without that disk no command helps", f.authority.Sequencer.Node),
			"this node was started again and does not know what the lost node did last. Bring the file of takeover-journals from there: without it a takeover would wait behind C1, with the volume closed")
	}
}
