// Package grantrun lets a guest that the broker fenced start once more (docs/spec/Takeover/11-broker-process.md, "grant, as built"): a command
// that a person gives on the host of the guests, with an approval that a person wrote. It writes the grant and starts nothing: the launch guard
// starts the guest under it. It asks the host whether the guest is down, and can stop none.
package grantrun

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerend"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/approvals"
)

// ErrRefused: nothing was granted.
var ErrRefused = errors.New("grantrun: refused")

func refusal(err error) error { return fmt.Errorf("%w: %w", ErrRefused, err) }

const (
	version = 1
	maxFile = 16 << 10
	// authorizationKind is the kind of record.Artifact that a grant names.
	authorizationKind = 6
)

// Approval is the file of a person: this guest may start once more, as the launch in Over has ended.
type Approval struct {
	Version int    `json:"version"`
	ID      string `json:"id"` // drawn for this file alone: one file is for one grant
	// Over is the newest launch of the guest. Whoever signs says that it does not run any more.
	Over approvals.Target `json:"over"`
	// WithoutProof gives up the proof that the launch which was stopped last has ended. A takeover that still needs it then has to wait for the next start.
	WithoutProof bool   `json:"without_proof"`
	By           string `json:"by"`
}

// paper is an approval that was read.
type paper struct {
	Approval
	over codec.Target
	as   record.Artifact
}

func read(raw []byte) (p paper, err error) {
	keys, err := admin.StrictJSONKeys(raw, maxFile, &p.Approval)
	if err == nil && !slices.Equal(keys, []string{"by", "id", "over", "version", "without_proof"}) {
		err = errors.New("it needs version, id, over, without_proof and by")
	}
	if err == nil && p.Version != version {
		err = fmt.Errorf("version %d is not known", p.Version)
	}
	if err == nil && !fencebroker.ValidPerson(p.By) {
		err = errors.New(`"by" has to name the person who approves`)
	}
	if err == nil {
		err = admin.CheckUUID(p.ID)
	}
	if err == nil {
		p.over, err = p.Over.Codec()
	}
	if err != nil {
		return p, fmt.Errorf("the approval: %w", err)
	}
	id, _ := fsapi.ParseUUID(p.ID) // checked above
	p.as = record.Artifact{Kind: authorizationKind, ID: record.UUID(id), Length: uint64(len(raw)), SHA256: sha256.Sum256(raw)}
	return p, nil
}

// Show says of each enrolled guest whether it needs a grant for its next start, what stands, and what an approval has to say. It takes no lock and
// writes nothing. start is Run.Start.
func Show(out io.Writer, s fencebroker.Reader, start string) error {
	allow, err := enrolled(s)
	if err != nil {
		return refusal(err)
	}
	var bad error
	for _, t := range allow.Targets {
		text, err := shown(s, t, start)
		if err != nil {
			bad = errors.Join(bad, fmt.Errorf("%s: %w", t.Name, err))
			continue
		}
		if _, err := fmt.Fprintf(out, "%s, VM %v: %s\n", t.Name, t.VM, text); err != nil {
			return err
		}
	}
	if bad != nil {
		return refusal(bad)
	}
	return nil
}

func enrolled(s fencebroker.Reader) (codec.Allowlist, error) {
	raw, err := s.Get(fencebroker.AllowlistPath)
	if err != nil {
		return codec.Allowlist{}, err
	}
	return codec.DecodeAllowlist(raw)
}

func shown(s fencebroker.Reader, t codec.EnrolledTarget, start string) (string, error) {
	n, err := fencebroker.NextStartOf(s, t.VM)
	switch {
	case err != nil:
		return "", err
	case n == nil:
		return "it was never fenced, and starts without a grant", nil
	case n.Open != (record.Hash{}):
		return fmt.Sprintf("operation %x is open, and until it has ended it does not start in any launch: end it by broker-run or broker-end first", n.Open[:8]), nil
	case n.Granted != nil && n.Started == 0:
		how, err := typed(t.Name, start, codec.Target{VM: t.VM, Launch: *n.Granted})
		return fmt.Sprintf("it may start as launch %v, granted for the approval %v and not started yet. %s", n.Granted.Launch, n.Approval.ID, how), err
	}
	text := fmt.Sprintf("it does not start again without a grant. Its newest launch is %v", n.Newest.Launch)
	if n.Started != 0 && n.Granted != nil && *n.Granted == n.Newest {
		text += ", which was granted and started: the guard takes that one again in this boot of the host, but nothing proves then that its first run is over"
	}
	switch n.Proof {
	case fencebroker.ProofMissing:
		text += fmt.Sprintf(". NOTHING PROVES THAT LAUNCH %v HAS ENDED: finish its stop by broker-run. Only if that cannot be, write \"without_proof\":true", n.Revoked.Launch)
	case fencebroker.ProofGivenUp:
		text += fmt.Sprintf(". The proof that launch %v has ended was given up, so the approval says \"without_proof\":true", n.Revoked.Launch)
	case fencebroker.ProofThere:
	}
	for _, l := range n.Unproven {
		text += fmt.Sprintf(". Nothing proves that launch %v, which was stopped before, has ended either", l.Launch)
	}
	id, err := draw()
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(Approval{Version: version, ID: id.String(), Over: approvals.TargetOf(codec.Target{VM: t.VM, Launch: n.Newest}), WithoutProof: n.Proof == fencebroker.ProofGivenUp})
	if err != nil {
		return "", err
	}
	return text + ".\n  An approval, once a person is sure that this launch does not run, with the name of that person in \"by\":\n  " + string(raw), nil
}

// typed says how a guest is started in a launch.
func typed(name, start string, t codec.Target) (string, error) {
	file, err := exclusion.EncodeGuest(t)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Start it in a root shell of this host:\n  %s -name %s -launch %v -incarnation %v\nThe guest learns its launch from that start, if its service homelabfs_launch is on. Its launch file must then be this, before its daemon starts:\n  %s",
		start, name, t.Launch.Launch, t.Launch.Incarnation, file[:len(file)-1]), nil
}

func draw() (u record.UUID, err error) {
	_, err = rand.Read(u[:])
	u[6], u[8] = u[6]&0x0f|0x40, u[8]&0x3f|0x80
	return u, err
}

// Run is one grant. Every field is required.
type Run struct {
	Out io.Writer
	// Read, Open, Key, Synchronized and Clock are those of brokerend.Run.
	Read         func() (fencebroker.Reader, error)
	Open         func() (brokerend.Store, error)
	Key          func() (ed25519.PrivateKey, error)
	Synchronized func() error
	Clock        fencebroker.Clock
	// Down asks the host whether this guest is stopped, with nothing left of it that could still run. An error refuses.
	Down     func(ctx context.Context, t codec.EnrolledTarget) error
	Approval []byte // the bytes of the file
	Start    string // what a person types to start a guest, behind which come the name and the launch
}

// Do grants one start for the approval. The same approval again grants nothing more: it says once more which launch was granted, as long as that
// one was not started. So a run that was killed is given again.
func (r Run) Do(ctx context.Context) error {
	p, err := read(r.Approval)
	if err != nil {
		return refusal(err)
	}
	s, err := r.Read()
	if err != nil {
		return refusal(err)
	}
	look := &look{Run: r, p: p}
	if done, err := look.at(ctx, s); done || err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return refusal(err)
	}
	return look.grants(ctx)
}

type look struct {
	Run
	p     paper
	watch *brokerend.Watch
	plans []fencebroker.Plan
	next  *fencebroker.NextStart
	guest codec.EnrolledTarget
	name  string
}

// at says whether the grant is there already, which it then shows. The error is why this approval grants nothing now.
func (l *look) at(ctx context.Context, s fencebroker.Reader) (done bool, err error) {
	allow, err := enrolled(s)
	if err != nil {
		return false, refusal(err)
	}
	i := slices.IndexFunc(allow.Targets, func(t codec.EnrolledTarget) bool { return t.VM == l.p.over.VM && t.Node == l.p.over.Launch.Node })
	if i < 0 {
		return false, refusal(fmt.Errorf("the approval is for VM %v of node %v, which is not enrolled", l.p.over.VM, l.p.over.Launch.Node))
	}
	l.guest, l.name = allow.Targets[i], allow.Targets[i].Name
	if l.next, err = fencebroker.NextStartOf(s, l.p.over.VM); err != nil {
		return false, refusal(fmt.Errorf("%s: %w; hfs-fence store-check says what is wrong", l.name, err))
	}
	if l.next == nil {
		return false, refusal(fmt.Errorf("%s was never fenced, and starts without a grant", l.name))
	}
	if l.next.Open != (record.Hash{}) {
		return false, refusal(fmt.Errorf("%s operation %x is open, and until it has ended the guest does not start: end it by broker-run or broker-end first", l.name, l.next.Open[:8]))
	}
	if g := l.next.Granted; g != nil && l.next.Approval == l.p.as {
		if l.next.Started != 0 {
			return false, refusal(fmt.Errorf("this approval was used: launch %v of %s was granted for it and started (audit %d). Another start needs another approval", g.Launch, l.name, l.next.Started))
		}
		return true, l.shows(*g)
	}
	if err := l.refuses(ctx, s, allow); err != nil {
		return false, refusal(err)
	}
	return false, nil
}

func (l *look) refuses(ctx context.Context, s fencebroker.Reader, allow codec.Allowlist) (err error) {
	used, err := fencebroker.GrantedFor(s, l.p.as.SHA256)
	switch {
	case err != nil:
		return err
	case used != 0:
		return fmt.Errorf("this approval was used (audit %d), and something came after that grant. Another start needs another approval", used)
	case l.next.Granted != nil && l.next.Started == 0:
		return fmt.Errorf("%s may start already, as launch %v granted for the approval %v: start that one", l.name, l.next.Granted.Launch, l.next.Approval.ID)
	case l.p.over.Launch != l.next.Newest:
		return fmt.Errorf("the approval says that launch %v is over, and the newest one of %s is %v", l.p.over.Launch.Launch, l.name, l.next.Newest.Launch)
	case l.p.WithoutProof && l.next.Proof == fencebroker.ProofThere:
		return fmt.Errorf("the approval gives up a proof that is there: write \"without_proof\":false")
	case !l.p.WithoutProof && l.next.Proof == fencebroker.ProofGivenUp:
		return fmt.Errorf("the proof that launch %v of %s has ended was given up, and the approval has to say so by \"without_proof\":true", l.next.Revoked.Launch, l.name)
	case !l.p.WithoutProof && l.next.Proof == fencebroker.ProofMissing:
		return fmt.Errorf("%w: nothing proves that launch %v of %s has ended. Finish its stop by broker-run; a grant without the proof needs \"without_proof\":true in the approval", fencebroker.ErrUnproven, l.next.Revoked.Launch, l.name)
	}
	if l.watch == nil {
		if l.plans, err = brokerend.Nobodys(allow); err != nil {
			return err
		}
		l.watch = &brokerend.Watch{Synchronized: l.Synchronized, Clock: l.Clock, Plans: l.plans}
	}
	v, err := l.watch.Look(s)
	if err != nil {
		return err
	}
	for _, o := range v.Open { // of any guest: a broker that starts has the time of a recorded exit begin anew
		err = errors.Join(err, fmt.Errorf("%s operation %x is open: end it by broker-run or broker-end first", l.watch.Name(o.Target.VM), o.Request[:8]))
	}
	if err == nil { // under the lock no guard starts it behind this
		if err = l.Down(ctx, l.guest); err != nil {
			err = fmt.Errorf("a grant for a guest that is not down would take the proof of its next stop away: %w", err)
		}
	}
	return err
}

// grants looks once more under the lock, and has the broker write.
func (l *look) grants(ctx context.Context) (retErr error) {
	s, err := l.Open()
	if err != nil {
		return refusal(err)
	}
	defer func() { retErr = errors.Join(retErr, s.Close()) }()
	if done, err := l.at(ctx, s); done || err != nil {
		return err
	}
	b, err := brokerend.Idle(s, l.Clock, l.Key, l.plans)
	if err != nil {
		return refusal(err)
	}
	next := codec.NodeLaunch{Node: l.p.over.Launch.Node}
	for _, u := range []*record.UUID{&next.Incarnation, &next.Launch} {
		if *u, err = draw(); err != nil {
			return refusal(err)
		}
	}
	if l.next.Proof == fencebroker.ProofMissing { // the approval gives it up, else refuses said so
		if err := b.GiveUpProof(ctx, l.p.over.VM, l.next.Revoked, l.p.By); err != nil {
			return refusal(err)
		}
		if err := l.say("%s: the proof that launch %v has ended is given up by %s", l.name, l.next.Revoked.Launch, l.p.By); err != nil {
			return err
		}
	}
	if err := b.AuthorizeRecoveryLaunch(ctx, l.p.over.VM, next, l.p.as); err != nil {
		return fmt.Errorf("%s: %w; give the same command again, which says whether it was granted", l.name, err)
	}
	return l.shows(next)
}

func (l *look) say(format string, a ...any) error {
	_, err := fmt.Fprintf(l.Out, format+"\n", a...)
	return err
}

// shows says how the guest is started now.
func (l *look) shows(g codec.NodeLaunch) error {
	how, err := typed(l.name, l.Start, codec.Target{VM: l.p.over.VM, Launch: g})
	if err != nil {
		return err
	}
	return l.say("%s may start as launch %v, granted for the approval %s of %s (sha256 %s). %s", l.name, g.Launch, l.p.ID, l.p.By, hex.EncodeToString(l.p.as.SHA256[:]), how)
}
