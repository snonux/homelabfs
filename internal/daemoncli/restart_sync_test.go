package daemoncli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/vfs"
)

var errTestReportSync = errors.New("report directory sync failed")

type reportingDisk struct {
	segment.Backend
	fail  string
	dirs  []string
	files []string
}

func (d *reportingDisk) SyncDir(ctx context.Context, name string) error {
	d.dirs = append(d.dirs, name)
	if name == d.fail {
		return errTestReportSync
	}
	return d.Backend.SyncDir(ctx, name)
}

type reportingFile struct {
	vfs.File
	vfs.Statter
	d    *reportingDisk
	name string
}

func (d *reportingDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.Backend.Open(ctx, name, flag, mode)
	if err != nil || flag != os.O_RDWR {
		return f, err
	}
	return &reportingFile{f, f.(vfs.Statter), d, name}, nil
}
func (f *reportingFile) Sync(ctx context.Context) error {
	f.d.files = append(f.d.files, f.name)
	if f.name == f.d.fail {
		return errTestReportSync
	}
	return f.File.Sync(ctx)
}

func reportDiskFixture(t *testing.T) (*reportingDisk, normalnode.RestartConfig, recovery.ReportPrefix, string) {
	t.Helper()
	j, dir, a, s := scanJournal(t)
	d := &reportingDisk{Backend: j}
	prev := record.Launch{Node: s.Origin, Incarnation: uuidN(99)}
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: 1, Operation: uuidN(101), Creator: prev, Payload: record.OriginOpen{Segment: uuidN(70), MaximumBytes: 1024}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, segment.FrameName(1)), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, segment.FrameName(2)), nextFrame(t, s, 2)[:10], 0600); err != nil {
		t.Fatal(err)
	}
	cfg := orderedRestart(d, uuidN(7), segment.OriginLimits{})
	if _, err := cfg.Streams(t.Context(), a, prev); err != nil {
		t.Fatal(err)
	}
	scan, err := cfg.Disk.Scan(t.Context(), s)
	if err != nil || scan.Inspection.Torn == nil || len(d.dirs)+len(d.files) > 0 {
		t.Fatal("expected read-only inspection", err)
	}
	return d, cfg, scan.Prefix(), dir
}

func TestRestartSyncEachParent(t *testing.T) {
	d, c, p, _ := reportDiskFixture(t)
	dir := segment.OriginDirectory(p.Stream)
	files := []string{dir + "/" + segment.FrameName(1), dir + "/" + segment.FrameName(2)}
	for _, name := range append(slices.Clone(files), dir, segment.OriginSpool, filepath.Dir(dir), ".") {
		d.fail = name
		if err := c.SyncReports(t.Context(), []recovery.ReportPrefix{p}); !errors.Is(err, errTestReportSync) {
			t.Fatalf("failure at %s: %v", name, err)
		}
		d.fail, d.files, d.dirs = "", nil, nil
		if err := c.SyncReports(t.Context(), []recovery.ReportPrefix{p}); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(d.files, files) || !slices.Contains(d.dirs, dir) || !slices.Contains(d.dirs, segment.OriginSpool) {
			t.Fatal(d.files, d.dirs)
		}
	}
}

func TestRestartSyncRequiresSameInspection(t *testing.T) {
	d, c, p, dir := reportDiskFixture(t)
	for _, change := range []func(*recovery.ReportPrefix){
		func(p *recovery.ReportPrefix) { p.Through++ },
		func(p *recovery.ReportPrefix) { p.Digest[0] ^= 1 },
		func(p *recovery.ReportPrefix) { p.Torn.SHA256[0] ^= 1 },
	} {
		other := p
		change(&other)
		if err := c.SyncReports(t.Context(), []recovery.ReportPrefix{other}); err == nil || len(d.files) > 0 {
			t.Fatal("synced another report", err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, segment.FrameName(2)), make([]byte, 10), 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.SyncReports(t.Context(), []recovery.ReportPrefix{p}); err == nil {
		t.Fatal("accepted changed partial file")
	}
}

func TestRestartSyncBeforeSubmission(t *testing.T) {
	service, _, _, _, _, peer, cfg := reportService(t)
	confirm := cfg.SyncReports
	called := false
	cfg.SyncReports = func(ctx context.Context, want []recovery.ReportPrefix) error {
		called = true
		if len(want) != 1 || want[0].Through != 1 || len(peer.got) != 0 {
			t.Fatal("bad inventory or early submission")
		}
		if err := confirm(ctx, want); err != nil {
			t.Fatal(err)
		}
		return errTestReportSync
	}
	st, err := service.node.RunRestart(t.Context(), cfg)
	if !called || !errors.Is(err, errTestReportSync) || len(peer.got) != 0 || st.Phase != recovery.Reconciling || st.Readiness().ServingReady {
		t.Fatal(called, err, len(peer.got), st)
	}
}
