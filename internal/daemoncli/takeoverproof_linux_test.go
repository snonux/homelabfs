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
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/transport"
)

const (
	proofPatience = 5 * time.Minute      // for anything that has to end, also with the race detector beside other tests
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
	open    bool // it was made before that answer: its word can be on its way, if its result is in the journal (selects)
	done    bool // it was acknowledged
}

// proof is a volume that three daemons serve, and its clients.
type proof struct {
	*catchUpCluster
	e        *etcdMembers
	ctl      *coord.Client // with the rights of a controller, at etcd itself
	revision int64
	granted  int64 // the revision at which etcd has the grant and the activation of the first authority, zero without them
	hash     record.Hash

	lives   [4][]record.Launch // of each node, the last one runs or ran last
	victims []*victimProcess   // the launches of a daemon that is a process of its own
	turned  int                // by how many places the daemons are turned (behind)
	often   bool               // a daemon that starts again publishes as often as the first ones
	past    []record.Hash      // the authorities before this one, the nearest first

	mu       sync.Mutex
	calls    []*proofCall
	answered [4]bool // the node gave its first answer
	stop     chan struct{}
	clients  sync.WaitGroup
	quiet    sync.Once
	holds    func() bool // the clients of this process make no new write while it says so; nil: never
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
	p.limit = livePatience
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

// serve waits until the volume serves and its clients have written.
func (p *proof) serve(opts serveOptions) *proof {
	p.t.Helper()
	p.runGated(opts)
	for m := range p.serves {
		p.lives[m] = append(p.lives[m], launchOf(p.serves[m]))
	}
	return p.write(1, 2)
}

// launch is the one of node m that runs.
func (p *proof) launch(m int) record.Launch { return p.lives[m][len(p.lives[m])-1] }

// starts starts the next launch of the stopped daemon m in this process.
func (p *proof) starts(m int) {
	p.t.Helper()
	opts := proofOptions()
	if p.often {
		opts.checkpoints = everyFourSlots().checkpoints
	}
	p.startOne(m, opts)
	p.lives[m] = append(p.lives[m], launchOf(p.serves[m]))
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
	for _, v := range p.victims {
		if v.m == m {
			n += len(v.said("done"))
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
		for p.holds != nil && p.holds() && p.t.Context().Err() == nil {
			time.Sleep(proofPause)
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
		if r.Code != fsapi.OK { // a node that stopped refuses at once, and does so for minutes
			time.Sleep(10 * proofPause)
		}
	}
}

// says is called as soon as an answer of node m is there. What is made later may not be acknowledged any more. What is
// open then may be, only if the cut has it: the right ends with the result in the journal, and the client can hear of it
// a moment later (part 14, "A stop in the middle": done before the stop stays done).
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
			if c.node == m {
				c.late, c.open = true, true
			}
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
		Trigger: coord.TriggerSequencer, Members: []coord.MemberRevision{{Volume: uuidN(7), Revision: l.p.granted}}, Predecessors: []string{hexHash(l.hash)}, Supersedes: instead, PolicyRevision: l.p.revision})
	if err != nil {
		return err
	}
	l.intends(r.Attempt)
	return nil
}

func (l *lead) intends(a coord.Attempt) {
	l.t.Helper()
	l.attempt = a
	l.intendsAt(1)
	l.intendsAt(2)
}

// intendsAt writes the intents of all steps at the launch of node m that runs, but for those that are answered.
func (l *lead) intendsAt(m int) {
	l.t.Helper()
	l.log.mu.Lock()
	defer l.log.mu.Unlock()
	for _, step := range liveSteps {
		r := l.request(step, l.p.launch(m))
		r.Closure = l.auth.Closure
		if l.log.intents[r.Key].Stored.Answer == nil {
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

func (l *lead) decoded(step uint16, m int) participant.Answer {
	l.t.Helper()
	a, err := participant.DecodeAnswer(l.answer(step, m))
	if err != nil || len(a.Results) != 1 {
		l.t.Fatalf("the answer to step %d of daemon %d: %+v, %v", step, m, a, err)
	}
	return a
}

func (l *lead) result(step uint16, m int) participant.Result { return l.decoded(step, m).Results[0] }

// by is the launch that made the answer.
func (l *lead) by(step uint16, m int) record.Launch { return l.decoded(step, m).Launch }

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
	at := netip.AddrPortFrom(netip.MustParseAddr(l.p.address(m)), uint16(l.p.configs[m].AllOriginPort))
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
	p.serveCluster.stop()
	var journals [3][]survey.Journal
	for m := range journals {
		journals[m] = p.journalsOf(m)
	}
	for _, m := range []int{1, 2} {
		l.closed(m, journals[m])
	}
	l.selects(journals)
}

// journalsOf reads every own journal of node m from its disk.
func (p *proof) journalsOf(m int) (out []survey.Journal) {
	p.t.Helper()
	disk := p.disk(m)
	streams, err := segment.OriginStreams(p.t.Context(), disk, uuidN(1), uuidN(7), nodeOf(p.t, p.configs[m]))
	if err := errors.Join(err, disk.Close()); err != nil {
		p.t.Fatal(err)
	}
	for _, s := range streams {
		out = append(out, survey.Journal{Stream: s, Frames: p.framesOf(m, s)})
	}
	return out
}

// moreAfter checks the words of the clients: none that was made behind the first answer of its node is acknowledged.
func (p *proof) moreAfter() {
	p.t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	done, late := [3]int{}, [3]int{}
	for _, c := range p.calls {
		if c.done && c.late && !c.open {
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

// closed holds the C2 of node m against its own journals: its last frame is there, and what is behind it chooses and
// completes nothing. D4 left nothing out; a later launch of B says that the RAM is lost.
func (l *lead) closed(m int, journals []survey.Journal) {
	l.t.Helper()
	ram := participant.RAMEmpty
	if m == 1 && l.by(participant.StepPreserve, m) != l.p.lives[m][0] {
		ram = participant.RAMLost
	}
	if d4 := l.result(participant.StepPreserve, m); d4.RAM != ram || len(d4.Frames) != 0 {
		l.t.Errorf("D4 of daemon %d: %+v", m, d4)
	}
	last := l.result(participant.StepRights, m).Last
	i := slices.IndexFunc(journals, func(j survey.Journal) bool { return last != nil && j.Stream == last.Stream })
	if i < 0 || last.Sequence > uint64(len(journals[i].Frames)) {
		l.t.Fatalf("daemon %d has %d journals and closes at %+v", m, len(journals), last)
	}
	frames := journals[i].Frames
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

func (l *lead) selects(journals [3][]survey.Journal) {
	l.t.Helper()
	l.p.selects(l.result(participant.StepRights, 1).Promise, journals)
}

// selects surveys the disks as a successor does (S1 to L2). Every acknowledged write is a commit in its cut. There is
// no cut while nobody has excluded an earlier launch of a node. The test knows that they are over, as C3 would.
func (p *proof) selects(raw []byte, journals [3][]survey.Journal) {
	p.t.Helper()
	promise, err := record.DecodeTransitionPromise(raw)
	if err != nil {
		p.t.Fatal(err)
	}
	var reports []survey.Report
	var over []record.Launch
	for m, lives := range p.lives[:3] {
		r, err := survey.Seal(p.auth, promise, survey.Disk{Reporter: p.launch(m), Lifetimes: lives, LostRAM: len(lives) > 1, Journals: journals[m]})
		if err != nil || r.Disk.Unread != "" {
			p.t.Fatalf("the disk of daemon %d: %v, %s", m, err, r.Disk.Unread)
		}
		reports, over = append(reports, r), append(over, lives[:len(lives)-1]...)
	}
	if d, err := survey.Decide(survey.Attempt{Authority: p.auth, Promise: promise}, reports); len(over) > 0 && (err != nil || d.Ready()) {
		p.t.Errorf("a cut without the end of %v: %v", over, err)
	}
	d, err := survey.Decide(survey.Attempt{Authority: p.auth, Promise: promise, Excluded: over}, reports)
	if err != nil || !d.Ready() {
		p.t.Fatalf("no cut: %v, %+v", err, d.Blocks)
	}
	commits := committed(p.t, d.Cut, journals[0][0].Frames)
	for _, data := range p.done() {
		if !commits[data] {
			p.t.Errorf("%q is acknowledged, and no commit of the cut has it", data)
		}
	}
}

// done are the writes that the clients were told are done.
func (p *proof) done() (out []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.calls {
		if c.done {
			out = append(out, c.data)
		}
	}
	for _, v := range p.victims {
		out = append(out, v.said("done")...)
	}
	return out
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
