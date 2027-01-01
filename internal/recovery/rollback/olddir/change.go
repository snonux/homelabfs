package olddir

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/vfs"
)

// ErrOrder: this directory does not do what the order says.
var ErrOrder = errors.New("the order does not fit this directory")

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: %w", ErrOrder, fmt.Errorf(format, args...))
}

// check refuses an order for another step or node, and one that the mark contradicts. It gives the transition whose mark is there, if any.
func (h *Held) check(o rollback.Order, step rollback.Step) (by record.UUID, err error) {
	switch {
	case o.Step != step:
		return by, refuse("it is for the step %q and not for %q", o.Step, step)
	case o.Node != h.d.Node || o.Incarnation != record.UUID{}:
		return by, refuse("it is for node %s, daemon %s, and this is the old directory of node %s", o.Node, o.Incarnation, h.d.Node)
	case !o.Transition.Valid() || o.Plan == record.Hash{} || o.Statement == record.Hash{} || slices.Contains(o.Supersedes, o.Transition):
		return by, refuse("it names no transition, no plan or no statement, or it supersedes itself")
	}
	m, _ := h.stopped.Mark()
	switch {
	case m == nil:
		return by, nil
	case m.Transition == o.Transition && m.Plan != o.Plan:
		return by, refuse("transition %s has shut this directory by plan %x and not by plan %x", m.Transition, m.Plan, o.Plan)
	case m.Transition != o.Transition && !slices.Contains(o.Supersedes, m.Transition):
		return by, refuse("transition %s has shut this directory, and the order does not supersede it", m.Transition)
	}
	return m.Transition, nil
}

func answer(o rollback.Order, by record.UUID, what record.Hash) (rollback.Answer, error) {
	raw, err := o.Encode()
	return rollback.Answer{Order: sha(raw), Step: o.Step, Node: o.Node, By: by, What: what}, err
}

// stated wants the directory whose statement the order names, as it was then. A node can have more than one.
func (h *Held) stated(ctx context.Context, o rollback.Order) error {
	s, err := h.State(ctx, record.UUID{})
	if err != nil {
		return err
	}
	digest, err := s.Digest()
	if err != nil {
		return err
	}
	if digest != o.Statement {
		return refuse("the statement of this directory is %x now and was %x when the plan was made: it is another directory of this node, a daemon ran here since, or somebody changed a file. If it is the right one, make a new statement and a new plan", digest, o.Statement)
	}
	return nil
}

// Shut does L3: nothing starts on this directory again. The directory must have what the approved plan was made for. It can be called again
// behind a crash at any point, and a mark of a transition that o supersedes will do.
func (h *Held) Shut(ctx context.Context, o rollback.Order) (rollback.Answer, error) {
	by, err := h.check(o, rollback.StepShut)
	if err != nil {
		return rollback.Answer{}, err
	}
	if err := h.stated(ctx, o); err != nil {
		return rollback.Answer{}, err
	}
	if !by.Valid() {
		by = o.Transition
	}
	if err := h.stopped.Shut(ctx, o.Transition, o.Plan, h.step); err != nil {
		return rollback.Answer{}, err
	}
	_, raw := h.stopped.Mark()
	return answer(o, by, sha(raw))
}

// retirement is one that is there, with its file.
type retirement struct {
	promise.Retirement
	name string
}

// keptLoss reads a kind 19 that Retire kept. Its transition is told only if a retirement names it (readRetired).
func (r *reader) keptLoss(base, name string) error {
	f, err := r.h.loss(base)
	if err != nil {
		return unread(name, err)
	}
	r.named.uncounted(f.record)
	r.kept[f.hash] = f.loss.Transition
	return nil
}

type lossFrame struct {
	raw    []byte
	hash   record.Hash
	record record.NormalRecord
	loss   record.NormalLossRecovery
}

func decodeLoss(raw []byte) (f lossFrame, err error) {
	f.raw, f.hash = raw, sha(raw)
	if f.record, err = record.DecodeNormal(raw); err != nil {
		return f, err
	}
	var ok bool
	if f.loss, ok = f.record.Payload.(record.NormalLossRecovery); !ok {
		err = errors.New("it is no kind 19")
	}
	return f, err
}

func keptName(transition record.UUID) string { return keptPrefix + transition.String() + keptSuffix }

// loss reads the kept frame base.
func (h *Held) loss(base string) (lossFrame, error) {
	name := filepath.Join(h.d.Control, base)
	if info, err := os.Lstat(name); err != nil || !info.Mode().IsRegular() || info.Size() > record.MaxFrame {
		return lossFrame{}, errors.Join(errors.New("it is no file with a frame"), err)
	}
	raw, err := os.ReadFile(name)
	if err != nil {
		return lossFrame{}, err
	}
	f, err := decodeLoss(raw)
	if err == nil && base != keptName(f.loss.Transition) {
		err = errors.New("it is of another transition than its name says")
	}
	return f, err
}

// readRetired finds out whose each retirement is, and that no floor is damaged: Retire would refuse that one, and then it is too late.
func (r *reader) readRetired() error {
	if len(r.retired) == 0 && len(r.promises) == 0 {
		return nil
	}
	for _, t := range r.retired {
		by, ok := r.kept[t.Loss]
		if l, found := r.named.losses[t.Loss]; !ok && found {
			by, ok = l.Transition, true
		}
		if !ok {
			return unread(t.name, fmt.Errorf("nothing here says which transition retired it: its record %x is not in this directory", t.Loss))
		}
		r.s.Shut = append(r.s.Shut, by)
	}
	root := filepath.Join(r.h.d.Control, promise.Directory)
	names, err := filepath.Glob(filepath.Join(root, "*", "*", "*"))
	if err != nil {
		return err
	}
	store, err := promise.Open(r.ctx, r.h.control, promise.Config{Cluster: r.h.d.Cluster, Generation: r.h.d.Cluster}) // the lineages are asked by name
	if err != nil {
		return unread(root, err)
	}
	for _, name := range names {
		var l promise.Lineage
		for i, id := range []*record.UUID{&l.Volume, &l.Generation, &l.Cluster} {
			at := name
			for range i {
				at = filepath.Dir(at)
			}
			if *id, err = fsapi.ParseUUID(filepath.Base(at)); err != nil {
				return unread(name, err)
			}
		}
		if _, err := store.Floor(l); err != nil {
			return unread(name, err)
		}
	}
	return nil
}

// Retire does the first part of L7: no promise and no authority of the predecessors counts here again. It needs the mark. A retirement by a
// transition that o supersedes is a receipt as well, and stays.
func (h *Held) Retire(ctx context.Context, o rollback.Order) (rollback.Answer, error) {
	by, err := h.check(o, rollback.StepRetire)
	if err != nil {
		return rollback.Answer{}, err
	}
	if !by.Valid() || !h.stopped.Done() {
		return rollback.Answer{}, refuse("this directory is not shut yet: rollback-shut comes first")
	}
	if err := h.stated(ctx, o); err != nil {
		return rollback.Answer{}, err
	}
	f, predecessors, err := h.losing(o)
	if err != nil {
		return rollback.Answer{}, err
	}
	receipts, missing, err := h.receipts(ctx, o, f, predecessors)
	if err != nil {
		return rollback.Answer{}, err
	}
	if len(missing) > 0 {
		if err := h.keep(ctx, f); err != nil {
			return rollback.Answer{}, err
		}
		stores := h.promises()
		for _, a := range missing {
			store, err := stores(ctx, a.RecoveryGeneration)
			if err == nil {
				err = store.Retire(ctx, a, f.raw)
			}
			if err == nil {
				err = h.step("a volume is retired")
			}
			if err != nil {
				return rollback.Answer{}, err
			}
		}
		if receipts, missing, err = h.receipts(ctx, o, f, predecessors); err != nil || len(missing) > 0 {
			return rollback.Answer{}, errors.Join(errors.New("a retirement read back is not there"), err)
		}
	}
	var lines []string
	by = record.UUID{}
	for _, t := range receipts {
		lines = append(lines, fmt.Sprintf("%s %s %s %s %x\n", t.Cluster, t.Generation, t.Volume, t.Successor, t.Loss))
		if t.by == o.Transition || !by.Valid() {
			by = t.by
		}
	}
	slices.Sort(lines)
	return answer(o, by, sha([]byte(strings.Join(slices.Compact(lines), ""))))
}

// promises opens the store of each generation once, as an opening reads and syncs all of it, and there can be hundreds of predecessors. Whoever wants
// to see what is on the disk now takes a new one.
func (h *Held) promises() func(context.Context, record.UUID) (*promise.Store, error) {
	open := map[record.UUID]*promise.Store{}
	return func(ctx context.Context, generation record.UUID) (*promise.Store, error) {
		if s := open[generation]; s != nil {
			return s, nil
		}
		s, err := promise.Open(ctx, h.control, promise.Config{Cluster: h.d.Cluster, Generation: generation})
		if err == nil {
			open[generation] = s
		}
		return s, err
	}
}

// losing takes the kind 19 of the order, and the authorities that it ends.
func (h *Held) losing(o rollback.Order) (lossFrame, []record.NormalAuthority, error) {
	s, err := rollback.DecodeStart(o.Start)
	if err != nil {
		return lossFrame{}, nil, refuse("%w", err)
	}
	f, err := decodeLoss(s.Loss)
	if err != nil {
		return f, nil, refuse("%w", err)
	}
	if f.loss.Transition != o.Transition || f.loss.Plan != o.Plan || f.record.Stream.Cluster != h.d.Cluster {
		return f, nil, refuse("its record of the loss is of transition %s, plan %x, cluster %s", f.loss.Transition, f.loss.Plan, f.record.Stream.Cluster)
	}
	var out []record.NormalAuthority
	var hashes []record.Hash
	for _, raw := range s.Predecessors {
		a, err := record.DecodeNormalAuthority(raw)
		if err != nil {
			return f, nil, refuse("a predecessor: %w", err)
		}
		hash, err := record.NormalAuthorityHash(a)
		if err != nil || a.Cluster != h.d.Cluster || len(a.Volumes) != 1 || a.Volumes[0].Volume != h.d.Volume || a.RecoveryGeneration == f.loss.NewGeneration {
			return f, nil, refuse("predecessor %x is not one of volume %s alone, or is of the new generation", hash[:6], h.d.Volume)
		}
		out, hashes = append(out, a), append(hashes, hash)
	}
	slices.SortFunc(hashes, func(x, y record.Hash) int { return bytes.Compare(x[:], y[:]) })
	if !slices.Equal(slices.Compact(hashes), f.loss.Predecessors) {
		return f, nil, refuse("it has other predecessors than its record of the loss names")
	}
	return f, out, nil
}

type receipt struct {
	promise.Retirement
	by record.UUID
}

// receipts reads the store anew. missing are the predecessors of which it has no retirement. One by a transition that o does not supersede
// is refused, before anything is written.
func (h *Held) receipts(ctx context.Context, o rollback.Order, f lossFrame, predecessors []record.NormalAuthority) (out []receipt, missing []record.NormalAuthority, err error) {
	accepted := map[record.Hash]record.UUID{f.hash: o.Transition}
	for _, id := range o.Supersedes {
		k, err := h.loss(keptName(id))
		if errors.Is(err, fs.ErrNotExist) {
			continue // that one retired nothing here
		}
		if err != nil {
			return nil, nil, unread(keptName(id), err)
		}
		accepted[k.hash] = id
	}
	stores := h.promises()
	for _, a := range predecessors {
		store, err := stores(ctx, a.RecoveryGeneration)
		if err != nil {
			return nil, nil, err
		}
		l := promise.Lineage{Cluster: a.Cluster, Generation: a.RecoveryGeneration, Volume: a.Volumes[0].Volume}
		if _, err := store.Floor(l); err != nil {
			return nil, nil, err
		}
		t, ok := store.Retired(l)
		if !ok {
			missing = append(missing, a)
			continue
		}
		by, ok := accepted[t.Loss]
		if !ok {
			return nil, nil, refuse("volume %s of generation %s is retired by the record %x, which is of no transition that the order supersedes: %w", l.Volume, l.Generation, t.Loss, promise.ErrRetired)
		}
		out = append(out, receipt{t, by})
	}
	return out, missing, nil
}

// keep puts the kind 19 beside the mark before the first retirement. That has only the hash of it, and a later rollback has to know whose it is.
func (h *Held) keep(ctx context.Context, f lossFrame) error {
	name := keptName(f.loss.Transition)
	if k, err := h.loss(name); err == nil && k.hash != f.hash {
		return refuse("%s has another record of the loss", filepath.Join(h.d.Control, name))
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return unread(name, err)
	}
	return vfs.PublishFile(ctx, h.control, name+tmp, name, f.raw, h.step) // the same bytes again, if a crash left them not synced
}
