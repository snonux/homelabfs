package fsservice

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/storage"
)

// TransactionRecovery is what a successor starts from. Images are the
// snapshots the first of Evidence.Predecessors was installed over; only their
// positions are checked, so choosing the right ones is the caller's duty. With
// Evidence.Start they are the images that were Offered when its checkpoint was proven, or
// those of TransactionPrefix.StartInside for a start inside an authority, and the checkpoint
// has their digests. Limits and MaxBytes are those of the view.
//
// Retain makes the copies in Evidence.Equivalents durable, where a later
// recovery finds them, each completed with what the origin's journal holds
// beyond it. The caller must keep what it is handed, not the sealed copy. It is
// required when there are any: they may exist in one node's RAM only, and the
// successor's history rests on them. It keeps them in the order it gets them,
// each durable before the next, or all as one: the copies come before the
// records of a place, and a place without its copy makes a later recovery wait
// for ever (origintxn.Recovered.Volatile). With Evidence.Start a copy of an
// authority at or below it comes as it was given, not completed: it must never
// replace one that is kept already.
type TransactionRecovery struct {
	Evidence origintxn.RecoverInput
	Images   []storage.Snapshot
	Limits   storage.Limits
	MaxBytes int64
	Retain   func(context.Context, []origintxn.Equivalent) error
	// Accept, if set, looks at the finished history before Retain is asked. Its error ends
	// the recovery with nothing kept. Whatever can still refuse the history belongs here: a
	// record of a place says that a recovery ended there, and one of a recovery that was
	// refused would stand against every later one, also over better evidence.
	Accept func(*TransactionHistory) error
	// Offered contains the 5c base prepared for the immediate successor of the
	// checkpoint's authority. Its position names that authority. Its receipts cover
	// the exact operations projected into that successor's epoch (B1).
	Offered []storage.Snapshot
	// Captured holds the original images of the settled view instead of a
	// base prepared for its successor. It is mutually exclusive with Offered.
	// It may be the view of any authority: what that one planned has the receipts of
	// its publications, and what it began from or finished for an earlier one has those
	// of a replay (origintxn.Effect.PlannedAt).
	Captured []storage.Snapshot
	// WithoutReceipts makes images with a receipt floor at their position: they have no
	// receipt, and TransactionHistory.Used has the operations instead, for the ledger of a
	// view with logicalview.Limits.Ledger. The running view gives its receipts up in the same
	// way (logicalview/floor.go), so images that kept them could be too large for the
	// successor's view. It excludes Offered and Captured, which have receipts.
	WithoutReceipts bool
}

// TransactionHistory is the recovered history of a closure for one successor.
type TransactionHistory struct {
	recovered   *origintxn.Recovered
	authorities map[record.Hash]record.NormalAuthority
	images      []storage.Snapshot
	used        *record.Operations // with WithoutReceipts, else nil
	ends        bool               // a file ends with its last name (endsNameless)
}

// endsNameless is whether the authorities of in say that a file ends with its last name (all_origin_nameless_end). Each replay
// has to do it at the same slot as the view did, or a later write does not fit. So all of them say the same, and so do the
// images of a start; those before the first slot get the mark here (docs/spec/Transactions/22-removed-files.md).
func endsNameless(in TransactionRecovery) (bool, error) {
	on, _ := in.Evidence.Successor.NamelessEnd()
	for _, a := range in.Evidence.Predecessors {
		was, known := a.NamelessEnd()
		if was != on {
			return false, fmt.Errorf("%w: all_origin_nameless_end is %t under one authority and %t under a later one", fsapi.Stale, was, on)
		}
		// One that says nothing at all is of before an authority could say it. Another text is of another build.
		if !known && a.ManifestSHA256 != (record.Hash{}) || a.NamesObjects() != in.Evidence.Successor.NamesObjects() {
			return false, fmt.Errorf("%w: an earlier authority says something of its settings that this build does not know, or that the next one does not say", fsapi.Stale)
		}
	}
	if on && !in.WithoutReceipts {
		return false, fmt.Errorf("%w: files that end with their last name need the table of all operations", fsapi.Unsupported)
	}
	for _, s := range in.Images {
		if s.Image.NamelessEnd != on && (in.Evidence.Start != nil || !on) {
			return false, fmt.Errorf("%w: the images say %t of all_origin_nameless_end, and the authorities %t", fsapi.Stale, s.Image.NamelessEnd, on)
		}
	}
	return on, nil
}

// Used are the operations of all slots of the images, in ascending order, if the images have no
// receipts (TransactionRecovery.WithoutReceipts): the highest of each row where operations have rows (record.Operations).
func (h *TransactionHistory) Used() []fsapi.UUID {
	if h.used == nil {
		return nil
	}
	return h.used.List()
}

// Baseline is what the successor's Order and memory roles bind, see
// origintxn.Recovered.Baseline.
func (h *TransactionHistory) Baseline() record.Hash { return h.recovered.Baseline() }

// Generation is the least Base of the successor's Order.
func (h *TransactionHistory) Generation() uint64 { return h.recovered.Generation() }

// OwnWrites lists the chosen own writes of A that the history has, see
// origintxn.Recovered.OwnWrites: the images have each COMMIT of them.
func (h *TransactionHistory) OwnWrites() []origintxn.OwnWrite { return h.recovered.OwnWrites() }

// OthersWrites lists the chosen ordinary writes of the other origins that the history has,
// see origintxn.Recovered.OthersWrites: the images have each COMMIT of them.
func (h *TransactionHistory) OthersWrites() []origintxn.OwnWrite { return h.recovered.OthersWrites() }

// LastDecided is every slot of the last authority before the successor, see origintxn.Recovered.LastDecided.
func (h *TransactionHistory) LastDecided() (selection.Input, []selection.Slot) {
	return h.recovered.LastDecided()
}

// Unledgered lists the authorities of which nobody had the sequencer's ledger, see
// origintxn.Recovered.Unledgered: the operator must hear of each.
func (h *TransactionHistory) Unledgered() []record.Hash { return h.recovered.Unledgered() }

// RecoverTransactions reads the closure's whole transaction history and builds
// the images its successor serves: the first baseline with every finished
// commit replayed in the closure's order. With Evidence.Start it reads what lies
// behind the start and replays that over the start's images. It decides nothing. fsapi.Unavailable
// means evidence is missing, fsapi.Stale that it conflicts (quarantine), and
// fsapi.Unsupported that this engine cannot resume it.
func RecoverTransactions(ctx context.Context, in TransactionRecovery) (*TransactionHistory, error) {
	if len(in.Evidence.Predecessors) == 0 {
		return nil, fmt.Errorf("%w: a recovery needs the authorities before it", fsapi.Invalid)
	}
	recovered, err := origintxn.Recover(in.Evidence)
	if err != nil {
		return nil, recoveryError(err)
	}
	h, err := historyBase(ctx, in, recovered)
	if err != nil {
		return nil, err
	}
	effects := recovered.Effects()
	at := recovered.CheckpointEffects()
	if err := h.replayEffects(ctx, in, effects[:at], successorReplay); err != nil {
		return nil, err
	}
	if err := h.takeOffered(ctx, in, effects[:at]); err != nil {
		return nil, err
	}
	if err := h.replayEffects(ctx, in, effects[at:], successorReplay); err != nil {
		return nil, err
	}
	if in.Accept != nil {
		if err := in.Accept(h); err != nil {
			return nil, err
		}
	}
	if kept := recovered.Volatile(); len(kept) > 0 {
		if in.Retain == nil {
			return nil, fmt.Errorf("%w: evidence that exists in RAM only must be kept first", fsapi.Unavailable)
		}
		if err := in.Retain(ctx, kept); err != nil {
			return nil, fmt.Errorf("keep recovery evidence: %w", err)
		}
	}
	return h, nil
}

// historyBase is recovered with the images that its effects are replayed over.
func historyBase(ctx context.Context, in TransactionRecovery, recovered *origintxn.Recovered) (*TransactionHistory, error) {
	h := &TransactionHistory{recovered: recovered, authorities: map[record.Hash]record.NormalAuthority{}}
	for _, a := range append(slices.Clone(in.Evidence.Predecessors), in.Evidence.Successor) {
		hash, err := record.NormalAuthorityHash(a)
		if err != nil {
			return nil, err
		}
		h.authorities[hash] = a
	}
	if err := startImages(in); err != nil {
		return nil, err
	}
	var err error
	if h.ends, err = endsNameless(in); err != nil {
		return nil, err
	}
	if h.images, err = successorImages(ctx, in, recovered.Began()); err != nil {
		return nil, err
	}
	return h, h.dropReceipts(in)
}

// dropReceipts begins a history with WithoutReceipts: what in begins at, a start of before this rule
// or a first baseline, can still have receipts.
func (h *TransactionHistory) dropReceipts(in TransactionRecovery) error {
	if !in.WithoutReceipts {
		return nil
	}
	if in.Offered != nil || in.Captured != nil {
		return fmt.Errorf("%w: images with receipts for a history without them", fsapi.Unsupported)
	}
	h.used = record.NewOperations(in.Evidence.Successor.NamesObjects())
	if in.Evidence.Start != nil {
		m := in.Evidence.Start.Checkpoint.Mixed
		if !m.HasOperations() {
			return fmt.Errorf("%w: a start without its table of operations", fsapi.Unavailable)
		}
		for _, i := range m.Identities {
			h.used.Add(i.Operation)
		}
	}
	for i := range h.images {
		for _, r := range h.images[i].Image.Receipts {
			h.used.Add(r.ID)
		}
		if err := raiseToPosition(&h.images[i]); err != nil {
			return err
		}
	}
	return nil
}

// raiseToPosition leaves the image as a projection of it has it: with no receipt, not an empty list.
func raiseToPosition(s *storage.Snapshot) (err error) {
	s.Image, err = storage.RaiseReceiptFloor(s.Image, s.Image.Position.Sequence)
	s.Image.Receipts = nil
	return err
}

// project applies the operations of one transaction or write, each to the image of its volume.
func (h *TransactionHistory) project(ctx context.Context, in TransactionRecovery, operations ...storage.Operation) error {
	return h.projectUsing(ctx, in, true, operations...)
}

// projectUsing is project, and enters the operations among the used ones or not.
func (h *TransactionHistory) projectUsing(ctx context.Context, in TransactionRecovery, enter bool, operations ...storage.Operation) error {
	for _, op := range operations { // no image refuses an operation whose receipt it gave up
		if h.used != nil && h.used.Has(op.ID) {
			return fmt.Errorf("%w: operation %v took effect twice", fsapi.Stale, op.ID)
		}
		if h.ends { // nor an object that ended
			if err := logicalview.CheckObjectNames(op); err != nil {
				return err
			}
		}
	}
	for _, op := range operations {
		i := slices.IndexFunc(h.images, func(s storage.Snapshot) bool { return s.Image.Volume == op.Position.Volume })
		next, err := storage.Project(ctx, h.images[i], []storage.Operation{op}, in.Limits, in.MaxBytes)
		if err != nil {
			return err
		}
		if h.used != nil {
			if enter {
				h.used.Add(op.ID)
			}
			if err := raiseToPosition(&next); err != nil {
				return err
			}
		}
		h.images[i] = next
	}
	return nil
}

// replayMode says whose publications a replay makes again: those of the authority with this
// index in Predecessors. What another authority planned it applies as a successor does, from
// the plan that it read.
type replayMode int

const successorReplay replayMode = -1 // of nobody

func (m replayMode) published(e origintxn.Effect) bool { return m >= 0 && int(m) == e.PlannedAt() }

// replayEffects applies one consecutive span of the closure's order.
func (h *TransactionHistory) replayEffects(ctx context.Context, in TransactionRecovery, effects []origintxn.Effect, mode replayMode) error {
	for _, e := range effects {
		if w := cmp.Or(e.Own, e.Other); w != nil { // an ordinary write of any origin is replayed alike
			if err := h.replayOwn(ctx, in, *w, mode.published(e)); err != nil {
				return fmt.Errorf("replay the ordinary write of slot %d of origin %x: %w", w.Serial, w.Origin.Node[:4], err)
			}
			continue
		}
		if err := h.replay(ctx, in, *e.Transaction, mode.published(e)); err != nil {
			return fmt.Errorf("replay request %d: %w", e.Transaction.ID.Request.Number, err)
		}
	}
	return nil
}

func recoveryError(err error) error {
	for _, c := range []struct {
		from error
		to   fsapi.Errno
	}{{origintxn.ErrWaiting, fsapi.Unavailable}, {origintxn.ErrContradiction, fsapi.Stale}, {origintxn.ErrStarted, fsapi.Stale}, {origintxn.ErrUnsupported, fsapi.Unsupported}} {
		if errors.Is(err, c.from) {
			return fmt.Errorf("%w: %w", c.to, err)
		}
	}
	return err
}

// successorImages moves the first baseline to the successor's epochs. The slot
// count stays: an image has one receipt for each of its slots. After a start, below which
// began predecessors are, the base is that of the last of them. The prefix of a first authority
// has no predecessor: its base is its own.
func successorImages(ctx context.Context, in TransactionRecovery, began int) ([]storage.Snapshot, error) {
	first, next := in.Evidence.Successor, in.Evidence.Successor
	if n := len(in.Evidence.Predecessors); n > 0 && began <= n { // or the start is inside the successor
		first = in.Evidence.Predecessors[max(began, 1)-1]
	}
	if len(in.Images) != len(first.Volumes) {
		return nil, fmt.Errorf("%w: a recovery needs one image of every member", fsapi.Invalid)
	}
	var out []storage.Snapshot
	for i, v := range first.Volumes {
		at := slices.IndexFunc(in.Images, func(s storage.Snapshot) bool { return s.Image.Volume == v.Volume })
		if at < 0 {
			return nil, fmt.Errorf("%w: a recovery needs one image of every member", fsapi.Invalid)
		}
		image := in.Images[at]
		if p := image.Image.Position; p.Volume != v.Volume || p.Generation != v.Generation || p.Configuration != v.Configuration || p.Epoch != v.Epoch {
			return nil, fmt.Errorf("%w: an image that the first authority was not installed over, or that is not of the start", fsapi.Stale)
		}
		n := next.Volumes[i] // Recover checked that the members are the same
		image.Image.NamelessEnd, _ = next.NamelessEnd()
		p := &image.Image.Position
		p.Generation, p.Configuration, p.Epoch = n.Generation, n.Configuration, n.Epoch
		image, err := storage.Project(ctx, image, nil, in.Limits, in.MaxBytes)
		if err != nil {
			return nil, err
		}
		out = append(out, image)
	}
	return out, nil
}

// takeOffered verifies an image in its original epoch. A receipt binds
// the whole operation, including that epoch. For a later successor keep
// the freshly replayed prefix with its new receipts and apply only the suffix.
func (h *TransactionHistory) takeOffered(ctx context.Context, in TransactionRecovery, prefix []origintxn.Effect) error {
	if err := provable(in); err != nil {
		return err
	}
	if in.Captured == nil && len(in.Offered) == 0 {
		return nil
	}
	if in.Captured != nil && in.Offered != nil {
		return fmt.Errorf("%w: cannot use both captured and prepared checkpoint images", fsapi.Invalid)
	}
	if in.Evidence.Checkpoint == nil {
		return fmt.Errorf("%w: an offered base without a 5c checkpoint", fsapi.Unsupported)
	}
	if in.Captured != nil {
		in.Offered = in.Captured
	}
	if len(in.Offered) != len(h.images) {
		return fmt.Errorf("%w: an offered base of another closure", fsapi.Stale)
	}
	at := h.recovered.CheckpointAuthority()
	if in.Captured != nil || at+1 < len(in.Evidence.Predecessors) {
		mode := successorReplay
		if in.Captured != nil {
			mode = replayMode(at)
			in.Evidence.Successor = in.Evidence.Predecessors[at]
		} else {
			in.Evidence.Successor = in.Evidence.Predecessors[at+1]
		}
		images, err := successorImages(ctx, in, h.recovered.Began())
		if err != nil {
			return err
		}
		original := TransactionHistory{images: images}
		if err := original.replayEffects(ctx, in, prefix, mode); err != nil {
			return err
		}
		return original.compareOffered(ctx, in, at)
	}
	return h.compareOffered(ctx, in, at)
}

// compareOffered takes the offered images for those of predecessor at.
func (h *TransactionHistory) compareOffered(ctx context.Context, in TransactionRecovery, at int) error {
	old, next := in.Evidence.Predecessors[at], in.Evidence.Successor
	for i, want := range h.images {
		got, err := offeredMember(ctx, in, old, next, want)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(got.Image, want.Image) || !slices.EqualFunc(got.Data, want.Data, bytes.Equal) {
			return fmt.Errorf("%w: the offered checkpoint image is not the recovered state", fsapi.Stale)
		}
		h.images[i] = got
	}
	return nil
}

func offeredMember(ctx context.Context, in TransactionRecovery, old, next record.NormalAuthority, want storage.Snapshot) (storage.Snapshot, error) {
	at := slices.IndexFunc(in.Offered, func(s storage.Snapshot) bool { return s.Image.Volume == want.Image.Volume })
	i := slices.IndexFunc(old.Volumes, func(v record.NormalVolume) bool { return v.Volume == want.Image.Volume })
	if at < 0 || i < 0 {
		return storage.Snapshot{}, fmt.Errorf("%w: the offered checkpoint image is not the recovered state", fsapi.Stale)
	}
	got, p := in.Offered[at], in.Offered[at].Image.Position
	if p.Volume != old.Volumes[i].Volume || p.Epoch != old.Volumes[i].Epoch || p.Generation != old.Volumes[i].Generation || p.Configuration != old.Volumes[i].Configuration {
		return storage.Snapshot{}, fmt.Errorf("%w: an offered image that the authority of the checkpoint was not over", fsapi.Stale)
	}
	got.Image.Position.Generation, got.Image.Position.Configuration, got.Image.Position.Epoch = next.Volumes[i].Generation, next.Volumes[i].Configuration, next.Volumes[i].Epoch
	return storage.Project(ctx, got, nil, in.Limits, in.MaxBytes)
}

// replay applies one finished commit exactly as Plan projected it.
func (h *TransactionHistory) replay(ctx context.Context, in TransactionRecovery, t origintxn.RecoveredTransaction, published bool) error {
	var images []storage.Image
	for _, s := range h.images {
		images = append(images, storage.CopyImage(s.Image)) // building an operation edits its catalog
	}
	catalog := newClosureCatalog(images)
	operations, code := homeOperations(ctx, catalog, transactionClaim(t.ID), t.Plan)
	if code != fsapi.NoFailure {
		return fmt.Errorf("%w: a committed effect does not fit its history (code %d)", fsapi.Stale, code)
	}
	if published {
		for _, op := range operations {
			restorePublishedText(catalog, op.Objects)
		}
	}
	// With rows a start names no transaction, so the history behind it does not either: each would be a row by itself.
	return h.projectUsing(ctx, in, h.used == nil || !h.used.Rows(), operations...)
}

// The planner copies existing text from the prior image and starts new
// non-symlinks with nil. The wire encodes nil and empty alike, but the receipt binds
// their distinct JSON encodings. Recover that distinction only for checking
// the original publication. A successor projects the decoded redo as usual.
func restorePublishedText(catalog closureCatalog, changes []storage.ObjectChange) {
	for i := range changes {
		after := &changes[i].After
		before, ok := catalog.objects[after.Attr.Object]
		if len(after.Text) == 0 && (changes[i].Before == 0 || (ok && before.Text == nil)) {
			after.Text = nil
		}
	}
}

// replayOwn applies the chosen COMMIT of an own write of A: its grant's redo, at the next
// slot of its volume's image and under its operation, as A's planner projected it when it
// granted (part 9 of the transactions, slice 3b). The image's receipt of that slot has the
// operation, so a view over it knows the write as done. A redo that does not fit the
// history before it is a contradiction, and nothing is built.
func (h *TransactionHistory) replayOwn(ctx context.Context, in TransactionRecovery, w origintxn.OwnWrite, published bool) error {
	i := slices.IndexFunc(h.images, func(s storage.Snapshot) bool { return s.Image.Volume == w.Volume })
	if i < 0 {
		return fmt.Errorf("%w: an own write of a volume that is no member", fsapi.Stale)
	}
	var images []storage.Image
	for _, s := range h.images {
		images = append(images, storage.CopyImage(s.Image)) // building an operation edits its catalog
	}
	position := h.images[i].Image.Position
	if position.Sequence == math.MaxUint64 {
		return fsapi.NoSpace
	}
	position.Sequence++
	catalog := newClosureCatalog(images)
	op, err := apply.MutationOperation(ctx, catalog, w.Operation, position, w.Mutation)
	if err != nil {
		return fmt.Errorf("%w: a committed own write does not fit its history: %w", fsapi.Stale, err)
	}
	if published {
		restorePublishedText(catalog, op.Objects)
	}
	return h.project(ctx, in, op)
}

// Images are the baseline of the successor's view. The caller must not change
// them.
func (h *TransactionHistory) Images() []storage.Snapshot { return slices.Clone(h.images) }

// ResumeTransactionService builds the service of a successor over the view of
// h.Images. It answers finished requests as before. If a COMMIT is still open
// the view admits no reader from before this returns until its effect is
// published again, because a reader of the earlier authority may have seen it;
// that also holds when this returns an error.
//
// h starts one service, and c.Log must hold no frame of the successor's
// authority: after a failure the way on is a new recovery for a new authority,
// never this call again. It is refused with fsapi.Stale.
//
// Like NewTransactionService it starts nothing: Resume does.
func ResumeTransactionService(c TransactionConfig, h *TransactionHistory) (*TransactionService, error) {
	if h == nil || c.FreshHistory {
		return nil, fmt.Errorf("%w: a successor has a recovered history", fsapi.Invalid)
	}
	s, err := buildTransactionService(c, func(cfg origintxn.Config) (*origintxn.Sequencer, error) {
		if held, err := c.Log.Holds(c.View.AuthorityHash()); err != nil {
			return nil, fmt.Errorf("read the transaction log: %w", err)
		} else if held {
			return nil, fmt.Errorf("%w: the transaction log holds a history of this authority already", fsapi.Stale)
		}
		if err := h.serves(cfg.Planner.(*transactionPlanner)); err != nil {
			return nil, err
		}
		seq, err := origintxn.NewSuccessor(cfg, h.recovered)
		if err != nil {
			return nil, recoveryError(err)
		}
		return seq, nil
	})
	if err != nil {
		return nil, err
	}
	if err := s.adopt(h); err != nil {
		s.cancel()
		return nil, err
	}
	return s, nil
}

// serves checks that the view starts at exactly the recovered images.
func (h *TransactionHistory) serves(p *transactionPlanner) error {
	o, err := p.view.Begin(p.ctx)
	if err != nil {
		return err
	}
	defer func() { _ = o.Close() }()
	for _, want := range h.images {
		got, err := o.Image(p.ctx, want.Image.Volume)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(got, storage.CopyImage(want.Image)) {
			return fmt.Errorf("%w: the view does not start at the recovered images", fsapi.Stale)
		}
	}
	return nil
}

// adopt fills the service's index from the history.
func (s *TransactionService) adopt(h *TransactionHistory) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.authorities = h.authorities
	for _, id := range h.recovered.Operations() {
		s.origin.Own(id)
	}
	s.earlier = map[fsapi.SessionID]bool{}
	for _, id := range h.recovered.Sessions() {
		s.sessions[id], s.earlier[id] = nil, true
	}
	s.affinity = h.recovered.Affine() // else see missingAffinity
	for _, t := range h.recovered.Transactions() {
		original, err := originalRequest(t.Original)
		if err != nil {
			return err
		}
		if record.Hash(original.Digest()) != t.ID.Digest {
			return fmt.Errorf("%w: a recovered request has another digest", fsapi.Stale)
		}
		if s.unusable(t.ID.Request) {
			continue
		}
		r := &transactionRequest{recovered: true, original: original}
		s.requests[t.ID.Request], s.open[t.ID.Request] = r, r
	}
	s.resumed = make(chan struct{})
	s.settle()
	return s.failed
}

// Resume starts the resumption, and drives it again after a lost message.
func (s *TransactionService) Resume() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down() {
		return
	}
	s.resend()
	s.runBarrier()
	s.pump()
}

// Resumed closes once every recovered session, the affinity and the open
// transaction are protected under this service's own authority. Until then
// requests of a session not yet protected again are answered INDETERMINATE. It
// stays open if the service fails first (see Err), and if the Order takes the first run
// back: then only the next authority can go on.
func (s *TransactionService) Resumed() <-chan struct{} { return s.resumed }

// settleResumption runs under mu, whenever the exchange has come to rest.
func (s *TransactionService) settleResumption() {
	select {
	case <-s.resumed:
		return
	default:
	}
	if s.seq.Resuming() || !s.protected() {
		return
	}
	close(s.resumed)
}

// protected reports that every record of the sessions and the affinity is.
func (s *TransactionService) protected() bool {
	for id := range s.sessions {
		if !s.seq.Session(id).Settled {
			return false
		}
	}
	return len(s.sessions) == 0 || s.seq.AffinityOpen()
}

// originalRequest is the inverse of the journal's canonical request bytes.
func originalRequest(r record.OriginalRequest) (fsapi.OriginalRequest, error) {
	revision := func(v *uint64) fsapi.ExpectedRevision {
		if v == nil {
			return fsapi.ExpectedRevision{}
		}
		return fsapi.ExpectedRevision{Set: true, Value: *v}
	}
	endpoint := func(e record.Endpoint) fsapi.Endpoint {
		return fsapi.Endpoint{Volume: e.Volume, View: e.View, Components: e.Components}
	}
	spec := fsapi.TransactionSpec{Version: r.Version, ID: r.ID, Operation: fsapi.NamespaceOperation(r.Operation), Source: endpoint(r.Source), Destination: endpoint(r.Destination),
		Replacement: fsapi.ReplacementPolicy(r.Replacement), SourceParent: revision(r.SourceParent), SourceName: revision(r.SourceName),
		DestinationParent: revision(r.DestinationParent), DestinationName: revision(r.DestinationName)}
	object := func(v *fsapi.ObjectID) fsapi.ExpectedObject {
		if v == nil {
			return fsapi.ExpectedObject{}
		}
		return fsapi.ExpectedObject{Set: true, Value: *v}
	}
	spec.ExpectedSource, spec.SourceParentObject, spec.DestinationParentObject = object(r.ExpectedSource), object(r.SourceParentObject), object(r.DestinationParentObject)
	return fsapi.NewOriginalRequest(spec)
}
