package normalnode

// Never an empty volume over earlier data (task 9d5, slice 6a;
// docs/design/Core-client-io.md, "Restart and retirement"). A's view starts from
// the empty baseline under every new authority. Over a disk that holds what an
// earlier authority acknowledged, the volume would look empty and take new
// writes. So with the client path a node installs no authority while its journal
// root holds data of the volume that is not of that same authority, and A grants
// nothing before every admitted node has installed it too.
//
// It only reads. It repairs, moves and deletes nothing, and no option skips it.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/vfs"
)

// ErrEarlierData refuses an authority over a volume of which this node's disk
// already holds data, or something that it cannot read.
var ErrEarlierData = errors.New("normalnode: a new authority would hide earlier data")

// errSameAuthority ends a scan: the data is of the authority that is asked for.
var errSameAuthority = errors.New("the same authority")

// CheckEarlierData refuses a unless root, a node's journal root, holds no file of
// a's volumes, or holds a frame that names a itself. Such a frame is written only
// under an installed authority, so this node passed the check before and only
// restarted. The scan covers every tree, generation, configuration and epoch;
// empty directories, which each lifetime leaves behind, are no data. What cannot
// be read or decoded counts as data, never as nothing.
func CheckEarlierData(ctx context.Context, root segment.Backend, a record.NormalAuthority) error {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return err
	}
	s := &earlierScan{root: root, authority: a, hash: hash, trees: map[string]int{}}
	switch err := s.directory(ctx, "."); {
	case errors.Is(err, errSameAuthority):
		return nil
	case err != nil:
		return err
	case s.files == 0 && s.damage == nil:
		return nil
	}
	return s.refusal()
}

// earlierScan is one read-only walk and what it found.
type earlierScan struct {
	root      segment.Backend
	authority record.NormalAuthority
	hash      record.Hash

	files  int
	bytes  int64
	first  string              // the first file, in the order of the walk
	trees  map[string]int      // files by top directory
	other  *record.OrderedSlot // the first slot of another authority
	damage error               // the first thing that could not be read
}

// directory walks dir. Only an ended ctx and errSameAuthority stop the walk;
// everything else that fails is damage.
func (s *earlierScan) directory(ctx context.Context, dir string) error {
	entries, err := readEntries(ctx, s.root, dir)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		s.damaged(dir, err)
	}
	for _, e := range entries {
		name := path.Join(dir, e.Name)
		if s.foreign(name) {
			continue
		}
		if e.Info.Mode.IsDir() {
			err = s.directory(ctx, name)
		} else {
			err = s.file(ctx, name, e.Info)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// readEntries lists dir in the order of the names, so that every scan of the
// same disk reports the same.
func readEntries(ctx context.Context, root segment.Backend, dir string) (out []vfs.Entry, err error) {
	d, err := root.OpenDir(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	for {
		entries, err := d.ReadDir(ctx, 256)
		out = append(out, entries...)
		if errors.Is(err, io.EOF) || err == nil && len(entries) == 0 {
			slices.SortFunc(out, func(x, y vfs.Entry) int { return strings.Compare(x.Name, y.Name) })
			return out, nil
		}
		if err != nil {
			return out, err
		}
	}
}

// streamTrees are the trees whose names go <tree>/<cluster>/<volume>/....
var streamTrees = []string{"origin-v3", "replica-v3", "replica-quarantine-v3", "replica-gated-v3"}

// foreign reports whether name is the directory of a volume that the authority
// does not name. A name that is no volume ID, and every tree that is not one of
// streamTrees, is not foreign: it counts.
func (s *earlierScan) foreign(name string) bool {
	parts := strings.Split(name, "/")
	at := 2
	if len(parts) > 1 && (parts[1] == "torn-evidence" || parts[1] == "divergent-evidence") {
		at = 3
	}
	if len(parts) != at+1 || !slices.Contains(streamTrees, parts[0]) {
		return false
	}
	id, err := fsapi.ParseUUID(parts[at])
	return err == nil && !slices.ContainsFunc(s.authority.Volumes, func(v record.NormalVolume) bool { return v.Volume == id })
}

// file counts one file. A frame's file is also read, for the authority it names.
func (s *earlierScan) file(ctx context.Context, name string, info vfs.Info) error {
	s.files++
	s.bytes += info.Size
	s.trees[strings.SplitN(name, "/", 2)[0]]++
	if s.first == "" {
		s.first = name
	}
	if base := path.Base(name); info.Mode.IsRegular() && (!strings.HasPrefix(base, "s") || !strings.HasSuffix(base, ".hfsn")) {
		return nil // no frame: a seal, an anchor or a leftover
	}
	slot, named, err := s.frame(ctx, name, info)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		s.damaged(name, err)
	case named && slot.Authority == s.hash:
		return errSameAuthority
	case named && s.other == nil:
		s.other = &slot
	}
	return nil
}

// frame reads one frame and returns the slot it belongs to, if it names one.
func (s *earlierScan) frame(ctx context.Context, name string, info vfs.Info) (slot record.OrderedSlot, named bool, err error) {
	if !info.Mode.IsRegular() || info.Size < 1 || info.Size > record.MaxFrame {
		return slot, false, fmt.Errorf("mode %v, %d bytes: %w", info.Mode, info.Size, segment.ErrCorrupt)
	}
	f, err := s.root.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return slot, false, err
	}
	raw := make([]byte, info.Size)
	n, err := f.ReadAt(ctx, raw, 0)
	if n == len(raw) && errors.Is(err, io.EOF) {
		err = nil
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return slot, false, err
	}
	r, err := record.DecodeNormal(raw)
	if err != nil {
		return slot, false, err
	}
	return slotOf(r.Payload)
}

// slotOf returns the slot of a frame that belongs to one. Every write starts with
// a grant at A and its fragment at O, so no node holds a write without such a
// frame; the frames that name no slot only accompany them.
func slotOf(payload any) (slot record.OrderedSlot, named bool, err error) {
	switch p := payload.(type) {
	case record.NormalGrant:
		return p.Slot, true, nil
	case record.OriginFragment:
		r, err := record.DecodeNormal(p.GrantBytes)
		if err != nil {
			return slot, false, err
		}
		if g, ok := r.Payload.(record.NormalGrant); ok {
			return g.Slot, true, nil
		}
		return slot, false, fmt.Errorf("a fragment without a grant: %w", segment.ErrCorrupt)
	case record.OriginChoice:
		return p.Slot, true, nil
	case record.MemoryAcceptance:
		return p.Slot, true, nil
	case record.SlotSelection:
		return p.Slot, true, nil
	}
	return slot, false, nil
}

func (s *earlierScan) damaged(name string, err error) {
	if s.damage == nil {
		s.damage = fmt.Errorf("%s cannot be read: %w", name, err)
	}
}

// refusal says what was found. The status is the one that Takeover (G-12) gives
// the closure: a changed A, or an A that nothing readable shows, waits for the
// sequencer transition, a changed B under the same A for the partner's.
func (s *earlierScan) refusal() error {
	status, owner := "WAITING(sequencer-transition)", "no readable frame names its authority"
	if s.other != nil {
		owner = fmt.Sprintf("it is of authority %x, not of %x", s.other.Authority[:6], s.hash[:6])
		if s.other.Sequencer == s.authority.Sequencer {
			status = "WAITING(partner-transition)"
		}
	}
	var volumes, trees []string
	for _, v := range s.authority.Volumes {
		volumes = append(volumes, v.Volume.String())
	}
	for _, tree := range slices.Sorted(maps.Keys(s.trees)) {
		trees = append(trees, fmt.Sprintf("%s %d", tree, s.trees[tree]))
	}
	found := fmt.Sprintf("%d files with %d bytes (%s), first %q; %s", s.files, s.bytes, strings.Join(trees, ", "), s.first, owner)
	if s.files == 0 {
		found = "a directory that cannot be read"
	}
	err := fmt.Errorf("%s: %w: volume %s: found %s. Nothing was written. The data is still on the disk, but it is not served. A new authority for disposable data needs new, empty directories",
		status, ErrEarlierData, strings.Join(volumes, ", "), found)
	if s.damage != nil {
		err = fmt.Errorf("%w. Damaged: %w", err, s.damage)
	}
	return err
}

// takeJournal keeps the journal root for the check, which only the client path has.
func (n *Node) takeJournal(o *ClientOptions) error {
	if o == nil {
		return nil
	}
	if o.Journal == nil {
		return fmt.Errorf("the client path without the journal root to look for earlier data in")
	}
	n.journal = o.Journal
	return nil
}

// refuseEarlierData runs the check before an install, if this node has the client
// path. A finding is kept for the authority: the data does not go away while the
// daemon has its journal root open, and the install is tried at every tick. The
// caller holds installMu, or is the node's start.
func (n *Node) refuseEarlierData(ctx context.Context, a record.NormalAuthority) error {
	if n.journal == nil {
		return nil
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return err
	}
	if n.earlier.err != nil && n.earlier.hash == hash {
		return n.earlier.err
	}
	err = CheckEarlierData(ctx, n.journal, a)
	if errors.Is(err, ErrEarlierData) {
		n.earlier.hash, n.earlier.err = hash, err
	}
	return err
}

// earlierFinding is the last refusal of refuseEarlierData.
type earlierFinding struct {
	hash record.Hash
	err  error
}

// unconfirmed lists, on A with the client path, the admitted nodes that had no
// READY session under the installed authority yet. A session binds both sides to
// the same authority, so a node that had one has installed it, and its own disk
// passed the check above. Later absence changes nothing.
func (r *Replication) unconfirmed() (missing []fsapi.UUID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.authority == nil || r.local != r.authority.Sequencer || r.roles == nil || r.roles.cfg.planner == nil {
		return nil
	}
	for _, node := range r.authority.Admitted {
		if node != r.local.Node && !r.confirmed[node] {
			missing = append(missing, node)
		}
	}
	return missing
}

// FirstWriteWait reports on A that it grants nothing yet, because a node has not
// shown that it holds no earlier data, or nil.
func (r *Replication) FirstWriteWait() error {
	missing := r.unconfirmed()
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("BLOCKED(missing-report): no write is granted until every node had a session under this authority, which it refuses over earlier data; missing: %v", missing)
}

// refuseFirst denies a request while a node is unconfirmed, and reports whether
// it did. It runs inside serial.Sequence. The request was never granted.
func (c *closure) refuseFirst(ctx context.Context, q sequencer.Request, unconfirmed bool) (sequencer.Event, bool, error) {
	if !unconfirmed || c.machine.InUse(q.Wire.Operation) {
		return sequencer.Event{}, false, nil
	}
	return c.unavailable(ctx, q)
}
