package receiver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// DefaultInterval is the batching interval: at most one checkpoint per foreign
// stream per interval. A pending checkpoint is written by the first Flush after
// the interval has elapsed.
const DefaultInterval = time.Second

// ErrRejected marks a frame refused before any state change: unknown stream,
// receiver outside R(v), origin or forwarder outside S, or bad bytes.
var ErrRejected = errors.New("receiver: frame rejected")

// ErrReleased marks a frame below the base of a trimmed copy. The copy held it
// and let it go, so it can no longer be compared, and nothing changed. A sender
// that does not know this replica's checkpoint yet sends such frames.
var ErrReleased = errors.New("receiver: frame below the base of a trimmed copy")

// Action is the receiver's verdict for one arriving frame (D5).
type Action uint8

const (
	// Appended: n = t+1, the frame and its directory are synced in the copy.
	Appended Action = iota + 1
	// Duplicate: n <= t with identical bytes; nothing changed.
	Duplicate
	// Hole: n > t+1; nothing stored, the reply asks for HoleAt.
	Hole
	// Conflict: n <= t with different bytes, or ingest already stopped by one.
	Conflict
	// Blocked: the copy is at its storage cap, or Config.Room has no room for the frame;
	// ingest stops without skipping.
	Blocked
	// Progress: a need reply that carries only the current checkpoint.
	Progress
)

// State is the per-stream receiver state reported as lag.
type State uint8

const (
	StateOK State = iota + 1
	StateHole
	StateConflict
	StateLost
	StateCapped
	StateFailed
)

// Config binds one receiver r for one volume v under an installed authority.
// Own is r's own origin stream for v (opened by the caller with OwnLimits);
// the caller serializes every other append to it with this receiver.
type Config struct {
	Backend    segment.Backend
	Self       record.Launch
	Authority  record.NormalAuthority
	Volume     record.UUID
	Own        *segment.OriginSource
	OwnStream  record.OriginStream
	OwnLimits  segment.OriginLimits
	CopyLimits segment.OriginLimits
	// Earlier are the own streams of r's earlier launches, when each launch
	// writes another one. Open only reads their checkpoints (earlier.go).
	Earlier []*segment.OriginSource
	// EarlierUnknown: not every such stream could be read, so what r confirmed is
	// not known in full, and no copy's cut end is set aside (cut.go).
	EarlierUnknown bool
	// Covered returns the last frame of a stream that this node's closure checkpoint
	// covers, nil if it covers none. While it fails no cut end is set aside. A nil Covered
	// means that this node has no closure checkpoints (cut.go).
	Covered func(context.Context, record.OriginStream) (*record.NormalRef, error)
	// CheckpointLoan lets checkpoints use a part of the whole own stream when
	// the budget of an instance is used up (budget.go). Off by default.
	CheckpointLoan bool
	// Opens has a flush open Own if this launch wrote nothing there, though no copy has a checkpoint to write. A node that has no copy
	// of anything yet has a frame then that a takeover can name (C2).
	Opens bool
	// Permitted is asked before each frame that r appends to Own, and before a resync install
	// changes the copies; nil means always. It must not call r.
	Permitted func() bool
	// Wrote, if set, gets each frame that r appended to Own, once it is synced. It must not
	// call r, nor wait.
	Wrote func(ref record.NormalRef, frame []byte)
	// MayInstall is asked beside Permitted before a resync install changes the first copy, and at
	// no other place; nil means always. The node says no once it installs another authority: no
	// promise needs to come before that. It is asked under the locks of r and must not call r.
	MayInstall func() bool
	// OwnRoom is asked before each checkpoint; nil means always. awaited: a trim waits for it
	// (keep.go). One without room stays pending as CHECKPOINT_BLOCKED, and the pass goes on to
	// the others. It must not call r.
	OwnRoom func(awaited bool) bool
	// Room is asked before a new frame of size bytes goes into a copy; nil means always.
	// It is asked first with Ordinary; after a no again for a frame that a trim may wait for.
	// Without room the frame is not taken (Blocked), and nothing is written or lost: its
	// creator still owes it. It must not call r.
	Room func(size int, frame CopyFrame) bool
	// Pinned is asked before a new frame of size bytes goes into the copy of s, with the copy
	// as it is; nil means never. true: the frame is not taken (Blocked), as without room, and
	// nothing is written, capped or lost: its creator still owes it. It is not asked for a
	// frame that the copy has. It must not call r. Only a node with runs sets it
	// (normalnode, run_partner_pin.go: the bound of B's pin of its copy of A's stream).
	Pinned func(s record.OriginStream, src *segment.OriginSource, size int) bool
	// Cuts reports r's selected, backing-installed and backing-durable cuts
	// for a checkpoint of s; nil means all unknown.
	Cuts     func(record.OriginStream) (selected, installed, checkpoint *record.SelectedRef)
	Interval time.Duration
	Now      func() time.Time
	// Readback is what is known of the installed checkpoint on Backend, shared with the other
	// readers of that disk (InstalledCutsWithin); nil: r has one of its own.
	Readback *InstalledReadback
	// Mends: the caller repairs an installed checkpoint that does not read (MendInstalled, or a
	// resync to a later one). Open goes on without it then, and nothing rests on it (mend.go).
	// Off: Open refuses.
	Mends bool
}

// Reply is the PROGRESS content for one stream: the current copy length, the
// first missing sequence on a hole, and r's latest durable checkpoint frame
// (nil when r has none yet). A sender resumes at the checkpoint's Through+1.
type Reply struct {
	Stream     record.OriginStream
	Action     Action
	Through    uint64
	HoleAt     uint64
	Checkpoint []byte
}

// Status is the receiver side of the per-(r, s) lag vector.
type Status struct {
	State                      State
	Through, CheckpointThrough uint64
	HoleAt                     uint64
	// Pending: a checkpoint is due. Blocked: the last attempt was refused by
	// the checkpoint budget (CHECKPOINT_BLOCKED).
	Pending, Blocked bool
	// TrimWaits is the next frame if Config.Room refused it and a trim may wait for it, else
	// Ordinary.
	TrimWaits CopyFrame
}

// checkpointInfo is the latest valid checkpoint for one stream in r's stream.
type checkpointInfo struct {
	data    []byte
	seq     uint64 // in r's own stream; 0: it is in an earlier lifetime's
	through uint64
	last    record.NormalRef
	launch  record.Launch
}

type copyState struct {
	stream     record.OriginStream
	src        *segment.OriginSource
	through    uint64
	last       record.NormalRef
	state      State
	holeAt     uint64
	pending    bool
	zeroDue    bool
	zeroDone   bool
	blocked    bool
	urged      bool // somebody waits for the next checkpoint (Urge)
	lostLaunch bool
	// released is the newest SourceRelease frame seen in the copy.
	released uint64
	// trimWaits: see Status.
	trimWaits CopyFrame
	// gated: the copy's RESYNC anchor belongs to an unpublished install.
	gated bool
	// movedTo is the directory that got the damaged copy, until that is synced (badcopy.go).
	movedTo string
	ck      *checkpointInfo
	// highest is the last frame of the highest checkpoint that any launch of r wrote, or each
	// different one if there are several; ck can be a lower one since a loss. closure is what the closure checkpoint covers, if it was
	// asked. missing are those that the open copy does not have, held the cut frame behind
	// its end that waits for them (lost.go).
	highest []record.NormalRef
	closure []record.NormalRef
	// coveredAsked: the open asked Config.Covered about this copy; coveredErr is its answer's error.
	coveredAsked bool
	coveredErr   error
	missing      []record.NormalRef
	held         *record.TornTail
	lastWrite    time.Time
	err          error
}

// Receiver ingests exact foreign frames into replica-v3/ copies and keeps
// their durable checkpoints in r's own stream. It is safe for concurrent use.
type Receiver struct {
	mu sync.Mutex
	// turns is held for reading by a turn of FlushIn, and by an install before it takes mu
	// (lockInstall).
	turns sync.RWMutex
	// resyncMu serializes the resync transition (resync.go); install also
	// takes mu while it changes copies.
	resyncMu    sync.Mutex
	pendingRoot *pendingInstall // guarded by resyncMu, from publication until adoption
	installed   *installedRoot
	broken      error // why the installed checkpoint does not read (mend.go); written under both locks
	cfg         Config
	copies      replicaBackend
	vol         record.NormalVolume
	streams     map[record.OriginStream]*copyState
	// departed: streams whose origin left S but whose latest checkpoint is
	// still in r's own stream, or in one of an earlier launch (keep.go).
	departed  map[record.OriginStream]*copyState
	ownCursor *segment.OriginCursor
	ownNext   uint64
	budget    checkpointUse         // of each own instance (budget.go)
	used      map[int]checkpointUse // the checkpoints in each own instance
	strays    []string
	aside     []SetAside
	kept      []KeptAside
	noted     map[record.OriginStream]bool // the note of a loss is durable (lostnote.go)
	doubt     bool                         // see NoteDoubt
}

// Open re-derives every copy and checkpoint from durable state alone: it
// scans r's own stream, verifies every copy of v in full, and compares them.
func Open(ctx context.Context, cfg Config) (*Receiver, error) {
	vol, err := checkConfig(&cfg)
	if err != nil {
		return nil, err
	}
	r := &Receiver{cfg: cfg, copies: replicaBackend{cfg.Backend}, vol: vol, streams: map[record.OriginStream]*copyState{}, departed: map[record.OriginStream]*copyState{}, noted: map[record.OriginStream]bool{}, ownNext: 1, budget: checkpointBudget(cfg.OwnLimits)}
	if r.ownCursor, err = cfg.Own.Cursor(ctx, nil); err != nil {
		return nil, err
	}
	if err := r.scanOwn(ctx); err != nil {
		return nil, err
	}
	if err := r.scanEarlier(ctx); err != nil {
		return nil, err
	}
	if err := r.openInstalled(ctx); err != nil {
		return nil, err
	}
	found, err := r.discover(ctx)
	if err != nil {
		return nil, err
	}
	for s := range r.streams {
		found = append(found, s)
	}
	// A copy that fails to open or verify blocks only that copy: load keeps
	// the error in the stream's state (StateFailed) and Open continues.
	for _, s := range found {
		_, _ = r.load(ctx, s)
	}
	copies := make([]record.OriginStream, 0, len(r.streams))
	for s := range r.streams {
		copies = append(copies, s)
	}
	cfg.Own.ExpectCopies(copies)
	return r, nil
}

func checkConfig(cfg *Config) (record.NormalVolume, error) {
	if cfg.Backend == nil || cfg.Own == nil {
		return record.NormalVolume{}, fmt.Errorf("receiver: backend and own stream required")
	}
	if cfg.Interval == 0 {
		cfg.Interval = DefaultInterval
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Readback == nil {
		cfg.Readback = &InstalledReadback{Now: cfg.Now}
	}
	for _, v := range cfg.Authority.Volumes {
		if v.Volume != cfg.Volume {
			continue
		}
		own := cfg.OwnStream
		if !slices.Contains(v.Replicas, cfg.Self.Node) || own.Origin != cfg.Self.Node || !inVolume(cfg.Authority, v, own) {
			return v, fmt.Errorf("receiver: self or own stream outside R(v)")
		}
		return v, nil
	}
	return record.NormalVolume{}, fmt.Errorf("receiver: volume not in installed authority")
}

func inVolume(a record.NormalAuthority, v record.NormalVolume, s record.OriginStream) bool {
	return s.Cluster == a.Cluster && s.Volume == v.Volume && s.Generation == v.Generation && s.Configuration == v.Configuration && s.Epoch == v.Epoch
}

// authorize is the protocol check before append: s belongs to v's history
// under the installed authority, its origin and the forwarder are in S, and s
// is not r's own stream.
func (r *Receiver) authorize(forwarder record.UUID, s record.OriginStream) error {
	a := r.cfg.Authority
	if !inVolume(a, r.vol, s) || s.Origin == r.cfg.Self.Node || !slices.Contains(a.Admitted, s.Origin) || !slices.Contains(a.Admitted, forwarder) {
		return ErrRejected
	}
	return nil
}

// discover lists every copy of v already on disk.
func (r *Receiver) discover(ctx context.Context) ([]record.OriginStream, error) {
	base := record.OriginStream{Cluster: r.cfg.Authority.Cluster, Volume: r.vol.Volume, Generation: r.vol.Generation, Configuration: r.vol.Configuration, Epoch: r.vol.Epoch}
	dir := volumeDirectory(base)
	origins, err := listNames(ctx, r.cfg.Backend, dir)
	if err != nil {
		return nil, err
	}
	var out []record.OriginStream
	for _, o := range origins {
		journals, err := listNames(ctx, r.cfg.Backend, dir+"/"+o)
		if err != nil {
			r.strays = append(r.strays, dir+"/"+o)
			r.copiesUnlisted(ctx, dir+"/"+o)
			continue
		}
		for _, j := range journals {
			s, err := parseStream(base, o, j)
			if err != nil || replicaDirectory(s) != dir+"/"+o+"/"+j {
				r.strays = append(r.strays, dir+"/"+o+"/"+j)
				continue
			}
			// A copy of an origin no longer in S stays on disk untouched.
			if r.authorize(r.cfg.Self.Node, s) == nil {
				out = append(out, s)
			}
		}
	}
	return out, nil
}

func parseStream(base record.OriginStream, origin, journal string) (record.OriginStream, error) {
	o, err := parseUUID(origin)
	if err != nil {
		return base, err
	}
	j, err := parseUUID(journal)
	base.Origin, base.Journal = o, j
	return base, err
}

// load opens (creating if needed) and verifies the copy of s, then derives its
// state against the latest checkpoint. It is idempotent per stream.
func (r *Receiver) load(ctx context.Context, s record.OriginStream) (*copyState, error) {
	c := r.state(s)
	if c.src != nil || c.err != nil {
		return c, c.err
	}
	if c.movedTo != "" {
		if err := r.beginAgain(ctx, c); err != nil {
			return c, err // the next load tries again
		}
	} else if err := mkdirAll(ctx, r.cfg.Backend, replicaDirectory(s)); err != nil {
		c.state, c.err = StateFailed, err
		return c, err
	}
	src, err := r.openCopy(ctx, c)
	if err != nil {
		c.state, c.err = StateFailed, err
		r.noteDamaged(ctx, c, err)
		return c, err
	}
	c.src = src
	if err := r.reconcile(ctx, c); err != nil {
		c.state, c.err = StateFailed, err
		r.noteDamaged(ctx, c, err)
		return c, err
	}
	if err := r.noteOpened(ctx, c); err != nil {
		return c, err
	}
	q, err := listNames(ctx, r.cfg.Backend, quarantineRoot+"/"+streamSuffix(s))
	if err != nil {
		c.state, c.err = StateFailed, err
		return c, err
	}
	if len(q) > 0 {
		c.state = StateConflict
	}
	return c, nil
}

func (r *Receiver) state(s record.OriginStream) *copyState {
	c := r.streams[s]
	if c == nil {
		c = &copyState{stream: s, state: StateOK}
		r.streams[s] = c
	}
	return c
}

// reconcile derives through/last from the verified copy and compares it with
// the latest checkpoint: the verified copy wins over a stale checkpoint, and
// a checkpoint claiming more than the copy holds is LOST coverage, also an earlier
// and higher one than the latest.
func (r *Receiver) reconcile(ctx context.Context, c *copyState) error {
	var after *record.NormalRef
	base, superseded, gated := r.resyncBase(c)
	if gated {
		// Pre-install state until the root pointer names the anchor's
		// checkpoint: no ingest, no coverage, no checkpoint.
		c.gated, c.pending, c.zeroDue = true, false, false
		return nil
	}
	if superseded {
		// The checkpoint names a frame at or below the RESYNC anchor's base:
		// it is replaced by one at the anchored base, never LOST.
		c.pending = true
	} else if c.ck != nil && c.ck.through > base {
		if _, err := c.src.Read(ctx, c.ck.last); err == nil {
			after, c.through, c.last = &c.ck.last, c.ck.through, c.ck.last
		}
	} else if c.ck != nil && c.ck.through == 0 && c.ck.launch == r.cfg.Self {
		c.zeroDone = true
	}
	c.lacks(ctx, base)
	advanced, err := r.scanCopy(ctx, c, after)
	if err != nil {
		return err
	}
	switch {
	case superseded:
		// Writable only once the exact ref at through is known.
		c.pending = c.last.Sequence == c.through
	case c.ck != nil && slices.Contains(c.missing, c.ck.last):
		c.lostLaunch = c.ck.launch == r.cfg.Self
		c.pending = !c.lostLaunch
	case c.ck == nil:
		c.pending, c.zeroDue = c.through > 0, c.through == 0
	case c.ck.launch != r.cfg.Self:
		// One re-assertion per new launch after re-verification.
		c.pending = true
	default:
		c.pending = advanced
	}
	return nil
}

// resyncBase starts a copy whose authoritative anchor is a RESYNC anchor at
// its anchored base First-1, with the exact ref at First-1 taken from the
// manifest the root pointer names when its cut for the stream is exactly
// the base. It reports whether the latest checkpoint lies at or below that
// base and is not exactly the base ref (superseded). RELEASE anchors keep
// the R15 rules (RC20 adds their base awareness).
//
// gated: the anchor belongs to an install whose root pointer is not
// published, because no pointer exists or the pointer's manifest does not
// cover the anchor's base (an anchor of an older installed checkpoint is
// covered: checkpoints only advance). The copy then reports its pre-install
// Through: the end of its lower runs or of the segment below the anchor.
func (r *Receiver) resyncBase(c *copyState) (uint64, bool, bool) {
	anchors := c.src.Anchors()
	if len(anchors) == 0 || anchors[len(anchors)-1].Basis != segment.AnchorResync {
		return 0, false, false
	}
	top := anchors[len(anchors)-1]
	base := top.First - 1
	sc, covered := record.SourceCut{}, false
	if root := r.installed; root != nil {
		sc, covered = root.cuts[c.stream]
		covered = covered && sc.Through >= base
	}
	if !covered && !r.wasPublished(top) {
		c.through, c.last = preInstallThrough(anchors, c.src.LowerInstances()), record.NormalRef{}
		return base, false, true
	}
	c.through, c.last = base, record.NormalRef{}
	if sc.Through == base && sc.Last != nil {
		c.last = *sc.Last
	}
	if c.ck == nil || c.ck.through > base {
		return base, false, false
	}
	return base, c.ck.through != base || c.ck.last != c.last || c.last.Sequence != base, false
}

// preInstallThrough is the last retained sequence below the authoritative
// anchor: the end of the highest lower run, or of the anchored base below it.
func preInstallThrough(anchors []segment.OriginAnchor, lower []segment.OriginInstance) uint64 {
	var t uint64
	for _, a := range anchors[:len(anchors)-1] {
		t = max(t, a.First-1)
	}
	for _, in := range lower {
		t = max(t, in.Last)
	}
	return t
}

// scanCopy walks the copy after the given exact ref and reports whether any
// non-checkpoint frame lies past it.
func (r *Receiver) scanCopy(ctx context.Context, c *copyState, after *record.NormalRef) (bool, error) {
	cur, err := c.src.Cursor(ctx, after)
	if err != nil {
		return false, err
	}
	advanced := false
	for {
		_, ref, err := cur.Next(ctx)
		if errors.Is(err, io.EOF) {
			return advanced, nil
		}
		if err != nil {
			return false, err
		}
		c.advance(ref)
		advanced = advanced || ref.Kind != record.NormalFrontierKind
	}
}

// Strays lists entries under v's copy tree that name no stream copy. They are
// left untouched and block nothing; repairing them belongs to R17/R18.
func (r *Receiver) Strays() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.strays)
}
