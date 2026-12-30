package daemoncli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"net"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/transport"
)

// Each exchange is sequential and bound to the initial STATUS. Never
// accept a durable acknowledgement on a replacement connection.
func receiveRestart(ctx context.Context, c *transport.Conn, first transport.Frame, tag byte) ([]byte, error) {
	got, body, err := receiveRestarts(ctx, c, first)
	if err == nil && got != tag {
		return nil, normalnode.ErrNotReady
	}
	return body, err
}

func receiveRestarts(ctx context.Context, c *transport.Conn, first transport.Frame) (byte, []byte, error) {
	f, err := c.Receive(ctx)
	if err != nil {
		return 0, nil, err
	}
	if f.Kind != transport.Status || f.Session != first.Session || f.Binding != first.Binding ||
		len(f.Body) <= 33 || !bytes.Equal(f.Body[:32], first.Body) {
		return 0, nil, normalnode.ErrNotReady
	}
	return f.Body[32], f.Body[33:], nil
}

func (s *replicationServe) sealRestart(ctx context.Context, c *transport.Conn, first transport.Frame) error {
	tag := transport.RestartSeal
	if s.labRestarts() {
		tag = transport.RestartOpen
	}
	msg, err := receiveRestart(ctx, c, first, tag)
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	if err != nil {
		return err
	}
	sessions := normalnode.RestartSessions{Node: s.node}
	next := record.Launch{Node: first.Source, Incarnation: first.SourceIncarnation}
	check := func() error {
		return sessions.CheckActivation(ctx, s.restartReader(), record.Hash(first.Body), next.Node)
	}
	if err := check(); err != nil {
		return err
	}
	var seal *normalnode.RestartSeal
	if parts, ok := transport.SplitRestart(msg); tag == transport.RestartOpen && ok && len(parts) >= 2 {
		seal, err = sessions.SealOpenReplica(ctx, next, first.Binding, parts[0], parts[1], parts[2:])
	} else if tag == transport.RestartOpen {
		err = normalnode.ErrNotReady
	} else {
		issue := sessions.SealReplica
		if s.opts.orderedRequests {
			issue = sessions.SealPublishedReplica
		}
		// The restart codec bounds both fields before dispatch.
		end := 4 + int(binary.BigEndian.Uint32(msg))
		seal, err = issue(ctx, next, first.Binding, msg[4:end], msg[end:])
	}
	if err != nil {
		return err
	}
	return finishRestart(ctx, c, first, tag, seal, check)
}

// Keep the receipt on this connection through both acknowledgments.
func finishRestart(ctx context.Context, c *transport.Conn, first transport.Frame, tag byte, seal *normalnode.RestartSeal, check func() error) error {
	raw := seal.Bytes()
	answer := raw
	if tag == transport.RestartOpen {
		answer = transport.JoinRestart(raw)
		if grant := seal.Unstaged(); grant != nil {
			answer = transport.JoinRestart(raw, grant)
		}
	}
	send := func(tag byte, payload []byte) error {
		b := append(bytes.Clone(first.Body), tag)
		return c.Send(ctx, transport.StatusReply, first.Binding, first.Session, append(b, payload...))
	}
	if err := send(tag, answer); err != nil {
		return err
	}
	last, ack, err := receiveRestarts(ctx, c, first)
	if err != nil {
		return err
	}
	ends := tag == transport.RestartOpen && last == transport.RestartEnd // it left a write open
	if !ends && last != transport.RestartActivate || len(ack) < len(record.Hash{}) {
		return normalnode.ErrNotReady
	}
	if err := check(); err != nil {
		return err
	}
	var added [][]byte
	if len(ack) > len(record.Hash{}) {
		var ok bool
		if added, ok = transport.SplitRestart(ack[len(record.Hash{}):]); !ok || !ends {
			return normalnode.ErrNotReady
		}
	}
	if err := seal.ActivateOpen(ctx, record.Hash(ack[:len(record.Hash{})]), added); err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	certificate := seal.Certificate()
	if (certificate != nil) != ends { // C's view of its own journal differs from A's
		return normalnode.ErrNotReady
	}
	if err := send(last, append(digest[:], certificate...)); err != nil {
		return err
	}
	if ends { // the successor writes the result of the write that was open
		result, err := receiveRestart(ctx, c, first, transport.RestartFinish)
		if err != nil {
			return err
		}
		if err := check(); err != nil {
			return err
		}
		if err := seal.Finish(ctx, result); err != nil {
			return err
		}
		if err := send(transport.RestartFinish, digest[:]); err != nil {
			return err
		}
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
	added    [][]byte         // behind the report: the DECLINE and the result of an open write
	unstaged []byte           // A's grant of an open write that this disk never had: its fragment comes first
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
// origin and the lab mount can submit a nonempty prefix. A requires every slot published,
// but for the last one of a lab mount.
func (d *installReplica) acceptsReport(s recovery.Submission) bool {
	if d.copies.present || len(d.origins) != 1 || len(s.Reports) != 1 || d.report.Sequence != 0 {
		return false
	}
	p, r := d.origins[0], s.Reports[0]
	if p.Torn != (record.TornTail{}) && !d.exchange.service.labRestarts() || p.Stream != r.Stream || p.Through != r.Payload.VerifiedThrough ||
		p.Through >= 4096 || r.Ref.Sequence != p.Through+1 {
		return false
	}
	if p.Through == 0 {
		return !d.published()
	}
	// What is beside three frames for each write is a client's sync. A only counts
	// those, as it never sees the bytes here.
	a, h, ok := (normalnode.RestartSessions{Node: d.exchange.node}).Candidate()
	last := r.Payload.Last
	if !ok || !d.published() || uint64(len(d.frames)) != p.Through || last == nil || last.Sequence != p.Through {
		return false
	}
	open := recovery.OpenTail(d.frames)
	return (open == 0 || d.exchange.service.labRestarts()) && recovery.ReturnedInOrder(d.frames, d.exchange.node.PriorLaunches()) &&
		recovery.OnlySyncsBeside(d.frames[:len(d.frames)-open], h, a.Sequencer)
}

// Release sets the frame aside that the previous launch was writing when it stopped, once
// A's seal names exactly these bytes. A has no word of C for that position. The scan that
// every later check compares with is then the one of the stream without it.
func (d *installReplica) Release(ctx context.Context, stream record.OriginStream, sealed record.TornTail) error {
	if !d.exchange.service.labRestarts() || d.appended || len(d.origins) != 1 || sealed == (record.TornTail{}) || sealed != d.origins[0].Torn ||
		sealed.Stream != stream || stream != d.report.Stream || sealed.Sequence != d.report.Sequence {
		return errRestartInventory
	}
	if err := d.stillCurrent(ctx); err != nil {
		return err
	}
	if err := d.confirmReports(ctx, d.origins); err != nil {
		return err
	}
	if _, err := segment.ReleaseOriginTornTail(ctx, d.exchange.service.journal, stream, segment.TornRelease{Limits: d.limits, Sealed: sealed,
		Authorize: func(ctx context.Context, _ record.TornTail) error { return d.stillCurrent(ctx) }}); err != nil {
		return err
	}
	want := d.origins[0]
	want.Torn = record.TornTail{}
	after := restartDisk{journal: d.journal, current: d.current, limits: d.limits}
	streams, err := after.list(ctx, d.copies.a, d.copies.previous)
	if err != nil {
		return err
	}
	if len(streams) != 1 || streams[0] != stream {
		return errRestartInventory
	}
	if _, err := after.Scan(ctx, stream); err != nil {
		return err
	}
	if after.copies.present || after.origins[0] != want {
		return errRestartInventory
	}
	d.files, d.origins, d.local = after.files, after.origins, after.local
	return nil
}

// staged is how many frames behind the report stage a write that this disk never had.
func (d *installReplica) staged() int {
	if d.unstaged == nil {
		return 0
	}
	return 1
}

// openWrite is the write that the previous launch left without a result, if any. One that
// this disk never had is there once this launch's fragment is.
func (d *installReplica) openWrite() (record.OpenWrite, bool) {
	if d.unstaged != nil {
		return record.OpenWriteOf(d.added[:min(1, len(d.added))])
	}
	var raws [][]byte
	for _, f := range d.frames[len(d.frames)-recovery.OpenTail(d.frames):] {
		raws = append(raws, f.Raw)
	}
	return record.OpenWriteOf(raws)
}

func (d *installReplica) Reconcile(ctx context.Context, s recovery.Submission) (recovery.Sealed, error) {
	var none recovery.Sealed
	if !d.acceptsReport(s) {
		return recovery.Sealed{Hold: recovery.Waiting, Reason: "restart-inventory"}, nil
	}
	if err := d.stillCurrent(ctx); err != nil {
		return none, err
	}
	tag := transport.RestartSeal
	buf := binary.BigEndian.AppendUint32(nil, uint32(len(s.Attestation)))
	buf = append(append(buf, s.Attestation...), s.Reports[0].Raw...)
	if d.exchange.service.labRestarts() {
		tag = transport.RestartOpen
		buf = transport.JoinRestart(slices.Concat([][]byte{s.Attestation, s.Reports[0].Raw}, recovery.LastFrames(d.frames))...)
	}
	raw, err := d.exchange.roundTrip(ctx, tag, buf)
	if err != nil {
		return none, err
	}
	if d.exchange.service.labRestarts() {
		parts, ok := transport.SplitRestart(raw)
		if !ok || len(parts) > 2 || len(parts) == 2 && recovery.OpenTail(d.frames) != 0 {
			return none, normalnode.ErrNotReady
		}
		if raw = parts[0]; len(parts) == 2 {
			d.unstaged = parts[1]
		}
	}
	d.report, d.seal = s.Reports[0].Ref, sha256.Sum256(raw)
	return recovery.Sealed{Seal: raw, Durable: true, Grant: d.unstaged}, nil
}

// The machine already checked the seal and synced the exact plan. It appends the
// report, and then the DECLINE of a write that the previous launch left open, behind
// this launch's fragment if that disk never had the write.
func (d *installReplica) Append(ctx context.Context, stream record.OriginStream, raw []byte) (record.NormalRef, error) {
	var none record.NormalRef
	ref, err := record.NormalReference(raw)
	if err == nil && d.appended && (d.isDecline(raw, ref) || d.isFragment(raw, ref)) {
		return d.add(ctx, raw)
	}
	if err != nil || d.appended || ref != d.report || stream != ref.Stream || len(d.origins) != 1 || ref.Sequence != d.origins[0].Through+1 || (ref.Sequence > 1) != d.published() {
		return none, errRestartInventory
	}
	ref, err = d.append(ctx, raw)
	d.appended = err == nil
	return ref, err
}

// isFragment reports whether raw may follow the report: this launch's fragment of exactly
// the grant that A sent with the seal. The machine has checked that against the seal.
func (d *installReplica) isFragment(raw []byte, ref record.NormalRef) bool {
	f, err := record.DecodeNormal(raw)
	p, ok := f.Payload.(record.OriginFragment)
	return d.unstaged != nil && len(d.added) == 0 && err == nil && ok && bytes.Equal(p.GrantBytes, d.unstaged) && ref.Creator == d.report.Creator
}

// isDecline reports whether raw may follow the report: this launch's DECLINE of the one
// write whose fragment is the last frame before it, of the previous launch or this one's.
func (d *installReplica) isDecline(raw []byte, ref record.NormalRef) bool {
	w, open := d.openWrite()
	f, err := record.DecodeNormal(raw)
	p, ok := f.Payload.(record.OriginChoice)
	return open && w.Choice == nil && err == nil && ok && p.Choice == 2 && p.Grant == w.GrantRef && len(d.added) == d.staged() && ref.Creator == d.report.Creator
}

// add appends a frame that follows the report.
func (d *installReplica) add(ctx context.Context, raw []byte) (record.NormalRef, error) {
	if d.exchange.service.labRestarts() {
		if ref, err := d.append(ctx, raw); err != nil {
			return ref, err
		}
		d.added = append(d.added, raw)
		return record.NormalReference(raw)
	}
	return record.NormalRef{}, errRestartInventory
}

// next is the free position behind the report and what follows it.
func (d *installReplica) next() uint64 {
	if !d.appended {
		return d.report.Sequence
	}
	return d.report.Sequence + uint64(len(d.added)) + 1
}

// append opens only the inspected existing directory. Never create or repair a stream.
func (d *installReplica) append(ctx context.Context, raw []byte) (record.NormalRef, error) {
	var none record.NormalRef
	ref, err := record.NormalReference(raw)
	if err != nil || ref.Stream != d.report.Stream || ref.Sequence != d.next() {
		return none, errRestartInventory
	}
	if err := d.stillCurrent(ctx); err != nil {
		return none, err
	}
	confirm := func(ctx context.Context) error { return d.confirmReports(ctx, d.origins) }
	if d.appended {
		confirm = d.checkInstalledReport
	}
	if err := confirm(ctx); err != nil {
		return none, err
	}
	src, err := segment.OpenRollingOriginSource(ctx, d.exchange.service.journal, ref.Stream, d.limits)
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
	w, open := d.openWrite()
	if d.unstaged != nil && len(d.added) != 2 {
		return normalnode.ErrNotReady
	}
	tag := transport.RestartActivate
	if open {
		tag = transport.RestartEnd
	}
	ack, err := d.exchange.roundTrip(ctx, tag, append(bytes.Clone(d.report.SHA256[:]), transport.JoinRestart(d.added...)...))
	if err != nil {
		return err
	}
	if !bytes.HasPrefix(ack, d.seal[:]) || open != (len(ack) > len(d.seal)) {
		return normalnode.ErrNotReady
	}
	if open {
		if err := d.endWrite(ctx, w, ack[len(d.seal):]); err != nil {
			return err
		}
		d.exchange.service.log.Info("the write that was open when this node stopped has ended",
			"slot", w.Grant.Slot.Serial, "effect", w.Choice != nil, "saved", d.unstaged == nil)
	}
	return check()
}

// endWrite writes the result of the open write under A's certificate for its choice,
// and has A publish it.
func (d *installReplica) endWrite(ctx context.Context, w record.OpenWrite, certificate []byte) error {
	choice := w.Choice
	if choice == nil {
		if len(d.added) != d.staged()+1 {
			return normalnode.ErrNotReady
		}
		choice = d.added[d.staged()]
	}
	raw, err := w.EndFrame(certificate, choice, d.next(), d.report.Creator, fsapi.WallClock{}.Now())
	if err != nil {
		return err
	}
	if _, err := d.add(ctx, raw); err != nil {
		return err
	}
	ack, err := d.exchange.roundTrip(ctx, transport.RestartFinish, raw)
	if err == nil && !bytes.Equal(ack, d.seal[:]) {
		err = normalnode.ErrNotReady
	}
	return err
}

// Check the sole inspected prefix plus exactly the successor's report and what it added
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
	n := len(scan.Frames) - len(d.added)
	if check.copies.present || scan.Inspection.Torn != nil || n < 1 || scan.Frames[n-1].Ref != d.report {
		return errRestartInventory
	}
	for i, raw := range d.added {
		if !bytes.Equal(scan.Frames[n+i].Raw, raw) {
			return errRestartInventory
		}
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
