package diskfill

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// spoolName is the file in the journals' spool from which each frame gets its name, so that a stop leaves no half one.
const spoolName = "disk-fill.tmp"

const markFormat = "homelabfs.disk-fill/1"

// mark is what the two files of a fill say (cluster.FillBegunName, cluster.FillDoneName).
type mark struct {
	Format    string        `json:"format"`
	Authority string        `json:"authority"`
	Disks     []string      `json:"disks"`
	Journals  []markJournal `json:"journals"`
	Launches  []string      `json:"launches,omitempty"`
	Placed    []string      `json:"launches_with_a_place,omitempty"` // those of Launches that get one in the chain
	Silent    []string      `json:"launches_without_a_frame,omitempty"`
	NewDisk   bool          `json:"new_disk,omitempty"`
	Lost      []string      `json:"launches_of_the_lost_disk,omitempty"` // of a new disk, also those that a run before this one recorded; cluster.FilledLost reads them
	Attempts  []string      `json:"attempts,omitempty"`                  // Plan.Attempts; cluster.FilledAttempts reads them
	Unserved  bool          `json:"never_served,omitempty"`              // Plan.Unserved; cluster.FilledUnserved reads it
}

type markJournal struct {
	Origin  string `json:"origin"`
	Journal string `json:"journal"`
	Had     uint64 `json:"had"`
	Ends    uint64 `json:"ends"`
	From    string `json:"from"`
}

func (h *Held) mark(p Plan) ([]byte, error) {
	m := mark{Format: markFormat, Authority: hex.EncodeToString(h.hash[:]), NewDisk: h.in.NewDisk, Unserved: h.unserved}
	for _, d := range h.disks {
		m.Disks = append(m.Disks, d.dir)
	}
	if h.last != nil {
		m.Disks = append(m.Disks, h.last.dir)
	}
	for _, j := range p.Journals {
		m.Journals = append(m.Journals, markJournal{j.Stream.Origin.String(), j.Stream.Journal.String(), j.Has, j.Ends, j.From})
	}
	for _, id := range p.Launches {
		m.Launches = append(m.Launches, id.String())
	}
	placed := slices.Clone(h.placed) // a fill that was stopped twice has to keep the first ones
	for _, one := range p.later.Starts {
		placed = append(placed, one.Incarnation)
	}
	for _, id := range placed {
		if text := id.String(); !slices.Contains(m.Placed, text) {
			m.Placed = append(m.Placed, text)
		}
	}
	if h.in.NewDisk {
		for _, id := range slices.Concat(h.marked, p.Launches) {
			if text := id.String(); !slices.Contains(m.Lost, text) {
				m.Lost = append(m.Lost, text)
			}
		}
		slices.Sort(m.Lost)
	}
	for _, id := range p.Silent {
		m.Silent = append(m.Silent, id.String())
	}
	for _, id := range p.Attempts {
		m.Attempts = append(m.Attempts, id.String())
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	return append(raw, '\n'), err
}

// floor names a journal of the authority of now.
type floor struct{ origin, journal string }

func floorOf(s record.OriginStream) floor { return floor{s.Origin.String(), s.Journal.String()} }

// beganNew says whether the fill that did not end here was one of a new disk.
func (h *Held) beganNew() (bool, error) {
	raw, err := os.ReadFile(filepath.Join(h.in.Control, cluster.FillBegunName))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	var m mark
	if err == nil {
		err = json.Unmarshal(raw, &m)
	}
	return m.NewDisk, err
}

// earlier says how far each journal of A and B goes by the marks of the fills before. One that did not end can have been the only one that knew of a
// frame, and the disks of now can be older than those of then. The journals of this node need no such floor: with A's journal all the certificates of
// then are there again, and they name what has to be there. The rest was never certified, and the only disk that had it can be gone since.
// It also keeps the starts that those brought, or wanted to bring: a disk that knew of one can be gone or not be named now.
func (h *Held) earlier(ctx context.Context) (map[floor]uint64, error) {
	out := map[floor]uint64{}
	h.marked, h.placed = nil, nil
	for _, name := range []string{cluster.FillBegunName, cluster.FillDoneName} {
		raw, err := os.ReadFile(filepath.Join(h.in.Control, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		var m mark
		if err == nil {
			err = json.Unmarshal(raw, &m)
		}
		if err == nil && m.Format != markFormat {
			err = fmt.Errorf("it has the format %q", m.Format)
		}
		if err != nil {
			return nil, refused("%s of an earlier fill: %w", name, err)
		}
		for i, text := range slices.Concat(m.Launches, m.Placed) {
			id, err := fsapi.ParseUUID(text)
			if err != nil {
				return nil, refused("%s of an earlier fill: %w", name, err)
			}
			if h.marked = append(h.marked, id); i >= len(m.Launches) && name == cluster.FillBegunName {
				h.placed = append(h.placed, id)
			}
		}
		if m.Authority != hex.EncodeToString(h.hash[:]) {
			continue // a takeover came since, and its journals are other ones
		}
		for _, j := range m.Journals {
			f := floor{j.Origin, j.Journal}
			if j.Origin == h.in.Node.String() {
				continue
			}
			out[f] = max(out[f], j.Ends)
		}
	}
	return out, ctx.Err()
}

// Run brings what p, the plan of just now, says. Behind an error the disk has the mark of a fill that began, and no daemon starts on it: the
// command is given again.
func (h *Held) Run(ctx context.Context, p Plan) error {
	if p.Empty() {
		return nil
	}
	raw, err := h.mark(p)
	if err != nil {
		return err
	}
	control := h.disks[0].control
	if err := vfs.PublishFile(ctx, control, cluster.FillBegunName+".tmp", cluster.FillBegunName, raw, nil); err != nil {
		return err
	}
	if err := h.step("begun"); err != nil {
		return err
	}
	if err := h.bring(ctx); err != nil {
		return err
	}
	if p.Promise != "" { // before the reports, which name it
		if err := makeDirectory(ctx, control, path.Dir(p.Promise)); err != nil {
			return err
		}
		if err := vfs.PublishFile(ctx, control, p.Promise+".tmp", p.Promise, p.promise, nil); err != nil {
			return err
		}
		if err := h.step("promise"); err != nil {
			return err
		}
	}
	if err := h.records(ctx, p); err != nil {
		return err
	}
	if err := h.disks[0].journal.Unlink(ctx, segment.OriginSpool+"/"+spoolName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err // what an earlier one left
	}
	for _, j := range p.Journals {
		if err := h.fill(ctx, j); err != nil {
			return fmt.Errorf("journal %s of node %s: %w", j.Stream.Journal, j.Stream.Origin, err)
		}
	}
	after, err := h.Plan(ctx) // it reads all of it again
	if after.Begun = false; err != nil || !after.Empty() {
		return errors.Join(errors.New("the disk still lacks something behind the fill; the disks changed meanwhile, or this one does not keep what is written"), err)
	}
	if err := vfs.PublishFile(ctx, control, cluster.FillDoneName+".tmp", cluster.FillDoneName, raw, nil); err != nil {
		return err
	}
	if err := h.step("done"); err != nil {
		return err
	}
	return errors.Join(control.Unlink(ctx, cluster.FillBegunName), control.SyncDir(ctx, "."))
}

// bring gives a new disk the files of the authority. Behind a stop in the middle the next run has the mark, and brings them again.
func (h *Held) bring(ctx context.Context) error {
	for _, from := range h.brings {
		raw, err := os.ReadFile(from)
		name := filepath.Base(from)
		if err == nil {
			err = vfs.PublishFile(ctx, h.disks[0].control, name+".tmp", name, raw, nil)
		}
		if err == nil {
			err = h.step("authority")
		}
		if err != nil {
			return fmt.Errorf("%s from %s: %w", name, nameA, err)
		}
	}
	if !h.in.NewDisk {
		return nil
	}
	if err := cluster.BindNewDisk(ctx, h.disks[0].control, h.in.Cluster, h.in.Node); err != nil {
		return err
	}
	if err := h.step("bound"); err != nil {
		return err
	}
	mine, err := normalnode.LookAtAuthority(h.in.Authority, h.in.Node)
	if err != nil {
		return err
	}
	if mine.Hash != h.hash {
		return fmt.Errorf("this disk shows the authority %x now and not %x", mine.Hash[:6], h.hash[:6])
	}
	return h.goesOn(ctx, mine)
}

// records brings the starts first: a report asks for the frames of those that the disk knows.
func (h *Held) records(ctx context.Context, p Plan) (retErr error) {
	control := h.disks[0].control
	if err := cluster.AddLaterLaunches(ctx, control, p.later, h.step); err != nil {
		return err
	}
	for _, id := range p.Launches {
		if starts(p.later, id) {
			continue
		}
		if err := cluster.AddLaunch(ctx, control, cluster.Identity{Cluster: h.in.Cluster, Node: h.in.Node, Incarnation: id}); err != nil {
			return err
		}
		if err := h.step("launch"); err != nil {
			return err
		}
	}
	if len(p.Joins) == 0 {
		return nil
	}
	s, err := participant.OpenJoinStore(ctx, control, h.in.Cluster)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, s.Close()) }()
	for _, j := range p.Joins {
		if err := s.Keep(ctx, j, nil); err != nil {
			return err
		}
		if err := h.step("join"); err != nil {
			return err
		}
	}
	return nil
}

// fill appends to one journal what it lacks, each frame synced before the next one.
func (h *Held) fill(ctx context.Context, j Journal) (err error) {
	if j.Ends == j.Has {
		return nil
	}
	b, own := h.disks[0].journal, j.Stream.Origin == h.in.Node
	dir := receiver.CopyDirectory(j.Stream)
	if own {
		dir = segment.OriginDirectory(j.Stream)
	}
	if j.cut != nil { // Plan has seen the whole one
		if err := errors.Join(b.Unlink(ctx, dir+"/"+j.cut.Name), b.SyncDir(ctx, dir)); err != nil {
			return err
		}
		if err := h.step("cut"); err != nil {
			return err
		}
	}
	var to *segment.OriginSource
	if own {
		if err = makeDirectory(ctx, b, dir); err == nil {
			to, err = segment.OpenRollingOriginSource(ctx, b, j.Stream, h.in.Limits)
		}
	} else {
		to, err = receiver.OpenCopyToFill(ctx, b, j.Stream, h.in.Limits)
	}
	if err != nil {
		return err
	}
	if to.Next() != j.Has+1 {
		return fmt.Errorf("it ends with frame %d now, and not with %d", to.Next()-1, j.Has)
	}
	add := func(raw []byte, what string) error {
		if _, err := to.AppendSpooled(ctx, raw, spoolName); err != nil {
			return err
		}
		return h.step(what)
	}
	if end := j.heldEnd(); to.Next() <= end {
		var after *record.NormalRef
		if after, err = to.LastFrame(ctx); err != nil {
			return err
		}
		c, err := j.held[j.best].src.Cursor(ctx, after)
		if err != nil {
			return err
		}
		for to.Next() <= end {
			raw, _, err := c.Next(ctx)
			if err != nil {
				return err
			}
			if err := add(raw, "frame"); err != nil {
				return err
			}
		}
	}
	for _, f := range j.kept {
		if f.ref.Sequence < to.Next() {
			continue
		}
		if err := add(f.raw, "report"); err != nil {
			return err
		}
	}
	return nil
}

func makeDirectory(ctx context.Context, b *vfs.OS, dir string) error {
	at := "."
	for _, part := range strings.Split(dir, "/") {
		next := path.Join(at, part)
		if err := b.Mkdir(ctx, next, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if err := b.SyncDir(ctx, at); err != nil {
			return err
		}
		at = next
	}
	return nil
}
