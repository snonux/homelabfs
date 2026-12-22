package filestore

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
)

// ErrBusy: the broker kept writing while the store was read.
var ErrBusy = errors.New("filestore: store kept changing while it was read")

const (
	readAttempts = 20
	readPause    = 10 * time.Millisecond
)

// Read returns the records of the store at dir and of its external tombstone
// copy at copyDir as they were at one moment, for a process that is not the
// broker. The checks on owners, modes and paths are those of Open.
//
// It takes no lock, because any lock would keep a starting broker out, and it
// writes nothing. Instead it reads everything until two reads in a row are
// equal. The broker never puts a record back to an earlier content, so nothing
// changed between the two. A store and copy that still differ after the last
// attempt are an incident.
//
// The answer is as old as the read, and its newest record may not be durable
// yet. Whoever acts on it must keep the broker from writing meanwhile.
func Read(dir, copyDir string) (fencebroker.Reader, error) {
	if err := checkPlaces(dir, copyDir, 0); err != nil {
		return nil, err
	}
	return reader{dir: dir, copyDir: copyDir, pause: readPause}.read()
}

// ReadUnprivileged is Read for tests and simulations, as OpenUnprivileged is
// Open.
func ReadUnprivileged(dir, copyDir string) (fencebroker.Reader, error) {
	return reader{dir: dir, copyDir: copyDir, uid: os.Getuid(), pause: readPause}.read()
}

type reader struct {
	dir, copyDir string
	uid          int
	pause        time.Duration
	onRead       func() // tests: before every single read
}

// snapshot is an unchanging fencebroker.Reader. It has no way to write.
type snapshot map[string][]byte

func (s snapshot) Get(name string) ([]byte, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	b, ok := s[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", fencebroker.ErrNotFound, name)
	}
	return bytes.Clone(b), nil
}

func (s snapshot) List(prefix string) ([]string, error) {
	names := slices.Sorted(maps.Keys(s))
	return slices.DeleteFunc(names, func(n string) bool { return !strings.HasPrefix(n, prefix) }), nil
}

func (s snapshot) equal(o snapshot) bool { return maps.EqualFunc(s, o, bytes.Equal) }

// read returns one moment in which store and copy agree.
func (r reader) read() (fencebroker.Reader, error) {
	var out fencebroker.Reader
	_, _, err := r.settle(func(store, copied snapshot) (err error) {
		out, err = agreed(store, copied)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func agreed(store, copied snapshot) (fencebroker.Reader, error) {
	both, err := fencebroker.ReadWithCopy(store, copied)
	if err != nil {
		return nil, err
	}
	guards, err := both.List("guard/")
	if err != nil {
		return nil, err
	}
	for _, g := range guards {
		if _, err := both.Get(g); err != nil {
			return nil, err
		}
	}
	return both, nil
}

// settle reads until two reads in a row are equal and accept likes them. An
// error can come from a record replaced in the middle of a read, so it counts
// only if it lasts. What accept refused to the end is returned with its error.
func (r reader) settle(accept func(store, copied snapshot) error) (store, copied snapshot, err error) {
	var last error
	refused := false
	for i := range readAttempts {
		if i > 0 {
			time.Sleep(r.pause)
		}
		s, c, err := r.collect()
		refused = false
		if err != nil {
			store, last = nil, err
			continue
		}
		same := store != nil && s.equal(store) && c.equal(copied)
		store, copied, last = s, c, ErrBusy
		if same {
			if last = accept(s, c); last == nil {
				return s, c, nil
			}
			refused = true
		}
	}
	if refused {
		return store, copied, last
	}
	return nil, nil, last
}

func (r reader) collect() (store, copied snapshot, err error) {
	if store, err = r.one(r.dir, layoutDirs); err != nil {
		return nil, nil, err
	}
	if copied, err = r.one(r.copyDir, copyDirs); err != nil {
		return nil, nil, fmt.Errorf("tombstone copy: %w", err)
	}
	return store, copied, nil
}

// one reads every record below dir.
func (r reader) one(dir string, dirs []string) (out snapshot, retErr error) {
	s, err := openRoot(dir, r.uid, dirs)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, s.root.Close()) }()
	r.step()
	names, err := s.List("")
	if err != nil {
		return nil, err
	}
	out = snapshot{}
	for _, n := range names {
		r.step()
		if out[n], err = s.Get(n); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (r reader) step() {
	if r.onRead != nil {
		r.onRead()
	}
}
