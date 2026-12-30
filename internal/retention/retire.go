package retention

// Retiring what finished trims leave behind (task ib5;
// docs/spec/Checkpoints-W3-cleanup.md). Nothing here is ever read as
// permission, so removing it changes no decision; what cannot be judged stays.

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"regexp"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Names of a trim's files: intentPrefix and spoolPrefix come before the lease.
const (
	intentPrefix  = "reclaim-"
	spoolPrefix   = "tmp-"
	releaseSuffix = "-release"
	anchorSuffix  = "-anchor"
)

var spooledByTrim = regexp.MustCompile("^" + spoolPrefix + "[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}(" + releaseSuffix + "|" + anchorSuffix + ")$")

// RetireIntents unlinks the reclaim intents of stream, src's, that an earlier,
// complete release wrote, and returns how many. Complete means: src, opened
// or reopened after its last trim, holds nothing below its authoritative
// RELEASE anchor. The intents of that anchor's own release stay as evidence.
// So does every file that is not a whole intent under its own lease's name,
// or belongs to another stream or another origin journal's release.
func RetireIntents(ctx context.Context, fsys segment.Backend, dir string, stream record.OriginStream, src *segment.OriginSource) (int, error) {
	anchors := src.Anchors()
	if len(anchors) == 0 || len(src.LowerInstances()) > 0 || src.Remnant() {
		return 0, nil
	}
	top := anchors[len(anchors)-1]
	if top.Basis != segment.AnchorRelease {
		return 0, nil
	}
	old := func(in ReclaimIntent) bool {
		return in.Last.Stream == stream && in.Last.Sequence < top.First &&
			in.Release.Stream == top.Ref.Stream && in.Release.Sequence < top.Ref.Sequence
	}
	return retireIntents(ctx, fsys, dir, old)
}

// RetireIntentsOf unlinks the intents of the streams that gone accepts, whose journals were removed as a whole.
func RetireIntentsOf(ctx context.Context, fsys segment.Backend, dir string, gone func(record.OriginStream) bool) (int, error) {
	return retireIntents(ctx, fsys, dir, func(in ReclaimIntent) bool { return gone(in.Last.Stream) })
}

func retireIntents(ctx context.Context, fsys segment.Backend, dir string, old func(ReclaimIntent) bool) (int, error) {
	return retire(ctx, fsys, dir, func(name string) (bool, error) {
		if !strings.HasPrefix(name, intentPrefix) {
			return false, nil
		}
		b, err := readFile(ctx, fsys, dir+"/"+name)
		if err != nil {
			return false, err
		}
		in, err := DecodeReclaimIntent(b)
		return err == nil && name == intentPrefix+in.Lease.String() && old(in), nil
	})
}

// RetireSpooled unlinks the spool files that crashed trims left, and returns
// how many. The caller must be the only trimmer on b, with no trim running
// and none whose outcome is unsettled: every stream trimmed before was opened
// or reopened since. Files of a resync install have other names and stay,
// since one may be running.
func RetireSpooled(ctx context.Context, b segment.Backend) (int, error) {
	n, err := retire(ctx, b, segment.OriginSpool, func(name string) (bool, error) {
		return spooledByTrim.MatchString(name), nil
	})
	if errors.Is(err, fs.ErrNotExist) && n == 0 {
		return 0, nil // nothing was ever published
	}
	return n, err
}

// retire unlinks every file of dir that old accepts and syncs dir once. A
// file that cannot be judged stays, is reported and does not hold up others.
func retire(ctx context.Context, fsys segment.Backend, dir string, old func(name string) (bool, error)) (n int, err error) {
	names, err := listDir(ctx, fsys, dir)
	if err != nil {
		return 0, err
	}
	for _, name := range names {
		if cerr := ctx.Err(); cerr != nil {
			err = errors.Join(err, cerr)
			break
		}
		ok, jerr := old(name)
		if err = errors.Join(err, jerr); !ok {
			continue
		}
		if uerr := fsys.Unlink(ctx, dir+"/"+name); uerr != nil {
			err = errors.Join(err, uerr)
			break
		}
		n++
	}
	if n > 0 {
		err = errors.Join(err, fsys.SyncDir(context.WithoutCancel(ctx), dir))
	}
	return n, err
}

func listDir(ctx context.Context, fsys segment.Backend, dir string) (names []string, retErr error) {
	d, err := fsys.OpenDir(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	for {
		entries, err := d.ReadDir(ctx, 64)
		for _, e := range entries {
			names = append(names, e.Name)
		}
		if errors.Is(err, io.EOF) {
			return names, nil
		}
		if err != nil {
			return nil, err
		}
	}
}
