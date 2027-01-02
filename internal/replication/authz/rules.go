package authz

import (
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/secevent"
	"git.buetow.org/homelabfs/internal/transport"
)

// view is an immutable snapshot of the state one Check needs.
type view struct {
	auth             *installed
	session          binding
	formation        bool // FormationVote admitted (AdmitFormationVotes)
	snapshots        bool // SnapshotAsk and SnapshotAnswer admitted (AdmitSnapshotRecords)
	barriers         bool // client sync admitted (AdmitClientBarriers)
	placement        bool // placement exchange admitted (AdmitPlacementSummaries)
	goesOn           bool // the lab frontend goes on over a takeover (AdmitLabTakeover)
	partnerToo       bool // the partner serves clients beside C (AdmitLabPartner)
	incoming         bool
	sender, receiver record.Launch
	// senderRoles and receiverRoles are the declared roles (zero before READY).
	senderRoles, receiverRoles Role
}

// Check validates one normal 3.0 stream message. It denies everything without
// installed authority, every 1.0-only stream kind, any frame naming a launch
// other than its node's installed expected incarnation, unbound sessions, and anything other than SessionManifest,
// SessionReady, FormationVote, EarlierDataChecked and historical forwarding
// before both READYs.
func (a *Authorizer) Check(peer cluster.Identity, f transport.Frame, d transport.Direction) error {
	err := a.check(peer, f, d)
	if err != nil {
		a.emit(secevent.AuthzFrameDenied, peer, f.Kind, d)
	}
	return err
}

// AwaitsReady reports whether f is a live message from an admitted peer on a
// session whose manifests are declared and that is not READY here. It may have
// overtaken the peer's READY, which travels on the control class. It permits
// nothing: whoever holds such a frame calls Check once the session is READY.
func (a *Authorizer) AwaitsReady(peer cluster.Identity, f transport.Frame) bool {
	v, err := a.snapshot(peer, f, transport.Incoming)
	return err == nil && f.Class == transport.Live && v.session.declared && !v.session.ready
}

func (a *Authorizer) check(peer cluster.Identity, f transport.Frame, d transport.Direction) error {
	v, err := a.snapshot(peer, f, d)
	if err != nil {
		return err
	}
	switch f.Kind {
	case transport.Frontend:
		return v.frontend(f)
	case transport.NormalControl:
		return v.control(f)
	case transport.Data:
		return v.data(f)
	case transport.Accepted:
		r, err := v.record(f, true)
		if err != nil {
			return err
		}
		return v.acceptance(r)
	case transport.Progress, transport.StatusReply:
		// NormalFrontier/NormalRecovery observations need no manifest role:
		// any admitted READY peer may report its own received/durable/selected
		// frontiers, and they never stand in for Durable or acceptance
		// evidence (Normal-format.md control field rules), so they grant
		// nothing to the receiver.
		if !v.session.ready {
			return fmt.Errorf("session not READY")
		}
		_, err := v.record(f, true)
		return err
	}
	return fmt.Errorf("kind %d is not a normal 3.0 stream message", f.Kind)
}

func (a *Authorizer) snapshot(peer cluster.Identity, f transport.Frame, d transport.Direction) (view, error) {
	src := record.Launch{Node: f.Source, Incarnation: f.SourceIncarnation}
	dst := record.Launch{Node: f.Destination, Incarnation: f.DestinationIncarnation}
	p := record.Launch{Node: peer.Node, Incarnation: peer.Incarnation}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.auth == nil {
		return view{}, fmt.Errorf("no installed normal authority")
	}
	if a.admitted(src) == 0 || a.admitted(dst) == 0 {
		return view{}, fmt.Errorf("incarnation is stale or not installed")
	}
	if peer.Cluster != a.auth.authority.Cluster || d == transport.Incoming && (src != p || dst != a.local) || d == transport.Outgoing && (src != a.local || dst != p) || d != transport.Incoming && d != transport.Outgoing {
		return view{}, fmt.Errorf("frame identity differs from session peer")
	}
	b := a.sessions[f.Session]
	if b == nil || b.peer != p {
		return view{}, fmt.Errorf("session not negotiated for this incarnation")
	}
	v := view{auth: a.auth, session: *b, sender: src, receiver: dst, formation: a.formation, snapshots: a.snapshots, barriers: a.barriers, placement: a.placement, goesOn: a.goesOn, partnerToo: a.partnerToo, incoming: d == transport.Incoming}
	if b.ready {
		v.senderRoles, v.receiverRoles = b.peerRoles, b.localRoles
		if d == transport.Outgoing {
			v.senderRoles, v.receiverRoles = b.localRoles, b.peerRoles
		}
	}
	return v, nil
}

// control applies the R01 kind/role table to one tag 22 body.
func (v view) control(f transport.Frame) error {
	c, err := record.DecodeControl(f.Body)
	if err != nil {
		return err
	}
	if f.Class != controlClass(c.Payload) {
		return fmt.Errorf("control class differs from its kind")
	}
	h := c.Header
	if h.Authority != v.auth.hash || h.Closure != v.auth.authority.Closure || h.Sender != v.sender || h.Receiver != v.receiver || h.Session != f.Session {
		return fmt.Errorf("control header differs from installed authority or session")
	}
	return v.controlRoles(c.Payload)
}

func (v view) controlRoles(payload any) error {
	switch p := payload.(type) {
	case record.SessionManifest:
		if Role(p.Roles)&^permitted(v.auth, v.sender) != 0 {
			return fmt.Errorf("manifest claims unpermitted roles")
		}
		return nil
	case record.SessionReady:
		return nil
	case record.StageRequest:
		return v.stage(v.sender, Origin, Sequencer)
	case record.StageChunk:
		return v.stage(v.receiver, Sequencer, Origin)
	case record.Request, record.Cancel:
		if v.session.frontend && !v.clientsNode() {
			return fmt.Errorf("this node accepts no lab mutations: C does, behind a takeover the partner, with AdmitLabPartner always the partner too, and always a node that keeps no copy")
		}
		return v.need(Origin, Sequencer)
	case record.RequestReply, record.CancelReply, record.Published:
		return v.need(Sequencer, Origin)
	case record.BarrierRequest:
		return v.barrierOrigin(p.Origin)
	case record.BarrierCut:
		return v.barrierAnswer(nil)
	case record.BarrierDone:
		return v.barrierAnswer(p.Barrier)
	case record.Durable:
		return v.durable(p)
	case record.ReadRequest:
		return v.need(Reader, Sequencer)
	case record.ReadReply:
		return v.need(Sequencer, Reader)
	case record.FormationVote:
		return v.formationVote(p)
	case record.EarlierDataChecked:
		return v.earlierDataChecked()
	case record.SnapshotAsk:
		return v.snapshotPair(v.sender, v.receiver)
	case record.SnapshotAnswer:
		return v.snapshotPair(v.receiver, v.sender)
	}
	return v.placementOrTransaction(payload)
}

func (v view) placementOrTransaction(payload any) error {
	switch payload.(type) {
	case record.PlacementSummary:
		if !v.placement && !v.incoming {
			return fmt.Errorf("placement summaries not admitted on this lifetime")
		}
		return v.need(Origin, Sequencer)
	case record.PlacementAck:
		if !v.placement {
			return fmt.Errorf("placement acknowledgements not admitted on this lifetime")
		}
		return v.need(Sequencer, Origin)
	case record.TransactionExecute, record.TransactionCancel, record.TransactionStatus, record.TransactionSession:
		return v.transaction(Origin, Sequencer)
	case record.TransactionAnswer, record.TransactionSessionAnswer, record.TransactionRefusal:
		return v.transaction(Sequencer, Origin)
	case record.OrderKnown:
		return v.partners(v.receiver, v.sender)
	case record.OrderCertificates:
		return v.partners(v.sender, v.receiver)
	case record.OrderStart:
		return v.starts(v.sender)
	case record.OrderStartProven:
		return v.starts(v.receiver)
	}
	return fmt.Errorf("unknown control body")
}

// transaction (r15) admits the transaction kinds only on a session whose HELLO
// negotiated them: a peer that does not know them would end the session.
func (v view) transaction(sender, receiver Role) error {
	if !v.session.transactions {
		return fmt.Errorf("transaction requests not negotiated on this session")
	}
	return v.need(sender, receiver)
}

// A closure checkpoint contains every volume. Only a replica of all of
// them may fetch it, and only from this authority's sequencer.
func (v view) stage(replica record.Launch, from, to Role) error {
	a := v.auth.authority
	if replica.Node == a.Sequencer.Node || len(a.Volumes) == 0 {
		return fmt.Errorf("staging needs a distinct replica")
	}
	for _, volume := range a.Volumes {
		if !slices.Contains(volume.Replicas, replica.Node) {
			return fmt.Errorf("not a replica of the closure")
		}
	}
	return v.need(from, to)
}

// partners (r15 4d-2) admits what A and B tell each other about their one order:
// only between the installed two, on a READY session that negotiated it.
func (v view) partners(a, b record.Launch) error {
	switch {
	case !v.session.order:
		return fmt.Errorf("the one order is not negotiated on this session")
	case !v.session.ready:
		return fmt.Errorf("session not READY")
	case a != v.auth.authority.Sequencer || b != v.auth.authority.OwnerPartner:
		return fmt.Errorf("not between the installed sequencer and its owner partner")
	}
	return nil
}

// starts (r15 6d) admits what A and any other node tell each other about the starts of a recovery. The
// sessions are only between nodes of the authority.
func (v view) starts(a record.Launch) error {
	switch {
	case !v.session.order:
		return fmt.Errorf("the one order is not negotiated on this session")
	case !v.session.ready:
		return fmt.Errorf("session not READY")
	case a != v.auth.authority.Sequencer:
		return fmt.Errorf("not to or from the installed sequencer")
	}
	return nil
}

// phaseGrant (r15 4d-2) admits a grant of the transaction engine from A to its
// origin, or to B as the memory of A's own; A's other role needs no message.
func (v view) phaseGrant(h record.TxnSlot) error {
	if !v.session.order {
		return fmt.Errorf("phase grants are not negotiated on this session")
	}
	to := Origin
	if h.OriginLaunch == v.auth.authority.Sequencer {
		to = Memory
	}
	if err := v.need(Sequencer, to); err != nil {
		return err
	}
	if hash, err := record.NormalAuthorityHash(h.Authority); err != nil || hash != v.auth.hash || h.Recipient != memoryFor(v.auth, h.OriginLaunch) || to == Origin && h.OriginLaunch != v.receiver || to == Memory && h.Recipient != v.receiver {
		return fmt.Errorf("phase grant authority, origin or memory differs")
	}
	return nil
}

// earlierDataChecked (9d5, 6a) is a node's word about its own disk, to the
// installed sequencer only. It follows the sender's READY, before the
// sequencer's may have come back, so it needs none. It lets the sequencer grant;
// the header check above binds it to this launch, session and authority.
func (v view) earlierDataChecked() error {
	if v.receiver != v.auth.authority.Sequencer {
		return fmt.Errorf("a check for earlier data goes only to the installed sequencer")
	}
	return nil
}

// formationVote (W1, z45): votes pass only on a lifetime with formation
// configured (AdmitFormationVotes). PREPARED goes only to the installed
// sequencer, from any admitted launch other than it (the header check above
// binds the sender to the authenticated session and launch; whether the
// sender is a member of the manifest is the formation code's check), and
// COMMITTED only from the installed sequencer. No READY is needed: a vote is
// no stream message and grants nothing by itself; the formation code decides
// what a set of votes proves.
func (v view) formationVote(p record.FormationVote) error {
	if !v.formation {
		return fmt.Errorf("formation votes not admitted on this lifetime")
	}
	seq := v.auth.authority.Sequencer
	if p.Phase == record.FormationPrepared && v.receiver == seq || p.Phase == record.FormationCommitted && v.sender == seq {
		return nil
	}
	return fmt.Errorf("formation vote not between a member and the installed sequencer")
}

// snapshotPair admits the snapshot barrier's exchange (task bb5) only between
// the installed A and B, on a READY session and with the gate configured.
func (v view) snapshotPair(a, b record.Launch) error {
	switch {
	case !v.snapshots:
		return fmt.Errorf("snapshot records not admitted on this lifetime")
	case !v.session.ready:
		return fmt.Errorf("session not READY")
	case a != v.auth.authority.Sequencer || b != v.auth.authority.OwnerPartner:
		return fmt.Errorf("snapshot records not between the installed sequencer and its owner partner")
	}
	return nil
}

// need requires READY and the declared sender/receiver roles. The sequencer
// role is additionally bound to the installed sequencer launch.
func (v view) need(sender, receiver Role) error {
	if !v.session.ready {
		return fmt.Errorf("session not READY")
	}
	if v.senderRoles&sender == 0 || v.receiverRoles&receiver == 0 {
		return fmt.Errorf("roles not declared for this message")
	}
	seq := v.auth.authority.Sequencer
	if sender == Sequencer && v.sender != seq || receiver == Sequencer && v.receiver != seq {
		return fmt.Errorf("not the installed sequencer")
	}
	return nil
}

// toMemory requires the receiver to be the designated memory recipient of the
// sending origin: A for O!=A, B for O=A. Self-counting is impossible.
func (v view) toMemory() error {
	if err := v.need(Origin, Memory); err != nil {
		return err
	}
	if v.receiver != memoryFor(v.auth, v.sender) {
		return fmt.Errorf("receiver is not the designated memory recipient")
	}
	return nil
}

// record decodes one HFSNREC body and checks its history is this cluster's.
// A fresh record must be created by the sending launch itself, on a stream of
// an installed volume history.
func (v view) record(f transport.Frame, fresh bool) (record.NormalRecord, error) {
	r, err := record.DecodeNormal(f.Body)
	if err != nil {
		return r, err
	}
	if r.Stream.Cluster != v.auth.authority.Cluster {
		return r, fmt.Errorf("record outside installed authority")
	}
	if !fresh {
		return r, nil
	}
	if r.Creator != v.sender {
		return r, fmt.Errorf("fresh record not created by the sender")
	}
	return r, v.installedStream(r.Stream)
}

// installedStream requires a fresh claim to name exactly one installed volume
// history (EM23, SEC02): a claimed higher or lower epoch, another generation
// or configuration, or a foreign volume never passes. Historical forwarding
// is exempt: it carries earlier histories and proves no freshness.
func (v view) installedStream(s record.OriginStream) error {
	if s.Cluster != v.auth.authority.Cluster {
		return fmt.Errorf("stream outside installed authority")
	}
	for _, vol := range v.auth.authority.Volumes {
		if s.Volume == vol.Volume && s.Generation == vol.Generation && s.Configuration == vol.Configuration && s.Epoch == vol.Epoch {
			return nil
		}
	}
	return fmt.Errorf("stream history differs from the installed authority")
}

// data separates historical forwarding (bulk) from fresh live proposals.
func (v view) data(f transport.Frame) error {
	if f.Class == transport.Bulk {
		return v.historical(f)
	}
	if f.Class != transport.Live {
		return fmt.Errorf("DATA class")
	}
	r, err := v.record(f, true)
	if err != nil {
		return err
	}
	switch p := r.Payload.(type) {
	case record.NormalGrant:
		if err := v.need(Sequencer, Origin); err != nil {
			return err
		}
		if h, err := record.NormalAuthorityHash(p.Authority); err != nil || h != v.auth.hash || p.OriginLaunch != v.receiver {
			return fmt.Errorf("grant authority or origin differs")
		}
		return nil
	case record.SlotSelection:
		return v.need(Sequencer, Origin)
	case record.MemoryAcceptance:
		return v.acceptance(r)
	case record.NormalBarrier:
		if p.Origin != r.Stream || !p.MatchesClientBarrier(v.auth.hash, v.sender, v.receiver) {
			return fmt.Errorf("client barrier differs from stream, cut or installed authority")
		}
		return v.barrierOrigin(r.Stream)
	case record.OriginOpen, record.OriginSeal, record.OriginChoice, record.OriginFragment, record.NormalResult:
		return v.toMemory()
	}
	if h, ok := record.PhaseGrant(r.Payload); ok {
		return v.phaseGrant(h)
	}
	return fmt.Errorf("record kind is not live normal-path traffic")
}

// historical admits a forwarder in S relaying exact creator bytes whose
// creator node is in S. It is allowed before READY; it never proves freshness.
func (v view) historical(f transport.Frame) error {
	// Every admitted launch may forward and snapshot admitted the sender, so
	// before READY nothing more is required.
	if v.session.ready && v.senderRoles&Forwarder == 0 {
		return fmt.Errorf("forwarder role not declared")
	}
	r, err := v.record(f, false)
	if err != nil {
		return err
	}
	for _, n := range v.auth.authority.Admitted {
		if n == r.Creator.Node {
			return nil
		}
	}
	return fmt.Errorf("historical creator outside S")
}

// acceptance is a fresh M -> O receipt for that origin's own stream.
func (v view) acceptance(r record.NormalRecord) error {
	p, ok := r.Payload.(record.MemoryAcceptance)
	if !ok {
		return fmt.Errorf("ACCEPTED without a memory acceptance")
	}
	if err := v.need(Memory, Origin); err != nil {
		return err
	}
	if p.Recipient != v.sender || p.Origin.Origin != v.receiver.Node || memoryFor(v.auth, v.receiver) != v.sender {
		return fmt.Errorf("acceptance recipient is not the designated memory")
	}
	return nil
}

// controlClass is the class fixed by control kind (Transport.md R01 addendum).
// The transport codec enforces it too; Check does not rely on the caller.
func controlClass(p any) transport.Class {
	switch p.(type) {
	case record.StageRequest, record.StageChunk:
		return transport.Bulk
	case record.SessionManifest, record.SessionReady, record.Durable, record.Published, record.FormationVote, record.EarlierDataChecked:
		return transport.Control
	}
	return transport.Live
}
