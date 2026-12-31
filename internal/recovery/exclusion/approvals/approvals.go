// Package approvals is exclusion.Orders from files that a person writes (task ad5, T12; docs/spec/Takeover/11-broker-process.md,
// "The approval of a stop"):
//
//	<dir>/<attempt>-<number>	one stop of one launch of one guest, for this attempt alone
//
// The file names the attempt, its own number and the guest launch, so that a copy under another name approves nothing. The SHA-256 of
// its bytes is the authorization in the request. A number counts once: a stop after one that ended UNKNOWN needs a higher one. Nothing
// here removes or changes a file.
package approvals

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

const (
	version   = 1
	maxFile   = 16 << 10
	maxNumber = 9999
	// authorizationKind is the kind of record.Artifact that a request to the broker names.
	authorizationKind = 6
	// WaitPrefix begins the name of the wait for a person, before the node whose guest is meant.
	WaitPrefix = takeover.WaitsForApproval
)

// ErrRefused is a file or a directory that approves nothing.
var ErrRefused = errors.New("approvals: refused")

// Approval is the content of a file.
type Approval struct {
	Version    int    `json:"version"`
	Attempt    string `json:"attempt"`
	Number     int    `json:"number"` // that of the file name
	Run        string `json:"run"`    // whose plan the broker has
	PlanSHA256 string `json:"plan_sha256"`
	Target     Target `json:"target"`
}

// Target is one launch of one guest.
type Target struct {
	VM          string `json:"vm"`
	Node        string `json:"node"`
	Incarnation string `json:"incarnation"`
	Launch      string `json:"launch"`
}

// TargetOf is t as a file has it.
func TargetOf(t codec.Target) Target {
	return Target{VM: t.VM.String(), Node: t.Launch.Node.String(), Incarnation: t.Launch.Incarnation.String(), Launch: t.Launch.Launch.String()}
}

// Codec is TargetOf back.
func (t Target) Codec() (codec.Target, error) {
	var ids [4]record.UUID
	for i, s := range []string{t.VM, t.Node, t.Incarnation, t.Launch} {
		if err := admin.CheckUUID(s); err != nil {
			return codec.Target{}, err
		}
		ids[i], _ = fsapi.ParseUUID(s) // checked right before
	}
	return codec.Target{VM: ids[0], Launch: codec.NodeLaunch{Node: ids[1], Incarnation: ids[2], Launch: ids[3]}}, nil
}

// Wanted is what a person is waited for. Stop is false as long as only the run is needed, for a question that stops nothing.
type Wanted struct {
	Attempt record.UUID
	Number  int    // that comes next
	File    string // its name
	Target  codec.Target
	Stop    bool
	Refused string // why the last file that is there does not count, empty if there is none
}

// Orders reads the directory anew at each call.
type Orders struct {
	dir string

	mu     sync.Mutex
	wanted *Wanted
}

var _ exclusion.Orders = (*Orders)(nil)

// Open makes dir if it is not there. It belongs to the user of the daemon alone.
func Open(dir string) (*Orders, error) {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	if err := CheckDirectory(dir); err != nil {
		return nil, err
	}
	return &Orders{dir: dir}, nil
}

// CheckDirectory refuses what is no directory of this user alone.
func CheckDirectory(dir string) error {
	var st unix.Stat_t
	if err := unix.Lstat(dir, &st); err != nil {
		return fmt.Errorf("%s: %w", dir, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != uint32(os.Geteuid()) || st.Mode&0o077 != 0 {
		return fmt.Errorf("%w: %s has to be a directory of the user of the daemon, with no access for anybody else (0700)", ErrRefused, dir)
	}
	return nil
}

// ReadPrivate is a regular file of this user that nobody else can write, of 1 to most bytes. No link is followed.
func ReadPrivate(name string, most int64) (raw []byte, err error) {
	f, err := os.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != uint32(os.Geteuid()) || st.Mode&0o022 != 0 {
		return nil, fmt.Errorf("%w: %s has to be a regular file of the user of the daemon that nobody else can write", ErrRefused, name)
	}
	raw, err = io.ReadAll(io.LimitReader(f, most+1))
	if err == nil && (len(raw) == 0 || int64(len(raw)) > most) {
		err = fmt.Errorf("%w: %s is empty or has more than %d bytes", ErrRefused, name, most)
	}
	return raw, err
}

// file is one that is there for an attempt.
type file struct {
	number        int
	raw           []byte
	run           record.UUID
	plan          record.Hash
	target        codec.Target
	authorization record.Artifact
	err           error // why it approves nothing
}

// of are the files of an attempt by their number.
func (o *Orders) of(ctx context.Context, attempt record.UUID) (out []file, err error) {
	if err := CheckDirectory(o.dir); err != nil {
		return nil, err
	}
	all, err := os.ReadDir(o.dir)
	if err != nil {
		return nil, err
	}
	for _, e := range all {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		tail, ok := strings.CutPrefix(e.Name(), attempt.String()+"-")
		n, bad := strconv.Atoi(tail)
		if !ok || bad != nil || n < 1 || n > maxNumber || strconv.Itoa(n) != tail {
			continue // a half written one has another name
		}
		f := file{number: n}
		if f.raw, f.err = ReadPrivate(filepath.Join(o.dir, e.Name()), maxFile); f.err == nil {
			f.err = f.read(attempt)
		}
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b file) int { return a.number - b.number })
	return out, nil
}

// Paper is what a file with these exact bytes approves, and how a request names it.
type Paper struct {
	Run           record.UUID
	Plan          record.Hash
	Target        codec.Target
	Authorization record.Artifact
}

// Read is the file number of an attempt, for whoever has its bytes: the node, and the host of the broker, to which a person brings the same
// ones. It refuses every other attempt or number than those in them.
func Read(raw []byte, attempt record.UUID, number int) (Paper, error) {
	f := file{number: number, raw: raw}
	if err := f.read(attempt); err != nil {
		return Paper{}, err
	}
	return Paper{Run: f.run, Plan: f.plan, Target: f.target, Authorization: f.authorization}, nil
}

// NumberOf is the number of the file that a request names, 0 if it names none of these.
func NumberOf(a record.Artifact) int {
	if n := binary.BigEndian.Uint32(a.ID[12:]); a.Kind == authorizationKind && n <= maxNumber {
		return int(n)
	}
	return 0
}

// FileName is that of a file.
func FileName(attempt record.UUID, number int) string { return fmt.Sprintf("%s-%d", attempt, number) }

func (f *file) read(attempt record.UUID) error {
	var a Approval
	if _, err := admin.StrictJSONKeys(f.raw, maxFile, &a); err != nil {
		return fmt.Errorf("%w: %w", ErrRefused, err)
	}
	target, err := a.Target.Codec()
	if err = errors.Join(err, admin.CheckUUID(a.Run)); err != nil {
		return fmt.Errorf("%w: %w", ErrRefused, err)
	}
	if err := admin.CheckHash(a.PlanSHA256); err != nil {
		return fmt.Errorf("%w: plan_sha256: %w", ErrRefused, err)
	}
	switch {
	case a.Version != version:
		return fmt.Errorf("%w: version %d is not known", ErrRefused, a.Version)
	case a.Attempt != attempt.String():
		return fmt.Errorf("%w: it is for attempt %q", ErrRefused, a.Attempt)
	case a.Number != f.number:
		return fmt.Errorf("%w: it says number %d, so it is a copy", ErrRefused, a.Number)
	}
	_, _ = hex.Decode(f.plan[:], []byte(a.PlanSHA256)) // checked above
	if f.plan == (record.Hash{}) {
		return fmt.Errorf("%w: a plan of zeros", ErrRefused)
	}
	f.run, _ = fsapi.ParseUUID(a.Run) // checked above
	f.target = target
	f.authorization = authorization(f.raw, f.number)
	return nil
}

// authorization is a file as a request names it. The last four bytes of the ID are its number, so that the log of the asks says which
// numbers are used, whatever became of the files.
func authorization(raw []byte, number int) record.Artifact {
	sum := sha256.Sum256(raw)
	a := record.Artifact{Kind: authorizationKind, Length: uint64(len(raw)), SHA256: sum}
	copy(a.ID[:], sum[:])
	a.ID[6], a.ID[8] = a.ID[6]&0x0f|0x80, a.ID[8]&0x3f|0x80
	binary.BigEndian.PutUint32(a.ID[12:], uint32(number)) //nolint:gosec // 1 to maxNumber
	return a
}

// Run implements exclusion.Orders: the run of the newest file of the attempt, whichever launch that is for. A question stops nothing.
func (o *Orders) Run(ctx context.Context, attempt record.UUID, about codec.Target) (record.UUID, error) {
	files, err := o.of(ctx, attempt)
	if err != nil {
		return record.UUID{}, err
	}
	for _, f := range slices.Backward(files) {
		if f.err == nil {
			o.wants(nil)
			return f.run, nil
		}
	}
	return record.UUID{}, o.waits(Wanted{Attempt: attempt, Target: about}, files, 1)
}

// Stop implements exclusion.Orders.
func (o *Orders) Stop(ctx context.Context, q exclusion.Order, earlier []record.Artifact) (record.Hash, record.Artifact, error) {
	next := 1
	for _, a := range earlier {
		next = max(next, int(binary.BigEndian.Uint32(a.ID[12:]))+1)
	}
	files, err := o.of(ctx, q.Attempt)
	if err != nil {
		return record.Hash{}, record.Artifact{}, err
	}
	files = slices.DeleteFunc(files, func(f file) bool { return f.number < next })
	for i := range files {
		f := &files[i]
		switch {
		case f.err != nil:
		case f.target != q.Target:
			f.err = fmt.Errorf("%w: it is for launch %s of VM %s", ErrRefused, f.target.Launch.Launch, f.target.VM)
		case f.run != q.Run:
			f.err = fmt.Errorf("%w: it is for run %s, and the newest file names %s", ErrRefused, f.run, q.Run)
		default:
			o.wants(nil)
			return f.plan, f.authorization, nil
		}
	}
	return record.Hash{}, record.Artifact{}, o.waits(Wanted{Attempt: q.Attempt, Target: q.Target, Stop: true}, files, next)
}

// waits notes what is wanted, and is the wait for it. files are those that do not count.
func (o *Orders) waits(w Wanted, files []file, next int) error {
	text := ""
	if n := len(files); n > 0 {
		last := files[n-1]
		next = last.number + 1
		w.Refused = fmt.Sprintf("%s-%d: %v", w.Attempt, last.number, last.err)
		text = "; " + w.Refused
	}
	w.Number = next
	w.File = fmt.Sprintf("%s-%d", w.Attempt, next)
	o.wants(&w)
	return takeover.WaitFor(WaitPrefix+w.Target.Launch.Node.String(), fmt.Errorf("a person has to write approval %s%s", w.File, text))
}

func (o *Orders) wants(w *Wanted) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.wanted = w
}

// Wanted is what the last call waited for, nil if it had what it needed.
func (o *Orders) Wanted() *Wanted {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.wanted == nil {
		return nil
	}
	w := *o.wanted
	return &w
}
