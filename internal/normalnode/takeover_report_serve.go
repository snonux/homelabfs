package normalnode

// The asks of S1 to V1 at this node (task ad5, T8b, T11 and T12; docs/spec/Takeover/13-building-the-messages.md, "The messages of S1
// and S2"): what the library of takeover_report.go makes goes out in parts, and what the controller brings comes in in
// parts and is checked as a whole before a byte of it is used.

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

const (
	// frameBatch is how much of frames goes at once, with their lengths. The last one of a batch may go over it, so a batch has
	// one at least, and maxFrameBatch at most.
	frameBatch    = 4 << 20
	maxFrameBatch = frameBatch + record.MaxFrame + 4
)

// errOtherLaunch: the pair of the attempt has a launch of this node that is over.
var errOtherLaunch = errors.New("another launch of this node was asked")

// AskReport is the ask of a controller at this node itself. It goes through the same door as one on a session.
func (n *Node) AskReport(ctx context.Context, authority record.Hash, closure record.UUID, q record.ReportAsk) (record.ReportPart, error) {
	if n.takeover == nil {
		return record.ReportPart{}, ErrNoTakeover
	}
	id := n.lifetime.Identity()
	self := record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	return n.takeover.door.Report(ctx, self, participant.ReportRequest{From: self, Authority: authority, Closure: closure, Ask: q}, n.answerReport), nil
}

// answerReport is participant.Reporter at this node.
func (n *Node) answerReport(ctx context.Context, q participant.ReportRequest) record.ReportPart {
	if again, ok := n.reportAgain(ctx, q); ok {
		return again
	}
	p, err := n.promiseOf(q)
	if err != nil {
		return reportFailure(err)
	}
	r, done, err := n.reportFor(ctx, p)
	if err != nil {
		return reportFailure(err)
	}
	defer done()
	r.asker = q.From
	return r.answer(ctx, q.Ask)
}

// promiseOf is the promise that q names, as this node has it. The ask brings no promise: one that this node did not give
// would be refused anyhow.
func (n *Node) promiseOf(q participant.ReportRequest) (none record.TransitionPromise, err error) {
	id := n.lifetime.Identity()
	if q.Ask.To != (record.Launch{Node: id.Node, Incarnation: id.Incarnation}) {
		return none, errOtherLaunch
	}
	a, hash, ok := n.takeoverAuthority()
	if !ok || hash != q.Authority || a.Closure != q.Closure {
		return none, fmt.Errorf("%w: the authority here is another one than that of the ask", ErrReportEarly)
	}
	for _, v := range a.Volumes {
		f, err := n.promises.Floor(promise.Lineage{Cluster: a.Cluster, Generation: a.RecoveryGeneration, Volume: v.Volume})
		if err != nil {
			return none, err
		}
		if f.Promise != nil && f.Promise.Transition == q.Ask.Attempt && sha256.Sum256(f.PromiseBytes) == q.Ask.Promise {
			return *f.Promise, nil
		}
	}
	return none, fmt.Errorf("%w: it gave no such promise to this attempt, or another one later", ErrReportEarly)
}

// whole is something that goes in parts: pieces with their lengths before them. They are not put together, as a
// report can take 64 MiB.
type whole struct {
	key    string
	pieces [][]byte
	total  uint64
	digest record.Hash
}

func wholeOf(key string, pieces ...[]byte) *whole {
	w := &whole{key: key}
	h := sha256.New()
	for _, p := range pieces {
		_, _ = h.Write(p)
		w.pieces, w.total = append(w.pieces, p), w.total+uint64(len(p))
	}
	h.Sum(w.digest[:0])
	return w
}

// framed puts its length before each frame.
func framed(frames [][]byte) (out [][]byte) {
	for _, f := range frames {
		out = append(out, binary.BigEndian.AppendUint32(nil, uint32(len(f))), f)
	}
	return out
}

// from is the part at offset.
func (w *whole) from(offset uint64) (out []byte) {
	for _, p := range w.pieces {
		if offset >= uint64(len(p)) {
			offset -= uint64(len(p))
			continue
		}
		p = p[offset:]
		out, offset = append(out, p[:min(len(p), record.MaxReportPart-len(out))]...), 0
		if len(out) == record.MaxReportPart {
			break
		}
	}
	return out
}

// transfers are what one launch has of the things that go in parts, one each way. They are gone with it, and
// whoever asked begins again.
type transfers struct {
	of    record.UUID // the attempt that all of it is of
	out   *whole
	holds *whole // the last look for ReportHolds. It stands until this node writes a frame (nodeReport.write, storeFrames)
	in    incoming
	// left are the questions that others came behind, the last one at the end. One step can ask several of a node, and if each needs longer
	// than a try of the controller, one place would lose the answer to the second whenever the first is asked again.
	left []incoming
}

// mostLeft is above what one step asks of a node, also with each question asked again a few times. What each left is small.
const mostLeft = 8

// incoming is a thing that comes. left is what it left once it was taken, for an ask that comes twice (not saysServes).
type incoming struct {
	key      string
	digest   record.Hash
	have     []byte
	left     *whole
	question bool // it has a name of its own (Look), so only a controller that has no answer yet asks by the same digest
}

// comes is where the thing that q is a part of gathers, or what it left.
func (t *transfers) comes(q record.ReportAsk) *incoming {
	key := keyOfReport(q)
	is := func(in incoming) bool { return in.key == key && in.digest == q.Digest }
	if is(t.in) {
		return &t.in
	}
	was := t.in
	t.in = incoming{key: key, digest: q.Digest, question: q.What >= record.ReportSurvey}
	if i := slices.IndexFunc(t.left, is); i >= 0 {
		t.in = t.left[i]
		t.left = slices.Delete(t.left, i, i+1)
	}
	if was.question && was.left != nil {
		if t.left = append(t.left, was); len(t.left) > mostLeft {
			t.left = slices.Delete(t.left, 0, 1)
		}
	}
	return &t.in
}

// keyOfReport tells the things of one attempt apart.
func keyOfReport(q record.ReportAsk) string {
	key := fmt.Sprintf("%x %x %d %d", q.Attempt, q.Promise, q.What, q.Through)
	if q.Stream != nil {
		key += fmt.Sprintf(" %x", *q.Stream)
	}
	if q.After != nil {
		key += fmt.Sprintf(" %x", *q.After)
	}
	return key
}

func (r *nodeReport) answer(ctx context.Context, q record.ReportAsk) record.ReportPart {
	r.forgetsOther()
	if q.Gives() {
		return r.takes(ctx, q)
	}
	w, err := r.wholeFor(ctx, q)
	if err != nil {
		return reportFailure(err)
	}
	if w.total > record.MaxReportWhole {
		return reportFailure(fmt.Errorf("%w: %d bytes in all", survey.ErrTooLarge, w.total))
	}
	if q.Total != 0 && (q.Digest != w.digest || q.Total != w.total || q.Offset >= w.total) {
		return reportFailure(errors.New("it is another one now than when the first part was asked for"))
	}
	return w.part(q.Offset)
}

// wholeFor is what q asks for a part of. What this node holds is asked for again and again under one key, as frames come in between. But a
// look for it can take longer than an ask may (Door.Report), and with a long journal each one does. Then the asker hears BUSY, and with a
// look for each ask it would hear that for good. So the look stands until this node writes a frame for this attempt. Behind C4 the catch-up
// gets no right for a frame any more. One that had it before can still wait there for a slow disk (CatchUp.ingest), and if it lands behind
// the look, what is told here lacks it. That loses nothing: S5 reads both disks again and ends the attempt (surveys-differ), and the command
// given again brings the frame.
func (r *nodeReport) wholeFor(ctx context.Context, q record.ReportAsk) (*whole, error) {
	parts, key := &r.memory().parts, keyOfReport(q)
	had := &parts.out
	if q.What == record.ReportHolds {
		had = &parts.holds
	}
	if w := *had; w != nil && w.key == key {
		return w, nil
	}
	pieces, err := r.gives(ctx, q)
	if err != nil {
		return nil, err
	}
	*had = wholeOf(key, pieces...)
	return *had, nil
}

func (w *whole) part(offset uint64) record.ReportPart {
	return record.ReportPart{State: record.ReportTold, Digest: w.digest, Total: w.total, Offset: offset, Bytes: w.from(offset)}
}

// gives makes what an ask wants to have.
func (r *nodeReport) gives(ctx context.Context, q record.ReportAsk) ([][]byte, error) {
	switch q.What {
	case record.ReportSeal:
		out, err := r.seal(ctx)
		return framed(out.Set.Frames), err
	case record.ReportHolds:
		h, err := r.holdings(ctx)
		if err != nil {
			return nil, err
		}
		raw, err := record.EncodeReportHoldings(h)
		return [][]byte{raw}, err
	case record.ReportRead:
		frames, err := r.readFrames(ctx, *q.Stream, q.After, q.Through)
		return framed(frames), err
	}
	return nil, fmt.Errorf("normalnode: nothing is given for an ask of %d", q.What)
}

// takes puts one part behind those that are there, and uses the whole once its digest is right. A part that is there
// already changes nothing, and one that comes too early neither: the answer says which one is next.
func (r *nodeReport) takes(ctx context.Context, q record.ReportAsk) record.ReportPart {
	in := r.memory().parts.comes(q)
	if in.left != nil {
		return in.left.part(0)
	}
	if q.What != record.ReportKeep && q.Total > maxFrameBatch {
		return reportFailure(fmt.Errorf("%w: %d bytes at once", survey.ErrTooLarge, q.Total))
	}
	if q.Offset == uint64(len(in.have)) {
		in.have = append(in.have, q.Bytes...)
	}
	if have := uint64(len(in.have)); have < q.Total {
		return record.ReportPart{State: record.ReportMore, Digest: q.Digest, Total: q.Total, Offset: have}
	}
	raw := in.have
	in.have = nil // whatever comes of it, a repeat brings it again
	if uint64(len(raw)) != q.Total || sha256.Sum256(raw) != q.Digest {
		return reportFailure(errors.New("the parts that came are not the whole that was named"))
	}
	left, err := r.uses(ctx, q, raw)
	if err != nil {
		return reportFailure(err)
	}
	w := wholeOf(in.key, left)
	if !saysServes(q.What, left) {
		in.left = w
	}
	return w.part(0)
}

// saysServes: left is the word that this node serves. That is true at its moment only, and V1 asks for the one of now: so nobody gets it from
// what was left. The next ask looks at the server, and at no disk (reportAgain).
func saysServes(what uint8, left []byte) bool {
	if what != record.ReportServe {
		return false
	}
	says, err := record.DecodeReportServing(left)
	return err == nil && says.Ends == ""
}

func (r *nodeReport) uses(ctx context.Context, q record.ReportAsk, raw []byte) (left []byte, err error) {
	if q.What >= record.ReportActivated {
		left, err := r.activates(ctx, q.What, raw)
		if err == nil && q.What == record.ReportServe {
			r.memory().over()
		}
		return left, err
	}
	if q.What >= record.ReportManifest {
		return r.installs(ctx, q.What, raw)
	}
	if q.What >= record.ReportSelect {
		return r.choice(ctx, q.What, raw)
	}
	if q.What == record.ReportSurvey {
		said, err := record.DecodeReportSaid(raw)
		if err != nil {
			return nil, fmt.Errorf("what came of the other checkpoint cannot be read: %w", err)
		}
		digest, err := r.surveyOf(ctx, said)
		return digest[:], err
	}
	frames, err := splitSeal(raw)
	if err != nil {
		return nil, errors.New("what came are no frames")
	}
	if q.What == record.ReportStore {
		return nil, r.storeFrames(ctx, *q.Stream, frames)
	}
	if len(frames) > record.MaxReportStarts {
		return nil, fmt.Errorf("%w: it has %d frames", survey.ErrTooLarge, len(frames))
	}
	got, err := r.forward(ctx, frames)
	if err != nil {
		return nil, err
	}
	for _, ref := range got.Refs {
		one, err := record.EncodeNormalRef(ref)
		if err != nil {
			return nil, err
		}
		left = append(left, one...)
	}
	return left, nil
}

// reportFailure is what the controller is told of an error.
func reportFailure(err error) record.ReportPart {
	out := record.ReportPart{State: record.ReportNotSaid, Detail: reportText(err)}
	if errors.Is(err, survey.ErrTooLarge) {
		out.State = record.ReportTooLarge
		return out
	}
	for _, person := range []error{errSealDamaged, ErrTwoReports, ErrOtherReport, ErrNoOwnJournal, ErrOtherSurvey, errCopyConflict, errSaidDamaged, survey.ErrPair, survey.ErrBroken, survey.ErrSet} {
		if errors.Is(err, person) {
			out.State = record.ReportPerson
		}
	}
	return out
}

// reportText is an error as it fits ReportPart.Detail.
func reportText(err error) string { return plainText(err.Error(), record.MaxReportText) }

func plainText(text string, most int) string {
	text = strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return ' '
		}
		return r
	}, text)
	if len(text) > most {
		text = text[:most-3] + "..."
	}
	return text
}
