package daemoncli

import (
	"context"
	"errors"
	"io/fs"
	"os"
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
	return cfg
}

type restartDisk struct {
	unwiredRestart // Append and Release still refuse.
	journal        segment.Backend
	current        record.UUID
	limits         segment.OriginLimits
	pending        []record.OriginStream
	files          restartBudget
}

func (d *restartDisk) list(ctx context.Context, a record.NormalAuthority, p record.Launch) ([]record.OriginStream, error) {
	d.pending = nil
	if !d.current.Valid() || !p.Node.Valid() || !p.Incarnation.Valid() {
		return nil, errRestartNotWired
	}
	dirs := &restartBudget{Backend: d.journal, entries: 64, directories: true}
	streams, err := normalnode.EarlierStreams(ctx, dirs, a, p.Node, d.current)
	if err != nil {
		return nil, err
	}
	d.pending = slices.Clone(streams)
	d.files = restartBudget{Backend: d.journal, entries: 4096, bytes: 64 << 20}
	return streams, nil
}

func (d *restartDisk) Scan(ctx context.Context, s record.OriginStream) (recovery.Scan, error) {
	if len(d.pending) == 0 || d.pending[0] != s {
		d.pending = nil
		return recovery.Scan{}, errors.New("restart: stream outside the current inventory")
	}
	scan, err := recovery.ScanStream(ctx, &d.files, s, d.limits)
	if err != nil {
		d.pending = nil
		return recovery.Scan{}, err
	}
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
}

type restartDir struct {
	vfs.Dir
	budget *restartBudget
}

func (b *restartBudget) OpenDir(ctx context.Context, path string) (vfs.Dir, error) {
	dir, err := b.Backend.OpenDir(ctx, path)
	if err != nil {
		return nil, err
	}
	return restartDir{dir, b}, nil
}

func (d restartDir) ReadDir(ctx context.Context, n int) ([]vfs.Entry, error) {
	entries, err := d.Dir.ReadDir(ctx, n)
	b := d.budget
	if len(entries) > b.entries {
		return nil, segment.ErrLimit
	}
	b.entries -= len(entries)
	if !b.directories {
		for _, e := range entries {
			if _, frame := segment.FrameNumber(e.Name); !frame {
				if _, seal := segment.SealNumber(e.Name); !seal {
					return nil, errors.New("restart: only untrimmed streams are supported")
				}
			}
			if e.Info.Size < 0 || e.Info.Size > b.bytes {
				return nil, segment.ErrLimit
			}
			b.bytes -= e.Info.Size
		}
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
		if info.Mode == 0600 && info.Links == 1 && info.UID == uint32(os.Geteuid()) {
			return f, nil
		}
	}
	return nil, errors.Join(segment.ErrCorrupt, f.Close())
}
