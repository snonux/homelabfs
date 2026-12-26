package daemoncli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
)

type reviewTwoJournals struct {
	a       record.NormalAuthority
	prev    record.Launch
	streams []record.OriginStream
	paths   []string
	cfg     normalnode.RestartConfig
}

func reviewScanSet(t *testing.T) reviewTwoJournals {
	t.Helper()
	journal, dir, a, s := scanJournal(t)
	later := s
	later.Journal = uuidN(8)
	other := filepath.Join(filepath.Dir(dir), later.Journal.String())
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	prev := record.Launch{Node: s.Origin, Incarnation: uuidN(17)}
	r := reviewTwoJournals{a: a, prev: prev, streams: []record.OriginStream{s, later}, cfg: orderedRestart(journal, uuidN(7), segment.OriginLimits{})}
	for i, base := range []string{dir, other} {
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: r.streams[i], Sequence: 1, Creator: prev, Operation: uuidN(31), Payload: record.OriginOpen{Segment: uuidN(85), MaximumBytes: 1024}})
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(base, segment.FrameName(1))
		if err := os.WriteFile(name, raw, 0600); err != nil {
			t.Fatal(err)
		}
		r.paths = append(r.paths, name)
	}
	return r
}

func (r reviewTwoJournals) list(t *testing.T) []record.OriginStream {
	t.Helper()
	got, err := r.cfg.Streams(t.Context(), r.a, r.prev)
	if err != nil || !slices.Equal(got, r.streams) {
		t.Fatalf("inventory %v %v", got, err)
	}
	return got
}

func TestReviewOrderedScanIsolation(t *testing.T) {
	r := reviewScanSet(t)
	if !r.cfg.ListAfterExclusion || !r.cfg.RecordExclusion || r.cfg.Store != nil || defaultServeOptions.orderLaunches {
		t.Fatal("wrong scan admission")
	}
	first, second := r.streams[0], r.streams[1]
	ctx := t.Context()
	returned := r.list(t)
	returned[0] = second
	for _, s := range []record.OriginStream{second, first} {
		if _, err := r.cfg.Disk.Scan(ctx, s); err == nil {
			t.Fatalf("wrong sequence or its continuation accepted %v", s)
		}
	}
	r.list(t)
	if _, err := r.cfg.Disk.Scan(ctx, first); err != nil {
		t.Fatal(err)
	}
	if _, err := r.cfg.Streams(ctx, r.a, record.Launch{}); err == nil {
		t.Fatal("empty launch")
	}
	if _, err := r.cfg.Disk.Scan(ctx, second); err == nil {
		t.Fatal("failed inventory retained pending stream")
	}
	r.list(t)
	for _, s := range r.streams {
		if got, err := r.cfg.Disk.Scan(ctx, s); err != nil || got.Inspection.VerifiedThrough != 1 || got.Stream != s {
			t.Fatalf("fresh scan %v %v", got.Inspection, err)
		}
	}
}

func TestReviewOrderedScanWrongJournal(t *testing.T) {
	r := reviewScanSet(t)
	raw, err := os.ReadFile(r.paths[1])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.paths[0], raw, 0600); err != nil {
		t.Fatal(err)
	}
	r.list(t)
	if _, err := r.cfg.Disk.Scan(t.Context(), r.streams[0]); !errors.Is(err, segment.ErrCorrupt) {
		t.Fatalf("same origin, volume and seq, different journal %v", err)
	}
	if _, err := r.cfg.Disk.Scan(t.Context(), r.streams[1]); err == nil {
		t.Fatal("continued after corrupt stream")
	}
}

func TestReviewOrderedScanLimitsAcrossStreams(t *testing.T) {
	for _, kind := range []string{"files", "bytes"} {
		t.Run(kind, func(t *testing.T) {
			r := reviewScanSet(t)
			r.list(t)
			d := r.cfg.Disk.(*restartDisk)
			if kind == "files" {
				d.files.entries = 1
			} else {
				info, err := os.Stat(r.paths[0])
				if err != nil {
					t.Fatal(err)
				}
				d.files.bytes = info.Size()
			}
			if _, err := d.Scan(t.Context(), r.streams[0]); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Scan(t.Context(), r.streams[1]); !errors.Is(err, segment.ErrLimit) {
				t.Fatalf("reset the %s limit on the next journal %v", kind, err)
			}
			r.list(t)
			for _, s := range r.streams {
				if _, err := d.Scan(t.Context(), s); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
