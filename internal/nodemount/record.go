//go:build linux

package nodemount

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Identity names one staged mount or one publication of it.
type Identity struct {
	Volume string `json:"volume"`
	View   string `json:"view"`
	// Stage is the host's stage generation s.
	Stage uint64 `json:"stage"`
	// Publication is the host's publication generation g of a pod target; 0
	// for the staged mount itself.
	Publication uint64 `json:"publication,omitempty"`
}

func (id Identity) older(than Identity) bool {
	return id.Stage < than.Stage || id.Stage == than.Stage && id.Publication < than.Publication
}

// Phase is the durable state of a record.
type Phase string

// Phases. PhaseUnmounted and PhaseRebooted retire the generation.
const (
	PhaseMounting   Phase = "mounting"          // intent recorded; the child may run
	PhaseMounted    Phase = "mounted"           // identity verified
	PhaseFailed     Phase = "failed"            // nothing is mounted; the same generation may try again
	PhaseUnmounting Phase = "unmounting"        // must be unmounted; never goes back
	PhaseUnmounted  Phase = "unmounted"         // proven gone
	PhaseRebooted   Phase = "ended-with-reboot" // the guest rebooted; no umount was seen
)

func (p Phase) retired() bool { return p == PhaseUnmounted || p == PhaseRebooted }

// Outcome says how a Wait ended.
type Outcome string

// Outcomes. A wait that gave up can still end as OutcomeUnmounted later.
const (
	OutcomePending    Outcome = "pending"
	OutcomeUnmounted  Outcome = "unmounted"
	OutcomeBusy       Outcome = "busy"              // gave up on EBUSY
	OutcomeBlocked    Outcome = "blocked"           // an attempt has not returned
	OutcomeFailed     Outcome = "failed"            // gave up on another error
	OutcomeSuperseded Outcome = "superseded"        // the server restarted again
	OutcomeRebooted   Outcome = "ended-with-reboot" // the guest rebooted
)

// Wait is one unmount effort: every attempt on one mount under one export
// authority. Times are on CLOCK_BOOTTIME of the record's boot.
type Wait struct {
	Mount     int      `json:"mount"` // Record.Mounts when it was made
	Authority string   `json:"authority"`
	Window    bool     `json:"window"` // the authority had changed: 15 s of retries
	Stop      StopKind `json:"server_stop"`
	Attempts  int      `json:"attempts"`

	First     time.Duration `json:"first_boottime_ns"`
	FirstWall time.Time     `json:"first_wall"`
	// GaveUp, Done and Gone are measured from First; 0 while it has not
	// happened. Done is the end of the umount: the target is free. Only it
	// counts for the 15 s window and gate G8.
	GaveUp time.Duration `json:"gave_up_ns,omitempty"`
	Done   time.Duration `json:"done_ns,omitempty"`
	// Gone is when a staged mount was proven gone from every namespace and
	// its superblock too. A late page can put it about 30 s after Done, which
	// is no fault. It stays 0 for a publication and for a wait of 0.
	Gone time.Duration `json:"gone_ns,omitempty"`

	Outcome Outcome `json:"outcome"`
	// UpperBound: no driver saw the umount end, so Done is when the mount was
	// found gone. An Overrun that rests on it is not proven.
	UpperBound bool `json:"upper_bound,omitempty"`
	// Overrun: a retry window ended before the umount did (gate G8 fails).
	Overrun bool `json:"overrun,omitempty"`
	// Defect is DefectRetryAfterCleanStop or empty.
	Defect string `json:"defect,omitempty"`
}

// DefectRetryAfterCleanStop marks a wait after a clean server stop, where gate
// G8 requires that the first attempt works.
const DefectRetryAfterCleanStop = "umount-retry-after-clean-stop"

// Observed is the mount that a record's own child made.
type Observed struct {
	MountID int    `json:"mount_id"`
	Device  string `json:"device"`
	Source  string `json:"source"`
}

func observe(e mountEntry) *Observed {
	return &Observed{MountID: e.ID, Device: e.Device, Source: e.Source}
}

// Record is the node's durable record of one mount.
type Record struct {
	Format   int      `json:"format"`
	ID       Identity `json:"id"`
	Target   string   `json:"target"`
	Staged   string   `json:"staged,omitempty"` // the staged mount that a publication binds
	Source   string   `json:"source"`
	Port     uint16   `json:"port"`
	ReadOnly bool     `json:"read_only"`
	FileID   uint64   `json:"file_id"`
	BootID   string   `json:"boot_id"`

	Phase          Phase     `json:"phase"`
	Mounts         int       `json:"mounts"` // mount children started
	MountAuthority string    `json:"mount_authority,omitempty"`
	Observed       *Observed `json:"observed,omitempty"`
	Child          string    `json:"child,omitempty"` // "mount" or "umount" while one may run
	// Mismatch is why the identity check refused the mount.
	Mismatch string `json:"mismatch,omitempty"`
	// Retiring: Unmount was called for this generation. Until it succeeds
	// nothing else may take the record out of PhaseUnmounting.
	Retiring bool   `json:"retiring,omitempty"`
	Waits    []Wait `json:"waits,omitempty"`
}

// Abnormal reports why the volume is to be reported abnormal, or "".
func (r Record) Abnormal() string {
	if r.Phase == PhaseUnmounting && len(r.Waits) > 0 && r.Waits[len(r.Waits)-1].GaveUp > 0 {
		return "umount-" + string(r.Waits[len(r.Waits)-1].Outcome)
	}
	return ""
}

func (r Record) bind() bool { return r.Staged != "" }

// Holds reports whether the record stands for a mount that may exist.
func (r Record) Holds() bool { return r.Phase != "" && r.Phase != PhaseFailed && !r.Phase.retired() }

// openWait returns the wait of the current mount that has not ended yet, or nil.
func (r *Record) openWait() *Wait {
	n := len(r.Waits)
	if n == 0 || r.Waits[n-1].Mount != r.Mounts || r.Waits[n-1].Outcome == OutcomeUnmounted {
		return nil
	}
	return &r.Waits[n-1]
}

func (r Record) clone() Record {
	r.Waits = slices.Clone(r.Waits)
	return r
}

// same reports whether r and o ask for the same mount.
func (r Record) same(o Record) bool {
	return r.ID == o.ID && r.Target == o.Target && r.Staged == o.Staged && r.Source == o.Source &&
		r.Port == o.Port && r.ReadOnly == o.ReadOnly && r.FileID == o.FileID
}

const (
	recordFormat = 1
	recordLimit  = 1 << 20
	recordSuffix = ".json"
)

// key names the record's files: one record per target and generation, so a
// later stage never overwrites the waits of an earlier one.
func (r Record) key() string {
	h := sha256.Sum256([]byte(r.Target))
	return fmt.Sprintf("%s-s%d-g%d", hex.EncodeToString(h[:16]), r.ID.Stage, r.ID.Publication)
}

func (r Record) check() error {
	switch {
	case r.Format != recordFormat:
		return fmt.Errorf("unknown format %d", r.Format)
	case checkIdentity(r.ID) != nil || checkPath(r.Target) != nil || r.Source == "" || r.Port == 0 || r.BootID == "":
		return errors.New("incomplete record")
	case r.bind() != (r.ID.Publication != 0):
		return errors.New("publication without a staged mount, or the reverse")
	case r.Child != "" && r.Child != "mount" && r.Child != "umount":
		return fmt.Errorf("unknown child %q", r.Child)
	}
	switch r.Phase {
	case PhaseMounting, PhaseMounted, PhaseFailed, PhaseUnmounting, PhaseUnmounted, PhaseRebooted:
		return nil
	}
	return fmt.Errorf("unknown phase %q", r.Phase)
}

// fsync is a variable so that a test can see and fail each sync of save.
var fsync = (*os.File).Sync

// save replaces the record atomically and durably.
func save(dir string, r Record) error {
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if len(raw) > recordLimit {
		return errors.New("record is too large")
	}
	name := filepath.Join(dir, r.key()+recordSuffix)
	f, err := os.OpenFile(name+".tmp", os.O_CREATE|os.O_WRONLY|os.O_TRUNC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(append(raw, '\n'))
	if err := errors.Join(werr, fsync(f), f.Close()); err != nil {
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

// load reads every record. One that cannot be read fails the whole load: it may
// describe a live mount or an open window.
func load(dir string) ([]Record, error) {
	names, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []Record
	for _, n := range names {
		if !strings.HasSuffix(n.Name(), recordSuffix) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, n.Name()))
		if err != nil {
			return nil, err
		}
		var r Record
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err := d.Decode(&r); err != nil {
			return nil, fmt.Errorf("record %s: %w", n.Name(), err)
		}
		if err := r.check(); err != nil {
			return nil, fmt.Errorf("record %s: %w", n.Name(), err)
		}
		if r.key()+recordSuffix != n.Name() {
			return nil, fmt.Errorf("record %s belongs to another name", n.Name())
		}
		out = append(out, r)
	}
	return out, nil
}

func checkIdentity(id Identity) error {
	for _, s := range []string{id.Volume, id.View} {
		if s == "" || len(s) > 128 || strings.ContainsFunc(s, func(c rune) bool { return c <= ' ' || c > '~' }) {
			return fmt.Errorf("volume or view name %q", s)
		}
	}
	if id.Stage == 0 {
		return errors.New("stage generation 0")
	}
	return nil
}

func checkPath(p string) error {
	if !filepath.IsAbs(p) || filepath.Clean(p) != p || p == "/" || len(p) > 4000 ||
		strings.ContainsFunc(p, func(c rune) bool { return c < ' ' || c == 0x7f }) {
		return fmt.Errorf("path %q is not absolute and clean", p)
	}
	return nil
}

func sourceOf(server netip.Addr) string {
	if server.Is6() {
		return "[" + server.String() + "]:/"
	}
	return server.String() + ":/"
}
