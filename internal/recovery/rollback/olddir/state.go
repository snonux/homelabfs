package olddir

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
)

// maxFile bounds a file that is read into memory. The files of a volume are in one, beside the authority or in a checkpoint.
const maxFile = 4 << 30

// reader makes one statement.
type reader struct {
	h        *Held
	ctx      context.Context
	named    *named
	s        rollback.Statement
	launches map[record.UUID]bool
	files    []string                    // a line for each file of Files
	promises []string                    // and of Promises
	kept     map[record.Hash]record.UUID // the losses that Retire kept beside the mark, with their transitions
	retired  []retirement
	journals journals
	// installed: there is an authority where the configuration says
	installed bool
}

func unread(name string, err error) error { return fmt.Errorf("%w: %s: %w", ErrUnread, name, err) }

// State reads all that is there, each journal from its first frame to its last, and changes nothing. A file that is damaged, a journal with a
// hole and a name that this version does not know are ErrUnread. What a crash leaves is none of these: the cut last frame of a journal, a
// file that never got its name, a dead socket. set, if valid, is the snapshot set whose records are wanted.
func (h *Held) State(ctx context.Context, set record.UUID) (rollback.Statement, error) {
	r := &reader{h: h, ctx: ctx, named: newNamed(), launches: map[record.UUID]bool{}, kept: map[record.Hash]record.UUID{}, journals: newJournals()}
	r.named.set = set
	r.s = rollback.Statement{Cluster: h.d.Cluster, Node: h.d.Node, Emergency: h.d.Emergency}
	for _, part := range []func() error{r.readLaunches, r.readControl, r.readJournals, r.readAuthorities, r.readRetired} {
		if err := errors.Join(ctx.Err(), part()); err != nil {
			return rollback.Statement{}, err
		}
	}
	return r.finish()
}

func (r *reader) finish() (rollback.Statement, error) {
	s, n := &r.s, r.named
	if h := r.h.d.Shorter; h != nil {
		missing, err := h()
		if err == nil && missing != "" {
			err = errors.New(missing)
		}
		if err != nil {
			return *s, unread(journalName, err)
		}
	}
	if n.stray != nil {
		return *s, unread(r.h.d.Control, n.stray)
	}
	if err := errors.Join(r.own(), r.missing()); err != nil {
		return *s, err
	}
	for id := range n.generations {
		s.Generations = append(s.Generations, id)
	}
	for _, l := range n.losses {
		s.Losses = append(s.Losses, l)
	}
	for h, slot := range n.slots {
		s.Slots = append(s.Slots, rollback.StatedSlot{Authority: h, Slot: slot})
	}
	s.Epoch, s.Serial = n.epoch, n.serial
	if n.set.Valid() {
		s.Set = &rollback.StatedSet{Set: n.set}
		for _, raw := range n.records {
			s.Set.Records = append(s.Set.Records, raw)
		}
		slices.SortFunc(s.Set.Records, bytes.Compare)
	}
	if m, _ := r.h.stopped.Mark(); m != nil {
		s.Shut = append(s.Shut, m.Transition)
	}
	ids := func(x, y record.UUID) int { return bytes.Compare(x[:], y[:]) }
	hashes := func(x, y record.Hash) int { return bytes.Compare(x[:], y[:]) }
	slices.SortFunc(s.Launches, ids)
	slices.SortFunc(s.Generations, ids)
	slices.SortFunc(s.Shut, ids)
	slices.SortFunc(s.Committed, hashes)
	slices.SortFunc(s.Cleared, hashes)
	slices.SortFunc(s.Slots, func(x, y rollback.StatedSlot) int { return hashes(x.Authority, y.Authority) })
	slices.SortFunc(s.Authorities, bytes.Compare)
	slices.SortFunc(s.Losses, func(x, y rollback.StatedLoss) int { return hashes(x.Frame, y.Frame) })
	slices.SortFunc(s.Joined, func(x, y rollback.StatedJoin) int {
		if c := hashes(x.Authority, y.Authority); c != 0 {
			return c
		}
		if c := ids(x.Launch.Node, y.Launch.Node); c != 0 {
			return c
		}
		return ids(x.Launch.Incarnation, y.Launch.Incarnation)
	})
	slices.Sort(s.LeftOut)
	s.Shut, s.Committed = slices.Compact(s.Shut), slices.Compact(s.Committed)
	s.Authorities = slices.CompactFunc(s.Authorities, bytes.Equal)
	s.Files, s.Promises = sumOf(r.files), sumOf(r.promises)
	return *s, nil
}

// missing wants an authority where the configuration says. Only a new daemon of a rollback may have none, and only as long as it did nothing that
// one without an authority cannot do: else the configuration names another place, or that dataset is not mounted.
func (r *reader) missing() error {
	s := &r.s
	if r.installed {
		return nil
	}
	err := fmt.Errorf("there is no authority. If this configuration is right and the node never got one, put a copy of the authority file of another node there")
	switch {
	case len(s.Authorities) > 0:
		err = errors.New("there is no authority, and earlier ones lie beside that name")
	case len(s.Streams)+len(s.Joined)+len(s.Committed)+len(s.Cleared) > 0 || s.Kept != nil:
		err = errors.New("there is no authority, and a daemon of this directory had one: it has journals, joined one or formed. Is its dataset mounted, and is this its configuration?")
	case r.h.d.Waits:
		return nil
	}
	return unread(r.h.d.Authority, err)
}

// sumOf is one hash over the lines in order. A line names the file, its length and its SHA-256. Directories are in none.
func sumOf(lines []string) record.Hash {
	slices.Sort(lines)
	return sha256.Sum256([]byte(strings.Join(lines, "")))
}

func line(name string, size int64, sum []byte) string {
	return fmt.Sprintf("%q %d %x\n", name, size, sum)
}

// read gives a file that has records, and notes it in list.
func (r *reader) read(list *[]string, as, name string) ([]byte, error) {
	var buf bytes.Buffer
	if err := r.copy(list, as, name, &buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// note is read for a file whose content names nothing.
func (r *reader) note(as, name string) error { return r.copy(&r.files, as, name, nil) }

func (r *reader) copy(list *[]string, as, name string, to *bytes.Buffer) (retErr error) {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	f, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return unread(name, err)
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return unread(name, errors.Join(errors.New("it is no regular file"), err))
	}
	sum, first := sha256.New(), &head{}
	out := io.MultiWriter(sum, first)
	if to != nil {
		if info.Size() > maxFile {
			return unread(name, fmt.Errorf("it has %d bytes", info.Size()))
		}
		to.Grow(int(info.Size()))
		out = io.MultiWriter(sum, first, to)
	}
	size, err := io.Copy(out, f)
	if err != nil {
		return unread(name, err)
	}
	if first.emergency() {
		r.s.Emergency = true
	}
	*list = append(*list, line(as, size, sum.Sum(nil)))
	return nil
}

// head keeps the beginning of a file.
type head struct{ b []byte }

func (h *head) Write(p []byte) (int, error) {
	h.b = append(h.b, p[:min(len(p), max(0, 64-len(h.b)))]...)
	return len(p), nil
}

// emergency knows the files of the emergency format by how they begin.
func (h *head) emergency() bool {
	return bytes.HasPrefix(h.b, []byte(emergency.FrameMagic)) || bytes.HasPrefix(h.b, []byte(emergency.PointerMagic)) ||
		bytes.HasPrefix(h.b, []byte("{")) && bytes.Contains(h.b, []byte(`"`+emergency.MarkerMagic+`"`))
}

// tree calls do for each file below name in the order of the names. A link or a device is an error, and so is a socket: those lie only at the
// top of the control directory.
func (r *reader) tree(name string, do func(as string, name string) error) error {
	return filepath.WalkDir(name, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return unread(name, err)
		}
		if d.IsDir() {
			return nil
		}
		as, err := filepath.Rel(r.h.d.Control, name)
		if err != nil {
			return err
		}
		return do(as, name)
	})
}

func (r *reader) readLaunches() error {
	ids, err := cluster.Launches(r.ctx, r.h.control)
	if err != nil {
		return unread(r.h.d.Control, err)
	}
	for _, id := range ids {
		r.launches[id] = true
	}
	r.s.Launches = ids
	var of struct {
		ID string `json:"cluster_id"`
	}
	raw, err := os.ReadFile(filepath.Join(r.h.d.Control, "cluster.json"))
	if err == nil {
		err = json.Unmarshal(raw, &of)
	}
	if err != nil || of.ID != r.h.d.Cluster.String() {
		return unread("cluster.json", errors.Join(fmt.Errorf("the directory is not bound to cluster %s of the configuration", r.h.d.Cluster), err))
	}
	return nil
}

// launched refuses the trace of a start that is not among the launches: then the directory, or its journals, are not what they were.
func (r *reader) launched(name string, id record.UUID) error {
	if !r.launches[id] {
		return unread(name, fmt.Errorf("it is of launch %s, and incarnations does not have that one: this directory or its journals were set back, or are of another node", id))
	}
	return nil
}

func (r *reader) readAuthorities() error {
	hashes, err := normalnode.CommittedAuthorities(r.ctx, r.h.d.Control, r.h.d.Cluster)
	if err != nil {
		return unread(r.h.d.Control, err)
	}
	r.s.Committed = hashes
	dir := filepath.Dir(r.h.d.Authority)
	if dir == r.h.d.Control {
		return nil // readControl had them
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return unread(dir, err)
	}
	for _, e := range entries {
		if r.isAuthority(e.Name()) {
			if err := r.authorityFile("authority:"+e.Name(), filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func splitSum(raw []byte) ([]byte, bool) {
	n := len(raw) - sha256.Size
	return raw[:max(n, 0)], n > 0 && sha256.Sum256(raw[:n]) == [sha256.Size]byte(raw[n:])
}
