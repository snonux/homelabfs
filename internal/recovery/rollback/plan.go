package rollback

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
	"git.buetow.org/homelabfs/internal/recovery/loss"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
)

// ErrNoPlan: a plan of this rollback cannot be made. Nothing has changed anywhere.
var ErrNoPlan = errors.New("rollback: no plan")

// Registry is what a plan reads of etcd (coord.Client). It writes nothing.
type Registry interface {
	GetPolicy(context.Context) (coord.Snapshot, error)
	GetGrant(context.Context, fsapi.UUID) (coord.Allocation, error)
	GetActivation(context.Context, fsapi.UUID) (coord.ActivationRecord, error)
	GetReservation(context.Context, fsapi.UUID) (coord.ReservationRecord, error)
	GetRollback(context.Context, fsapi.UUID) (coord.Rollback, error)
	GetAttempt(context.Context, fsapi.UUID) (coord.AttemptRecord, error)
	CheckRollback(context.Context, coord.RollbackRequest) error
}

// Daemons are what the three new daemons say of themselves.
type Daemons struct {
	Cluster, Volume, Generation record.UUID
	RegistryRevision            uint64
	NamelessEnd, Restored       bool
	Bytes                       int64            // that a volume of them can have
	Launches                    [3]record.Launch // A, B, C
}

// PlanInput is all that a plan is made of, beside etcd.
type PlanInput struct {
	View       *nextview.View
	Checked    Checked
	Statements []Statement
	New        Daemons
	Served     []record.Hash // authorities with a finished formation whose writes the operator gives up on purpose
	Supersedes []record.UUID
	Transition record.UUID // random
	// Gone is the node with a directory that is lost, or zero, and Replaced the plan that named that directory, which this one supersedes. Without
	// Replaced it is the disk of a volume that no takeover can open any more (vanished).
	Gone     record.UUID
	Replaced Planned
	Now      time.Time
}

// Planned are the bytes of a plan and of what it binds.
type Planned struct{ Plan, Terms, Evidence []byte }

// planning is one plan while it is made.
type planning struct {
	PlanInput
	set      record.NormalAuthority // the authority of the set
	agreed   Agreed
	ends     []record.NormalAuthority
	hashes   []record.Hash
	wholes   []record.Hash // of the statements
	policy   coord.Snapshot
	active   coord.ActivationRecord
	epoch    uint64 // the highest one known
	serial   uint64
	ended    []record.UUID
	names    []naming
	creators []StatedStream
	gives    uint64 // the slots that are lost
	earlier  []coord.Rollback

	takeovers []record.UUID // those of the superseded ones that are no rollback
}

// MakePlan is L0. It writes nothing. What it can refuse it refuses here, as behind L2 the only way on is to begin again.
func MakePlan(ctx context.Context, etcd Registry, in PlanInput) (Planned, error) {
	p := &planning{PlanInput: in}
	for _, step := range []func() error{p.checked, p.stated, func() error { return p.fromEtcd(ctx, etcd) }, p.superseded, p.lost, p.authorities, p.slots, p.formed, p.covered, p.fresh} {
		if err := step(); err != nil {
			return Planned{}, fmt.Errorf("%w: %w", ErrNoPlan, err)
		}
	}
	out, err := p.made(ctx, etcd)
	if err != nil {
		return Planned{}, fmt.Errorf("%w: %w", ErrNoPlan, err)
	}
	return out, nil
}

func (p *planning) checked() error {
	c := p.Checked
	p.set = p.View.Old()
	_, cut := p.View.Through()
	switch {
	case !c.Whole:
		return fmt.Errorf("%w: the check of the set was one of its content alone. Check it again with the statements of the nodes", fsapi.Unsupported)
	case c.View != p.View.Digest() || cut == nil || c.Cut.Selected != *cut:
		return fmt.Errorf("%w: the view is not the one that the check wrote", fsapi.Stale)
	case len(p.set.Volumes) != 1 || len(p.set.Admitted) != 3 || c.Cut.Volume != p.set.Volumes[0].Volume:
		return fmt.Errorf("%w: a rollback is for one volume in its closure, on three nodes", fsapi.Unsupported)
	case c.Cluster != p.set.Cluster || c.Closure != p.set.Closure:
		return fmt.Errorf("%w: the set is of cluster %s and closure %s, and its files are not", fsapi.Stale, c.Cluster, c.Closure)
	}
	return nil
}

// stated takes what the statements say. That none is missing is for covered.
func (p *planning) stated() error {
	seen := map[record.UUID]record.UUID{} // launch to node
	for _, s := range p.Statements {
		digest, err := s.Digest()
		whole, bad := s.Whole()
		if err = errors.Join(err, bad); err != nil {
			return err
		}
		switch {
		case s.Cluster != p.set.Cluster || !slices.Contains(p.set.Admitted, s.Node):
			return fmt.Errorf("%w: a statement of node %s in cluster %s, which is not of this volume", fsapi.Stale, s.Node, s.Cluster)
		case s.Emergency:
			return fmt.Errorf("%w: node %s has a record of an emergency", fsapi.Unsupported, s.Node)
		case len(s.Launches) == 0:
			return fmt.Errorf("%w: the statement of node %s names no launch", fsapi.Invalid, s.Node)
		case slices.Contains(p.wholes, whole):
			return fmt.Errorf("%w: one statement of node %s was given twice", fsapi.Invalid, s.Node)
		}
		for _, l := range s.Launches {
			if _, twice := seen[l]; twice {
				return fmt.Errorf("%w: two statements have launch %s: two states of one directory, or a copy of it. Give one statement of each directory, the last one", fsapi.Invalid, l)
			}
			seen[l] = s.Node
		}
		for _, x := range s.Streams {
			if x.Stream.Cluster != p.set.Cluster || x.Stream.Volume != p.set.Volumes[0].Volume {
				return fmt.Errorf("%w: node %s has a journal of volume %s. A rollback is for a node with one volume", fsapi.Unsupported, s.Node, x.Stream.Volume)
			}
			if p.epoch, p.ended = max(p.epoch, x.Stream.Epoch), append(p.ended, x.Stream.Generation); x.Last == nil {
				continue
			}
			if runs, _ := p.set.Runs(); !runs && x.Last.Kind >= record.TxnSessionKind && x.Last.Kind <= record.TxnCompleteKind { // the last frame is all that is known here; the check of the set refuses the others
				return fmt.Errorf("%w: node %s has transactions in its journals, and the authority of the set has none", fsapi.Unsupported, s.Node)
			}
			p.creators = append(p.creators, x)
		}
		for _, j := range s.Joined {
			p.name(j.Authority, j.Launch)
		}
		p.epoch, p.serial, p.ended = max(p.epoch, s.Epoch), max(p.serial, s.Serial), append(p.ended, s.Generations...)
		p.wholes = append(p.wholes, whole)
		p.agreed.Directories = append(p.agreed.Directories, Directory{Node: s.Node, Statement: digest, Whole: whole, Files: s.Files, Launches: s.Launches})
	}
	if !slices.Equal(sorted(p.wholes), sorted(p.Checked.Statements)) {
		return fmt.Errorf("%w: the set was checked against other statements than these. A daemon that ran since gives another one. Give both commands the same files", fsapi.Stale)
	}
	return nil
}

func (p *planning) fromEtcd(ctx context.Context, etcd Registry) error {
	volume, known := p.set.Volumes[0].Volume, []cluster.History(nil)
	var err error
	if p.policy, err = etcd.GetPolicy(ctx); err != nil {
		return fmt.Errorf("the policy: %w", err)
	}
	if p.policy.Policy.Mode != coord.Normal {
		return fmt.Errorf("%w: etcd's policy is for an emergency. End it first", fsapi.Unsupported)
	}
	for _, v := range p.policy.Policy.Registry.Volumes {
		if v.ID == volume {
			known = append(known, v.History)
		}
	}
	grant, err := etcd.GetGrant(ctx, volume)
	if err != nil {
		return fmt.Errorf("the grant: %w", err)
	}
	if p.active, err = etcd.GetActivation(ctx, volume); err != nil {
		return fmt.Errorf("the activation: %w", err)
	}
	reserved, err := etcd.GetReservation(ctx, volume)
	switch {
	case err == nil:
		known = append(known, reserved.Reservation.History)
	case !errors.Is(err, coord.ErrNotFound):
		return fmt.Errorf("the reservation: %w", err)
	}
	known = append(known, grant.Grant.History)
	p.agreed.Grant, p.agreed.Activation, p.agreed.Reservation = grant.Revision, p.active.Revision, reserved.Revision
	a := p.active.Activation
	if p.agreed.Active, err = hashFrom(a.Authority); err != nil {
		return err
	}
	p.name(p.agreed.Active, record.Launch{Node: grant.Grant.Owner, Incarnation: grant.Grant.Incarnation}, record.Launch(a.Sequencer), record.Launch(a.Partner))
	p.histories(known...)

	marks := ascending(p.Supersedes)  // each once, as covered counts them
	for i := 0; i < len(marks); i++ { // those that an earlier one named are superseded for good, so they need no word of the operator
		if x, err := etcd.GetAttempt(ctx, marks[i]); err == nil && x.Attempt.Trigger != coord.TriggerRollback {
			if !slices.Equal(x.Attempt.Members, []fsapi.UUID{volume}) {
				return fmt.Errorf("%w: takeover %s is not of volume %s alone", fsapi.Unsupported, marks[i], volume)
			}
			p.takeovers = append(p.takeovers, marks[i])
			p.histories(x.Attempt.Reserved[0].History)
			continue
		} // what else GetAttempt says, GetRollback says too
		r, err := etcd.GetRollback(ctx, marks[i])
		if errors.Is(err, coord.ErrNotFound) {
			continue // this etcd is from before it; then only a mark can know it
		}
		if err != nil {
			return fmt.Errorf("rollback %s: %w", marks[i], err)
		}
		p.earlier = append(p.earlier, r)
		under := record.Hash{}
		if r.Committed != nil { // a takeover can have ended it since
			if under, err = hashFrom(r.Committed.Activation.Authority); err != nil {
				return err
			}
		}
		p.name(under, record.Launch(r.Loss.Sequencer), record.Launch(r.Loss.Partner))
		p.serial, p.ended = max(p.serial, r.Loss.Serial), append(p.ended, r.Loss.Ended...)
		p.histories(r.Attempt.Reserved[0].History)
		for _, x := range r.Attempt.Supersedes {
			if !slices.Contains(marks, x) {
				marks = append(marks, x)
			}
		}
	}
	p.agreed.Supersedes = ascending(marks)
	if t := reserved.Reservation.Attempt; p.policy.Policy.LossHold == nil && reserved.Revision != 0 && t != a.Attempt && !slices.Contains(marks, t) {
		return fmt.Errorf("%w: takeover %s has reserved the volume and has not ended. End it (takeover-end). If it can never end, name it as one that this plan supersedes", coord.ErrRediscover, t)
	}
	return nil
}

func (p *planning) histories(all ...cluster.History) {
	for _, h := range all {
		p.epoch, p.ended = max(p.epoch, h.Epoch), append(p.ended, h.Generation)
	}
}

// superseded wants every other rollback by name: whoever runs one may not know of this one.
func (p *planning) superseded() error {
	marked := []record.UUID(nil)
	for _, s := range p.Statements {
		marked = append(marked, s.Shut...)
	}
	if hold := p.policy.Policy.LossHold; hold != nil && !slices.Contains(p.agreed.Supersedes, hold.Transition) {
		return fmt.Errorf("%w: rollback %s. Go on with it, or name it as one that this plan supersedes", coord.ErrLossHold, hold.Transition)
	}
	for _, t := range marked {
		if !slices.Contains(p.agreed.Supersedes, t) {
			return fmt.Errorf("%w: rollback %s has shut an old directory. Go on with it, or name it as one that this plan supersedes", fsapi.Stale, t)
		}
	}
	for _, t := range p.Supersedes {
		if !slices.Contains(marked, t) && !slices.Contains(p.takeovers, t) && !slices.ContainsFunc(p.earlier, func(r coord.Rollback) bool { return r.Loss.Transition == t }) {
			return fmt.Errorf("%w: neither etcd nor a statement knows a rollback or takeover %s", fsapi.NotFound, t)
		}
	}
	return nil
}

// authorities are all that end: each that a statement has, also a stored successor that never served, and that of the set.
func (p *planning) authorities() error {
	set, err := record.EncodeNormalAuthority(p.set)
	if err != nil {
		return err
	}
	raws := [][]byte{set}
	for _, s := range p.Statements {
		raws = append(raws, s.Authorities...)
	}
	for _, raw := range raws {
		a, err := record.DecodeNormalAuthority(raw)
		if err != nil {
			return err
		}
		h, err := record.NormalAuthorityHash(a)
		if err != nil {
			return err
		}
		if slices.Contains(p.hashes, h) {
			continue
		}
		if a.Cluster != p.set.Cluster || a.Closure != p.set.Closure || len(a.Volumes) != 1 || a.Volumes[0].Volume != p.set.Volumes[0].Volume || !slices.Equal(a.Admitted, p.set.Admitted) {
			return fmt.Errorf("%w: authority %x is not of the closure, the one volume and the nodes of the set", fsapi.Unsupported, h[:6])
		}
		if on, known := a.NamelessEnd(); known && on != p.New.NamelessEnd {
			return fmt.Errorf("%w: all_origin_nameless_end is %t under authority %x, and %t at the new daemons", fsapi.Stale, on, h[:6], p.New.NamelessEnd)
		}
		p.ends, p.hashes = append(p.ends, a), append(p.hashes, h)
		p.epoch, p.ended = max(p.epoch, a.Volumes[0].Epoch), append(p.ended, a.RecoveryGeneration, a.Volumes[0].Generation)
		p.name(h, a.Sequencer, a.OwnerPartner)
	}
	if len(p.hashes) > coord.MaxRolledBack {
		return fmt.Errorf("%w: the directories have %d authorities, and one rollback ends at most %d", fsapi.Unsupported, len(p.hashes), coord.MaxRolledBack)
	}
	if !slices.ContainsFunc(p.hashes, func(h record.Hash) bool { return h == p.agreed.Active }) {
		return fmt.Errorf("%w: etcd names authority %s, and no statement has it. A directory is missing", fsapi.Stale, p.active.Activation.Authority)
	}
	return nil
}

// covered: each directory that a daemon ever had is here or known as gone, as far as anything knows of it, and of a lost one it is known how its
// launches ended.
func (p *planning) covered() error {
	// C has no launch in etcd. But each rollback that made new directories made one on each node. A takeover made none.
	least := 1 + len(p.agreed.Supersedes) - len(p.takeovers)
	p.wrote()
	if err := p.vanished(); err != nil {
		return err
	}
	for _, n := range p.set.Admitted {
		have := 0
		for _, d := range p.agreed.Directories {
			if d.Node == n && !d.Uncounted {
				have++
			}
		}
		if have < least {
			return fmt.Errorf("%w: %d statements of node %s, and there have to be %d: one of its old directory, and one of the new directory of each rollback that is superseded", fsapi.NotFound, have, n, least)
		}
	}
	if err := p.fenced(); err != nil {
		return err
	}
	return p.written()
}

// written wants each journal that somebody has a copy of from the launch that wrote it. A lost disk and one that is gone have none, and a node may
// have removed those of an authority that ended. A new disk that disk-fill made has only those journals of the lost one that it brought.
func (p *planning) written() error {
	for _, x := range p.creators {
		if !x.Copy || x.Last.Kind == record.NormalLossRecoveryKind { // B and C begin their copy with the record of a rollback, before A has it
			continue
		}
		for i, s := range p.Statements {
			if s.Node != x.Last.Creator.Node || !slices.Contains(s.Launches, x.Last.Creator.Incarnation) || p.isGone(p.wholes[i]) ||
				slices.ContainsFunc(s.Streams, func(own StatedStream) bool { return !own.Copy && own.Stream == x.Stream }) || p.cleared(s, x.Stream) || s.lacks(x) {
				continue
			}
			return fmt.Errorf("%w: node %s wrote journal %s in epoch %d, another node has a copy of it, and the statement of its directory does not have it. Its journals are not whole", fsapi.Stale, s.Node, x.Stream.Journal, x.Stream.Epoch)
		}
	}
	return nil
}

// lacks: the launch that wrote the journal had a disk that is lost, and disk-fill did not bring it, so nobody can have taken it away since.
func (s Statement) lacks(x StatedStream) bool {
	return s.Filled != nil && slices.Contains(s.Filled.Launches, x.Last.Creator.Incarnation) && !slices.Contains(s.Filled.Journals, x.Stream.Journal)
}

func (p *planning) cleared(s Statement, stream record.OriginStream) bool {
	return slices.ContainsFunc(s.Cleared, func(h record.Hash) bool {
		i := slices.Index(p.hashes, h)
		return i >= 0 && Wrote(p.ends[i], stream)
	})
}

// fresh holds the new daemons to what they replace.
func (p *planning) fresh() error {
	n, size := p.New, int64(0)
	for _, data := range p.View.Inherited().Files.Data {
		size += int64(len(data))
	}
	p.ended = ascending(p.ended)
	p.ended = slices.DeleteFunc(p.ended, func(g record.UUID) bool { return g == record.UUID{} })
	switch {
	case n.Cluster != p.set.Cluster || n.Volume != p.set.Volumes[0].Volume:
		return fmt.Errorf("%w: the new daemons are of cluster %s and volume %s", fsapi.Stale, n.Cluster, n.Volume)
	case !n.Restored: // else they refuse the authority behind L7. The key needs all_origin_etcd_gate too
		return fmt.Errorf("%w: the new daemons need all_origin_restored", fsapi.Unsupported)
	case size > n.Bytes:
		return fmt.Errorf("%w: the files of the set have %d bytes, and a volume of the new daemons takes %d", fsapi.NoSpace, size, n.Bytes)
	case !n.Generation.Valid():
		return fmt.Errorf("%w: the new daemons have no recovery generation", fsapi.Invalid)
	case slices.Contains(p.ended, n.Generation):
		return fmt.Errorf("%w: %s. Start three new daemons with a new one", coord.ErrGenerationUsed, n.Generation)
	case n.RegistryRevision != p.policy.Policy.Registry.Revision:
		return fmt.Errorf("%w: the cluster file of the new daemons has registry revision %d, and etcd's policy %d", fsapi.Stale, n.RegistryRevision, p.policy.Policy.Registry.Revision)
	case len(p.ended) > coord.MaxEndedGenerations:
		return fmt.Errorf("%w: %d recovery generations have ended, and one rollback takes at most %d", fsapi.Unsupported, len(p.ended), coord.MaxEndedGenerations)
	case p.epoch >= math.MaxUint64-1:
		return fmt.Errorf("%w: the epochs are used up", fsapi.Unsupported)
	}
	nodes := map[record.UUID]bool{}
	for _, l := range n.Launches {
		if nodes[l.Node] || !slices.Contains(p.set.Admitted, l.Node) || !l.Incarnation.Valid() {
			return fmt.Errorf("%w: the new daemons have to be one on each node of the volume", fsapi.Invalid)
		}
		nodes[l.Node] = true
		if slices.ContainsFunc(p.agreed.Directories, func(d Directory) bool { return slices.Contains(d.Launches, l.Incarnation) }) {
			return fmt.Errorf("%w: launch %s of a new daemon is in an old directory", fsapi.Stale, l.Incarnation)
		}
	}
	return nil
}

// made puts the papers together, and asks etcd whether it would take them now.
func (p *planning) made(ctx context.Context, etcd Registry) (Planned, error) {
	var out Planned
	var err error
	g := &p.agreed
	g.Set, g.Ended = p.Checked.Set, p.ended
	g.Terms = Terms{Transition: p.Transition, Generation: p.New.Generation, RegistryRevision: p.New.RegistryRevision, Epoch: p.epoch + 1, Launches: p.New.Launches, View: p.Checked.View}
	for _, a := range p.ends {
		raw, err := record.EncodeNormalAuthority(a)
		if err != nil {
			return out, err
		}
		g.Predecessors = append(g.Predecessors, raw)
	}
	slices.SortFunc(g.Predecessors, func(a, b []byte) int { return byHash(a, b) })
	slices.SortFunc(p.hashes, func(a, b record.Hash) int { return bytes.Compare(a[:], b[:]) })
	slices.SortFunc(g.Directories, func(a, b Directory) int {
		if c := bytes.Compare(a.Node[:], b.Node[:]); c != 0 {
			return c
		}
		return bytes.Compare(a.Statement[:], b.Statement[:])
	})
	if out.Terms, err = g.Encode(); err != nil {
		return out, err
	}
	report := p.report()
	if out.Evidence, _, err = evidence.Encode(report); err != nil {
		return out, err
	}
	plan, err := loss.PreviewRollback(loss.RollbackInput{Artifact: report.Baselines[0].Artifact, Suffixes: lost(p.Checked, p.set, p.Statements), Terms: sum(out.Terms), PreviewInput: loss.PreviewInput{
		Evidence: out.Evidence, Transition: p.Transition, RegistryRevision: g.Terms.RegistryRevision, PolicyRevision: uint64(p.policy.Revision), //nolint:gosec // above 0
		Cuts: []record.NormalCut{p.Checked.Cut}, Baselines: []record.Hash{p.Checked.Checkpoint}, Preserve: p.preserved(),
		A: g.Terms.Launches[0], B: g.Terms.Launches[1], ObservedMaxSerial: p.serial}})
	if err != nil {
		return out, err
	}
	if out.Plan, _, err = loss.EncodePlan(plan); err != nil {
		return out, err
	}
	b, err := bind(out.Plan, out.Terms, p.View)
	if err != nil {
		return out, err
	}
	if err := b.writable(); err != nil {
		return out, err
	}
	return out, etcd.CheckRollback(ctx, b.request())
}

func byHash(a, b []byte) int {
	x, y := authorityHash(a), authorityHash(b)
	return bytes.Compare(x[:], y[:])
}

func authorityHash(raw []byte) (h record.Hash) {
	if a, err := record.DecodeNormalAuthority(raw); err == nil {
		h, _ = record.NormalAuthorityHash(a)
	}
	return h
}

// holder stands for the directory of a statement where a record wants one launch.
func holder(s Statement) record.Launch {
	return record.Launch{Node: s.Node, Incarnation: s.Launches[0]}
}

// told gives the journals and copies of each directory that the report and the record of the loss name: those of which something is left out, and one
// of each directory at least. Both take few enough of them, a node has one for each start, and the directories stay whole whatever is named.
func (p *planning) told() [][]StatedStream {
	out, all := lost(p.Checked, p.set, p.Statements), make([][]StatedStream, len(p.Statements))
	for i, s := range p.Statements {
		if p.isGone(p.wholes[i]) {
			continue // nothing of it can be kept
		}
		for _, x := range s.Streams {
			if x.Last != nil && slices.ContainsFunc(out, func(l record.LossSuffix) bool { return l.Stream == x.Stream }) {
				all[i] = append(all[i], x)
			}
		}
		if len(all[i]) == 0 {
			all[i] = s.Streams[:min(1, len(s.Streams))]
		}
	}
	return all
}

func (p *planning) preserved() (all []loss.Preserve) {
	for i, streams := range p.told() {
		for _, x := range streams {
			one := loss.Preserve{Holder: holder(p.Statements[i]), Stream: x.Stream, Last: x.Last}
			if x.Last != nil {
				one.Through = x.Last.Sequence
			}
			all = append(all, one)
		}
	}
	return all
}

// report is the evidence that the plan binds. Its exclusions rest on the statements: each was made under the lifetime lock of its directory. L4 asks
// for the proof again, behind the shut.
func (p *planning) report() evidence.Input {
	cut := p.Checked.Cut
	serial := cut.Selected.Slot.Serial
	in := evidence.Input{Cluster: p.set.Cluster, Closure: p.set.Closure, Observer: p.New.Launches[0], ObservedAt: p.Now, Reasons: []evidence.WaitReason{evidence.UncertainResult},
		Authorities: p.ends, Selected: []evidence.Selected{{Volume: cut.Volume, Serial: &serial, Certificate: &cut.Selected.Certificate, Checkpoint: &serial}}}
	over := func(l record.Launch, report evidence.ReportState, proof record.Hash) {
		in.Origins = append(in.Origins, evidence.Origin{Launch: l, InReplicas: true, Report: report})
		in.Exclusions = append(in.Exclusions, lifetime(l, proof))
	}
	for _, l := range p.agreed.Fenced {
		over(l, evidence.Missing, p.agreed.Active)
	}
	for _, d := range p.agreed.Directories {
		for _, l := range d.Launches {
			if d.gone() {
				over(record.Launch{Node: d.Node, Incarnation: l}, evidence.Missing, d.Gone)
			}
		}
	}
	told := p.told()
	for i, s := range p.Statements {
		if p.isGone(p.wholes[i]) {
			continue
		}
		for _, l := range s.Launches {
			over(record.Launch{Node: s.Node, Incarnation: l}, evidence.Complete, p.wholes[i])
		}
		for _, x := range told[i] {
			c := record.SourceCoverage{Stream: x.Stream, Holder: holder(s)}
			if x.Last != nil {
				c.Through, c.Last = x.Last.Sequence, *x.Last
			}
			in.Sources = append(in.Sources, evidence.Source{Coverage: c, Verified: true})
		}
	}
	in.Baselines = []evidence.Baseline{{Artifact: hex.EncodeToString(p.Checked.SetDigest[:]), Checkpoint: p.Checked.Checkpoint, ExcludedSlots: p.gives, Validated: p.Checked.Whole}}
	return in
}
