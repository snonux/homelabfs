package delivery

// Sender and catch-up loop (R16). The sender delivers the streams this node
// holds durably (its own stream, and verified copies it may forward under D2)
// to every replica lifetime in R(v). It keeps no send queue: every pass scans
// the held journals, collects the replicas' durable checkpoints (PROGRESS),
// and asks Derive for the undischarged obligations. A restarted sender starts
// with empty RAM and recomputes the same obligations from the journal plus the
// checkpoints the replicas report. Each frame is the creator's exact original
// bytes, read from the durable source and sent as one Bulk DATA under a
// CatchUp admission credit; a reconnect resumes at the replica's checkpoint
// and never assumes the old session's progress.
//
// A held source that was trimmed (RC20, D8) opens at its authoritative anchor:
// the sender scans from that retained base, passes it to Derive as a Base so
// the released prefix is neither a hole nor a conflict, and reports an
// obligation whose next frame lies below the base as Released instead of
// sending it (another holder or staging serves it). A trim of a held source
// while a sender runs goes through Maintain, which rescans it.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// defaultBatch bounds the frames sent to one (replica, stream) per pass, so a
// long catch-up cannot starve other pairs of a pass.
const defaultBatch = 256

// Progress is one PROGRESS observation from a replica for one stream.
// Checkpoint is the exact bytes of r's latest durable checkpoint frame (nil
// when r reported none); only it can discharge, through Derive. Received is
// r's copy length and HoleAt its first missing sequence: send hints only.
type Progress struct {
	Checkpoint       []byte
	Received, HoleAt uint64
}

// Peer is one authenticated session to a replica lifetime. Deliver sends one
// exact original frame as Bulk DATA and returns r's PROGRESS for that frame's
// stream; Need returns r's PROGRESS for a stream without sending a frame. Any
// error ends the session: the sender closes it and redials on a later pass.
type Peer interface {
	Deliver(ctx context.Context, frame []byte) (Progress, error)
	Need(ctx context.Context, s record.OriginStream) (Progress, error)
	Close() error
}

// Dialer opens a fresh session to exactly that replica lifetime. A new session
// never imports the readiness or progress of an earlier one.
type Dialer func(ctx context.Context, replica record.Launch) (Peer, error)

// Held is one durable stream this node may send: its own origin stream, or a
// verified byte-exact copy it forwards as historical forwarder.
type Held struct {
	Stream record.OriginStream
	Source *segment.OriginSource
}

// SenderConfig binds one sender to one volume. Replicas holds the current
// lifetime of every node in R(v); a changed lifetime is installed explicitly
// with SetReplicas. Credits supplies the CatchUp pool. Batch bounds frames per
// (replica, stream) per pass; zero selects 256.
type SenderConfig struct {
	Self     record.Launch
	Volume   record.UUID
	Replicas []record.Launch
	Held     []Held
	Dial     Dialer
	Credits  *admission.Budget
	Batch    int
	// DialPatience, if not zero, is how long a pass waits for its dials. One that takes longer
	// goes on behind the pass, and a later pass takes its session: so a replica that answers
	// nothing does not hold up the others. Zero, the default, waits as long as the pass may last.
	DialPatience time.Duration
	// Dialed, which goes with it, hears of each dial that brought a session, maybe behind its pass. It must not wait.
	Dialed func()
}

// PassReport is the result of one pass. Lag and Obligations cover only the
// held streams. Disconnected lists replica lifetimes whose session failed or
// could not be opened; Throttled lists obligations stopped by CatchUp credits;
// Released lists obligations whose next frame lies below the held source's
// retained base (RC20), which this node cannot serve.
type PassReport struct {
	Lag          []Lag
	Obligations  []Obligation
	Sent         int
	Disconnected []record.Launch
	Throttled    []Obligation
	Released     []Obligation
}

// Converged reports a zero lag vector: every entry CURRENT, nothing owed.
func (p PassReport) Converged() bool {
	if len(p.Obligations) != 0 || len(p.Lag) == 0 {
		return false
	}
	for _, l := range p.Lag {
		if l.State != StateCurrent {
			return false
		}
	}
	return true
}

// heldState is the sender's RAM view of one held stream, rebuilt from the
// durable source after every restart: run holds the frames from base on, the
// source's authoritative anchor (1 without one), and lastHash is the anchor's hash
// of the frame at base-1. The cursor continues as the creator appends.
type heldState struct {
	Held
	cursor   *segment.OriginCursor
	base     uint64
	lastHash [32]byte
	run      *Run
}

// session is one live peer. sent is the highest sequence handed to the
// transport per stream in this session only; it is dropped with the session.
type session struct {
	launch   record.Launch
	peer     Peer
	sent     map[record.OriginStream]uint64
	received map[record.OriginStream]Progress
}

// Sender delivers held streams to the replicas of one volume. Pass, Run,
// SetReplicas, Lag and Close are safe for concurrent use; passes serialize.
type Sender struct {
	mu       sync.Mutex
	cfg      SenderConfig
	held     []*heldState
	sessions map[record.UUID]*session
	// checkpoints holds the latest reported checkpoint bytes per (replica
	// launch, stream). It is evidence for Derive, not a delivery record.
	checkpoints map[pairKey][]byte
	lag         []Lag
	dials       map[record.UUID]*lateDial // with DialPatience (dial.go)
}

// NewSender validates the configuration. It reads nothing until Pass.
func NewSender(cfg SenderConfig) (*Sender, error) {
	if !cfg.Self.Node.Valid() || !cfg.Self.Incarnation.Valid() || !cfg.Volume.Valid() || cfg.Dial == nil || cfg.Credits == nil || cfg.Batch < 0 {
		return nil, fmt.Errorf("delivery: invalid sender configuration")
	}
	if cfg.Batch == 0 {
		cfg.Batch = defaultBatch
	}
	s := &Sender{cfg: cfg, sessions: map[record.UUID]*session{}, checkpoints: map[pairKey][]byte{}}
	for _, h := range cfg.Held {
		if h.Source == nil || h.Stream.Volume != cfg.Volume || slices.ContainsFunc(s.held, func(o *heldState) bool { return o.Stream == h.Stream }) {
			return nil, fmt.Errorf("delivery: invalid held stream")
		}
		s.held = append(s.held, &heldState{Held: h})
	}
	s.cfg.Replicas = slices.Clone(cfg.Replicas)
	return s, nil
}

// SetReplicas installs the current lifetimes of R(v). Sessions to a replaced
// lifetime are closed; its checkpoints remain historical and no longer count.
func (s *Sender) SetReplicas(replicas []record.Launch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.Replicas = slices.Clone(replicas)
	_ = s.endDials(replicas)
	for node, sess := range s.sessions {
		if !slices.Contains(replicas, sess.launch) {
			_ = sess.peer.Close()
			delete(s.sessions, node)
		}
	}
	for key := range s.checkpoints {
		if !slices.Contains(replicas, key.replica) {
			delete(s.checkpoints, key)
		}
	}
}

// Lag returns the per (replica, held stream) lag vector of the last pass.
func (s *Sender) Lag() []Lag {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.lag)
}

// Close ends every session. Obligations are untouched: they live in the
// journals and checkpoints and are recomputed by the next sender.
func (s *Sender) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.endDials(nil)
	for node, sess := range s.sessions {
		err = errors.Join(err, sess.peer.Close())
		delete(s.sessions, node)
	}
	return err
}

// Run calls Pass on every tick until ctx ends. A failed peer is retried on
// the next tick; only a local journal read failure stops the loop.
func (s *Sender) Run(ctx context.Context, tick <-chan time.Time) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick:
			if _, err := s.Pass(ctx); err != nil {
				return err
			}
		}
	}
}

// Pass scans the held journals, (re)connects to every replica lifetime,
// refreshes PROGRESS where the last pass was not CURRENT, derives obligations,
// sends what is owed and re-derives the lag from the replies.
//
// Note for R21 wiring: Pass holds s.mu across all peer I/O (Dial, Need,
// Deliver), so Lag, SetReplicas and Close block until the pass ends and
// cannot interrupt a hung peer. Bound each pass with ctx (a per-tick
// deadline) and give Peer implementations their own I/O timeouts.
func (s *Sender) Pass(ctx context.Context) (PassReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.held {
		if err := h.scan(ctx); err != nil {
			return PassReport{}, err
		}
	}
	var rep PassReport
	s.connect(ctx, &rep)
	s.refresh(ctx, &rep)
	for _, ob := range s.heldObligations(s.derive().Obligations) {
		if err := s.deliver(ctx, ob, &rep); err != nil {
			return rep, err
		}
	}
	d := s.derive()
	rep.Obligations = s.heldObligations(d.Obligations)
	for _, l := range d.Lag {
		if s.holding(l.Stream) != nil {
			rep.Lag = append(rep.Lag, l)
		}
	}
	s.lag = slices.Clone(rep.Lag)
	return rep, nil
}

// scan appends every frame the creator made durable since the last scan.
func (h *heldState) scan(ctx context.Context) error {
	if h.cursor == nil {
		h.base = 1
		if as := h.Source.Anchors(); len(as) > 0 {
			h.base, h.lastHash = as[len(as)-1].First, as[len(as)-1].LastHash
		}
		c, err := h.Source.Cursor(ctx, nil)
		if err != nil {
			return err
		}
		h.cursor, h.run = c, newRun(h.Stream, h.base)
	}
	for {
		data, ref, err := h.cursor.Next(ctx)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("delivery: scan held stream: %w", err)
		}
		if err := h.run.add(ref, int64(len(data))); err != nil {
			return err
		}
	}
}

// owedTail is the last sequence that is not a receiver checkpoint (D7).
func (h *heldState) owedTail() uint64 { return h.run.owed }

func (s *Sender) holding(st record.OriginStream) *heldState {
	for _, h := range s.held {
		if h.Stream == st {
			return h
		}
	}
	return nil
}

// heldObligations keeps the obligations of streams this node holds.
func (s *Sender) heldObligations(obs []Obligation) []Obligation {
	var out []Obligation
	for _, ob := range obs {
		if s.holding(ob.Stream) != nil {
			out = append(out, ob)
		}
	}
	return out
}

// connect opens a session to every replica lifetime other than this node
// that has none. A dial failure is reported and retried next pass.
func (s *Sender) connect(ctx context.Context, rep *PassReport) {
	if s.cfg.DialPatience > 0 {
		s.startDials(ctx)
	}
	for _, r := range s.cfg.Replicas {
		if r.Node == s.cfg.Self.Node {
			continue
		}
		if sess := s.sessions[r.Node]; sess != nil && sess.launch == r {
			continue
		}
		s.drop(r.Node, nil)
		p, err := s.dial(ctx, r)
		if err != nil {
			rep.Disconnected = append(rep.Disconnected, r)
			continue
		}
		s.sessions[r.Node] = &session{launch: r, peer: p, sent: map[record.OriginStream]uint64{}, received: map[record.OriginStream]Progress{}}
	}
}

// drop closes a replica's session; with rep it records the disconnect.
func (s *Sender) drop(node record.UUID, rep *PassReport) {
	sess := s.sessions[node]
	if sess == nil {
		return
	}
	_ = sess.peer.Close()
	delete(s.sessions, node)
	if rep != nil {
		rep.Disconnected = append(rep.Disconnected, sess.launch)
	}
}

// refresh asks for PROGRESS on every (session, held stream) pair that was not
// CURRENT at the stream's present owed tail in the last pass.
func (s *Sender) refresh(ctx context.Context, rep *PassReport) {
	for _, r := range s.cfg.Replicas {
		sess := s.sessions[r.Node]
		if sess == nil || sess.launch != r {
			continue
		}
		for _, h := range s.held {
			if h.Stream.Origin == r.Node || s.wasCurrent(r, h) {
				continue
			}
			p, err := sess.peer.Need(ctx, h.Stream)
			if err != nil {
				s.drop(r.Node, rep)
				break
			}
			s.observe(sess, h.Stream, p)
		}
	}
}

func (s *Sender) wasCurrent(r record.Launch, h *heldState) bool {
	for _, l := range s.lag {
		if l.Replica == r && l.Stream == h.Stream {
			return l.State == StateCurrent && l.OwedTail == h.owedTail()
		}
	}
	return false
}

// observe records one PROGRESS: the send hints for this session, and the
// checkpoint bytes when they decode as r's checkpoint for s with a Durable
// not below the one already held (Derive re-validates everything).
func (s *Sender) observe(sess *session, st record.OriginStream, p Progress) {
	sess.received[st] = Progress{Received: p.Received, HoleAt: p.HoleAt}
	f, ok := decodeCheckpoint(p.Checkpoint, sess.launch, st)
	if !ok {
		return
	}
	key := pairKey{sess.launch, st}
	if prev, ok := decodeCheckpoint(s.checkpoints[key], sess.launch, st); ok && prev.Durable > f.Durable {
		return
	}
	s.checkpoints[key] = slices.Clone(p.Checkpoint)
}

func decodeCheckpoint(b []byte, holder record.Launch, st record.OriginStream) (record.NormalFrontier, bool) {
	if len(b) == 0 {
		return record.NormalFrontier{}, false
	}
	r, err := record.DecodeNormal(b)
	if err != nil || r.Creator != holder {
		return record.NormalFrontier{}, false
	}
	f, ok := r.Payload.(record.NormalFrontier)
	return f, ok && f.Stream == st
}

func (s *Sender) derive() Derivation { return Derive(s.input()) }

// input builds the R14 input from the held journals, the reported
// checkpoint frames and this pass's receiver observations. The frames of the held
// journals are in Runs.
func (s *Sender) input() Input {
	in := Input{Volume: s.cfg.Volume, Replicas: slices.Clone(s.cfg.Replicas)}
	known := map[record.NormalRef]bool{}
	for _, h := range s.held {
		in.Runs = append(in.Runs, h.run)
		if h.base > 1 {
			in.Bases = append(in.Bases, Base{Holder: s.cfg.Self, Stream: h.Stream, First: h.base, LastHash: h.lastHash})
		}
	}
	for key, b := range s.checkpoints {
		f, ok := decodeCheckpoint(b, key.replica, key.stream)
		ref, err := record.NormalReference(b)
		if !ok || err != nil {
			continue
		}
		if h := s.holding(ref.Stream); !known[ref] && (h == nil || !h.run.has(ref)) {
			in.Frames = append(in.Frames, Frame{Ref: ref, Bytes: int64(len(b))})
			known[ref] = true
		}
		in.Checkpoints = append(in.Checkpoints, Checkpoint{Frame: ref, Frontier: f})
	}
	for _, sess := range s.sessions {
		for st, p := range sess.received {
			in.Reports = append(in.Reports, Report{Replica: sess.launch, Stream: st, Received: p.Received, HoleAt: p.HoleAt})
		}
	}
	return in
}

// deliver sends ob's owed frames to its replica's live session, at most Batch
// per pass. It resumes past the checkpoint and what this session already
// handed over, and rewinds to a reported hole. Only a local read
// failure is returned; a peer failure drops the session.
func (s *Sender) deliver(ctx context.Context, ob Obligation, rep *PassReport) error {
	sess := s.sessions[ob.Replica.Node]
	h := s.holding(ob.Stream)
	if sess == nil || sess.launch != ob.Replica || h == nil {
		return nil
	}
	next := s.resume(sess, ob)
	var cur *segment.OriginCursor
	for sent := 0; next <= ob.Through && sent < s.cfg.Batch; sent++ {
		if next < h.base {
			rep.Released = append(rep.Released, ob)
			return nil
		}
		if cur == nil {
			var err error
			if cur, err = h.cursorAt(ctx, next); err != nil {
				return err
			}
		}
		frame, _, err := cur.Next(ctx)
		if err != nil {
			return fmt.Errorf("delivery: read held frame %d: %w", next, err)
		}
		p, ok := s.send(ctx, sess, ob, frame, rep)
		if !ok {
			return nil
		}
		rep.Sent++
		sess.sent[ob.Stream] = next
		s.observe(sess, ob.Stream, p)
		next++
		if p.HoleAt != 0 && p.HoleAt < next {
			// Clamp at ob.From: frames below it are discharged by r's durable
			// checkpoint. A hole there contradicts that checkpoint; it is a
			// loss of coverage that Derive reopens as LOST, not a resend.
			next, cur = max(p.HoleAt, ob.From), nil
			sess.sent[ob.Stream] = next - 1
		}
	}
	return nil
}

// resume is the first sequence to send: past the obligation's discharged
// prefix (the durable checkpoint, D5) and past what this session already
// sent, or at r's reported hole if that is earlier. Received is RAM and never
// moves the resume point, so a new session restarts at the checkpoint.
func (s *Sender) resume(sess *session, ob Obligation) uint64 {
	hint := sess.received[ob.Stream]
	next := max(ob.From, sess.sent[ob.Stream]+1)
	if hint.HoleAt != 0 && hint.HoleAt < next {
		next = max(hint.HoleAt, ob.From)
	}
	return next
}

// cursorAt returns a cursor whose next frame is sequence seq.
func (h *heldState) cursorAt(ctx context.Context, seq uint64) (*segment.OriginCursor, error) {
	if _, held := h.run.at(seq); !held {
		return nil, fmt.Errorf("delivery: held stream has no frame %d", seq)
	}
	if seq == h.base {
		return h.Source.Cursor(ctx, nil)
	}
	before, _ := h.run.at(seq - 1)
	return h.Source.Cursor(ctx, &before.Ref)
}

// send delivers one frame under a CatchUp credit held until r replies. With
// no credit the obligation is reported throttled and stays owed.
func (s *Sender) send(ctx context.Context, sess *session, ob Obligation, frame []byte, rep *PassReport) (Progress, bool) {
	lease, err := s.cfg.Credits.Reserve(admission.Request{
		Peer: sess.launch.Node.String(), Volume: s.cfg.Volume.String(), Class: admission.CatchUp,
		Cost: admission.Resources{Bytes: uint64(len(frame)), Operations: 1},
	})
	if err != nil {
		rep.Throttled = append(rep.Throttled, ob)
		return Progress{}, false
	}
	p, err := sess.peer.Deliver(ctx, frame)
	_ = lease.Release()
	if err != nil {
		s.drop(ob.Replica.Node, rep)
		return Progress{}, false
	}
	return p, true
}
