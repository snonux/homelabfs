// Package etcdgate closes the gate of a node that serves when etcd cannot be asked or names something else than the
// authority of this node, and opens it by the three conditions of P7 (docs/spec/Takeover/08-rc01-close-and-notes.md,
// "Detected versus fence-completed records"; task ad5, T13).
//
// A Keeper looks at etcd again and again. Each look is one read with a fixed time; the first that
// fails closes the gate, in RAM first and then with its records on the disk. The withdrawal is recorded in etcd with the
// certificate of a controller, by the node itself: in normal operation no other controller runs.
package etcdgate

import (
	"context"
	"fmt"
	"sync"
	"time"
	"unicode/utf8"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// Node is the gate of this node and what it knows itself (normalnode.EtcdGate).
type Node interface {
	Local() record.Launch
	Installed() (record.NormalAuthority, record.Hash, bool)
	Holds(authority record.Hash) error
	Floor(volume record.UUID) (epoch, term uint64, err error)
	Raise(ctx context.Context, volume record.UUID, grant coord.Allocation) error
	Saw(store uint64) // the etcd of the last look, 0 if that failed
	Close()
	End(authority record.Hash)
	Open(authority record.Hash)
}

// Reader looks once, and ends by itself after the time of a read.
type Reader interface {
	GateLook(ctx context.Context, volume, node fsapi.UUID) (coord.GateLook, error)
}

// Recorder has the rights of a controller, and is used for these two calls only.
type Recorder interface {
	CheckController(ctx context.Context, volume fsapi.UUID) error
	RecordWithdrawal(ctx context.Context, look coord.GateLook, w coord.Withdrawal) error
}

// Log is the log of the node's own records (participant.GateLog).
type Log interface {
	fence.RecordLog
	Reopen(ctx context.Context) error
}

// The states of a Status.
const (
	Unconfirmed = "UNCONFIRMED" // never open under this authority yet
	Open        = "OPEN"
	Closed      = "CLOSED"
	Superseded  = "SUPERSEDED" // etcd has an attempt or an authority after this one: closed for good
)

// Status is what a person is shown.
type Status struct {
	State    string
	Since    time.Time
	Checked  time.Time // the last look that etcd answered
	Cause    string    // what closed the gate last
	Waits    string    // why it is not open now
	Closings uint64    // since the start of this node
	Etcd     Etcd      // that answered last
}

// Config is all that a Keeper needs.
type Config struct {
	Node     Node
	Reader   Reader
	Recorder Recorder
	Log      Log
	Pause    time.Duration // between two looks
	Changed  func(Status)  // hears of each change of State, from a goroutine of its own, or nil
}

// Keeper is used by one goroutine, but for Status and Accept.
type Keeper struct {
	cfg       Config
	turn      chan struct{} // has an element while a Round or a part of Accept is at work, which own all down to seen
	hash      record.Hash   // the authority that the rest is about
	gate      *fence.ServingGate
	confirmed bool   // the gate was open once
	checked   bool   // etcd takes what this node records
	pending   string // a detection whose records are not known to be on the disk
	ended     bool   // superseded
	seen      history

	mu      sync.Mutex
	status  Status
	untold  []Status // for Changed, at most mostUntold
	telling bool     // a goroutine calls Changed
}

// mostUntold bounds what waits for a Changed that does not return. The oldest is left out: the last one is what counts.
const mostUntold = 16

// New returns a Keeper. The gate of its node is closed.
func New(cfg Config) *Keeper {
	cfg.Node.Close()
	return &Keeper{cfg: cfg, turn: make(chan struct{}, 1), status: Status{State: Unconfirmed, Since: time.Now()}}
}

// Status may be asked at any time.
func (k *Keeper) Status() Status {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.status
}

// Run looks until ctx ends, and closes the gate then: from there on nobody looks.
func (k *Keeper) Run(ctx context.Context) {
	defer k.cfg.Node.Close()
	pause := time.NewTimer(0)
	defer pause.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-pause.C:
		}
		k.Round(ctx)
		pause.Reset(k.cfg.Pause)
	}
}

// Round looks and does what follows, and looks once more if etcd was asked for something in between: the gate opens
// only on what a look found after that.
func (k *Keeper) Round(ctx context.Context) {
	_ = k.alone(ctx, func() error { k.round(ctx); return nil })
}

func (k *Keeper) round(ctx context.Context) {
	if k.look(ctx) {
		k.look(ctx)
	}
}

// look is one look. What is installed is read before etcd: read after it, an authority installed in between would be held
// against an etcd that named the one before.
func (k *Keeper) look(ctx context.Context) (again bool) {
	a, hash, ok := k.cfg.Node.Installed()
	if !ok || len(a.Volumes) != 1 {
		k.cfg.Node.Close()
		k.hash = record.Hash{}
		k.say(Unconfirmed, "", "no authority over one volume is installed")
		return false
	}
	if hash != k.hash {
		k.takes(hash)
	}
	look, err := k.cfg.Reader.GateLook(ctx, a.Volumes[0].Volume, k.cfg.Node.Local().Node)
	if err != nil && ctx.Err() != nil {
		return false // this node ends; that says nothing about etcd
	}
	k.cfg.Node.Saw(look.Store) // 0 after an error
	cause, attempt := k.judge(a, hash, look, err)
	switch {
	case attempt || k.ended:
		k.supersede(ctx, a, look, cause)
	case cause != "":
		k.shut(ctx, cause)
	case k.Status().State != Open:
		return k.tryOpen(ctx, a, look)
	}
	return false
}

// takes begins with another authority. What etcd said before still counts.
func (k *Keeper) takes(hash record.Hash) {
	k.cfg.Node.Close()
	k.hash, k.gate, k.confirmed, k.pending, k.ended = hash, nil, false, "", false
	k.say(Unconfirmed, "", "etcd was not asked yet")
}

// shut closes the gate, and only then writes that it did. A gate that was never open has nothing to write.
func (k *Keeper) shut(ctx context.Context, cause string) {
	k.cfg.Node.Close()
	if !k.confirmed {
		k.say(Unconfirmed, "", cause)
		return
	}
	k.say(Closed, cause, cause)
	if err := k.detect(ctx, cause); err != nil {
		k.say(Closed, "", err.Error())
	}
}

// detect writes the records of a detection. If they fail the gate stays closed, and mend writes them later.
func (k *Keeper) detect(ctx context.Context, cause string) error {
	if k.gate == nil || k.gate.State() == fence.Failed || k.pending != "" {
		if k.pending == "" {
			k.pending = short(cause)
		}
		return k.mend(ctx)
	}
	if s := k.gate.State(); s != fence.Serving && s != fence.Withdrawing {
		return nil
	}
	k.pending = short(cause)
	if err := k.gate.Detect(ctx, k.pending); err != nil {
		return err
	}
	k.pending = ""
	return nil
}

// mend reads the log again after a write that failed, or for the first time, and brings the gate to where the log is. A
// detection that is not in it is written now: without that the gate would open over an earlier one.
func (k *Keeper) mend(ctx context.Context) error {
	if k.gate != nil && k.gate.State() != fence.Failed && k.pending == "" {
		return nil
	}
	if err := k.cfg.Log.Reopen(ctx); err != nil {
		return err
	}
	a, hash, ok := k.cfg.Node.Installed()
	if !ok || hash != k.hash {
		return fmt.Errorf("etcd gate: another authority is installed")
	}
	gate, err := fence.NewServingGate(ctx, fence.GateConfig{Closure: a.Closure, Authority: hash, Launch: k.cfg.Node.Local(), Log: k.cfg.Log, Clock: func() int64 { return time.Now().Unix() }})
	if err != nil {
		return err
	}
	k.gate = gate
	if s := gate.State(); k.pending != "" && (s == fence.Serving || s == fence.Withdrawing) {
		if err := gate.Detect(ctx, k.pending); err != nil {
			return err
		}
	}
	k.pending = ""
	return nil
}

// supersede ends the gate for this authority: an attempt that was reserved may close it anywhere, any time. A grant
// raises the floor of this node, so that no later start of it serves under the old authority.
func (k *Keeper) supersede(ctx context.Context, a record.NormalAuthority, look coord.GateLook, cause string) {
	k.cfg.Node.End(k.hash)
	v := a.Volumes[0]
	switch {
	case !k.ended:
		k.ended = true
		k.say(Superseded, cause, cause)
		k.notes(ctx, v, look, cause)
	case k.pending != "": // the disk did not take it before
		if k.notes(ctx, v, look, cause); k.pending == "" {
			k.say(Superseded, "", k.Status().Cause)
		}
	}
	if g := look.Grant; g != nil && g.Grant.History.Epoch > v.Epoch {
		epoch, _, err := k.cfg.Node.Floor(v.Volume)
		if err == nil && epoch < g.Grant.History.Epoch {
			err = k.cfg.Node.Raise(ctx, v.Volume, *g)
		}
		if err != nil {
			k.say(Superseded, "", err.Error())
		}
	}
}

// notes writes the detection of an attempt. What fails stays pending.
func (k *Keeper) notes(ctx context.Context, v record.NormalVolume, look coord.GateLook, cause string) {
	if err := k.detect(ctx, cause); err != nil {
		k.say(Superseded, "", err.Error())
		return
	}
	// It writes nothing: a grant after the installed one ends the gate of the records too. The gate of this node ended before.
	_ = k.gate.Revalidate(ctx, fence.Revalidation{Volumes: []fence.VolumeCounters{k.counters(v, look, 0, 0)}})
}

// tryOpen opens the gate if all three conditions hold, on a look that names the installed authority.
func (k *Keeper) tryOpen(ctx context.Context, a record.NormalAuthority, look coord.GateLook) (again bool) {
	opens, err := k.conditions(ctx, a, look)
	if err != nil {
		k.say(k.Status().State, "", err.Error())
		return false
	}
	if opens {
		k.confirmed = true
		k.cfg.Node.Open(k.hash)
		k.say(Open, "", "")
	}
	return !opens
}

func (k *Keeper) conditions(ctx context.Context, a record.NormalAuthority, look coord.GateLook) (opens bool, err error) {
	v := a.Volumes[0]
	if err := k.mend(ctx); err != nil {
		return false, err
	}
	if err := k.cfg.Node.Holds(k.hash); err != nil {
		return false, err
	}
	epoch, term, err := k.floor(ctx, v, look)
	if err != nil {
		return false, err
	}
	c := k.counters(v, look, epoch, term)
	if c.GrantEpoch != epoch || c.GrantTerm != term || epoch != v.Epoch {
		return false, fmt.Errorf("the grant (%d,%d), the floor (%d,%d) and the installed epoch %d are not the same", c.GrantEpoch, c.GrantTerm, epoch, term, v.Epoch)
	}
	if !k.checked {
		// Before the first opening: a right that is missing would show at the first outage, when nobody can give it.
		if err := k.cfg.Recorder.CheckController(ctx, v.Volume); err != nil {
			return false, fmt.Errorf("etcd takes no withdrawal of this node: %w", err)
		}
		k.checked = true
		return false, nil
	}
	if k.gate.State() == fence.Serving { // never open under this authority, or it could not be here
		return true, nil
	}
	return k.withdraw(ctx, look, c)
}

// floor is the floor of this node. One that started before its authority was registered in etcd found no grant, and gets
// the floor now that its start would have written. That is only so before the gate was open.
func (k *Keeper) floor(ctx context.Context, v record.NormalVolume, look coord.GateLook) (epoch, term uint64, err error) {
	epoch, term, err = k.cfg.Node.Floor(v.Volume)
	if err != nil || k.confirmed || epoch != 0 || look.Grant.Grant.History.Epoch != v.Epoch {
		return epoch, term, err
	}
	if err := k.cfg.Node.Raise(ctx, v.Volume, *look.Grant); err != nil {
		return 0, 0, err
	}
	return k.cfg.Node.Floor(v.Volume)
}

// withdraw writes the withdrawal here and has it recorded in etcd. The acknowledgement is a look that has it, so an answer
// that is lost costs nothing, and an etcd that forgets it later is found out. Each part can be done again.
func (k *Keeper) withdraw(ctx context.Context, look coord.GateLook, c fence.VolumeCounters) (opens bool, err error) {
	if err := k.gate.Revalidate(ctx, fence.Revalidation{G06: true, Volumes: []fence.VolumeCounters{c}}); err != nil {
		return false, err
	}
	ordinal := k.gate.Withdrawal()
	w := coord.Withdrawal{Format: 1, Cluster: look.Activation.Activation.Cluster, Volume: c.Volume, Authority: look.Activation.Activation.Authority,
		Node: coord.Launch{Node: k.cfg.Node.Local().Node, Incarnation: k.cfg.Node.Local().Incarnation}, Ordinal: ordinal}
	for _, r := range k.cfg.Log.Records() {
		if r.Ordinal == ordinal {
			w.Request = r.Ref
		}
	}
	if look.Withdrawal == nil || look.Withdrawal.Withdrawal != w {
		if err := k.cfg.Recorder.RecordWithdrawal(ctx, look, w); err != nil {
			return false, fmt.Errorf("the withdrawal is not recorded: %w", err)
		}
		return false, nil
	}
	return true, k.gate.Acknowledged(ordinal)
}

// say changes the status. An empty cause leaves the one before.
func (k *Keeper) say(state, cause, waits string) {
	k.mu.Lock()
	changed := k.status.State != state
	if changed {
		k.status.State, k.status.Since = state, time.Now()
		if state == Closed || state == Superseded {
			k.status.Closings++
		}
	}
	if cause != "" && (changed || k.status.Cause == "") {
		k.status.Cause = short(cause)
	}
	k.status.Waits = short(waits)
	defer k.mu.Unlock()
	if !changed || k.cfg.Changed == nil {
		return
	}
	k.untold = append(k.untold, k.status)
	k.untold = k.untold[max(0, len(k.untold)-mostUntold):]
	if !k.telling {
		k.telling = true
		go k.tell()
	}
}

// tell calls Changed for what is untold, in order. No look waits for it: a listener that hangs would keep the gate open.
func (k *Keeper) tell() {
	for {
		k.mu.Lock()
		if len(k.untold) == 0 {
			k.telling = false
			k.mu.Unlock()
			return
		}
		next := k.untold[0]
		k.untold = k.untold[1:]
		k.mu.Unlock()
		k.cfg.Changed(next)
	}
}

// short cuts a text to what a record and a status take.
func short(text string) string {
	const most = 300
	if len(text) > most {
		text = text[:most]
	}
	for !utf8.ValidString(text) && len(text) > 0 {
		text = text[:len(text)-1]
	}
	return text
}
