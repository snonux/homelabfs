package promise

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Root is the control root: the local persistence seam plus discovery.
type Root interface {
	vfs.FS
	vfs.Discovery
}

// Config is the node's own lineage. Promises and authorities of any other
// cluster or recovery generation are not comparable and are refused.
type Config struct {
	Cluster, Generation record.UUID
}

var (
	// ErrQuarantined: the volume's floor is damaged or behind its own stream.
	ErrQuarantined = errors.New("promise floor quarantined")
	// ErrIncomplete: the volume's startup floor (P3) is not complete. If a grant
	// read of Startup failed for one of the next two and none was answered since,
	// that comes with it.
	ErrIncomplete = errors.New("promise floor incomplete")
	// ErrGrantDenied: etcd refuses this node the read of a grant, or the
	// connection for its certificate. That does not pass by itself: a person looks.
	ErrGrantDenied = errors.New("etcd denies the read of the grant")
	// ErrGrantUnreadable: a grant was read and is damaged, or the read failed
	// in a way that is not known to pass by itself. A person looks.
	ErrGrantUnreadable = errors.New("the grant in etcd cannot be read")
	// ErrClosed: an authority is below a stored floor.
	ErrClosed = errors.New("authority closed by promise floor")
	// ErrRetired: an installed kind 19 superseded an authority over the
	// volume, so every authority and promise of the node's generation over
	// that volume is refused, whatever its epoch.
	ErrRetired = errors.New("volume lineage retired by an installed loss record")
	// ErrForeignGeneration: another cluster or recovery generation.
	ErrForeignGeneration = errors.New("promise lineage not comparable")
	// ErrInvalid: a malformed promise or predecessor.
	ErrInvalid = errors.New("invalid promise")
	// ErrFailed: a write failed; this Store refuses everything until reopened.
	ErrFailed = errors.New("promise store failed")
)

// Floor is one volume's durable floor. PromiseBytes is the exact canonical
// body of Promise.
type Floor struct {
	Promise      *record.TransitionPromise
	PromiseBytes []byte
	Counter      *Counter
}

// Effective returns the larger (Epoch, Term) of the promise and counter
// entries, (0, 0) for an empty floor. A loaded floor is never crossed.
func (f Floor) Effective() (uint64, uint64) {
	var e, t uint64
	if f.Promise != nil {
		e, t = f.Promise.Epoch, f.Promise.Term
	}
	if f.Counter != nil && f.Counter.Epoch >= e {
		e, t = f.Counter.Epoch, f.Counter.Term
	}
	return e, t
}

// below refuses a volume whose epoch the floor closed.
func (f Floor) below(nv record.NormalVolume) error {
	if e, _ := f.Effective(); nv.Epoch < e {
		return fmt.Errorf("%w: volume %v epoch %d below floor %d", ErrClosed, nv.Volume, nv.Epoch, e)
	}
	return nil
}

// promiseAtTop reports whether the highest entry is a promise file.
func (f Floor) promiseAtTop() bool {
	e, t := f.Effective()
	return f.Promise != nil && f.Promise.Epoch == e && f.Promise.Term == t
}

type volumeState struct {
	floor       Floor
	retired     *Retirement // never mutated once set
	quarantined error
	complete    bool  // startup floor (P3) done
	unread      error // the last named failure of a grant read since one was answered
}

// incomplete is ErrIncomplete with its cause, if that needs a person.
func (v *volumeState) incomplete(l Lineage) error {
	if v != nil && v.unread != nil {
		return fmt.Errorf("%w: %w", ErrIncomplete, v.unread)
	}
	return fmt.Errorf("%w: volume %v", ErrIncomplete, l.Volume)
}

// Store is one daemon lifetime's view of the promise store. It is safe for
// concurrent use. Promise, Startup and Retire serialize their decisions and
// writes on mu, but never hold it across a grant read. Closed, Floor and
// Retired never take mu: they read an immutable snapshot published after
// every durable change, so they never wait for a sync or for etcd.
type Store struct {
	mu      sync.Mutex
	root    Root
	cfg     Config
	volumes map[Lineage]*volumeState
	failed  error
	changed func() // OnChange, or nil
	snap    atomic.Pointer[snapshot]
}

// OnChange binds f, once. f runs after every change of a floor has been
// published, and before the call that made it returns, so before a promise is
// answered. It runs under the store's write lock: it must not wait for
// anything and may call only Closed, Floor and Retired.
func (s *Store) OnChange(f func()) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f == nil || s.changed != nil {
		return fmt.Errorf("%w: absent or second change hook", ErrInvalid)
	}
	s.changed = f
	return nil
}

// snapshot is an immutable copy of every volume state. Floor and retirement
// pointers and byte slices in it are never mutated after publication.
type snapshot struct {
	volumes map[Lineage]volumeState
	failed  error
}

// publish replaces the snapshot. Callers hold mu and call it after every
// change to volumes or failed, and only after the change is durable.
func (s *Store) publish() {
	m := make(map[Lineage]volumeState, len(s.volumes))
	for l, v := range s.volumes {
		m[l] = *v
	}
	s.snap.Store(&snapshot{volumes: m, failed: s.failed})
	if s.changed != nil {
		s.changed()
	}
}

// Open loads every floor in the control root. It fails closed on an
// unreadable tree; damage inside one volume directory quarantines that volume.
//
// It syncs each directory before it trusts the names in it, and refuses if that
// fails: a process that ended between the rename of an entry and the sync of its
// directory left a name that a power cut can still take away. A promise answered
// from such a name would not be on disk (N2).
func Open(ctx context.Context, root Root, cfg Config) (*Store, error) {
	if root == nil || !cfg.Cluster.Valid() || !cfg.Generation.Valid() {
		return nil, fmt.Errorf("%w: store configuration", ErrInvalid)
	}
	s := &Store{root: root, cfg: cfg, volumes: map[Lineage]*volumeState{}}
	if err := s.loadTree(ctx); err != nil {
		return nil, err
	}
	s.publish()
	return s, nil
}

// view returns the current snapshot, or an error for an unusable store.
func (s *Store) view() (*snapshot, error) {
	if s.root == nil {
		return nil, fmt.Errorf("%w: store not opened", ErrInvalid)
	}
	v := s.snap.Load()
	if v.failed != nil {
		return nil, fmt.Errorf("%w: %v", ErrFailed, v.failed)
	}
	return v, nil
}

// Floor returns a copy of a volume's published floor. It never blocks.
func (s *Store) Floor(l Lineage) (Floor, error) {
	v, err := s.view()
	if err != nil {
		return Floor{}, err
	}
	st := v.volumes[l]
	if st.quarantined != nil {
		return Floor{}, st.quarantined
	}
	f := Floor{PromiseBytes: bytes.Clone(st.floor.PromiseBytes)}
	if st.floor.Promise != nil {
		p := *st.floor.Promise
		p.Exclusions = append([]record.NormalRef(nil), p.Exclusions...)
		f.Promise = &p
	}
	if st.floor.Counter != nil {
		c := *st.floor.Counter
		f.Counter = &c
	}
	return f, nil
}

// Closed returns nil only if auth belongs to the node's lineage and every one
// of its volumes is unretired and has a complete, unquarantined floor whose
// effective epoch is at most the volume's epoch. Anything else refuses (fail
// closed); a volume an installed kind 19 retired refuses whatever the epoch
// and before its startup floor is complete (ErrRetired). It reads the
// published snapshot only: bounded by the authority's volumes, it never
// waits for a write, a sync or a grant read.
func (s *Store) Closed(auth record.NormalAuthority) error {
	v, err := s.view()
	if err != nil {
		return err
	}
	if auth.Cluster != s.cfg.Cluster || auth.RecoveryGeneration != s.cfg.Generation {
		return ErrForeignGeneration
	}
	for _, nv := range auth.Volumes {
		l := Lineage{auth.Cluster, auth.RecoveryGeneration, nv.Volume}
		st, ok := v.volumes[l]
		switch {
		case ok && st.quarantined != nil:
			return st.quarantined
		case ok && st.retired != nil:
			return st.retired.refusal()
		case !ok || !st.complete:
			return st.incomplete(l)
		}
		if err := st.floor.below(nv); err != nil {
			return err
		}
	}
	return nil
}

// Unread is why a grant read of Startup needs a person (ErrGrantDenied or
// ErrGrantUnreadable), from then until a read is answered, else nil. It never
// blocks.
func (s *Store) Unread(l Lineage) error {
	v, err := s.view()
	if err != nil {
		return nil // Closed and Startup say that the store failed
	}
	return v.volumes[l].unread
}

// Shut tells whether the control root alone closes auth: a loss record, damage, or a floor
// above a volume's epoch. It does not need the startup floor, so it answers while etcd is
// away. Nil is no leave to act; only Closed gives that.
func (s *Store) Shut(auth record.NormalAuthority) error {
	err := s.Closed(auth)
	if !errors.Is(err, ErrIncomplete) {
		return err
	}
	v, err := s.view()
	if err != nil {
		return err
	}
	for _, nv := range auth.Volumes {
		st := v.volumes[Lineage{auth.Cluster, auth.RecoveryGeneration, nv.Volume}]
		switch {
		case st.quarantined != nil:
			return st.quarantined
		case st.retired != nil:
			return st.retired.refusal()
		}
		if err := st.floor.below(nv); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) usable() error {
	if s.root == nil {
		return fmt.Errorf("%w: store not opened", ErrInvalid)
	}
	if s.failed != nil {
		return fmt.Errorf("%w: %v", ErrFailed, s.failed)
	}
	return nil
}

func (s *Store) volume(l Lineage) *volumeState {
	v := s.volumes[l]
	if v == nil {
		v = &volumeState{}
		s.volumes[l] = v
	}
	return v
}

// ready returns a volume whose startup floor is complete and unquarantined.
// It never inserts a state for an unknown volume.
func (s *Store) ready(l Lineage) (*volumeState, error) {
	v := s.volumes[l]
	switch {
	case v != nil && v.quarantined != nil:
		return nil, v.quarantined
	case v == nil || !v.complete:
		return nil, v.incomplete(l)
	}
	return v, nil
}

func quarantine(l Lineage, detail string) error {
	return fmt.Errorf("%w: volume %v: %s", ErrQuarantined, l.Volume, detail)
}

// loadTree walks promise-v1/<cluster>/<generation>/<volume>.
func (s *Store) loadTree(ctx context.Context) error {
	clusters, err := s.subdirs(ctx, storeRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, c := range clusters {
		gens, err := s.subdirs(ctx, storeRoot+"/"+c.String())
		if err != nil {
			return err
		}
		for _, g := range gens {
			vols, err := s.subdirs(ctx, storeRoot+"/"+c.String()+"/"+g.String())
			if err != nil {
				return err
			}
			for _, v := range vols {
				l := Lineage{c, g, v}
				if err := s.root.SyncDir(ctx, lineageDir(l)); err != nil {
					return fmt.Errorf("promise store: %w", err)
				}
				st := s.volume(l)
				st.floor, st.retired, st.quarantined = s.loadVolume(ctx, l)
			}
		}
	}
	return nil
}

// subdirs syncs and lists a tree level; every entry must be a directory named by a
// canonical UUID, or the whole load fails closed.
func (s *Store) subdirs(ctx context.Context, dir string) ([]record.UUID, error) {
	if err := s.root.SyncDir(ctx, dir); err != nil {
		return nil, fmt.Errorf("promise store: %w", err)
	}
	entries, err := s.list(ctx, dir)
	if err != nil {
		return nil, err
	}
	var out []record.UUID
	for _, e := range entries {
		u, err := fsapi.ParseUUID(e.Name)
		if err != nil || !u.Valid() || !e.Info.Mode.IsDir() {
			return nil, fmt.Errorf("promise store: unexpected entry %s/%s", dir, e.Name)
		}
		out = append(out, u)
	}
	return out, nil
}

func (s *Store) list(ctx context.Context, dir string) ([]vfs.Entry, error) {
	d, err := s.root.OpenDir(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = d.Close() }()
	var out []vfs.Entry
	for {
		page, err := d.ReadDir(ctx, vfs.MaxReadDir)
		out = append(out, page...)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// loadVolume decodes every entry of one volume and returns its floor and its
// retirement, if any, or a quarantine error for any damage.
func (s *Store) loadVolume(ctx context.Context, l Lineage) (Floor, *Retirement, error) {
	entries, err := s.list(ctx, lineageDir(l))
	if err != nil {
		return Floor{}, nil, quarantine(l, err.Error())
	}
	var f Floor
	var retired *Retirement
	var seen [][2]uint64
	for _, e := range entries {
		if isTemporary(e) {
			continue // an unacknowledged write: never renamed into place
		}
		if e.Name == retiredName && e.Info.Mode.IsRegular() {
			if retired, err = s.loadRetirement(ctx, l); err != nil {
				return Floor{}, nil, quarantine(l, e.Name+": "+err.Error())
			}
			continue
		}
		kind, ep, t, ok := parseName(e.Name)
		if !ok || !e.Info.Mode.IsRegular() {
			return Floor{}, nil, quarantine(l, "unexpected entry "+e.Name)
		}
		if err := s.loadEntry(ctx, l, e.Name, kind, ep, t, &f); err != nil {
			return Floor{}, nil, quarantine(l, e.Name+": "+err.Error())
		}
		seen = append(seen, [2]uint64{ep, t})
	}
	if crossed(seen) {
		return Floor{}, nil, quarantine(l, "crossed counters")
	}
	return f, retired, nil
}

// crossed reports whether two (Epoch, Term) pairs do not rise together.
func crossed(seen [][2]uint64) bool {
	for i := range seen {
		for j := range seen {
			if (seen[i][0] < seen[j][0]) != (seen[i][1] < seen[j][1]) || (seen[i][0] == seen[j][0]) != (seen[i][1] == seen[j][1]) {
				return true
			}
		}
	}
	return false
}

// isTemporary accepts only a regular file named by a valid entry name (a
// promise, counter or retirement entry) plus ".tmp"; any other stray entry
// quarantines.
func isTemporary(e vfs.Entry) bool {
	base, ok := strings.CutSuffix(e.Name, tmpSuffix)
	if !ok || !e.Info.Mode.IsRegular() {
		return false
	}
	if base == retiredName {
		return true
	}
	_, _, _, ok = parseName(base)
	return ok
}

func (s *Store) loadEntry(ctx context.Context, l Lineage, name string, kind entryKind, e, t uint64, f *Floor) error {
	b, err := s.read(ctx, lineageDir(l)+"/"+name)
	if err != nil {
		return err
	}
	if kind == counterEntry {
		c, err := matchCounter(b, l, e, t)
		if err != nil {
			return err
		}
		if f.Counter == nil || c.Epoch > f.Counter.Epoch {
			f.Counter = &c
		}
		return nil
	}
	p, body, err := matchPromise(b, l, e, t)
	if err != nil {
		return err
	}
	if f.Promise == nil || p.Epoch > f.Promise.Epoch {
		f.Promise, f.PromiseBytes = &p, body
	}
	return nil
}

func (s *Store) read(ctx context.Context, name string) ([]byte, error) {
	info, err := s.root.Stat(ctx, name)
	if err != nil {
		return nil, err
	}
	if info.Size <= 0 || info.Size > maxEntryBytes {
		return nil, codecError("size")
	}
	f, err := s.root.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b := make([]byte, info.Size)
	if _, err := f.ReadAt(ctx, b, 0); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return b, nil
}

// ensureDir creates each level of a lineage directory and syncs its parent.
// The parent is synced even when the level exists: an earlier lifetime may
// have crashed between Mkdir and SyncDir.
func (s *Store) ensureDir(ctx context.Context, l Lineage) error {
	parent := "."
	for _, part := range []string{storeRoot, l.Cluster.String(), l.Generation.String(), l.Volume.String()} {
		dir := part
		if parent != "." {
			dir = parent + "/" + part
		}
		if err := s.root.Mkdir(ctx, dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if err := s.root.SyncDir(ctx, parent); err != nil {
			return err
		}
		parent = dir
	}
	return nil
}

// writeEntry makes one entry durable: a temporary sibling is written and
// synced, renamed into place and the directory synced. A crash leaves either
// no entry or the complete one (a leftover temporary is ignored on load). The
// end of ctx does not stop it: an error here fails the store for good (fail),
// and a caller that gave up is no reason for that.
func (s *Store) writeEntry(ctx context.Context, l Lineage, name string, b []byte) error {
	ctx = context.WithoutCancel(ctx)
	if err := s.ensureDir(ctx, l); err != nil {
		return err
	}
	dir := lineageDir(l)
	tmp := dir + "/" + name + tmpSuffix
	f, err := s.root.Open(ctx, tmp, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if n, err := f.WriteAt(ctx, b, 0); err != nil || n != len(b) {
		_ = f.Close()
		return errors.Join(err, io.ErrShortWrite)
	}
	if err := f.Sync(ctx); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// Exclusive: Rename would replace an existing entry, so refuse one.
	if _, err := s.root.Stat(ctx, dir+"/"+name); !errors.Is(err, fs.ErrNotExist) {
		return errors.Join(fmt.Errorf("promise store: entry %s already exists", name), err)
	}
	if err := s.root.Rename(ctx, tmp, dir+"/"+name); err != nil {
		return err
	}
	return s.root.SyncDir(ctx, dir)
}

// fail poisons the store after a write error.
func (s *Store) fail(err error) error {
	s.failed = err
	s.publish()
	return fmt.Errorf("%w: %v", ErrFailed, err)
}

func samePromise(f Floor, body []byte) bool {
	return f.Promise != nil && bytes.Equal(f.PromiseBytes, body)
}
