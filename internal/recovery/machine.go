package recovery

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Hints are the two peer hints verified in STARTING. They only narrow whom
// EXCLUDING waits for; they are never authority.
type Hints struct {
	// Candidate is the control-root installed-authority candidate (a).
	Candidate *record.NormalAuthority
	// Pointer is the etcd activation pointer (b), read once.
	Pointer *Pointer
}

// Pointer is the etcd activation-authorization registration: the current
// closure-authority hash and the activated vector's sequencer and partner.
type Pointer struct {
	Authority          record.Hash
	Sequencer, Partner record.UUID
}

// LocalFacts are exclusion facts 2 (local cache domains) and 3 (non-local
// client domains), positively proven, with the successor's boot identity.
type LocalFacts struct {
	Boot       record.UUID
	LocalCache segment.LocalCacheProof
	Clients    segment.ClientProof
}

// Excluder proves positive exclusion. Revoke opens recovery-only sessions to
// the nodes and returns the exact launches that confirmed revocation of the
// old lifetimes; an unreachable node is simply absent. Local returns ok=false
// while facts 2 and 3 cannot be proven (a busy mount is waited for, never
// forced). A deadline or silence is never exclusion.
type Excluder interface {
	Revoke(ctx context.Context, nodes []record.UUID) ([]record.Launch, error)
	Local(ctx context.Context) (LocalFacts, bool, error)
}

// Discovered is the authority verified from A over the EXCLUDING session.
// Reachable is false when etcd or A could not be asked; Continuous is A's
// statement that its incarnation and ledger are unbroken. Pointer is the etcd
// pointer read again here when it was missing in STARTING.
type Discovered struct {
	Authority  record.NormalAuthority
	Pointer    *Pointer
	Reachable  bool
	Continuous bool
}

// Discovery verifies the current authority (G-06); it is asked once per
// DISCOVERING pass, never per I/O.
type Discovery interface {
	Discover(ctx context.Context) (Discovered, error)
}

// Disk is the successor's own origin streams. Scan is read-only. Release
// moves a sealed torn tail to the torn-evidence tree (segment.
// ReleaseOriginTornTail). Append syncs one frame at the next position;
// appending identical bytes at an existing position is a no-op.
type Disk interface {
	Scan(ctx context.Context, stream record.OriginStream) (Scan, error)
	Release(ctx context.Context, stream record.OriginStream, sealed record.TornTail) error
	Append(ctx context.Context, stream record.OriginStream, frame []byte) (record.NormalRef, error)
}

// Sealed is A's answer to one submission over the recovery-only session:
// either a hold, or A's exact seal frame and whether it is durable at A.
type Sealed struct {
	Hold    Hold
	Reason  string
	Seal    []byte
	Durable bool
	Resend  []record.NormalRef
	// Grant is A's exact frame of the one unresolved grant that Old's disk never had, or
	// nil. The Machine stages it and declines it (Takeover part 2, stage-then-DECLINE).
	Grant []byte
}

// Sequencer carries submissions to A, which runs Reconcile against its ledger,
// appends and syncs the seal, installs the successor (Install) and answers.
type Sequencer interface {
	Reconcile(ctx context.Context, s Submission) (Sealed, error)
}

// Frontend registers the successor's fresh frontend/cache domain generation
// with A's barrier set.
type Frontend interface {
	Register(ctx context.Context, successor record.Launch) error
}

// Store persists each phase's intent before its side effects.
type Store interface {
	Intent(ctx context.Context, closure record.UUID, phase Phase) error
}

// Config binds one restart Machine to one closure of the restarting node.
// Previous is the immediate predecessor lifetime from the lifetime store;
// Streams are this node's origin streams for the closure's volumes; Admitted
// is S from the loaded registry (the wait set without hints).
type Config struct {
	Cluster, Closure    record.UUID
	Previous, Successor record.Launch
	// PriorOrder, if supplied, ranks every earlier local launch from one
	// through Previous, oldest first. A journal position orders only its stream.
	PriorOrder map[record.Launch]int
	Attempt    record.UUID
	Streams    []record.OriginStream
	// ListStreams replaces Streams when inventory requires the old disk.
	// Call it at each LOCAL_VERIFY, after exclusion, never at construction.
	ListStreams func(context.Context) ([]record.OriginStream, error)
	// SaveExclusion, when set, durably records the current canonical
	// attestation before each LOCAL_VERIFY inventory or scan. A retry
	// supplies the same bytes. New confirmations can change the hash.
	SaveExclusion func(context.Context, record.Hash, []byte) error
	// SaveReportIntent replaces Store.Intent for RECONCILING on ordered
	// starts. Check the entire original submission plan on every retry.
	SaveReportIntent func(context.Context, ReportIntent) error
	// SyncReports makes the inspected origins durable on every pass
	// after saving the report intent and before submitting any group.
	SyncReports func(context.Context, []ReportPrefix) error
	// SaveInstallPlan checks and saves the planned frames on every
	// INSTALLING pass. Store.Intent must still allow installation.
	SaveInstallPlan func(context.Context, InstallPlan) error
	Admitted        []record.UUID
	Hints           Hints
	Observed        func() record.Time
	Excluder        Excluder
	Discovery       Discovery
	Disk            Disk
	Sequencer       Sequencer
	Frontend        Frontend
	Store           Store
}

// Machine is the restart state machine of one closure. It is a pure,
// single-caller event machine: Step advances at most one phase. It is not
// safe for concurrent use.
type Machine struct {
	cfg           Config
	status        Status
	revoked       map[record.UUID]record.Launch
	local         LocalFacts
	attestation   []byte
	exclusion     record.Hash
	inventoryHash *record.Hash // candidate as verified at STARTING
	scans         []Scan
	authority     record.NormalAuthority
	hash          record.Hash
	scope         Scope
	reports       map[record.Launch][]Report
	seals         []sealed
	resend        []Frame
	declined      map[record.OriginStream][][]byte
	coverage      []record.SourceCoverage
	intended      map[Phase]bool
}

type sealed struct {
	ref        record.NormalRef
	unresolved map[record.NormalRef]Frame
	unstaged   []byte // Sealed.Grant; its fragment is still to be written
	raw        []byte
	payload    record.LifetimeSeal
}

// New validates the configuration. The machine starts in STARTING.
func New(c Config) (*Machine, error) {
	if c.Excluder == nil || c.Discovery == nil || c.Disk == nil || c.Sequencer == nil || c.Frontend == nil || c.Store == nil || c.Observed == nil {
		return nil, errors.New("recovery: incomplete configuration")
	}
	if !c.Cluster.Valid() || !c.Closure.Valid() || !c.Attempt.Valid() || (len(c.Streams) == 0 && c.ListStreams == nil) {
		return nil, errors.New("recovery: missing cluster, closure, attempt or streams")
	}
	if c.Previous.Node != c.Successor.Node || c.Previous == c.Successor || !c.Previous.Incarnation.Valid() || !c.Successor.Incarnation.Valid() {
		return nil, errors.New("recovery: successor must be a new incarnation of the previous lifetime's node")
	}
	if c.SaveInstallPlan != nil && c.SaveReportIntent == nil {
		return nil, errors.New("recovery: installation plan requires report intent")
	}
	if c.SyncReports != nil && c.SaveReportIntent == nil {
		return nil, errors.New("recovery: report sync requires report intent")
	}
	if c.SaveReportIntent != nil && (c.PriorOrder == nil || c.ListStreams == nil || c.SaveExclusion == nil || c.Hints.Candidate == nil) {
		return nil, errors.New("recovery: report intent requires ordered launch, candidate, proof and deferred inventory")
	}
	if c.PriorOrder != nil {
		if !c.validPriorOrder() {
			return nil, errors.New("recovery: incomplete or inconsistent launch order")
		}
		c.PriorOrder = maps.Clone(c.PriorOrder)
	}
	if c.ListStreams != nil && c.Streams != nil {
		return nil, errors.New("recovery: ambiguous stream inventory")
	}
	for _, s := range c.Streams {
		if s.Origin != c.Successor.Node || s.Cluster != c.Cluster {
			return nil, fmt.Errorf("recovery: stream %v is not this node's", s)
		}
	}
	return &Machine{cfg: c, status: Status{Closure: c.Closure, Phase: Starting}, revoked: map[record.UUID]record.Launch{}, intended: map[Phase]bool{}}, nil
}

func (c Config) validPriorOrder() bool {
	n := len(c.PriorOrder)
	if n == 0 || n > 4095 || c.PriorOrder[c.Previous] != n {
		return false
	}
	seen := make([]bool, n+1)
	for l, rank := range c.PriorOrder {
		if l.Node != c.Successor.Node || l == c.Successor || !l.Incarnation.Valid() || rank < 1 || rank > n || seen[rank] {
			return false
		}
		seen[rank] = true
	}
	return true
}

// Status returns the closure's current restart status.
func (m *Machine) Status() Status { return m.status }

// Step advances the machine by at most one phase. A hold is reported in the
// status, not as an error; an error is a local failure and changes nothing.
func (m *Machine) Step(ctx context.Context) (Status, error) {
	if err := ctx.Err(); err != nil {
		return m.status, err
	}
	if m.status.Hold == Quarantined || m.status.Hold == NeedsOperator {
		return m.status, nil
	}
	var err error
	switch m.status.Phase {
	case Starting:
		err = m.start(ctx)
	case Excluding:
		err = m.exclude(ctx)
	case LocalVerify:
		err = m.verify(ctx)
	case Discovering:
		err = m.discover(ctx)
	case Reconciling:
		err = m.reconcile(ctx)
	case Installing:
		err = m.install(ctx)
	}
	return m.status, err
}

// Run steps until SERVING, a hold, or an error.
func (m *Machine) Run(ctx context.Context) (Status, error) {
	for {
		before := m.status
		s, err := m.Step(ctx)
		if err != nil || s.Phase == Serving || s.Hold != Running || s == before {
			return s, err
		}
	}
}

// Resend returns the exact fragment and COMMIT frames of every pending grant
// (boundary class pending), which the origin runtime resends to M over the
// successor's session after SERVING. Nothing is re-executed.
func (m *Machine) Resend() [][]byte {
	out := make([][]byte, 0, len(m.resend))
	for _, f := range m.resend {
		out = append(out, slices.Clone(f.Raw))
	}
	return out
}

// Coverage returns the successor's durable coverage of every continued
// stream after INSTALLING, for A's barrier coverage seed.
func (m *Machine) Coverage() []record.SourceCoverage { return slices.Clone(m.coverage) }

// Seals returns the exact seal frames A returned for this attempt.
func (m *Machine) Seals() [][]byte {
	out := make([][]byte, 0, len(m.seals))
	for _, s := range m.seals {
		out = append(out, slices.Clone(s.raw))
	}
	return out
}

func (m *Machine) advance(p Phase) {
	m.status.Phase, m.status.Hold, m.status.Reason = p, Running, ""
	m.status.RecoveryReady = p >= Discovering
}

func (m *Machine) hold(h Hold, reason string) {
	m.status.Hold, m.status.Reason = h, reason
}

// intent persists the intent of a phase once, before its first side effect.
func (m *Machine) intent(ctx context.Context, p Phase) error {
	if m.intended[p] {
		return nil
	}
	if err := m.cfg.Store.Intent(ctx, m.cfg.Closure, p); err != nil {
		return fmt.Errorf("recovery: persist %v intent: %w", p, err)
	}
	m.intended[p] = true
	return nil
}
