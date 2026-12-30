package participant

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/vfs"
)

// GateDirectory is the directory of the P7 records in a node's control root:
//
//	gate-v1/<cluster>/r<ordinal20>.hfsnfrq
const GateDirectory = "gate-v1"

const (
	gateSuffix = ".hfsnfrq"
	gateTemp   = "next" + tmpSuffix
	gateAside  = "damaged-" // before the name of a file that OpenGateLog set aside
)

// maxGateRecords bounds the files: an etcd that comes and goes makes three of them each time. The
// records of one detection are the last three, so what is removed says nothing about a gate.
const maxGateRecords = 96

// GateLog is the fence.RecordLog on the disk of a node that serves. From OpenGateLog to Close it
// holds the lock of its directory. A write that fails leaves it failed until Reopen: whether the
// record is there is not known before the disk is read again.
type GateLog struct {
	tree
	cluster record.UUID

	writes sync.Mutex // held over the disk
	lock   io.Closer  // nil once closed
	failed error

	mu      sync.Mutex // never held over the disk
	records []fence.Record

	aside []error // written by OpenGateLog alone
}

var _ fence.RecordLog = (*GateLog)(nil)

// OpenGateLog reads the whole log. A launch opens it once, so every record there is of an earlier one and decides
// nothing for this one: a file that cannot be read is set aside (Aside), or it would keep the daemon from its start. A
// directory of another version or another cluster refuses the log and stays.
func OpenGateLog(ctx context.Context, root Root, cluster record.UUID) (_ *GateLog, err error) {
	if root == nil || !cluster.Valid() {
		return nil, fmt.Errorf("%w: configuration of the gate's log", ErrInvalid)
	}
	l := &GateLog{tree: tree{root}, cluster: cluster}
	if err := l.ensureDirs(ctx, GateDirectory); err != nil {
		return nil, err
	}
	if l.lock, err = root.LockDir(ctx, GateDirectory); err != nil {
		return nil, err
	}
	if err = l.newerElsewhere(ctx, "gate-v", GateDirectory); err == nil {
		err = l.reopen(ctx, l.setAside)
	}
	if err != nil {
		return nil, errors.Join(err, l.Close())
	}
	return l, nil
}

func (l *GateLog) dir() string { return GateDirectory + "/" + l.cluster.String() }

func gateName(ordinal uint64) string { return fmt.Sprintf("r%020d%s", ordinal, gateSuffix) }

// Aside is what OpenGateLog set aside: each file by its new name, and why. The bytes are as they were.
func (l *GateLog) Aside() []error { return slices.Clone(l.aside) }

// setAside gives a damaged file a name that no record has.
func (l *GateLog) setAside(ctx context.Context, d *Damaged, name string, taken map[string]bool) error {
	to := gateAside + name
	for taken[to] {
		to = gateAside + to
	}
	taken[to] = true
	if err := l.root.Rename(ctx, d.Path, l.dir()+"/"+to); err != nil {
		return errors.Join(d, err)
	}
	l.aside = append(l.aside, &Damaged{l.dir() + "/" + to, d.err})
	return l.root.SyncDir(ctx, l.dir())
}

// refuseDamage is for a log that this launch may have written itself.
func refuseDamage(_ context.Context, d *Damaged, _ string, _ map[string]bool) error { return d }

// Reopen reads the log again, and with it whether the last write is there. What it finds is synced
// before it is trusted. Damage refuses it: the file can be of this launch.
func (l *GateLog) Reopen(ctx context.Context) error { return l.reopen(ctx, refuseDamage) }

type onDamage func(ctx context.Context, d *Damaged, name string, taken map[string]bool) error

func (l *GateLog) reopen(ctx context.Context, damaged onDamage) error {
	l.writes.Lock()
	defer l.writes.Unlock()
	if l.lock == nil {
		return errClosed
	}
	if err := l.ensureDirs(ctx, GateDirectory, l.dir()); err != nil {
		return err
	}
	clusters, err := l.dirs(ctx, GateDirectory)
	if err != nil {
		return err
	}
	if len(clusters) != 1 || clusters[0] != l.cluster {
		return corrupt("gate records of another cluster")
	}
	found, err := l.load(ctx, damaged)
	if err != nil {
		return err
	}
	l.failed = nil
	l.set(found)
	return nil
}

func (l *GateLog) load(ctx context.Context, damaged onDamage) ([]fence.Record, error) {
	entries, err := l.list(ctx, l.dir())
	if err != nil {
		return nil, err
	}
	taken := map[string]bool{}
	for _, e := range entries {
		taken[e.Name] = true
	}
	var found []fence.Record
	for _, e := range entries {
		name := l.dir() + "/" + e.Name
		if strings.HasPrefix(e.Name, gateAside) || e.Name == gateTemp && e.Info.Mode.IsRegular() {
			continue // the temporary file was never renamed, so it never was a record
		}
		raw, damage, err := l.read(ctx, name, e.Info, maxRecordBytes)
		if err != nil {
			return nil, err
		}
		var r fence.Record
		if damage == nil {
			r, damage = DecodeRecord(raw)
		}
		if damage == nil && e.Name != gateName(r.Ordinal) {
			damage = corrupt("name of a gate record")
		}
		if damage != nil {
			if err := damaged(ctx, &Damaged{name, damage}, e.Name, taken); err != nil {
				return nil, err
			}
			continue
		}
		found = append(found, r)
	}
	slices.SortFunc(found, func(a, b fence.Record) int { return strings.Compare(gateName(a.Ordinal), gateName(b.Ordinal)) })
	return found, nil
}

func (l *GateLog) set(records []fence.Record) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.records = records
}

// Records implements fence.RecordLog.
func (l *GateLog) Records() []fence.Record {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.records)
}

// Append implements fence.RecordLog. The end of ctx does not stop a write.
func (l *GateLog) Append(ctx context.Context, r fence.Record) error {
	ctx = context.WithoutCancel(ctx)
	raw, err := EncodeRecord(r)
	if err != nil {
		return err
	}
	l.writes.Lock()
	defer l.writes.Unlock()
	switch {
	case l.lock == nil:
		return errClosed
	case l.failed != nil:
		return fmt.Errorf("%w: %w", ErrFailed, l.failed)
	}
	records := l.Records()
	if n := len(records); n > 0 && r.Ordinal <= records[n-1].Ordinal {
		return fmt.Errorf("%w: ordinal %d of a gate record after %d", ErrInvalid, r.Ordinal, records[n-1].Ordinal)
	}
	if err := vfs.PublishFile(ctx, l.root, l.dir()+"/"+gateTemp, l.dir()+"/"+gateName(r.Ordinal), raw, nil); err != nil {
		l.failed = err
		return fmt.Errorf("%w: %w", ErrFailed, err)
	}
	l.set(l.shortened(ctx, append(records, r)))
	return nil
}

// shortened removes the oldest records above the bound. One that stays is removed another time.
func (l *GateLog) shortened(ctx context.Context, records []fence.Record) []fence.Record {
	for len(records) > maxGateRecords {
		err := l.root.Unlink(ctx, l.dir()+"/"+gateName(records[0].Ordinal))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			break
		}
		records = records[1:]
	}
	return records
}

// Close gives the directory back. It waits for a write that runs.
func (l *GateLog) Close() error {
	l.writes.Lock()
	defer l.writes.Unlock()
	if l.lock == nil {
		return nil
	}
	lock := l.lock
	l.lock = nil
	return lock.Close()
}
