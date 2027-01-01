package normalnode

// What a node with ReplicationConfig.Takeover shows of the takeovers that stopped its gates (T6
// slice 6h, task ad5; docs/spec/Takeover/15-the-status-of-a-takeover.md). Nothing here is asked by
// a step, a gate or an install.

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

const (
	adminAttempts = 4                // lines of one status, and the attempts that etcd is asked for
	adminNames    = 4                // names of one kind in a line
	attemptsPause = 10 * time.Second // between two looks at etcd
	nobodyAsks    = 10 * time.Minute

	markNobodyAsks = "NOBODY_ASKS"
	markRestarted  = "NEEDS_OPERATOR(controller-restarted)"

	etcdUnknown = "UNKNOWN"
	etcdNone    = "NONE"
	etcdThis    = "THIS"
	etcdOther   = "OTHER"
)

const (
	onlySuccessor = "only a successor of this authority; no restart helps"
	// notAtB is the exception to every restart: what B retained is in its RAM only.
	notAtB = "; not at the node of B while A's disk cannot be read"
)

// needsOf is heldNeeds for one cause at a node that has role under the authority in question, "A", "B" or
// neither. An answer of a newer build is whole. An authority names the very launches of A and B, so where a restart
// is named, it is also said what no restart brings back (C87).
func needsOf(reason, floor, role string, err error) string {
	needs := heldNeeds(reason, floor)
	if reason == HeldAnswer && errors.Is(err, participant.ErrNewer) {
		needs = "start the newer build again, which wrote the answer: nothing is broken, so put no copy back; never remove the file, as that can open gates that a takeover stopped"
	} else if !slices.Contains(restartHelps, reason) {
		return needs
	}
	if role == "" {
		return needs
	}
	return fmt.Sprintf("%s; this is the node of %s: no restart makes it %[2]s again, so the volume needs a successor in any case", needs, role)
}

// restartHelps are the reasons whose heldNeeds names a restart.
var restartHelps = []string{HeldUnanswered, HeldAnswer, HeldQuarantined, HeldStoreFailed, HeldEmergency}

// roleOf is the role that authority gives node by its name, whichever launch of it is meant.
func roleOf(authority record.NormalAuthority, node record.UUID) string {
	switch node {
	case authority.Sequencer.Node:
		return "A"
	case authority.OwnerPartner.Node:
		return "B"
	}
	return ""
}

// errEarlierLaunch: the authority names a launch of this node that is over. This one has the choice right only.
var errEarlierLaunch = errors.New("normalnode: the authority names an earlier launch of this node")

// earlierLaunch is an errEarlierLaunch if authority names another launch of self's node as A or B.
func earlierLaunch(authority record.NormalAuthority, self record.Launch) error {
	role := roleOf(authority, self.Node)
	if role == "" || self == authority.Sequencer || self == authority.OwnerPartner {
		return nil
	}
	return fmt.Errorf("%w as %s", errEarlierLaunch, role)
}

// heldNeeds is what ends a reason, for a person. A restart is named only where it helps.
func heldNeeds(reason, floor string) string {
	switch reason {
	case HeldNoAuthority:
		return "the authority file at all_origin_authority; the node looks again by itself"
	case HeldFile:
		return "a readable authority file of this cluster; the node looks again by itself"
	case HeldClosed:
		return onlySuccessor + "; never edit or remove the promise file"
	case HeldRetired:
		return "only the authority that the loss record made way for"
	case HeldGates:
		return onlySuccessor + ", as the answer to the takeover is on the disk"
	case HeldEarlierLaunch:
		return onlySuccessor + ", as the launch that it names is over"
	case HeldUnanswered:
		return "wait while the attempt goes on; once it is given up, restart this daemon: no answer is stored, so the next start does not know of it" + notAtB
	case HeldAnswer:
		return "put that one file back from a copy that has it, never the directory, and restart; never remove it, as that can open gates that a takeover stopped" + notAtB
	case HeldAsked, HeldInstalling:
		return "nothing; it passes"
	case HeldQuarantined:
		return "a person: keep every file of the promise store. Only if the error says that a file is damaged, put that one back from a copy and restart; if a grant or the stream contradicts the floor, every file is whole: put no older one back" + notAtB
	case HeldStoreFailed:
		return "see to the disk and keep it, as only it knows what was written; then restart this daemon: only a new start finds that out" + notAtB
	case HeldGeneration:
		return "make all_origin_promise_generation and the authority file name the same generation; never change the store"
	case HeldJoin:
		return "one other node of the authority that runs, with this build and with the settings of the fence broker (two with a copy, if this node keeps none); then it passes by itself. If the error names a file or another record of this launch: a person, who keeps it. With JOINS_CLOSED nothing helps this authority, as a takeover ends it"
	case HeldEarlierData:
		return "keep the journal directory; only the authority that the data belongs to, or one that follows it, takes it"
	case HeldStartupFloor:
		switch floor {
		case FloorDenied:
			return "put this node's certificate or its role in etcd right"
		case FloorUnreadable:
			return "a person at the grant in etcd, which cannot be read"
		case FloorOwnJournal:
			return "keep the journal directory: an attempt to take over was begun, and this journal may have its promise. Put the one file that the error names back from a copy that has it, and restart; without one this node waits for a successor"
		}
		return "etcd must answer; then it passes by itself"
	case HeldEmergency:
		return "end the emergency by its own procedure, then restart" + notAtB
	}
	return "a person: see error and the log"
}

// etcdSays is what etcd said of one attempt, for the status only.
type etcdSays struct {
	attempt     *coord.Attempt // nil: not read, or there is none
	none        bool
	reservation string
	read        time.Time // the last look that was answered in full
	err         error     // of the last look
}

func (t *takeoverStart) trying(authority record.NormalAuthority) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.about = authority
}

// shownAttempt is a line of the status before it has its texts.
type shownAttempt struct {
	participant.Trace
	asked participant.Asked
	ours  bool // it may have stopped the gates of the authority of this node
}

// shownAttempts are the attempts that matter to this node, the first ones most. One that an
// installed authority is no predecessor of has its successor.
func (n *Node) shownAttempts() (out []shownAttempt, omitted int) {
	t := n.takeover
	installed, ok := n.repl.installedHash()
	if !ok {
		t.mu.Lock()
		about := t.about
		t.mu.Unlock()
		installed, _ = record.NormalAuthorityHash(about) // zero if there is none, which nobody names
	}
	asked := t.door.Asked()
	for _, a := range t.answers.Traces() {
		if s := (shownAttempt{a, asked[a.Attempt], a.Names(installed)}); s.ours || !ok {
			out = append(out, s)
		}
	}
	slices.SortStableFunc(out, func(a, b shownAttempt) int {
		if a.ours != b.ours {
			if a.ours {
				return -1
			}
			return 1
		}
		return b.asked.Last.Compare(a.asked.Last)
	})
	shown := min(len(out), adminAttempts)
	return out[:shown], len(out) - shown
}

// attemptWatch reads etcd for the status, in the background, so that a status waits for nobody.
type attemptWatch struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (w *attemptWatch) Close() error {
	w.cancel()
	<-w.done
	return nil
}

func (n *Node) watchAttempts(etcd participant.Attempts) *attemptWatch {
	ctx, cancel := context.WithCancel(context.Background())
	w := &attemptWatch{cancel, make(chan struct{})}
	go func() {
		defer close(w.done)
		tick := time.NewTicker(attemptsPause)
		defer tick.Stop()
		for {
			n.readAttempts(ctx, etcd)
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return w
}

// readAttempts asks etcd once for each attempt that is shown, and forgets the others. After a read
// that etcd did not answer it asks for no more, which would wait as long.
func (n *Node) readAttempts(ctx context.Context, etcd participant.Attempts) {
	t := n.takeover
	shown, _ := n.shownAttempts()
	t.mu.Lock()
	before := t.etcd
	t.mu.Unlock()
	now := map[record.UUID]etcdSays{}
	var away error
	for _, a := range shown {
		s := before[a.Attempt]
		if s.err = away; away == nil {
			s = lookAtAttempt(ctx, etcd, a.Attempt, s)
			if errors.Is(s.err, coord.ErrUnavailable) {
				away = s.err
			}
		}
		now[a.Attempt] = s
	}
	if ctx.Err() != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.etcd = now
}

func lookAtAttempt(ctx context.Context, etcd participant.Attempts, id record.UUID, s etcdSays) etcdSays {
	if s.attempt == nil { // it never changes
		rec, err := etcd.GetAttempt(ctx, id)
		switch {
		case errors.Is(err, coord.ErrNotFound):
			return etcdSays{none: true, reservation: etcdNone, read: time.Now()}
		case err == nil && rec.Attempt.Attempt != id:
			err = fmt.Errorf("etcd has the record of attempt %v there", rec.Attempt.Attempt)
		}
		if s.err = err; err != nil {
			return s
		}
		s.attempt, s.none = &rec.Attempt, false
	}
	found := map[string]bool{}
	for _, v := range s.attempt.Members {
		rec, err := etcd.GetReservation(ctx, v)
		switch {
		case errors.Is(err, coord.ErrNotFound):
			found[etcdNone] = true
		case err != nil:
			s.err = err
			return s
		case rec.Reservation.Attempt == id:
			found[etcdThis] = true
		default:
			found[etcdOther] = true
		}
	}
	for _, name := range []string{etcdThis, etcdNone, etcdOther} { // the last one found says most
		if found[name] {
			s.reservation = name
		}
	}
	s.read, s.err = time.Now(), nil
	return s
}

var stepNames = map[uint16]string{participant.StepGate: "D3", participant.StepPreserve: "D4", participant.StepPromise: "C1", participant.StepRights: "C2"}

// AdminTakeover is the takeover part of the status, or nil without ReplicationConfig.Takeover. It
// waits for no read and no disk.
func (n *Node) AdminTakeover() *admin.Takeover {
	if n.takeover == nil {
		return nil
	}
	t := n.takeover
	shown, omitted := n.shownAttempts()
	out := &admin.Takeover{Stopped: n.adminStopped(), Attempts: []admin.TakeoverAttempt{}, AttemptsOmitted: omitted}
	if err := n.repl.RestartWait(); err != nil {
		out.Restart = restartText(err) // its end says what to do
	}
	id := n.lifetime.Identity()
	self := coord.Launch{Node: id.Node, Incarnation: id.Incarnation}
	for _, a := range shown {
		t.mu.Lock()
		s := t.etcd[a.Attempt]
		t.mu.Unlock()
		out.Attempts = append(out.Attempts, a.line(s, self, t.started))
	}
	return out
}

// adminStopped is why this node may not act under the authority that is installed, or nil (C72). What the
// control root closes counts as well as a step: a kept promise says that no restart helps, whatever its answer
// is. A store of answers that failed stops nothing by itself, and is no reason alone. Behind all that, a node
// whose earlier launch was A or B says so (C87): it was restarted, by whatever, and the volume waits for a successor.
func (n *Node) adminStopped() *admin.HeldAlso {
	authority, hash, _, ok := n.repl.installedAt()
	if !ok {
		return nil // not_installed says it
	}
	shut, gates := n.promises.Shut(authority), n.takeover.answers.Held(hash)
	if !errors.Is(gates, participant.ErrGatesStopped) {
		gates = nil
	}
	if shut == nil && gates == nil {
		if gates = earlierLaunch(authority, n.repl.local); gates == nil {
			return nil
		}
	}
	reason, err := heldReason(errors.Join(shut, gates)), gates
	if shut != nil && heldReason(shut) == reason {
		err = shut
	}
	return &admin.HeldAlso{Reason: reason, Error: cutText(err.Error()), Needs: needsOf(reason, "", roleOf(authority, n.repl.local.Node), err)}
}

func (a shownAttempt) line(s etcdSays, self coord.Launch, started time.Time) admin.TakeoverAttempt {
	utc := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
	l := admin.TakeoverAttempt{Attempt: a.Attempt.String(), Controller: etcdUnknown, Reservation: cmp.Or(s.reservation, etcdUnknown)}
	for _, step := range a.Steps {
		l.Answered = append(l.Answered, stepNames[step])
	}
	l.AnsweredBy = names(a.Launches, func(l record.Launch) string { return l.Incarnation.String() })
	l.Predecessors, l.Unanswered = names(a.Predecessors, shortHash), names(a.Unanswered, shortHash)
	if a.Unread != nil {
		l.Unreadable = cutText(a.Unread.Error())
	}
	from := started
	if !a.asked.Last.IsZero() {
		from, l.LastAsked = a.asked.Last, utc(a.asked.Last)
	}
	silent := max(0, time.Since(from))
	l.SilentSeconds = uint64(silent / time.Second)
	if silent > nobodyAsks && a.ours {
		l.Marks = append(l.Marks, markNobodyAsks)
	}
	switch {
	case s.attempt != nil:
		c := s.attempt.Controller
		l.Controller = c.Node.String() + "/" + c.Incarnation.String()
		if c.Node == self.Node && c != self {
			l.Marks = append(l.Marks, markRestarted)
		}
	case s.none:
		l.Controller = etcdNone
	}
	if !s.read.IsZero() {
		l.EtcdRead = utc(s.read)
	}
	if s.err != nil {
		l.EtcdError = cutText(s.err.Error())
	}
	if r := a.asked.Refused; r != nil {
		l.Refused, l.RefusedSince, l.Detail, l.Needs = r.Name(), utc(a.asked.Since), cutText(r.Detail), participant.Needs(*r)
		switch {
		case r.Kept != 0:
			l.Detail = fmt.Sprintf("this node keeps registry revision %d", r.Kept)
		case r.Own != 0:
			l.Detail = fmt.Sprintf("this node has registry revision %d", r.Own)
		}
	}
	return l
}

func shortHash(h record.Hash) string { return hex.EncodeToString(h[:8]) }

// names tells at most adminNames of all, and how many more there are.
func names[T any](all []T, name func(T) string) (out []string) {
	for i, x := range all {
		if i == adminNames {
			return append(out, fmt.Sprintf("and %d more", len(all)-i))
		}
		out = append(out, name(x))
	}
	return out
}
