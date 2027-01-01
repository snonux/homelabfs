package normalnode

// What the next authority is chosen from, at one node of the pair (S5, task ad5, T8b;
// docs/spec/Takeover/19-the-successor.md, "The survey"). Each node makes the survey of both from its own disk, and tells
// the controller the digest of it. Behind it each node chooses from that survey (takeover_choice.go).

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/vfs"
)

var (
	// ErrOtherSurvey: since S5 a journal here got a frame or lost one, or something beside the journals changed. The other
	// node would choose from something else.
	ErrOtherSurvey = errors.New("normalnode: this disk does not make the survey any more that both nodes had at S5")
	// ErrDoorBusy: this node does not look now, and the caller asks again. Mostly it is at work, on this ask or another one. It is also that
	// etcd does not say yet whose the attempt is, an install, or the end of the daemon: the text behind it says which.
	ErrDoorBusy    = errors.New("normalnode: this node is at work for a takeover, ask again")
	errSaidDamaged = errors.New("normalnode: what this node keeps from beside the other one's report is damaged")
)

// SurveyedPair gives the disks and reports of both nodes of the pair under p, read from the disk of this node alone, with what S4
// proved, and only if that is what S5 found at both nodes. agreed is the digest in the evidence of S5. Whoever decides
// from it decides by Both.Attempt, and by no word of his own. It is for a caller in this process, and goes through the door as an
// ask of L1 does: from has to be the controller of the attempt, the place has to be free, and the end of the daemon waits.
//
// Nobody may change what it gives: the node keeps the same memory for its next ask (reportKept). If the first look and the survey last longer than one
// ask, each call is an ErrDoorBusy, for good, as far as no ask of the controller left them. Whoever wants to call it in a daemon with long journals has
// to change that first. Only tests do today.
func (n *Node) SurveyedPair(ctx context.Context, from record.Launch, p record.TransitionPromise, agreed record.Hash) (survey.Both, error) {
	return throughDoor(ctx, n, from, p, record.ReportSelect, func(ctx context.Context, r *nodeReport) (survey.Both, error) {
		b, err := r.pair(ctx, agreed)
		return b.Both, err
	})
}

// throughDoor gives what work makes of this node's disk, as the door lets an ask of what through that from sends.
func throughDoor[T any](ctx context.Context, n *Node, from record.Launch, p record.TransitionPromise, what uint8, work func(context.Context, *nodeReport) (T, error)) (none T, err error) {
	raw, err := record.EncodeTransitionPromise(p)
	if err != nil {
		return none, err
	}
	if n.takeover == nil {
		return none, ErrNoTakeover
	}
	id := n.lifetime.Identity()
	self := record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	came, failed := make(chan T, 1), make(chan error, 1)
	q := participant.ReportRequest{From: from, Authority: p.PredecessorAuthority, Ask: record.ReportAsk{Attempt: p.Transition, Promise: sha256.Sum256(raw), To: self, What: what}}
	said := n.takeover.door.Report(ctx, self, q, func(ctx context.Context, _ participant.ReportRequest) record.ReportPart {
		r, done, err := n.reportFor(ctx, p)
		if err == nil {
			defer done()
			var out T
			if out, err = work(ctx, r); err == nil {
				came <- out
				return record.ReportPart{State: record.ReportTold}
			}
		}
		failed <- err
		return reportFailure(err)
	})
	if said.State == record.ReportTold {
		return <-came, nil
	}
	select {
	case err := <-failed:
		return none, err
	default:
		if said.State == record.ReportBusy {
			return none, fmt.Errorf("%w: %s", ErrDoorBusy, said.Detail)
		}
		return none, fmt.Errorf("%w: the door gives nothing (state %d) %s", ErrReportEarly, said.State, said.Detail)
	}
}

// pair is SurveyedPair behind the door.
func (r *nodeReport) pair(ctx context.Context, agreed record.Hash) (none bothDisks, err error) {
	b, err := r.both(ctx, func(other record.Launch) (record.ReportSaid, error) { return r.seals.said(ctx, other.Incarnation) })
	if err == nil && b.digest != agreed {
		err = fmt.Errorf("%w: it is %x, and it was %x", ErrOtherSurvey, b.digest[:8], agreed[:8])
	}
	if err != nil {
		return none, err
	}
	return b, nil
}

// surveyOf is S5 at this node: the digest of the survey that its disk makes. said is what the other node says beside its report,
// and what S4 proved. That is kept before anybody hears of the digest, as a later launch has to come to the same one.
func (r *nodeReport) surveyOf(ctx context.Context, said record.ReportSaid) (none record.Hash, err error) {
	b, err := r.both(ctx, func(record.Launch) (record.ReportSaid, error) { return said, nil })
	if err == nil {
		err = r.seals.keepSaid(ctx, b.other.Incarnation, said)
	}
	if err != nil {
		return none, err
	}
	return b.digest, nil
}

// bothDisks is the survey of the two nodes. other is the launch whose report this node keeps.
type bothDisks struct {
	survey.Both
	digest record.Hash
	other  record.Launch
	disk   *reportDisk
	sets   [2]survey.Set // this node's own report, and that of the other one
}

func (r *nodeReport) both(ctx context.Context, said func(other record.Launch) (record.ReportSaid, error)) (out bothDisks, err error) {
	d, own, err := r.standing(ctx)
	if err != nil {
		return out, err
	}
	other, err := r.keptSet(d.disk)
	if err != nil {
		return out, err
	}
	out.other, out.disk, out.sets = other.Reporter(), d, [2]survey.Set{own.Set, other}
	says, err := said(out.other)
	if err != nil {
		return out, err
	}
	word := survey.SaidOf(says)
	if word.Start, err = r.startOf(says.Start); err != nil {
		return out, err
	}
	if b := r.memory().disk.surveyed(d, out.sets, says); b != nil && reflect.DeepEqual(b.Start, word.Start) {
		b.disk = d
		return *b, nil
	}
	out.Start = word.Start
	if out.Disks, out.Reports, err = survey.Pair(r.authority, d.disk, own.Set, other, word); err != nil {
		return out, err
	}
	out.Basis = survey.Basis{GivenUp: says.GivenUp, Own: selection.OwnWrites(says.Own)}
	if err = out.Check(r.authority, r.promise); err != nil {
		return out, err
	}
	if out.digest, err = survey.Digest(r.authority, out.Both, own.Set, other); err == nil {
		r.memory().disk.keeps(own, out, says)
	}
	return out, err
}

// saidSuffix is of the file beside the seals of an attempt that keeps a record.ReportSaid: no report has what is in it.
const saidSuffix = ".said"

// keepSaid makes said durable. There is one word for each attempt: no node installs a checkpoint once it has stopped.
func (s reportSeals) keepSaid(ctx context.Context, of record.UUID, said record.ReportSaid) error {
	said.Look = s.attempt // in the file it names whose it is
	raw, err := record.EncodeReportSaid(said)
	if err != nil {
		return err
	}
	name := s.dir() + "/" + of.String()
	switch had, err := s.read(ctx, name+saidSuffix, maxFrameBatch); {
	case errors.Is(err, fs.ErrNotExist): // else it is written again, as a seal is: the sync behind the rename can have failed
	case err != nil:
		return err
	case !bytes.Equal(had, raw):
		return fmt.Errorf("%w: launch %s says something else beside its report than before", ErrOtherReport, of)
	}
	if err := s.durable(ctx); err != nil {
		return err
	}
	return vfs.PublishFile(ctx, s.root, name+saidSuffix+".tmp", name+saidSuffix, raw, nil)
}

func (s reportSeals) said(ctx context.Context, of record.UUID) (out record.ReportSaid, err error) {
	raw, err := s.read(ctx, s.dir()+"/"+of.String()+saidSuffix, maxFrameBatch)
	if errors.Is(err, fs.ErrNotExist) {
		return out, fmt.Errorf("%w: it was not asked for its survey (S5)", ErrReportEarly)
	}
	if err != nil {
		return out, err
	}
	return checkSaid(s.attempt, raw)
}

func checkSaid(attempt record.UUID, raw []byte) (record.ReportSaid, error) {
	out, err := record.DecodeReportSaid(raw)
	if err == nil && out.Look != attempt {
		err = errors.New("it is of another attempt")
	}
	if err != nil {
		return out, fmt.Errorf("%w: %w", errSaidDamaged, err)
	}
	return out, nil
}

// keptSet is the report of the other node, out of the frames in which this one keeps it. ReadSet finds a part of one,
// and frames of two nodes.
func (r *nodeReport) keptSet(d survey.Disk) (none survey.Set, err error) {
	var kept []record.ForwardedReport
	for _, j := range d.Journals {
		if j.Stream.Origin != r.self.Node {
			continue
		}
		for _, raw := range j.Frames {
			at, err := record.PlaceOf(raw) // read decoded it
			if err != nil {
				return none, err
			}
			if at.Kind != record.NormalForwardedReportKind {
				continue
			}
			f, err := record.DecodeNormal(raw)
			if err != nil {
				return none, err
			}
			if p, ok := f.Payload.(record.ForwardedReport); ok && p.Transition == r.promise.Transition {
				kept = append(kept, p)
			}
		}
	}
	if len(kept) == 0 {
		return none, fmt.Errorf("%w: this node keeps no report of another one", ErrReportEarly)
	}
	slices.SortFunc(kept, func(x, y record.ForwardedReport) int { return cmp.Compare(x.Original.Sequence, y.Original.Sequence) })
	var frames [][]byte
	for i, k := range kept {
		if i == 0 || k.Original != kept[i-1].Original { // a launch that was cut off kept some, and the next one all
			frames = append(frames, k.Frame)
		}
	}
	return survey.ReadSet(r.authority, r.promise, frames)
}
