package participant

// The join records at a node (T12, task ad5; docs/spec/Takeover/11-broker-process.md, "The join record at the nodes"): in which
// launch of which guest a launch of a daemon runs. The end of a guest closes the daemons in it by these alone, so what is damaged
// or said in two ways is an error for its authority, and never no record.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// JoinDirectory is the directory of the join records in a node's control root, those of all nodes together:
//
//	fence-join-v1/<cluster>/<authority, 64 hex>/<node>-<incarnation>.hfsnjoi
const JoinDirectory = "fence-join-v1"

// MaxJoinAuthorities is how many authorities a store has join records of. It is asked behind C1, so what lets a takeover begin has to stay below.
const MaxJoinAuthorities = 1024

const (
	joinMagic  = "HFSNJOI\x00"
	joinSuffix = ".hfsnjoi"
	// maxJoins is the most launches under one authority. All of them go in one message.
	maxJoins          = 1024
	maxJoinsAuthority = MaxJoinAuthorities
)

// ErrJoinConflict: a launch has another join record already. A launch runs in one guest, so one of the two is wrong.
var ErrJoinConflict = errors.New("participant: the launch has another join record")

// Join says that Daemon ran in Guest, and that it could get a right under Authority from then on.
type Join struct {
	Authority record.Hash
	Daemon    record.Launch
	Guest     codec.Target
	// Generation is what a request for a stop names as the serving generation of the launch.
	Generation record.UUID
}

func (j Join) check() error {
	g := j.Guest.Launch
	if j.Authority == (record.Hash{}) || !validLaunch(j.Daemon) || !j.Guest.VM.Valid() || g.Node != j.Daemon.Node || !g.Incarnation.Valid() || !g.Launch.Valid() || !j.Generation.Valid() {
		return corrupt("join record")
	}
	return nil
}

// EncodeJoin gives the bytes of j, which are the same on every disk and in a message.
func EncodeJoin(cluster record.UUID, j Join) ([]byte, error) {
	if err := j.check(); err != nil {
		return nil, err
	}
	b := append(append([]byte(nil), cluster[:]...), j.Authority[:]...)
	b = appendTarget(appendLaunch(b, j.Daemon), j.Guest)
	return seal(joinMagic, append(b, j.Generation[:]...))
}

// DecodeJoin takes one record of cluster, and nothing behind it.
func DecodeJoin(cluster record.UUID, raw []byte) (Join, error) {
	r, err := unseal(joinMagic, raw)
	if err != nil {
		return Join{}, err
	}
	of := r.uuid()
	j := Join{Authority: r.hash(), Daemon: r.launch(), Guest: r.target(), Generation: r.uuid()}
	if r.bad || len(r.b) != 0 || of != cluster {
		return Join{}, corrupt("join record")
	}
	return j, j.check()
}

// EncodeJoins puts records into one message.
func EncodeJoins(cluster record.UUID, all []Join) ([]byte, error) {
	var out []byte
	for _, j := range all {
		raw, err := EncodeJoin(cluster, j)
		if err != nil {
			return nil, err
		}
		out = appendBytes(out, raw)
	}
	return out, nil
}

// DecodeJoins takes them all, each about authority.
func DecodeJoins(cluster record.UUID, authority record.Hash, raw []byte) (out []Join, err error) {
	for r := (&reader{b: raw}); len(r.b) > 0; {
		one := r.bytes()
		if r.bad {
			return nil, corrupt("join records")
		}
		j, err := DecodeJoin(cluster, one)
		if err == nil && j.Authority != authority {
			err = corrupt("join record of another authority")
		}
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, nil
}

// JoinStore keeps the join records of one node.
type JoinStore struct {
	tree
	cluster record.UUID

	mu     sync.Mutex // held over the disk
	lock   io.Closer  // nil once closed
	failed bool       // a write failed: the disk is read again first
	joins  map[record.Hash]*joined
}

type joined struct {
	all []Join
	err error // one of them cannot be read
}

// OpenJoinStore reads every record. Damage below the directory of an authority is that authority's alone. Any other name there can
// be what is left of an authority, so it refuses the store.
func OpenJoinStore(ctx context.Context, root Root, cluster record.UUID) (_ *JoinStore, err error) {
	if root == nil || !cluster.Valid() {
		return nil, fmt.Errorf("%w: configuration of the join records", ErrInvalid)
	}
	s := &JoinStore{tree: tree{root}, cluster: cluster}
	if err := s.ensureDirs(ctx, JoinDirectory); err != nil {
		return nil, err
	}
	if s.lock, err = root.LockDir(ctx, JoinDirectory); err != nil {
		return nil, err
	}
	if err = s.newerElsewhere(ctx, "fence-join-v", JoinDirectory); err == nil {
		err = s.load(ctx)
	}
	if err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

// Close gives the directory back.
func (s *JoinStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return nil
	}
	lock := s.lock
	s.lock = nil
	return lock.Close()
}

func (s *JoinStore) dir() string { return JoinDirectory + "/" + s.cluster.String() }

func joinName(l record.Launch) string {
	return l.Node.String() + "-" + l.Incarnation.String() + joinSuffix
}

func (s *JoinStore) load(ctx context.Context) error {
	if err := s.ensureDirs(ctx, JoinDirectory, s.dir()); err != nil {
		return err
	}
	clusters, err := s.dirs(ctx, JoinDirectory)
	if err != nil {
		return err
	}
	if len(clusters) != 1 || clusters[0] != s.cluster {
		return corrupt("join records of another cluster")
	}
	entries, err := s.list(ctx, s.dir())
	if err != nil {
		return err
	}
	found := map[record.Hash]*joined{}
	for _, e := range entries {
		var h record.Hash
		raw, err := hex.DecodeString(e.Name)
		if err != nil || len(raw) != len(h) || hex.EncodeToString(raw) != e.Name || !e.Info.Mode.IsDir() {
			return &Damaged{s.dir() + "/" + e.Name, corrupt("not the join records of an authority")}
		}
		copy(h[:], raw)
		if found[h], err = s.loadAuthority(ctx, h); err != nil {
			return err
		}
	}
	s.joins, s.failed = found, false
	return nil
}

func (s *JoinStore) loadAuthority(ctx context.Context, h record.Hash) (*joined, error) {
	dir := s.dir() + "/" + hex.EncodeToString(h[:])
	entries, err := s.list(ctx, dir)
	if err != nil {
		return nil, err
	}
	out := &joined{}
	for _, e := range entries {
		if strings.HasSuffix(e.Name, joinSuffix+tmpSuffix) && e.Info.Mode.IsRegular() {
			continue // never renamed, so nobody was told that it is here
		}
		raw, damage, err := s.read(ctx, dir+"/"+e.Name, e.Info, maxRecordBytes)
		if err != nil {
			return nil, err
		}
		var j Join
		if damage == nil {
			j, damage = DecodeJoin(s.cluster, raw)
		}
		if damage == nil && (j.Authority != h || joinName(j.Daemon) != e.Name) {
			damage = corrupt("join record of another launch")
		}
		if damage != nil {
			out.err = errors.Join(out.err, &Damaged{dir + "/" + e.Name, damage})
			continue
		}
		out.all = append(out.all, j)
	}
	return out, nil
}

// under gives what is known under an authority. The caller holds s.mu.
func (s *JoinStore) under(ctx context.Context, authority record.Hash) (*joined, error) {
	if s.lock == nil {
		return nil, errClosed
	}
	if s.failed {
		if err := s.load(ctx); err != nil {
			return nil, err
		}
	}
	if j := s.joins[authority]; j != nil {
		return j, j.err
	}
	return &joined{}, nil
}

// Joins are the records under an authority. If one of them cannot be read there are none.
func (s *JoinStore) Joins(ctx context.Context, authority record.Hash) ([]Join, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.under(ctx, authority)
	if err != nil {
		return nil, err
	}
	return append([]Join(nil), j.all...), nil
}

// Keep returns nil only once j is synced here. The same record again is no other one. A new one is written only if refuses, which may be nil,
// gives no error. It is asked while nobody can read: so whoever reads behind the moment from which it refuses sees all that is ever kept.
func (s *JoinStore) Keep(ctx context.Context, j Join, refuses func() error) error {
	raw, err := EncodeJoin(s.cluster, j)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	had, err := s.under(ctx, j.Authority)
	if err != nil {
		return err
	}
	for _, x := range had.all {
		if x == j {
			return nil
		}
		if x.Daemon == j.Daemon {
			return fmt.Errorf("%w: launch %v of node %v", ErrJoinConflict, j.Daemon.Incarnation, j.Daemon.Node)
		}
	}
	if len(had.all) >= maxJoins || s.joins[j.Authority] == nil && len(s.joins) >= maxJoinsAuthority {
		return fmt.Errorf("%w: join records", ErrFull)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if refuses != nil {
		if err := refuses(); err != nil {
			return err
		}
	}
	ctx = context.WithoutCancel(ctx)
	dir := s.dir() + "/" + hex.EncodeToString(j.Authority[:])
	name := dir + "/" + joinName(j.Daemon)
	if err = s.ensureDirs(ctx, JoinDirectory, s.dir(), dir); err == nil {
		err = vfs.PublishFile(ctx, s.root, name+tmpSuffix, name, raw, nil)
	}
	if err != nil {
		s.failed = true
		return fmt.Errorf("participant: the join record of launch %v is not known to be on the disk: %w", j.Daemon.Incarnation, err)
	}
	had.all = append(had.all, j)
	s.joins[j.Authority] = had
	return nil
}
