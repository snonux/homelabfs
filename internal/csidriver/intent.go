//go:build linux

package csidriver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/csirecord"
)

// intent says that a stage of a view was, or was about to be, asked for by this
// guest boot. It is durable before the first request is sent, so a driver that
// restarts knows every view that the host may have staged for it, although no
// mount record was ever written. There is one per view, kept for good.
type intent struct {
	Format uint64
	Volume csirecord.ID
	View   string
	Boot   csirecord.ID
	// Authority is the one that the last request carried.
	Authority csirecord.Authority
	// Answered: that request and every earlier one to the same daemon got an
	// answer that settles it, so none can take effect late.
	Answered bool
}

const (
	intentFormat = 1
	intentSuffix = ".json"
)

func (i intent) view() view   { return view{i.Volume, i.View} }
func (i intent) name() string { return i.Volume.String() + "." + i.View + intentSuffix }

// loadIntents reads every intent. One that cannot be read fails the start: it
// may be the only trace of a claim.
func loadIntents(dir string) (map[view]intent, error) {
	st, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); !ok || !st.IsDir() || int(sys.Uid) != os.Geteuid() || st.Mode().Perm()&0o022 != 0 {
		return nil, fmt.Errorf("%s is no directory that only this user can write to", dir)
	}
	names, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := map[view]intent{}
	for _, n := range names {
		if !strings.HasSuffix(n.Name(), intentSuffix) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, n.Name()))
		if err != nil {
			return nil, err
		}
		var i intent
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err := d.Decode(&i); err != nil {
			return nil, fmt.Errorf("intent %s: %w", n.Name(), err)
		}
		if _, err := parseHandle(i.view().handle()); err != nil || i.Format != intentFormat || !i.Boot.Valid() || i.Authority.Check() != nil || i.name() != n.Name() {
			return nil, fmt.Errorf("intent %s is incomplete or misnamed", n.Name())
		}
		out[i.view()] = i
	}
	return out, nil
}

// fsync is a variable so that a test can fail it, or save its time.
var fsync = (*os.File).Sync

// saveIntent replaces the view's intent atomically and durably.
func saveIntent(dir string, i intent) error {
	raw, err := json.Marshal(i)
	if err != nil {
		return err
	}
	name := filepath.Join(dir, i.name())
	f, err := os.OpenFile(name+".tmp", os.O_CREATE|os.O_WRONLY|os.O_TRUNC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(raw, '\n'))
	if err := errors.Join(err, fsync(f), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(name+".tmp", name); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(fsync(d), d.Close())
}
