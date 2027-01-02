package daemoncli

// The controller of a takeover in the daemon (task ad5, T9, slice 9e; docs/spec/Takeover/18-building-the-controller.md,
// "9e"). It is there only with the certificate of a controller. Without the keys of the fence broker (takeoverfence.go) no
// attempt can be finished, so outside of a test every takeover-start is refused by name.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// takeoverNotBuilt refuses every start. An attempt would stop the last two nodes, for good and for nothing.
const takeoverNotBuilt = "TAKEOVER_NOT_BUILT"

// takeoverControl is what a daemon with all_origin_takeover has for its commands. A nil one is a daemon without the key.
type takeoverControl struct {
	c          Config
	log        *slog.Logger
	patience   time.Duration
	fence      *takeoverFence   // nil without its keys
	unfinished bool             // serveOptions.unfinishedTakeover
	runner     *takeover.Runner // without the certificate of a controller it gives turns only
	gate       *etcdGate        // nil without its key
	facts      func(context.Context, record.UUID) (takeover.Facts, error)

	// The rest is nil without that certificate.
	root *vfs.OS
	disk participant.Root // root, or what a test put before it
	// attempts is the only Store of this process: it is what keeps two attempts from one volume. Whoever lets the daemon run
	// placement takes this one, and no second one over the same directory.
	attempts *transition.Store
	cluster  record.UUID
	asks     atomic.Pointer[participant.AskStore] // set once, by who has the turn of the runner
	reports  *takeover.ReportSessions             // nil without the fence and before the first command
	last     record.UUID                          // the attempt of the last start, only for who has the turn
	told     string                               // what the log had last, only for the one Run
	static   *cluster.Once                        // the cluster file of this launch
	// installed is the authority of this node, and paired whether it was READY with the other node of the pair under one.
	installed func() (record.UUID, record.Hash, bool)
	paired    func(record.Hash) bool
	finished  atomic.Pointer[finishedAttempt]
}

// finishedAttempt is one that this launch brought to its end, and the successor that both nodes serve since.
type finishedAttempt struct {
	attempt   record.UUID
	successor record.Hash
}

// takeoverLogs has the control for whoever does not run after its opening. The node is there before it.
type takeoverLogs struct {
	atomic.Pointer[takeoverControl]
}

// takeoverSeams is what a test puts between a controller and its disk, and between it and the nodes that it asks, to end the
// process exactly there. As unfinishedTakeover, no configuration, flag or environment sets one.
type takeoverSeams struct {
	disk func(participant.Root) participant.Root
	asks func(*participant.AskConfig)
	// fence changes what C3 works with: a clock with shorter times.
	fence func(*exclusion.Config)
}

// openTakeoverControl comes after the start of the node and before the admin socket. A damaged log is no error: the status
// names it, and the next command opens it again.
func (s *replicationServe) openTakeoverControl(ctx context.Context, c Config) (_ *takeoverControl, err error) {
	if !c.AllOriginTakeover {
		return nil, nil
	}
	if err := s.servesSuccessors(); err != nil {
		return nil, err
	}
	s.fence.useNode(s.node, normalnode.TakeoverRoute{Dial: s.dialTakeover, NewID: randomID})
	t := &takeoverControl{c: c, log: s.log, fence: s.fence, patience: s.opts.timeout * 2 / 3, unfinished: s.opts.unfinishedTakeover, gate: s.etcdGate, static: s.cluster,
		facts: s.node.TakeoverFacts(normalnode.TakeoverRoute{Dial: s.dialTakeover, NewID: randomID})}
	if c.AllOriginTakeoverEtcdCert == "" {
		t.runner, err = takeover.NewRunner(ctx, takeover.RunnerConfig{Clock: transport.WallClock(), Patience: t.patience})
		return t, err
	}
	volume, err := fsapi.ParseUUID(c.VolumeID)
	if err != nil {
		return nil, err
	}
	if t.root, err = vfs.NewOS(ctx, c.ControlDir); err != nil {
		return nil, err
	}
	t.installed, t.paired = s.node.Replication().InstalledAuthority, s.node.Replication().PairWasReady
	t.disk = t.root
	if seam := s.opts.takeoverSeams.disk; seam != nil {
		t.disk = seam(t.root)
	}
	t.cluster = s.node.Cluster()
	if t.attempts, err = transition.NewStore(t.disk, t.cluster); err != nil {
		return nil, errors.Join(err, t.root.Close())
	}
	rights := takeoverRights(c, s.node.Cluster(), s.opts.etcdTimeout)
	t.runner, err = takeover.NewRunner(ctx, takeover.RunnerConfig{Rights: rights, Volume: volume, Clock: transport.WallClock(), Patience: t.patience,
		Open: func(ctx context.Context, progress func(takeover.Stand)) (*takeover.Controller, error) {
			return t.open(ctx, s, rights, progress)
		}})
	if err != nil {
		return nil, errors.Join(err, t.root.Close())
	}
	s.takeoverLogs.Store(t)
	return t, nil
}

// attemptRuns: the controller of this node goes on with an attempt, and has sessions with the other one for it.
func (t *takeoverControl) attemptRuns() bool { return t != nil && t.runner.At().Runs }

// begunHere is TakeoverOptions.Begun, nil without the certificate of a controller. A question before the controller has
// opened its logs is a wait.
func (s *replicationServe) begunHere(c Config) func(context.Context, record.UUID, record.Hash) ([]record.Launch, error) {
	if c.AllOriginTakeoverEtcdCert == "" {
		return nil
	}
	return func(ctx context.Context, volume record.UUID, authority record.Hash) ([]record.Launch, error) {
		t := s.takeoverLogs.Load()
		if t == nil {
			return nil, errors.New("the controller of this node has not opened its logs yet")
		}
		return t.begun(ctx, volume, authority)
	}
}

// begun reads the logs through the stores that write them. A log of the asks that could not be opened has no writer, so it is
// read from the disk: a person may have moved the damage away since. If it was opened meanwhile, that one counts.
func (t *takeoverControl) begun(ctx context.Context, volume record.UUID, authority record.Hash) ([]record.Launch, error) {
	if t.asks.Load() == nil {
		out, err := takeover.ReadBegun(ctx, t.disk, t.attempts, t.cluster, volume, authority)
		if t.asks.Load() == nil {
			return out, err
		}
	}
	asked, err := t.asks.Load().Attempts()
	if err != nil {
		return nil, err
	}
	return takeover.Begun(ctx, t.attempts, asked, volume, authority)
}

// open is RunnerConfig.Open.
func (t *takeoverControl) open(ctx context.Context, s *replicationServe, rights *takeover.Rights, progress func(takeover.Stand)) (*takeover.Controller, error) {
	id := s.node.Identity()
	self := record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	asks, err := participant.OpenAskStore(ctx, t.disk, id.Cluster, self)
	if err != nil {
		return nil, err
	}
	ask := participant.AskConfig{Cluster: id.Cluster, Self: self, Revision: s.node.Transport().RegistryRevision(), Timeout: s.opts.timeout,
		Dial: s.dialTakeover, AskSelf: s.node.AskSelf}
	if seam := s.opts.takeoverSeams.asks; seam != nil {
		seam(&ask)
	}
	cfg := takeover.Config{Facts: t.asksFacts, Emergency: s.node.TakeoverEmergency,
		Etcd: rights, Attempts: t.attempts, Asks: asks, Clock: transport.WallClock(), NewID: randomID, Ask: ask,
		Forgot: t.forgot, Progress: func(at takeover.Stand) { t.tell(at); progress(at) }}
	if err := t.behindD5(s, &cfg); err != nil {
		return nil, errors.Join(err, asks.Close())
	}
	ctl, err := takeover.New(cfg)
	if err != nil {
		return nil, errors.Join(err, asks.Close())
	}
	t.asks.Store(asks)
	return ctl, nil
}

// tell logs each step and each other wait of an attempt once, and its end. The controller calls it.
func (t *takeoverControl) tell(at takeover.Stand) {
	now := fmt.Sprint(at.Attempt, at.Step, at.Name(), at.Over)
	if now == t.told {
		return
	}
	t.told = now
	if at.Finished {
		if _, hash, ok := t.installed(); ok {
			t.finished.Store(&finishedAttempt{at.Attempt, hash})
		}
		t.log.Info("takeover: the attempt is finished, and both nodes serve the successor", "attempt", at.Attempt.String())
		t.asksNoMore()
		return
	}
	if at.Over {
		t.log.Warn("takeover: the attempt goes no further", "attempt", at.Attempt.String(), "step", at.Step, "state", at.Name(), "needs", at.Needs())
		t.asksNoMore()
		return
	}
	t.log.Info("takeover: an attempt goes on", "attempt", at.Attempt.String(), "step", at.Step, "state", at.Name())
}

// asksNoMore: behind the end of an attempt nobody shall carry its asks to the fence broker.
func (t *takeoverControl) asksNoMore() {
	if err := t.fence.over(); err != nil {
		t.log.Warn("takeover: what the attempt asked the fence broker still lies in its directory: carry nothing from there", "error", cutError(err))
	}
}

// asksFacts is facts, and tells of a node that was given up and did not answer: it can be the only one that knows what another disk lacks.
func (t *takeoverControl) asksFacts(ctx context.Context, node record.UUID) (takeover.Facts, error) {
	f, err := t.facts(ctx, node)
	if err != nil && errors.Is(context.Cause(ctx), takeover.ErrLostSilent) {
		t.log.Warn("takeover: the node that is given up did not say in time what it knows. If a disk of the other two was set back, its word would be missed", "node", node.String())
	}
	return f, err
}

// forgot: a command found that the directory of an attempt is gone from the log of the asks, and goes on without it.
func (t *takeoverControl) forgot(attempt record.UUID) {
	t.log.Warn("takeover: the directory of an attempt is gone from the log of the asks, and nothing of it is known from there any more", "attempt", attempt.String(), "directory", participant.AskDirectory)
}

// dialTakeover opens a takeover session to a node, for a question or a step.
func (s *replicationServe) dialTakeover(ctx context.Context, peer record.UUID) (participant.Ends, participant.Carrier, error) {
	at, err := s.peerAddress(peer)
	if err != nil {
		return participant.Ends{}, nil, err
	}
	c, err := s.node.Transport().DialTakeover(ctx, peer, at)
	if err != nil {
		return participant.Ends{}, nil, err
	}
	i, id := c.Info(), s.node.Identity()
	return participant.Ends{Cluster: id.Cluster, Session: i.Session, Self: record.Launch{Node: id.Node, Incarnation: id.Incarnation}, Peer: record.Launch{Node: i.Peer, Incarnation: i.Incarnation}}, c, nil
}

func randomID() (id record.UUID, err error) {
	_, err = rand.Read(id[:])
	id[6], id[8] = id[6]&0x0f|0x40, id[8]&0x3f|0x80
	return id, err
}

// stop is the first thing at the end of a daemon: an attempt asks this node and its sessions, so it ends before them. An
// error is one that hangs, and then nothing may be closed.
func (t *takeoverControl) stop() error {
	if t == nil {
		return nil
	}
	err := t.runner.Stop(t.patience)
	if err != nil && !errors.Is(err, takeover.ErrHangs) {
		t.log.Warn("takeover: the client of etcd was not closed", "error", cutError(err))
		err = nil
	}
	if err == nil {
		t.asksNoMore() // a daemon that starts again goes on with no attempt
	}
	return err
}

// close comes after everything that could give a command. It ends nothing that hangs.
func (t *takeoverControl) close() error {
	if err := t.stop(); err != nil || t == nil || t.root == nil {
		return err
	}
	var err error
	if asks := t.asks.Load(); asks != nil {
		err = asks.Close()
	}
	if t.reports != nil {
		t.reports.Close()
	}
	return errors.Join(err, t.root.Close())
}

// hook is admin.Config.TakeoverCommand, nil without the key.
func (t *takeoverControl) hook() admin.TakeoverHook {
	if t == nil {
		return nil
	}
	return t.command
}

type auditFunc = func(ctx context.Context, outcome string) error

func (t *takeoverControl) command(ctx context.Context, r admin.TakeoverRequest, audit auditFunc) (admin.TakeoverReply, error) {
	if r.Volume != t.c.VolumeID {
		return admin.TakeoverReply{}, t.notBegun(ctx, audit, fmt.Errorf("volume %s is not the one of this daemon", r.Volume))
	}
	var began atomic.Bool
	reply, err := takeover.Do(ctx, t.runner, r.Operation, func(ctx context.Context, turn takeover.Turn) (admin.TakeoverReply, error) {
		began.Store(true)
		return t.audited(ctx, turn, r, audit)
	})
	if err != nil && !began.Load() && !errors.Is(err, takeover.ErrHangs) {
		err = t.notBegun(ctx, audit, err)
	}
	reply.Node, reply.Controller = t.c.NodeID, t.status()
	return reply, err
}

// asideTime is how long a command that got no turn waits for its line in the audit.
const asideTime = 5 * time.Second

// notBegun is why a command got no turn, with its one line in the audit. The command that has the turn can hang under
// the audit, so this one waits for a short time only. At the end of the daemon there is no line.
func (t *takeoverControl) notBegun(ctx context.Context, audit auditFunc, why error) error {
	ctx, cancel := context.WithTimeout(ctx, asideTime)
	defer cancel()
	err := t.runner.Aside(ctx, func(ctx context.Context) error { return audit(ctx, "rejected") })
	if err == nil || errors.Is(err, takeover.ErrEnds) {
		return why
	}
	t.log.Warn("takeover: a command that was refused has no line in the audit", "why", cutError(why), "error", cutError(err))
	return fmt.Errorf("%w; and the audit may have no line of this: %w", why, err)
}

// audited is a command between its two lines of the audit. It has the turn, so a disk that hangs under the audit holds up
// nobody but the next command.
func (t *takeoverControl) audited(ctx context.Context, turn takeover.Turn, r admin.TakeoverRequest, audit auditFunc) (admin.TakeoverReply, error) {
	if err := audit(ctx, "requested"); err != nil {
		return admin.TakeoverReply{}, fmt.Errorf("the audit cannot be written, and nothing was done: %w", err)
	}
	reply, err := t.carryOut(ctx, turn, r)
	outcome := "applied"
	refused := new(takeover.Refused)
	switch {
	case errors.As(err, &refused):
		outcome, err = "rejected", nil
		reply.Note = "refused: nothing was written, and no node was stopped"
		for _, l := range refused.Lines {
			reply.Refused = append(reply.Refused, admin.PlanLine{Name: l.Name, Reason: l.Reason, Needs: l.Needs})
		}
	case errors.Is(err, takeover.ErrNoAttempt):
		outcome = "rejected"
	case err != nil:
		outcome = "uncertain"
	}
	if e := audit(context.WithoutCancel(ctx), outcome); e != nil {
		err = errors.Join(err, fmt.Errorf("the audit has no end of this command, look at the status before another one: %w", e))
	}
	return reply, err
}

func (t *takeoverControl) carryOut(ctx context.Context, turn takeover.Turn, r admin.TakeoverRequest) (reply admin.TakeoverReply, err error) {
	if l := t.missing(r); l != nil {
		turn.Reread(ctx) // each command opens the logs again, also one that is refused before it looks
		return reply, &takeover.Refused{Lines: []takeover.Line{*l}}
	}
	switch r.Operation {
	case admin.OpEtcdAccept:
		return t.acceptEtcd(ctx, r)
	case admin.OpTakeoverFloors:
		return t.settleFloors(ctx, r)
	case admin.OpTakeoverBase:
		return t.savesBase(ctx, r.NewDisk)
	case admin.OpTakeoverEnd:
		volume, attempt, err := twoIDs(r.Volume, r.Attempt)
		if err != nil {
			return reply, err
		}
		at, err := turn.End(ctx, volume, attempt)
		if err == nil {
			t.asksNoMore()
		}
		reply.Attempt, reply.Note = r.Attempt, endNote(at)
		return reply, err
	}
	cmd, err := startCommand(r)
	if err != nil {
		return reply, err
	}
	id, err := turn.Start(ctx, cmd)
	if err == nil {
		if id != t.last { // it took the place of an attempt that ended without a word
			t.asksNoMore()
		}
		t.last = id
		reply.Attempt, reply.Note = id.String(), "the attempt has begun and goes on at this node without this command; controller, also in replication-lag, says where it is"
	}
	return reply, err
}

// endNote says of an attempt that is over what the next command has to name.
func endNote(at takeover.Stand) string {
	const over = "the attempt is over. No gate opens by this, and "
	switch {
	case at.Owner.Valid():
		return over + "the volume is with a later one, attempt " + at.Owner.String() + ": the next takeover-start has to name that one"
	case at.Attempt.Valid() && at.Dir != "":
		return over + "a log of the attempts at this node is damaged: controller names the directory to move, and the next takeover-start then names the attempt that etcd has"
	}
	return over + "the volume stays with it: the next takeover-start has to name it"
}

// missing is what this daemon does not have for any command of the kind.
func (t *takeoverControl) missing(r admin.TakeoverRequest) *takeover.Line {
	switch {
	case t.root == nil:
		return &takeover.Line{Name: takeover.BlockNoClient, Reason: "the configuration has no " + takeoverCertField + " and " + takeoverKeyField,
			Needs: "both keys at this node from its next planned start on, or the command at the other node. " + takeover.RestartCost}
	case r.Operation == admin.OpTakeoverStart && t.fence == nil && !t.unfinished:
		return &takeover.Line{Name: takeoverNotBuilt, Reason: "this daemon runs without " + fenceDirField + " and " + guestField + ", so it cannot finish an attempt, and one that has begun stops the last two nodes for good",
			Needs: "nothing helps this volume: every node needs both keys from its first start on, and no later start gives them. takeover-plan shows what a takeover would find. " + takeover.RestartCost}
	}
	return nil
}

func twoIDs(a, b string) (x, y record.UUID, err error) {
	if x, err = fsapi.ParseUUID(a); err == nil {
		y, err = fsapi.ParseUUID(b)
	}
	return x, y, err
}

func startCommand(r admin.TakeoverRequest) (cmd takeover.Command, err error) {
	if cmd.Volume, cmd.LostNode, err = twoIDs(r.Volume, r.LostNode); err != nil {
		return cmd, err
	}
	raw, err := hex.DecodeString(r.Authority)
	if err != nil || len(raw) != len(cmd.Authority) || hex.EncodeToString(raw) != r.Authority {
		return cmd, errors.New("the authority is no hash of 64 hexadecimal digits")
	}
	copy(cmd.Authority[:], raw)
	cmd.OnB, cmd.Cold, cmd.StopsRecorded, cmd.OwnerStays = r.OnB, r.Cold, r.Recorded, r.OwnerStays
	for _, x := range []struct {
		from string
		to   *record.UUID
	}{{r.Admit, &cmd.Admit}, {r.CopyTo, &cmd.CopyTo}} {
		if x.from == "" {
			continue
		}
		if *x.to, err = fsapi.ParseUUID(x.from); err != nil {
			return cmd, err
		}
	}
	for _, l := range []struct {
		from []string
		to   *[]record.UUID
	}{{r.Supersede, &cmd.Supersedes}, {r.NodeGone, &cmd.NodesGone}} {
		for _, text := range l.from {
			id, err := fsapi.ParseUUID(text)
			if err != nil {
				return cmd, err
			}
			*l.to = append(*l.to, id)
		}
	}
	return cmd, nil
}

// status is Takeover.Controller of replication-lag, nil without the certificate of a controller. It waits for nobody.
func (t *takeoverControl) status() *admin.TakeoverController {
	if t == nil || t.root == nil {
		return nil
	}
	at := t.runner.At()
	out := shownController(at)
	t.waitsForThePair(out, at)
	out.Approval = t.fence.approval(at)
	return out
}

// waitsForThePair shows a finished attempt of this launch as one that waits, until both nodes of the pair were READY for each other: before
// that nobody can write. Only the status waits. The attempt has its end in the log, as nothing of it is left to do, and a loss of the other
// node now must find no open attempt. Behind a start of this daemon nothing is known of the session of before, and it says FINISHED.
func (t *takeoverControl) waitsForThePair(out *admin.TakeoverController, at takeover.At) {
	if f := t.finished.Load(); f != nil && at.Stand.Finished && at.Stand.Attempt == f.attempt && !t.paired(f.successor) {
		out.State, out.Over = waitsForPair, time.Since(at.Since) > pairPatience
		out.Detail = "both nodes serve the successor, and were not READY for each other yet, so no change is confirmed"
		out.Needs = "nothing at first: the two connect by themselves"
		if out.Over {
			out.Needs = "a person: the two nodes did not connect. See whether both daemons run, and what their logs say of the session. The takeover itself is over, and holds up no later one"
		}
	}
}

// pairPatience is when that wait is over for the status too: if the other node ended behind V1, it never comes to an end.
const pairPatience = 5 * time.Minute

// waitsForPair is shown in place of FINISHED meanwhile.
const waitsForPair = "WAITING(session)"

func shownController(at takeover.At) *admin.TakeoverController {
	s := at.Stand
	out := &admin.TakeoverController{State: "NO_ATTEMPT", Runs: at.Runs, Reserved: s.Reserved, Command: at.Command, CommandSince: shownTime(at.Begun)}
	if s.Attempt.Valid() || s.Over {
		out.State, out.Step, out.Since, out.Over = s.Name(), s.Step, shownTime(at.Since), s.Over
		out.Detail, out.Directory, out.Needs = cutText(s.Detail), s.Dir, s.Needs()
	}
	if s.Attempt.Valid() {
		out.Attempt = s.Attempt.String()
		if !at.Runs && !s.Over && at.Command == "" {
			out.Needs = "a person: nobody goes on with it. takeover-end gives it up, and a takeover-start that names it (--supersede) replaces it. " + takeover.RestartCost
		}
	}
	for _, n := range s.Stopped {
		out.Stopped = append(out.Stopped, n.String())
	}
	if at.LastErr != nil {
		out.LastError, out.LastErrorAt = cutError(at.LastErr), shownTime(at.ErrAt)
		if !s.Over && at.Fails { // one that is over is no reason to move the log of an attempt that runs
			showDamage(out, at.LastErr)
		}
	}
	if at.Open != nil {
		out.State, out.LastError = "LOG_UNREADABLE", cutError(at.Open)
		out.Needs = "a person: see last_error. The next command opens the log again. " + takeover.RestartCost
		showDamage(out, at.Open)
	}
	// The words above can have taken the place of those of the stand.
	if (s.Unsure || at.Open != nil && !s.Attempt.Valid()) && !strings.Contains(out.Needs, takeover.NeedsUnsure) {
		out.Needs = strings.TrimSuffix(out.Needs, ".") + ". " + takeover.NeedsUnsure
	}
	return out
}

// showDamage names the one directory that stands in the way, if err is about one, and what a person does with it.
func showDamage(out *admin.TakeoverController, err error) {
	asks, attempts := new(participant.Damaged), new(transition.DamagedLog)
	switch {
	case errors.Is(err, participant.ErrNewer):
		out.Needs = "a newer version wrote the log at this node: only that version goes on. " + takeover.RestartCost
		return
	case errors.As(err, &asks):
		out.Directory = asks.Path
	case errors.As(err, &attempts):
		out.Directory = attempts.Dir
	default:
		return
	}
	out.Needs = "a person: with no command at work, move " + out.Directory + ", and nothing else, out of control_dir and keep it. The next command opens the log again; a takeover-start then names the attempt that etcd has (--supersede). " + takeover.RestartCost
}

// shownTime is empty for no time.
func shownTime(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return at.UTC().Format(time.RFC3339)
}
