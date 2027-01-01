package normalnode

// Async delivery wiring (R21; Replication-protocol.md, "Async delivery
// wiring (R21)"). With ReplicationConfig.Delivery set, Start builds the R16
// sender for this lifetime and runs its catch-up loop until Close. The loop
// keeps no queue: every pass recomputes obligations from the held journals
// and the replicas' durable checkpoints. Each pass is bounded by
// PassTimeout, so a hung peer delays only that pass, and the lag observation
// is a copy of the last finished pass that never waits for peer I/O.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
)

// Delivery loop defaults: one pass per second, each bounded by the interval.
const defaultDeliveryInterval = time.Second

// DeliveryOptions configures the async delivery daemon of one volume. Nil,
// the default, starts none. Replicas lists the current lifetimes of R(v)
// other than this node (the sender never delivers to itself); Held the
// durable streams this node sends; Dial opens one authenticated session per
// replica lifetime; Credits supplies the CatchUp admission pool. Interval
// spaces the passes and PassTimeout bounds each (zero selects one second and
// the interval). PassTimeout must exceed the cost of opening the sessions
// plus sending one Batch: below it every pass is cut or ends with replicas
// disconnected, and delivery never advances (visible as BEHIND, never
// converged). The bound holds only for a Dial and Peer that honor ctx
// (R16 also asks for their own I/O timeouts): Close cancels the pass in
// flight and waits for it. The R15 receiver side is not started here: its
// ingest is driven by whoever terminates the replica sessions.
type DeliveryOptions struct {
	Volume      record.UUID
	Replicas    []record.Launch
	Held        []delivery.Held
	Dial        delivery.Dialer
	Credits     *admission.Budget
	Batch       int
	Interval    time.Duration
	PassTimeout time.Duration
	// DialPatience is delivery.SenderConfig.DialPatience. A dial that ends behind its pass brings the next one.
	DialPatience time.Duration
}

// DeliveryObservation is the last finished pass of the loop. Lag holds one
// entry per (replica lifetime, held stream) (D6); Converged only when every
// entry is CURRENT and nothing is owed. CURRENT and Converged are durable
// checkpoint facts, not liveness: a replica that went away after reaching
// CURRENT stays CURRENT until something new is owed. Disconnected lists only
// the sessions that failed or could not be opened in the last uncut pass.
// Passes counts finished passes, cut ones included; CutPasses counts passes
// cut by PassTimeout, and LastPassCut marks that Lag and Disconnected are
// from an earlier pass. Stopped is the local failure that ended the loop, if
// any; the loop is not restarted (fail closed, R21) and never reads as
// converged once stopped.
type DeliveryObservation struct {
	Passes       uint64
	CutPasses    uint64
	LastPassCut  bool
	Lag          []delivery.Lag
	Disconnected []record.Launch
	Throttled    int
	Released     int
	Converged    bool
	Stopped      error
}

// asyncDelivery runs one Sender until Close.
type asyncDelivery struct {
	sender          *delivery.Sender
	interval, bound time.Duration
	cancel          context.CancelFunc
	done            chan struct{}
	soon            chan struct{} // has room for one: a pass before the next tick
	mu              sync.Mutex
	obs             DeliveryObservation
	closeOnce       sync.Once
	closeErr        error
}

// startDelivery builds and starts the delivery loop when o asks for one.
// It is closed before the Replication (services close in reverse order).
func (n *Node) startDelivery(o *DeliveryOptions) error {
	if o == nil {
		return nil
	}
	id := n.lifetime.Identity()
	d, err := newAsyncDelivery(record.Launch{Node: id.Node, Incarnation: id.Incarnation}, *o)
	if err != nil {
		return err
	}
	n.delivery = d
	n.services = append(n.services, d)
	return nil
}

// newAsyncDelivery builds and starts a delivery loop, which runs until Close.
func newAsyncDelivery(self record.Launch, o DeliveryOptions) (*asyncDelivery, error) {
	if o.Interval < 0 || o.PassTimeout < 0 {
		return nil, fmt.Errorf("delivery interval and pass timeout must not be negative")
	}
	d := &asyncDelivery{interval: o.Interval, bound: o.PassTimeout, done: make(chan struct{}), soon: make(chan struct{}, 1)}
	var err error
	if d.sender, err = delivery.NewSender(delivery.SenderConfig{Self: self, Volume: o.Volume, Replicas: o.Replicas, Held: o.Held, Dial: o.Dial,
		Credits: o.Credits, Batch: o.Batch, DialPatience: o.DialPatience, Dialed: d.now}); err != nil {
		return nil, err
	}
	if d.interval == 0 {
		d.interval = defaultDeliveryInterval
	}
	if d.bound == 0 {
		d.bound = d.interval
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	go d.run(ctx)
	return d, nil
}

// now asks for a pass before the next tick. It waits for nothing.
func (d *asyncDelivery) now() {
	select {
	case d.soon <- struct{}{}:
	default: // one is asked for, and it reads the journals after this call
	}
}

// run passes on every tick, and when asked to, until ctx ends or a pass fails locally.
func (d *asyncDelivery) run(ctx context.Context) {
	defer close(d.done)
	t := time.NewTicker(d.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-d.soon:
		}
		if err := d.pass(ctx); err != nil {
			d.mu.Lock()
			d.obs.Stopped, d.obs.Converged = err, false
			d.mu.Unlock()
			return
		}
	}
}

// pass runs one bounded Sender pass and records its report. A pass that
// failed after its own deadline expired (pctx.Err, not the error's text: a
// source's own wrapped DeadlineExceeded is a local failure) is cut and
// retried next tick; a peer failure never reaches here
// (the sender drops the session). Only a local journal read failure, which
// R16 returns, stops the loop. A pass ended by Close is neither.
func (d *asyncDelivery) pass(ctx context.Context) error {
	pctx, cancel := context.WithTimeout(ctx, d.bound)
	defer cancel()
	rep, err := d.sender.Pass(pctx)
	if ctx.Err() != nil {
		return nil // closing: the loop ends on its next select
	}
	cut := err != nil && pctx.Err() != nil // the pass deadline expired
	if err != nil && !cut {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.obs.Passes++
	d.obs.LastPassCut = cut
	if cut {
		d.obs.CutPasses++
		d.obs.Converged = false // a cut pass proves nothing
		return nil
	}
	d.obs.Lag, d.obs.Disconnected = rep.Lag, rep.Disconnected
	d.obs.Throttled, d.obs.Released = len(rep.Throttled), len(rep.Released)
	d.obs.Converged = rep.Converged()
	return nil
}

// owes runs one more pass, and reports whether a replica that takes frames still lacks one
// that counts. After a failure, or once ctx has ended, there is nothing to wait for.
func (d *asyncDelivery) owes(ctx context.Context, counts func(delivery.Obligation) bool) bool {
	if ctx.Err() != nil {
		return false
	}
	rep, err := d.sender.Pass(ctx)
	return err == nil && slices.ContainsFunc(rep.Obligations, func(o delivery.Obligation) bool {
		return counts(o) && !slices.Contains(rep.Disconnected, o.Replica)
	})
}

// observe returns a copy of the last finished pass.
func (d *asyncDelivery) observe() DeliveryObservation {
	d.mu.Lock()
	defer d.mu.Unlock()
	o := d.obs
	o.Lag, o.Disconnected = slices.Clone(o.Lag), slices.Clone(o.Disconnected)
	return o
}

// Close stops the loop, waits for the pass in flight and ends every
// session. Obligations stay in the journals and checkpoints.
func (d *asyncDelivery) Close() error {
	d.closeOnce.Do(func() {
		d.cancel()
		<-d.done
		d.closeErr = d.sender.Close()
	})
	return d.closeErr
}

// DeliveryObservation returns the delivery loop's last finished pass; false
// when the async delivery daemon is off (the default).
func (n *Node) DeliveryObservation() (DeliveryObservation, bool) {
	if n.delivery == nil {
		return DeliveryObservation{}, false
	}
	return n.delivery.observe(), true
}

// SetDeliveryReplicas installs the current lifetimes of R(v) other than
// this node on the delivery loop, for example a restarted replica's new
// incarnation once it is installed (R22). Sessions to replaced lifetimes
// end; obligations are recomputed on the next pass. It waits for a pass in
// flight and fails when delivery is off (the default).
func (n *Node) SetDeliveryReplicas(replicas []record.Launch) error {
	if n.delivery == nil {
		return errDeliveryOff
	}
	n.delivery.sender.SetReplicas(replicas)
	return nil
}

// errDeliveryOff answers a lag read on a node without the delivery daemon.
var errDeliveryOff = errors.New("normalnode: async delivery is off")

// AdminReplicationLag is the admin.Config.ReplicationLag hook (R21): the
// last pass as the D6 lag vector. It fails when delivery is off, so a
// server given this hook on such a node reports lag unavailable.
func (n *Node) AdminReplicationLag(context.Context) (admin.ReplicationLag, error) {
	o, on := n.DeliveryObservation()
	if !on {
		return admin.ReplicationLag{}, errDeliveryOff
	}
	return adminLagOf(o), nil
}

func adminLagOf(o DeliveryObservation) admin.ReplicationLag {
	lag := admin.ReplicationLag{Enabled: true, Passes: o.Passes, CutPasses: o.CutPasses, LastPassCut: o.LastPassCut, Converged: o.Converged,
		Disconnected: []string{}, Throttled: o.Throttled, Released: o.Released, Entries: []admin.LagEntry{}}
	if o.Stopped != nil {
		lag.Stopped = o.Stopped.Error() // run already cleared Converged
	}
	for _, l := range o.Disconnected {
		lag.Disconnected = append(lag.Disconnected, l.Node.String())
	}
	for _, l := range o.Lag {
		lag.Entries = append(lag.Entries, adminLagEntry(l))
	}
	return lag
}

var lagStates = map[delivery.State]string{
	delivery.StateUnknown: "UNKNOWN", delivery.StateBehind: "BEHIND", delivery.StateCurrent: "CURRENT",
	delivery.StateHole: "HOLE", delivery.StateConflict: "CONFLICT", delivery.StateLost: "LOST",
	delivery.StateUnavailable: "UNAVAILABLE",
}

func adminLagEntry(l delivery.Lag) admin.LagEntry {
	state, ok := lagStates[l.State]
	if !ok {
		state = "UNKNOWN" // an unnamed state never reads as caught up
	}
	e := admin.LagEntry{ReplicaNode: l.Replica.Node.String(), ReplicaIncarnation: l.Replica.Incarnation.String(),
		StreamOrigin: l.Stream.Origin.String(), StreamJournal: l.Stream.Journal.String(), OwedTail: l.OwedTail,
		Through: l.Through, Received: l.Received, FirstHole: l.FirstHole, FramesBehind: l.FramesBehind,
		BytesBehind: l.BytesBehind, State: state, Causes: []string{}}
	for _, c := range l.Causes {
		if c == delivery.CauseCheckpointBlocked {
			e.Causes = append(e.Causes, "CHECKPOINT_BLOCKED")
		} else {
			e.Causes = append(e.Causes, fmt.Sprintf("CAUSE_%d", c))
		}
	}
	return e
}
