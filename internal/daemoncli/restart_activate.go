package daemoncli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"net"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/transport"
)

// Each exchange is sequential and bound to the initial STATUS. Never
// accept a durable acknowledgement on a replacement connection.
func receiveRestart(ctx context.Context, c *transport.Conn, first transport.Frame, tag byte) ([]byte, error) {
	f, err := c.Receive(ctx)
	if err != nil {
		return nil, err
	}
	if f.Kind != transport.Status || f.Session != first.Session || f.Binding != first.Binding ||
		len(f.Body) <= 33 || f.Body[32] != tag || !bytes.Equal(f.Body[:32], first.Body) {
		return nil, normalnode.ErrNotReady
	}
	return f.Body[33:], nil
}

func (s *replicationServe) sealRestart(ctx context.Context, c *transport.Conn, first transport.Frame) error {
	msg, err := receiveRestart(ctx, c, first, transport.RestartSeal)
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	if err != nil {
		return err
	}
	// The restart codec bounds both fields before dispatch.
	end := 4 + int(binary.BigEndian.Uint32(msg))
	sessions := normalnode.RestartSessions{Node: s.node}
	next := record.Launch{Node: first.Source, Incarnation: first.SourceIncarnation}
	check := func() error {
		return sessions.CheckActivation(ctx, s.restartReader(), record.Hash(first.Body), next.Node)
	}
	if err := check(); err != nil {
		return err
	}
	issue := sessions.SealReplica
	if s.opts.orderedRequests || s.labRestarts() {
		issue = sessions.SealPublishedReplica
	}
	seal, err := issue(ctx, next, first.Binding, msg[4:end], msg[end:])
	if err != nil {
		return err
	}
	return finishRestart(ctx, c, first, seal, check)
}

// Keep the receipt on this connection through both acknowledgments.
func finishRestart(ctx context.Context, c *transport.Conn, first transport.Frame, seal *normalnode.RestartSeal, check func() error) error {
	raw := seal.Bytes()
	send := func(tag byte, payload []byte) error {
		b := append(bytes.Clone(first.Body), tag)
		return c.Send(ctx, transport.StatusReply, first.Binding, first.Session, append(b, payload...))
	}
	if err := send(transport.RestartSeal, raw); err != nil {
		return err
	}
	ack, err := receiveRestart(ctx, c, first, transport.RestartActivate)
	if err != nil {
		return err
	}
	if err := check(); err != nil {
		return err
	}
	if err := seal.Activate(ctx, record.Hash(ack)); err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	if err := send(transport.RestartActivate, digest[:]); err != nil {
		return err
	}
	_, _ = c.Receive(ctx) // hold through delivery and the dialler's final check
	return nil
}

func (x *restartExchange) roundTrip(ctx context.Context, tag byte, payload []byte) ([]byte, error) {
	if x.control == nil {
		return nil, normalnode.ErrNotReady
	}
	ctx, cancel := context.WithTimeout(ctx, x.service.opts.timeout)
	defer cancel()
	session := x.control.Info().Session
	prefix := append(bytes.Clone(x.hash[:]), tag)
	if err := x.control.Send(ctx, transport.Status, x.old, session, append(prefix, payload...)); err != nil {
		return nil, err
	}
	f, err := x.control.Receive(ctx)
	if err != nil {
		return nil, err
	}
	if f.Kind != transport.StatusReply || f.Binding != x.old || f.Correlation != session || !bytes.HasPrefix(f.Body, prefix) {
		return nil, normalnode.ErrNotReady
	}
	return f.Body[len(prefix):], nil
}

type installReplica struct {
	*restartDisk
	exchange *restartExchange
	reader   normalnode.ActivationReader
	report   record.NormalRef
	seal     record.Hash
	appended bool
	frames   []recovery.Frame // of the stream that was scanned last
}

func (d *installReplica) Scan(ctx context.Context, s record.OriginStream) (recovery.Scan, error) {
	scan, err := d.restartDisk.Scan(ctx, s)
	d.frames = scan.Frames
	return scan, err
}

// published says that this node comes back with writes, not empty.
func (d *installReplica) published() bool {
	return d.exchange.service.opts.orderedPublished || d.exchange.service.labRestarts()
}

// One report of the sole inspected stream. Only the in-process ordered
// origin and the lab mount can submit a nonempty prefix. A requires every slot published.
func (d *installReplica) acceptsReport(s recovery.Submission) bool {
	if d.copies.present || len(d.origins) != 1 || len(s.Reports) != 1 || d.report.Sequence != 0 {
		return false
	}
	p, r := d.origins[0], s.Reports[0]
	if p.Torn != (record.TornTail{}) || p.Stream != r.Stream || p.Through != r.Payload.VerifiedThrough ||
		p.Through >= 4096 || r.Ref.Sequence != p.Through+1 {
		return false
	}
	if p.Through == 0 {
		return !d.published()
	}
	// What is beside three frames for each write is a client's sync. A only counts
	// those, as it never sees the bytes here.
	a, h, ok := (normalnode.RestartSessions{Node: d.exchange.node}).Candidate()
	n, last := len(r.Payload.Results), r.Payload.Last
	return ok && d.published() && n > 0 && uint64(len(d.frames)) == p.Through && r.Payload.Torn == nil &&
		last != nil && last.Sequence == p.Through &&
		(last.Kind == record.NormalResultKind || last.Kind == record.NormalBarrierKind) &&
		recovery.OnlySyncsBeside(d.frames, n, h, s.Old, a.Sequencer)
}

func (d *installReplica) Reconcile(ctx context.Context, s recovery.Submission) (recovery.Sealed, error) {
	var none recovery.Sealed
	if !d.acceptsReport(s) {
		return recovery.Sealed{Hold: recovery.Waiting, Reason: "restart-inventory"}, nil
	}
	if err := d.stillCurrent(ctx); err != nil {
		return none, err
	}
	buf := binary.BigEndian.AppendUint32(nil, uint32(len(s.Attestation)))
	buf = append(buf, s.Attestation...)
	raw, err := d.exchange.roundTrip(ctx, transport.RestartSeal, append(buf, s.Reports[0].Raw...))
	if err != nil {
		return none, err
	}
	d.report, d.seal = s.Reports[0].Ref, sha256.Sum256(raw)
	return recovery.Sealed{Seal: raw, Durable: true}, nil
}

// The machine already checked the seal and synced the exact plan. Open
// only the inspected existing directory. Never create or repair a stream.
func (d *installReplica) Append(ctx context.Context, stream record.OriginStream, raw []byte) (record.NormalRef, error) {
	var none record.NormalRef
	ref, err := record.NormalReference(raw)
	if err != nil || d.appended || ref != d.report || stream != ref.Stream || len(d.origins) != 1 || ref.Sequence != d.origins[0].Through+1 || (ref.Sequence > 1) != d.published() {
		return none, errRestartInventory
	}
	if err := d.stillCurrent(ctx); err != nil {
		return none, err
	}
	if err := d.confirmReports(ctx, d.origins); err != nil {
		return none, err
	}
	src, err := segment.OpenRollingOriginSource(ctx, d.exchange.service.journal, stream, d.limits)
	if err != nil {
		return none, err
	}
	if src.Next() != ref.Sequence || len(src.Anchors()) != 0 {
		return none, errRestartInventory
	}
	wrote, err := src.Append(ctx, raw)
	if err != nil {
		return none, err
	}
	back, err := src.Read(ctx, ref)
	if err != nil {
		return none, err
	}
	if wrote != ref || !bytes.Equal(back, raw) {
		return none, errRestartInventory
	}
	d.appended = true
	return ref, ctx.Err()
}

// There is no frontend in this deployment. A must acknowledge the
// installed successor and its exact report before the gate may open.
func (d *installReplica) activate(ctx context.Context, next record.Launch, verifyPlan func() error) error {
	if !d.appended || next != d.report.Creator {
		return normalnode.ErrNotReady
	}
	check := func() error {
		if err := d.stillCurrent(ctx); err != nil {
			return err
		}
		if err := verifyPlan(); err != nil {
			return err
		}
		if err := d.checkInstalledReport(ctx); err != nil {
			return err
		}
		return d.stillCurrent(ctx) // again: the reads can take long
	}
	if err := check(); err != nil {
		return err
	}
	ack, err := d.exchange.roundTrip(ctx, transport.RestartActivate, d.report.SHA256[:])
	if err != nil {
		return err
	}
	if !bytes.Equal(ack, d.seal[:]) {
		return normalnode.ErrNotReady
	}
	return check()
}

// Check the sole inspected prefix plus exactly the successor's report
// with the same read-only inventory and copy limits. Never repair a tip.
func (d *installReplica) checkInstalledReport(ctx context.Context) error {
	check := restartDisk{journal: d.journal, current: d.current, limits: d.limits}
	streams, err := check.list(ctx, d.copies.a, d.copies.previous)
	if err != nil {
		return err
	}
	if len(streams) != 1 || streams[0] != d.report.Stream || len(d.origins) != 1 {
		return errRestartInventory
	}
	scan, err := check.Scan(ctx, streams[0])
	if err != nil {
		return err
	}
	n := len(scan.Frames)
	if check.copies.present || scan.Inspection.Torn != nil || n == 0 || scan.Frames[n-1].Ref != d.report {
		return errRestartInventory
	}
	// Compare the old bytes separately from the appended report.
	scan.Frames = scan.Frames[:n-1]
	scan.Inspection.VerifiedThrough = uint64(n - 1)
	if scan.Prefix() != d.origins[0] {
		return errRestartInventory
	}
	return ctx.Err()
}

func (d *installReplica) stillCurrent(ctx context.Context) error {
	return (normalnode.RestartSessions{Node: d.exchange.node}).CheckActivation(ctx, d.reader, d.exchange.hash, d.exchange.node.Identity().Node)
}
