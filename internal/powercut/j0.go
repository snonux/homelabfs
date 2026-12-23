package powercut

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// SyncTime is how long J0 (segment.SyncAfter over a whole journal) took.
type SyncTime struct {
	// Case is "clean" (every byte was synced before), "last-dirty" (the last
	// 4 KiB were not, as after a kill), "all-dirty" (none was; no writer
	// leaves that, it is the bound the disk sets) or "read" (one read of the
	// same files, for comparison: every start does that).
	Case     string `json:"case"`
	Segments int    `json:"segments"`
	Bytes    int64  `json:"bytes"`
	Repeats  int    `json:"repeats"`
	MinUS    int64  `json:"min_us"`
	MedianUS int64  `json:"median_us"`
	MaxUS    int64  `json:"max_us"`
}

// SyncTimes measures J0 on a new journal of total bytes in the given number of
// segments under dir, which must not exist. J0 reads no frame, so the files
// hold filler.
func SyncTimes(ctx context.Context, dir string, segments int, total int64, repeats int) ([]SyncTime, error) {
	s := segment.Stream{Volume: benchID(1), Generation: benchID(2), Configuration: benchID(3), Epoch: 1, Kind: 1}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, s.Directory()), 0o700); err != nil {
		return nil, err
	}
	backend, err := vfs.NewOS(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = backend.Close() }()
	names := segmentNames(filepath.Join(dir, s.Directory()), segments)
	size := total / int64(segments)
	sync := func() error {
		n, err := segment.SyncAfter(ctx, backend, s, segment.Limits{Segments: segments, Bytes: total}, 0)
		if err == nil && n != segments {
			err = fmt.Errorf("powercut: J0 synced %d of %d segments", n, segments)
		}
		return err
	}
	fillAll := func() error { return dirty(names, 0, size) }
	if err := fillAll(); err != nil {
		return nil, err
	}
	if err := sync(); err != nil {
		return nil, err
	}
	var out []SyncTime
	for _, c := range []struct {
		name    string
		prepare func() error
		run     func() error
	}{
		{"clean", func() error { return nil }, sync},
		{"last-dirty", func() error { return dirty(names[segments-1:], size-4096, 4096) }, sync},
		{"all-dirty", fillAll, sync},
		{"read", func() error { return nil }, func() error { return readAll(names) }},
	} {
		times, err := repeat(repeats, c.prepare, c.run)
		if err != nil {
			return out, err
		}
		out = append(out, SyncTime{Case: c.name, Segments: segments, Bytes: total, Repeats: repeats,
			MinUS: times[0], MedianUS: times[repeats/2], MaxUS: times[repeats-1]})
	}
	return out, nil
}

// repeat measures run n times, each after prepare, in microseconds, sorted.
func repeat(n int, prepare, run func() error) ([]int64, error) {
	times := make([]int64, n)
	for i := range times {
		if err := prepare(); err != nil {
			return nil, err
		}
		at := time.Now()
		if err := run(); err != nil {
			return nil, err
		}
		times[i] = max(1, time.Since(at).Microseconds())
	}
	slices.Sort(times)
	return times, nil
}

func benchID(n byte) fsapi.UUID { return fsapi.UUID{6: 0x40, 8: 0x80, 15: n} }

// segmentNames are the names a journal of that many segments has.
func segmentNames(dir string, segments int) []string {
	var names []string
	for i := range segments {
		name := fmt.Sprintf("%020d-%020d.hfj", i*100+1, i*100+100)
		if i == segments-1 {
			name = fmt.Sprintf("%020d-open.hfj", i*100+1)
		}
		names = append(names, filepath.Join(dir, name))
	}
	return names
}

// dirty writes size new bytes at off of each file and does not sync them.
func dirty(names []string, off, size int64) error {
	for _, name := range names {
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE, 0o600)
		if err != nil {
			return err
		}
		_, err = f.WriteAt(Frame(uint64(time.Now().UnixNano()), 0, 1, int(size)), off)
		if e := f.Close(); err == nil {
			err = e
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func readAll(names []string) error {
	for _, name := range names {
		f, err := os.Open(name)
		if err != nil {
			return err
		}
		_, err = io.Copy(io.Discard, struct{ io.Reader }{f})
		_ = f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
