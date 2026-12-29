//go:build linux

package daemoncli

// The proof of T6 over three daemons (step 8, task ad5; docs/spec/Takeover/13-building-the-messages.md): they serve
// one volume, clients of B and C write all the time, etcd is real, and a real participant.Asker asks B and C, the
// other node on a takeover session and its own by Node.AskSelf. Only its log is one of the test (T9 has the durable
// one), and the test reports SERVING, which no daemon does yet.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/transport"
)

const (
	proofPatience = 60 * time.Second     // for anything that has to end
	proofPause    = 5 * time.Millisecond // of a client between two writes
	proofWrites   = 5                    // of each client before the first ask
)

// proofLog is the log of one controller in memory, by the contract of participant.AskLog.
type proofLog struct {
	mu      sync.Mutex
	intents map[transition.Key]participant.AskIntent
	ended   map[record.UUID]participant.AskAction // attempts that ask nothing any more
	kept    participant.RevisionFloor
}

var errProofLog = errors.New("the log of the test refuses")

func newProofLog() *proofLog {
	return &proofLog{intents: map[transition.Key]participant.AskIntent{}, ended: map[record.UUID]participant.AskAction{}}
}

func (l *proofLog) Load(_ context.Context, k transition.Key) (participant.AskIntent, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	i, ok := l.intents[k]
	if end := l.ended[k.Attempt]; !ok || end != 0 {
		return participant.AskIntent{}, fmt.Errorf("%w: attempt %v, intent %v, ended by %d", errProofLog, k.Attempt, ok, end)
	}
	return i, nil
}

func (l *proofLog) Sync(_ context.Context, k transition.Key, n participant.AskNote) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	i, ok := l.intents[k]
	if !ok || l.ended[k.Attempt] != 0 || i.Stored.Answer != nil {
		return fmt.Errorf("%w: a second word on %v", errProofLog, k)
	}
	if i.FirstNotYet.IsZero() {
		i.FirstNotYet = n.FirstNotYet
	}
	i.Stored = n.Response
	l.intents[k] = i
	if n.Action != participant.AskRepeat && n.Action != participant.AskAnswered && n.Action != participant.AskExclude {
		l.ended[k.Attempt] = n.Action
	}
	if n.Floor.Revision > l.kept.Revision {
		l.kept = n.Floor
	}
	return nil
}

func (l *proofLog) Highest(context.Context, []record.UUID) (participant.RevisionFloor, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.kept, nil
}

// proofCall is one write of a client.
type proofCall struct {
	node    int
	data    string
	request *fsapi.Request
	late    bool // it was open, or not made yet, when the first answer of its node was there
	done    bool // it was acknowledged
}

// proof is a volume that three daemons serve, and its clients.
type proof struct {
	*catchUpCluster
	e        *etcdMembers
	ctl      *coord.Client // with the rights of a controller, at etcd itself
	revision int64
	hash     record.Hash

	mu       sync.Mutex
	calls    []*proofCall
	answered [3]bool // the node gave its first answer
	stop     chan struct{}
	clients  sync.WaitGroup
	quiet    sync.Once
}

func proofOptions() serveOptions {
	opts := retentionServeOptions
	opts.grants, opts.etcdTimeout = nil, time.Second
	return opts
}

// newProof starts the daemons, with etcd at endpoint or, if that is empty, as it is. set may change them before.
func newProof(t *testing.T, e *etcdMembers, endpoint string, set func(*catchUpCluster)) *proof {
	t.Helper()
	p := &proof{catchUpCluster: newClientCluster(t), e: e, ctl: e.client(coord.Controller), stop: make(chan struct{})}
	p.revision = livePolicy(t, e.client(coord.Operator), p.serveCluster)
	if endpoint == "" {
		endpoint = e.endpoints[0]
	}
	for m := range p.configs {
		p.set(m, takeoverKeys(t, e.pki, endpoint))
	}
	if set != nil {
		set(p.catchUpCluster)
	}
	return p
}

// serves waits until the volume serves and its clients have written.
func (p *proof) serve(opts serveOptions) *proof {
	p.t.Helper()
	p.runGated(opts)
	return p.write(1, 2)
}

// write starts a client at each of the nodes and waits for its first writes.
func (p *proof) write(nodes ...int) *proof {
	p.t.Helper()
	var err error
	if p.hash, err = record.NormalAuthorityHash(p.auth); err != nil {
		p.t.Fatal(err)
	}
	for _, m := range nodes {
		file := p.must(m, createCommand(p.root(m), "of"+itoa(m))).Attr.Object
		client := p.serves[m].node.Client() // of this launch
		p.clients.Go(func() { p.writes(m, file, client.Dispatch) })
	}
	p.t.Cleanup(p.ends)
	for _, m := range nodes {
		p.moves(m)
	}
	return p
}

// moves waits for more acknowledged writes of the client at node m.
func (p *proof) moves(m int) {
	p.t.Helper()
	before := p.acknowledged(m)
	p.await("writes at daemon "+itoa(m), func() bool { return p.acknowledged(m) >= before+proofWrites })
}

func (p *proof) acknowledged(m int) (n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.calls {
		if c.node == m && c.done {
			n++
		}
	}
	return n
}

// writes is a client: one write after the other, whatever becomes of each.
func (p *proof) writes(m int, file fsapi.ObjectID, dispatch func(context.Context, *fsapi.Request, fsapi.Command) error) {
	for n := 0; ; n++ {
		select {
		case <-p.stop:
			return
		case <-time.After(proofPause):
		}
		c := &proofCall{node: m, data: fmt.Sprintf("write %6d of the client at %d.", n, m), request: fsapi.NewRequest(clientRoot)}
		p.mu.Lock()
		c.late = p.answered[m]
		p.calls = append(p.calls, c)
		p.mu.Unlock()
		err := dispatch(p.t.Context(), c.request, fsapi.Command{Operation: fsapi.Write, Mount: uuidN(7), Object: file, Data: []byte(c.data)})
		if err != nil {
			continue // not taken
		}
		ctx, cancel := context.WithTimeout(context.Background(), proofPatience)
		r, err := c.request.Completion().Wait(ctx)
		cancel()
		if err != nil {
			p.t.Errorf("a write at daemon %d hangs: %v\n%s", m, err, allGoroutines())
			return
		}
		p.mu.Lock()
		c.done = r.Code == fsapi.OK
		p.mu.Unlock()
	}
}

// says is called as soon as an answer of node m is there: what is open then may not be acknowledged any more.
func (p *proof) says(m int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.answered[m] {
		return
	}
	p.answered[m] = true
	for _, c := range p.calls {
		select {
		case <-c.request.Completion().Done():
		default:
			c.late = c.late || c.node == m
		}
	}
}

// ends ends the clients.
func (p *proof) ends() {
	p.quiet.Do(func() { close(p.stop) })
	p.clients.Wait()
}

// lead is the controller of attempts, at node m.
type lead struct {
	*controller
	p     *proof
	m     int
	log   *proofLog
	asker *participant.Asker
	now   transition.Key // that is asked for
	// wrap changes what the carrier does. sent are the asks as they went out, by step.
	wrap func(*proofSession) participant.Carrier
	sent map[uint16]record.StepAsk
}

// leadAt is the controller in daemon m, as this launch of it. etcd is what it reads, nil for etcd itself.
func (p *proof) leadAt(m int, etcd participant.Attempts) *lead {
	p.t.Helper()
	node := p.serves[m].node
	l := &lead{controller: &controller{t: p.t, s: p.serveCluster, me: launchOf(p.serves[m]), auth: p.auth, hash: p.hash}, p: p, m: m, log: newProofLog(), sent: map[uint16]record.StepAsk{}}
	if etcd == nil {
		etcd = p.ctl
	}
	self := func(ctx context.Context, r participant.Request) (participant.Response, error) {
		a, err := node.AskSelf(ctx, r)
		if err == nil {
			p.says(m)
		}
		return a, err
	}
	var err error
	l.asker, err = participant.NewAsker(participant.AskConfig{Cluster: uuidN(1), Self: l.me, Revision: 1, Log: l.log, Attempts: etcd,
		Dial: l.dial, AskSelf: self, Timeout: proofOptions().timeout})
	if err != nil {
		p.t.Fatal(err)
	}
	return l
}

func launchOf(s *replicationServe) record.Launch {
	id := s.node.Identity()
	return record.Launch{Node: id.Node, Incarnation: id.Incarnation}
}

func (p *proof) indexOf(node record.UUID) int {
	return slices.IndexFunc(p.configs[:], func(c Config) bool { return c.NodeID == node.String() })
}

// reserves is D2 for a new attempt that takes the place of the ones named. It writes the intents of all steps at
// B and C, as their launches are now.
func (l *lead) reserves(attempt byte, instead ...record.UUID) error {
	if err := l.asker.BeforeReserve(l.t.Context(), []record.UUID{uuidN(7)}); err != nil {
		return err
	}
	r, err := l.p.ctl.Reserve(l.t.Context(), coord.ReserveRequest{Attempt: uuidN(attempt), Controller: coord.Launch{Node: l.me.Node, Incarnation: l.me.Incarnation},
		Trigger: coord.TriggerSequencer, Members: []coord.MemberRevision{{Volume: uuidN(7)}}, Predecessors: []string{hexHash(l.hash)}, Supersedes: instead, PolicyRevision: l.p.revision})
	if err != nil {
		return err
	}
	l.intends(r.Attempt)
	return nil
}

func (l *lead) intends(a coord.Attempt) {
	l.t.Helper()
	l.attempt = a
	l.log.mu.Lock()
	defer l.log.mu.Unlock()
	for _, step := range liveSteps {
		for _, m := range []int{1, 2} {
			r := l.request(step, launchOf(l.p.serves[m]))
			r.Closure = l.auth.Closure
			l.log.intents[r.Key] = participant.AskIntent{Controller: l.me, Request: r, Members: []record.UUID{uuidN(7)}}
		}
	}
}

// asks asks node m for one step until there is a word that ends the asking.
func (l *lead) asks(step uint16, m int) (participant.AskNote, error) {
	ctx, cancel := context.WithTimeout(l.t.Context(), proofPatience)
	defer cancel()
	return l.asksIn(ctx, step, m)
}

func (l *lead) asksIn(ctx context.Context, step uint16, m int) (participant.AskNote, error) {
	l.now = transition.Key{Attempt: l.attempt.Attempt, Code: step, Instance: nodeOf(l.t, l.p.configs[m])}
	return l.asker.Ask(ctx, l.now)
}

// everyStep has B and C do all four steps.
func (l *lead) everyStep() {
	l.t.Helper()
	for _, step := range liveSteps {
		l.answeredBoth(step)
	}
}

func (l *lead) answeredBoth(step uint16) {
	l.t.Helper()
	for _, m := range []int{1, 2} {
		if n, err := l.asks(step, m); err != nil || n.Action != participant.AskAnswered {
			l.t.Fatalf("step %d at daemon %d: %+v, %v", step, m, n, err)
		}
	}
}

// answer is the one that the log has.
func (l *lead) answer(step uint16, m int) []byte {
	l.log.mu.Lock()
	defer l.log.mu.Unlock()
	return l.log.intents[transition.Key{Attempt: l.attempt.Attempt, Code: step, Instance: nodeOf(l.t, l.p.configs[m])}].Stored.Answer
}

func (l *lead) result(step uint16, m int) participant.Result {
	l.t.Helper()
	a, err := participant.DecodeAnswer(l.answer(step, m))
	if err != nil || len(a.Results) != 1 {
		l.t.Fatalf("the answer to step %d of daemon %d: %+v, %v", step, m, a, err)
	}
	return a.Results[0]
}

// proofSession is a real session, and tells the proof of each answer that comes on it.
type proofSession struct {
	*transport.TakeoverSession
	l    *lead
	peer int
}

func (s *proofSession) Send(ctx context.Context, authority record.Hash, closure record.UUID, ask any) error {
	s.l.sent[s.l.now.Code] = ask.(record.StepAsk)
	return s.TakeoverSession.Send(ctx, authority, closure, ask)
}

func (s *proofSession) Receive(ctx context.Context) (record.NormalControl, error) {
	r, err := s.TakeoverSession.Receive(ctx)
	if _, ok := r.Payload.(record.StepAnswer); err == nil && ok {
		s.l.p.says(s.peer)
	}
	return r, err
}

func (l *lead) dial(ctx context.Context, node record.UUID) (participant.Ends, participant.Carrier, error) {
	s, err := l.open(ctx, l.p.indexOf(node))
	if err != nil {
		return participant.Ends{}, nil, err
	}
	i := s.Info()
	ends := participant.Ends{Cluster: uuidN(1), Session: i.Session, Self: l.me, Peer: record.Launch{Node: i.Peer, Incarnation: i.Incarnation}}
	if l.wrap != nil {
		return ends, l.wrap(s), nil
	}
	return ends, s, nil
}

// open opens a takeover session of the controller's own daemon with daemon m.
func (l *lead) open(ctx context.Context, m int) (*proofSession, error) {
	at := netip.AddrPortFrom(netip.MustParseAddr(serveAddress(m)), uint16(l.p.configs[m].AllOriginPort))
	s, err := l.p.serves[l.m].node.Transport().DialTakeover(ctx, nodeOf(l.t, l.p.configs[m]), at)
	if err != nil {
		return nil, err
	}
	return &proofSession{s, l, m}, nil
}

// again has the other node repeat its answers on a new session: each has the very bytes of the first one.
func (l *lead) again(m int) {
	l.t.Helper()
	s, err := l.open(l.t.Context(), m)
	if err != nil {
		l.t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	for _, step := range liveSteps {
		l.log.mu.Lock()
		r := l.log.intents[transition.Key{Attempt: l.attempt.Attempt, Code: step, Instance: nodeOf(l.t, l.p.configs[m])}].Request
		l.log.mu.Unlock()
		if got, refusal := l.says(s.TakeoverSession, r); !bytes.Equal(got, l.answer(step, m)) || got == nil {
			l.t.Errorf("step %d at daemon %d comes again as %x, %s", step, m, got, refusal)
		}
	}
}

// judge ends clients and daemons, and holds what the clients were told against the answers of the attempt and
// against what a successor selects from the three disks.
func (l *lead) judge() {
	l.t.Helper()
	p := l.p
	p.ends()
	p.moreAfter()
	p.published = true
	streams := [3]record.OriginStream{p.own(0), p.own(1), p.own(2)}
	launches := [3]record.Launch{launchOf(p.serves[0]), launchOf(p.serves[1]), launchOf(p.serves[2])}
	p.serveCluster.stop()
	var frames [3][][]byte
	for m := range frames {
		frames[m] = p.framesOf(m, streams[m])
	}
	for _, m := range []int{1, 2} {
		l.closed(m, frames[m])
	}
	l.selects(launches, streams, frames)
}

// moreAfter checks the words of the clients: none is acknowledged behind the first answer of its node.
func (p *proof) moreAfter() {
	p.t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	done, late := [3]int{}, [3]int{}
	for _, c := range p.calls {
		if c.done && c.late {
			p.t.Errorf("%q is acknowledged behind the answer of daemon %d", c.data, c.node)
		}
		if c.done {
			done[c.node]++
		} else if c.late {
			late[c.node]++
		}
	}
	p.t.Logf("acknowledged writes %v, and %v that came to nothing behind the answer", done, late)
}

// closed holds the C2 of node m against its own journal: its last frame is there, and what is behind it chooses and
// completes nothing. D4 left nothing out.
func (l *lead) closed(m int, frames [][]byte) {
	l.t.Helper()
	if d4 := l.result(participant.StepPreserve, m); d4.RAM != participant.RAMEmpty || len(d4.Frames) != 0 {
		l.t.Errorf("D4 of daemon %d: %+v", m, d4)
	}
	last := l.result(participant.StepRights, m).Last
	if last == nil || last.Sequence > uint64(len(frames)) {
		l.t.Fatalf("daemon %d has %d frames and closes at %+v", m, len(frames), last)
	}
	if ref, err := record.NormalReference(frames[last.Sequence-1]); err != nil || ref != *last {
		l.t.Errorf("daemon %d closes at %+v, and has %+v there: %v", m, *last, ref, err)
	}
	for _, raw := range frames[last.Sequence:] {
		if r, err := record.DecodeNormal(raw); err != nil || completes(r.Payload) {
			l.t.Errorf("daemon %d wrote %T behind its C2: %v", m, r.Payload, err)
		}
	}
}

// completes says whether a frame grants, chooses, accepts, selects or acknowledges.
func completes(payload any) bool {
	switch p := payload.(type) {
	case record.OriginChoice:
		return p.Choice != 2 // a DECLINE needs no right (part 14)
	case record.NormalGrant, record.OriginFragment, record.MemoryAcceptance, record.NormalResult:
		return true
	}
	return strings.Contains(fmt.Sprintf("%T", payload), "Selection")
}

// selects surveys the disks as a successor does (S1 to L2). Every acknowledged write is a commit in its cut.
func (l *lead) selects(launches [3]record.Launch, streams [3]record.OriginStream, frames [3][][]byte) {
	l.t.Helper()
	promise, err := record.DecodeTransitionPromise(l.result(participant.StepRights, 1).Promise)
	if err != nil {
		l.t.Fatal(err)
	}
	var reports []survey.Report
	for m, launch := range launches {
		r, err := survey.Seal(l.auth, promise, survey.Disk{Reporter: launch, Lifetimes: []record.Launch{launch}, Journals: []survey.Journal{{Stream: streams[m], Frames: frames[m]}}})
		if err != nil || r.Disk.Unread != "" {
			l.t.Fatalf("the disk of daemon %d: %v, %s", m, err, r.Disk.Unread)
		}
		reports = append(reports, r)
	}
	d, err := survey.Decide(survey.Attempt{Authority: l.auth, Promise: promise}, reports)
	if err != nil || !d.Ready() {
		l.t.Fatalf("no cut: %v, %+v", err, d.Blocks)
	}
	commits := committed(l.t, d.Cut, frames[0])
	for _, c := range l.p.calls {
		if c.done && !commits[c.data] {
			l.t.Errorf("%q is acknowledged, and no commit of the cut has it", c.data)
		}
	}
}

// committed are the bytes of the writes that are commits in cut, by the grants of A.
func committed(t *testing.T, cut []selection.Slot, a [][]byte) map[string]bool {
	t.Helper()
	outcome := map[record.NormalRef]selection.Outcome{}
	for _, s := range cut {
		outcome[s.Grant] = s.Outcome
	}
	out := map[string]bool{}
	for _, raw := range a {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		g, ok := r.Payload.(record.NormalGrant)
		if !ok {
			continue
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			t.Fatal(err)
		}
		if w, ok := g.Mutation.Intent.Arguments.(record.Write); ok && outcome[ref] == selection.OutcomeCommit {
			out[string(w.Data)] = true
		}
	}
	return out
}
