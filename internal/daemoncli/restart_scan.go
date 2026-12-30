package daemoncli

import (
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"maps"
	"math"
	"os"
	"path"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/vfs"
)

// One ordered pass, single caller. The machine lists only after it has
// saved the exclusion attestation. Earlier journals must stay immutable
// for the entire scan. Neither an inspection nor a partial tail authorizes
// a write, a release or a change to the serving gate.
func orderedRestart(journal segment.Backend, current record.UUID, limits segment.OriginLimits) normalnode.RestartConfig {
	cfg := daemonRestart(journal, current)
	disk := &restartDisk{journal: segment.ReadOnly(journal), current: current, limits: limits}
	cfg.Store, cfg.RecordExclusion = nil, true
	cfg.Disk, cfg.Streams = disk, disk.list
	cfg.SyncReports = func(ctx context.Context, expected []recovery.ReportPrefix) error {
		return disk.syncReports(ctx, journal, expected)
	}
	return cfg
}

type restartDisk struct {
	unwiredRestart // Append and Release still refuse.
	journal        segment.Backend
	current        record.UUID
	limits         segment.OriginLimits
	pending        []record.OriginStream
	copies         restartCopies
	files          restartBudget
	origins        []recovery.ReportPrefix
	local          map[string]*restartEntry
	floorOf        func() *record.ReportFloor // node A's floor for this return, or nil
	floor          *record.ReportFloor        // as of the last list
	scan           recovery.Scan              // the last one
	first          *restartDisk               // of the first pass of this return, for a later one
}

// again is d for one more pass over the same journal. What lies up to the floor is read once
// in a return, for a journal can be long. A later pass compares the metadata of these files.
func (d *restartDisk) again() *restartDisk {
	return &restartDisk{journal: d.journal, current: d.current, limits: d.limits, floorOf: d.floorOf, first: d}
}

// maxAbove is how many entries of a journal a return takes, or how many above the floor. Those
// below it are only counted: node A has as many.
const maxAbove = 4096

func (d *restartDisk) list(ctx context.Context, a record.NormalAuthority, p record.Launch) ([]record.OriginStream, error) {
	d.pending = nil
	d.origins, d.local = nil, nil
	d.copies = restartCopies{}
	if !d.current.Valid() || !p.Node.Valid() || !p.Incarnation.Valid() {
		return nil, errRestartNotWired
	}
	dirs := &restartBudget{Backend: d.journal, entries: 64, directories: true}
	streams, err := normalnode.EarlierStreams(ctx, dirs, a, p.Node, d.current)
	if err != nil {
		return nil, err
	}
	d.pending = slices.Clone(streams)
	d.copies = restartCopies{a: a, previous: p, claims: make(map[record.OriginStream][]restartClaim)}
	if d.floor = nil; d.floorOf != nil {
		d.floor = d.floorOf()
	}
	if d.floor.At() > math.MaxInt32 || d.first != nil && !d.floor.Equal(d.first.floor) {
		return nil, errRestartInventory
	}
	d.files = restartBudget{Backend: d.journal, entries: maxAbove + int(d.floor.At()), bytes: 64 << 20, listed: make(map[string]*restartEntry), floor: d.floor.At()}
	if d.first != nil && d.floor != nil {
		d.files.known = d.first.files.listed
	}
	return streams, nil
}

func (d *restartDisk) Scan(ctx context.Context, s record.OriginStream) (recovery.Scan, error) {
	if len(d.pending) == 0 || d.pending[0] != s {
		d.pending = nil
		d.local = nil
		return recovery.Scan{}, errors.New("restart: stream outside the current inventory")
	}
	var scan recovery.Scan
	var err error
	if d.files.known != nil {
		if d.first.scan.Stream != s {
			return recovery.Scan{}, errRestartInventory
		}
		scan, err = d.first.scan.Again(ctx, &d.files, d.limits)
	} else {
		scan, err = recovery.ScanStreamAbove(ctx, &d.files, s, d.limits, d.floor)
	}
	if err == nil {
		err = d.copies.remember(scan)
	}
	if err == nil && len(d.pending) == 1 {
		d.local = maps.Clone(d.files.listed)
		err = d.copies.verify(ctx, &d.files, d.limits)
	}
	if err != nil {
		d.pending = nil
		d.local = nil
		return recovery.Scan{}, err
	}
	d.scan = scan
	d.origins = append(d.origins, scan.Prefix())
	d.pending = d.pending[1:]
	return scan, nil
}

// Limit the whole pass, including directory discovery, before retaining
// frames in memory. An anchor would require a separately verified baseline.
type restartBudget struct {
	segment.Backend
	directories bool
	entries     int
	bytes       int64
	listed      map[string]*restartEntry
	opened      map[string]vfs.Info
	// Frames up to floor cost no bytes: nothing keeps them. Those of a pass before are known.
	floor uint64
	known map[string]*restartEntry
}

type restartDir struct {
	vfs.Dir
	budget *restartBudget
	dir    string
}

func (b *restartBudget) OpenDir(ctx context.Context, path string) (vfs.Dir, error) {
	dir, err := b.Backend.OpenDir(ctx, path)
	if err != nil {
		return nil, err
	}
	if !b.directories {
		info, err := dir.Stat(ctx)
		if err != nil {
			return nil, errors.Join(err, dir.Close())
		}
		if b.opened == nil {
			b.opened = make(map[string]vfs.Info)
		}
		b.opened[path] = info
	}
	return restartDir{dir, b, path}, nil
}

func (d restartDir) ReadDir(ctx context.Context, n int) ([]vfs.Entry, error) {
	entries, err := d.Dir.ReadDir(ctx, n)
	b := d.budget
	if len(entries) > b.entries {
		return nil, segment.ErrLimit
	}
	b.entries -= len(entries)
	for _, e := range entries {
		if b.directories {
			continue
		}
		n, frame := segment.FrameNumber(e.Name)
		if !frame {
			if _, seal := segment.SealNumber(e.Name); !seal {
				return nil, errors.New("restart: only untrimmed streams are supported")
			}
		}
		name := path.Join(d.dir, e.Name)
		if frame && n <= b.floor {
			if e.Info.Size < 0 || b.listed[name] != nil {
				return nil, segment.ErrCorrupt
			}
			entry := &restartEntry{info: e.Info}
			if b.known != nil {
				old := b.known[name]
				if old == nil || !old.read || old.info != e.Info {
					return nil, errRestartInventory
				}
				*entry = *old
			}
			b.listed[name] = entry
			continue
		}
		if e.Info.Size < 0 || e.Info.Size > b.bytes {
			return nil, segment.ErrLimit
		}
		if b.listed[name] != nil {
			return nil, segment.ErrCorrupt
		}
		b.listed[name] = &restartEntry{info: e.Info}
		b.bytes -= e.Info.Size
	}
	return entries, err
}

// Also check the descriptor on the second read, when ScanStream decodes
// each verified frame for the reports.
func (b *restartBudget) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := b.Backend.Open(ctx, name, flag, mode)
	if err != nil {
		return nil, err
	}
	if st, ok := f.(vfs.Statter); ok {
		info, err := st.Stat(ctx)
		if err != nil {
			return nil, errors.Join(err, f.Close())
		}
		entry := b.listed[name]
		if entry != nil && entry.info == info && info.Mode == 0600 && info.Links == 1 && info.UID == uint32(os.Geteuid()) {
			return restartFile{f, entry}, nil
		}
	}
	return nil, errors.Join(segment.ErrCorrupt, f.Close())
}

type restartEntry struct {
	info   vfs.Info
	digest record.Hash
	read   bool
}

type restartFile struct {
	vfs.File
	entry *restartEntry
}

func (f restartFile) Stat(ctx context.Context) (vfs.Info, error) {
	if err := ctx.Err(); err != nil {
		return vfs.Info{}, err
	}
	return f.entry.info, nil
}

// Inspection and report construction each read the entire frame.
// Never combine one verified prefix with different interior bytes.
func (f restartFile) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	if off != 0 || int64(len(p)) != f.entry.info.Size {
		return 0, segment.ErrCorrupt
	}
	n, err := f.File.ReadAt(ctx, p, off)
	if err != nil || n != len(p) {
		return n, err
	}
	h := sha256.Sum256(p)
	if f.entry.read && f.entry.digest != h {
		return 0, segment.ErrCorrupt
	}
	f.entry.digest, f.entry.read = h, true
	return n, nil
}
