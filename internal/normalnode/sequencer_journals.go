package normalnode

// The journals of a lost sequencer as a file (r15; docs/spec/Transactions/19-the-disk-of-the-lost-node.md). What B kept in memory of A's own
// work is gone once B was started again, and then only the disk of A has it. A command there writes the journals of the launch that the
// authority names, with the daemon of that node stopped. A person copies the file to the node of B:
//
//	<authority file>.journals-<SHA-256 of the authority, 64 hex digits>
//
// The daemon there puts the frames that it lacks into its copies, as if A had sent them, and then writes into its own journal that it has
// them all (record.SequencerJournals). A takeover goes by that record as by the set that a living B writes (survey.OwnWork).

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

const (
	sequencerInfix     = ".journals-"
	sequencerTempInfix = ".journals-new-" // of a write that did not end
	sequencerMagic     = "HOMELABFS-SEQUENCER-JOURNALS/1\n"
	// maxSequencerFile is above all that a report has room for, and a person sees the size.
	maxSequencerFile = 1 << 30
	sequencerSettles = 2 * time.Second
)

var (
	// ErrSequencerFile: the file with the journals of the lost node cannot be used. It stays as it is, and nothing of it is kept.
	ErrSequencerFile = errors.New("normalnode: the file with the journals of the lost node cannot be used")
	// ErrSequencerDisk: the disk of the sequencer cannot say what its launch did last.
	ErrSequencerDisk = errors.New("normalnode: the journals of this node do not say what its launch did last")
	// errJournalsWhole is behind the last frame of a file that is whole. An end that comes too early is io.EOF, and never this one.
	errJournalsWhole = errors.New("normalnode: the file was read to its end")
)

// SequencerFile is the place of the journals of the sequencer of the authority with hash, beside the installed authority file.
func SequencerFile(installed string, hash record.Hash) string {
	return installed + sequencerInfix + hex.EncodeToString(hash[:])
}

// SavedJournals is what SaveSequencerJournals wrote.
type SavedJournals struct {
	File   string
	Ends   []record.NormalRef
	Frames int
}

// SaveSequencerJournals writes the file at the node of a's sequencer. The caller has the lock of the journals below backend, so that launch
// is over, and it looked for the trace of a loss. A last write that was cut off is no frame: its append never returned, so the sequencer
// sent it to nobody and told nobody.
func SaveSequencerJournals(ctx context.Context, installed string, a record.NormalAuthority, backend segment.Backend, limits segment.OriginLimits) (out SavedJournals, err error) {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return out, err
	}
	journals, err := sequencerJournals(ctx, a, backend, limits)
	if err != nil {
		return out, err
	}
	if on, _ := a.Runs(); !on {
		return out, fmt.Errorf("normalnode: authority %x has no transactions, and a takeover of it needs no such file: %w", hash[:6], fsapi.Invalid)
	}
	s, err := NewSuccessorFiles(installed, a.Sequencer.Node)
	if err != nil {
		return out, err
	}
	if err := s.sweepOf(sequencerTempInfix); err != nil {
		return out, err
	}
	temp, err := writesPrivateTemp(installed+sequencerTempInfix, func(w io.Writer) error {
		out, err = writeJournals(ctx, w, hash, a.Sequencer, journals)
		return err
	}, (*os.File).Sync)
	if err != nil {
		return SavedJournals{}, err
	}
	out.File = SequencerFile(installed, hash)
	if err := os.Rename(temp, out.File); err != nil {
		return SavedJournals{}, errors.Join(err, os.Remove(temp))
	}
	return out, syncDirectory(filepath.Dir(installed))
}

// sequencerJournals are the journals that the launch of the sequencer wrote under a, on the disk of its node.
func sequencerJournals(ctx context.Context, a record.NormalAuthority, backend segment.Backend, limits segment.OriginLimits) (out []*segment.OriginSource, err error) {
	streams, err := EarlierStreams(ctx, backend, a, a.Sequencer.Node, record.UUID{})
	if err != nil {
		return nil, err
	}
	for _, stream := range streams {
		// What was written there and not synced may not be there behind a power cut, and nobody may have it from a file only.
		if err := segment.SyncDirectory(ctx, backend, segment.OriginDirectory(stream)); err != nil {
			return nil, err
		}
		for _, dir := range evidenceOf(stream) {
			if names, err := namesIn(ctx, backend, dir); err != nil || len(names) > 0 {
				return nil, errors.Join(fmt.Errorf("%w: an end of journal %s was set aside, and somebody can have been told of it", ErrSequencerDisk, stream.Journal), err)
			}
		}
		src, _, err := segment.LookAtOriginSource(ctx, backend, stream, limits)
		if err != nil {
			return nil, fmt.Errorf("%w: journal %s: %w", ErrSequencerDisk, stream.Journal, err)
		}
		last, err := src.LastFrame(ctx)
		if err != nil {
			return nil, fmt.Errorf("%w: journal %s: %w", ErrSequencerDisk, stream.Journal, err)
		}
		if last != nil && last.Creator == a.Sequencer { // else of another start of this node, which was not the sequencer, or without a frame
			out = append(out, src)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: there is no journal of launch %s, which the authority names", ErrSequencerDisk, a.Sequencer.Incarnation)
	}
	return out, nil
}

// writeJournals writes each frame behind its length, a length of zero behind the last one, and the sum of all.
func writeJournals(ctx context.Context, w io.Writer, authority record.Hash, creator record.Launch, journals []*segment.OriginSource) (out SavedJournals, err error) {
	sum := sha256.New()
	to := bufio.NewWriterSize(io.MultiWriter(w, sum), 1<<20)
	put := func(raw []byte) {
		if err == nil {
			_, err = to.Write(raw)
		}
	}
	put([]byte(sequencerMagic))
	put(authority[:])
	for _, src := range journals {
		at, e := src.Cursor(ctx, nil)
		if e != nil {
			return out, e
		}
		var last record.NormalRef
		for {
			raw, ref, e := at.Next(ctx)
			if errors.Is(e, io.EOF) {
				break
			}
			if e == nil && ref.Creator != creator {
				e = fmt.Errorf("%w: frame %d of journal %s is of another start of this node", ErrSequencerDisk, ref.Sequence, ref.Stream.Journal)
			}
			if e != nil {
				return out, e
			}
			put(binary.BigEndian.AppendUint32(nil, uint32(len(raw)))) //nolint:gosec // record.MaxFrame
			put(raw)
			last = ref
			out.Frames++
		}
		out.Ends = append(out.Ends, last)
	}
	put(make([]byte, 4))
	if err == nil {
		err = to.Flush()
	}
	if err == nil {
		_, err = w.Write(sum.Sum(nil))
	}
	return out, err
}

// journalsReader reads such a file, and holds each frame against the authority.
type journalsReader struct {
	authority record.NormalAuthority
	from      *bufio.Reader
	sum       hash.Hash
	last      record.NormalRef // of the journal that is being read
	ends      []record.NormalRef
}

func readJournals(r io.Reader, a record.NormalAuthority, authority record.Hash) (*journalsReader, error) {
	j := &journalsReader{authority: a, from: bufio.NewReaderSize(r, 1<<20), sum: sha256.New()}
	head := make([]byte, len(sequencerMagic)+len(authority))
	if err := j.read(head); err != nil {
		return nil, err
	}
	if string(head[:len(sequencerMagic)]) != sequencerMagic {
		return nil, errors.New("it is no such file, or of another version")
	}
	if !bytes.Equal(head[len(sequencerMagic):], authority[:]) {
		return nil, errors.New("it is of another authority")
	}
	return j, nil
}

func (j *journalsReader) read(into []byte) error {
	if _, err := io.ReadFull(j.from, into); err != nil {
		return fmt.Errorf("it ends too early: %w", err)
	}
	_, _ = j.sum.Write(into)
	return nil
}

// next gives the next frame, errJournalsWhole behind the last one if the sum is right and nothing follows.
func (j *journalsReader) next() (raw []byte, ref record.NormalRef, err error) {
	var size [4]byte
	if err := j.read(size[:]); err != nil {
		return nil, ref, err
	}
	n := binary.BigEndian.Uint32(size[:])
	if n == 0 {
		return nil, ref, j.end()
	}
	if n > record.MaxFrame {
		return nil, ref, fmt.Errorf("a frame of %d bytes", n)
	}
	raw = make([]byte, n)
	if err := j.read(raw); err != nil {
		return nil, ref, err
	}
	if ref, err = record.NormalReference(raw); err == nil {
		_, err = record.DecodeNormal(raw)
	}
	switch {
	case err != nil:
		return nil, ref, err
	case ref.Creator != j.authority.Sequencer || !under(j.authority, ref.Stream):
		return nil, ref, fmt.Errorf("frame %d of journal %s is not of the launch that the authority names", ref.Sequence, ref.Stream.Journal)
	case ref.Stream == j.last.Stream && ref.Sequence != j.last.Sequence+1:
		return nil, ref, fmt.Errorf("frame %d of journal %s follows frame %d", ref.Sequence, ref.Stream.Journal, j.last.Sequence)
	}
	if ref.Stream != j.last.Stream && j.last.Sequence > 0 {
		j.ends = append(j.ends, j.last)
	}
	j.last = ref
	return raw, ref, nil
}

func (j *journalsReader) end() error {
	want := j.sum.Sum(nil)
	got := make([]byte, len(want))
	if err := j.read(got); err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return errors.New("its sum is wrong")
	}
	if _, err := j.from.ReadByte(); !errors.Is(err, io.EOF) {
		return errors.Join(errors.New("something follows its end"), err)
	}
	if j.last.Sequence == 0 {
		return errors.New("it has no frame")
	}
	j.ends = append(j.ends, j.last)
	slices.SortFunc(j.ends, func(x, y record.NormalRef) int { return compareStreams(x.Stream, y.Stream) })
	for i := 1; i < len(j.ends); i++ {
		if j.ends[i].Stream == j.ends[i-1].Stream {
			return fmt.Errorf("journal %s is there twice", j.ends[i].Stream.Journal)
		}
	}
	return errJournalsWhole
}

// TakeSequencerJournals takes the file that a person brought, if this node is the one of B and was started again since. True says that this
// node has all of the journals now, or had them before. Without a file it does nothing.
func (n *Node) TakeSequencerJournals(ctx context.Context) (bool, error) {
	t := n.takeover
	if t == nil || t.successors == nil || n.repl == nil {
		return false, nil
	}
	a, hash, ok := n.takeoverAuthority()
	self := n.repl.local
	if on, _ := a.Runs(); !ok || !on || self.Node != a.OwnerPartner.Node || self == a.OwnerPartner { // a launch that lives has its memory
		return false, nil
	}
	file := SequencerFile(t.successors.name, hash)
	st, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	is := fileState{st.Size(), st.ModTime()}
	if age := time.Since(is.modified); age >= 0 && age < sequencerSettles && t.ofLostFile != is {
		return false, nil // somebody may be writing it
	}
	if t.ofLostFile != is { // another one than the last try had
		t.ofLost, t.ofLostFile = lateRuns{}, is
	}
	if t.ofLost.hash == hash && t.ofLost.err == nil {
		return true, nil // it was taken, or was not needed
	}
	err = t.ofLost.takes(hash, time.Now(), func() error { return n.takeJournals(ctx, a, hash, file) })
	return err == nil, err
}

// fileState tells one file from the next one that a person puts in its place.
type fileState struct {
	size     int64
	modified time.Time
}

func (n *Node) takeJournals(ctx context.Context, a record.NormalAuthority, hash record.Hash, file string) error {
	c := n.catchUp.Load()
	if c == nil {
		return errNoLedger
	}
	if err := ctxlock.Lock(ctx, &n.takeover.reporting); err != nil { // no report is made of a disk that gets frames
		return err
	}
	defer n.takeover.reporting.Unlock()
	if err := n.barred(); err != nil {
		return err
	}
	r := &nodeReport{authority: a, promise: record.TransitionPromise{PredecessorAuthority: hash}, self: n.repl.local, current: c.roles.Journal, journals: c.journals,
		seals: reportSeals{root: n.takeover.root}, settings: settingsOf(c.roles), roles: n.repl.roles, now: time.Now, remembers: &n.takeover.reports,
		look: func(ctx context.Context) planDisk { return n.planDisk(ctx, a, hash) }}
	f, err := n.promises.Floor(promise.Lineage{Cluster: a.Cluster, Generation: a.RecoveryGeneration, Volume: a.Volumes[0].Volume})
	if err != nil {
		return err
	}
	if f.Promise != nil && f.Promise.PredecessorAuthority == hash {
		r.promised = f.Promise.Transition
	}
	r.takesCopiesOf(c)
	return r.takeJournals(ctx, hash, file)
}

// takeJournals reads the whole file before anything of it is kept.
func (r *nodeReport) takeJournals(ctx context.Context, hash record.Hash, file string) error {
	r.memory().disk = nil // its look begins anew, and what an ask left is of another one
	d := r.look(ctx)
	if err := errors.Join(d.hangs, d.unknown); err != nil || d.busy {
		return fmt.Errorf("%w: %w", ErrReportDisk, errors.Join(err, stillLooks(d.busy)))
	}
	switch {
	case d.keptWhole:
		return nil
	case d.lost || d.aside != "":
		return fmt.Errorf("%w: this disk lost frames once, and a person has to look at that first", ErrReportDisk)
	}
	if err := r.hasOwnJournal(ctx); err != nil { // the one that this launch makes for the record would hide it
		return err
	}
	f, st, err := openPrivate(file, maxSequencerFile)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrSequencerFile, file, err)
	}
	if f == nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	ends, work, err := r.checkJournals(ctx, f, st.Size, hash, d)
	if err != nil {
		if errors.Is(err, ErrReportDisk) {
			return err // the file is not to blame
		}
		return fmt.Errorf("%w: %s: %w", ErrSequencerFile, file, err)
	}
	if _, most := d.limits(); d.work+work > most {
		return fmt.Errorf("%w: beside the %d bytes of work on this disk the journals of the lost node bring %d, and a report has room for %d", survey.ErrTooLarge, d.work, work, most)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	disk, err := r.read(ctx) // as for a report: all that this disk says, also what a launch that was cut off kept of its memory
	if err != nil {
		return err
	}
	if err := survey.JournalsFit(r.authority, ends, disk.disk); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrSequencerFile, file, err)
	}
	news := !slices.Equal(ends, d.said)
	if news { // before a copy gets a frame, as S5 and all behind it stand on these copies
		if err := r.mayTake(ctx, d); err != nil {
			return err
		}
	}
	if err := r.bringJournals(ctx, f, hash, d); err != nil || !news {
		return err
	}
	return r.sayJournals(ctx, record.SequencerJournals{Authority: hash, Ends: ends})
}

// mayTake refuses what would change the disk under an attempt that goes by it: this launch made its report, or this node wrote the recovery
// of the attempt that has its promise, so that etcd can have the successor already. An attempt that another one replaced has none.
func (r *nodeReport) mayTake(ctx context.Context, d planDisk) error {
	switch ended, err := r.journals.workEnded(ctx, r.own()); {
	case err != nil:
		return err
	case ended:
		return errOwnReport
	case len(d.chose) > 0 && (!r.promised.Valid() || slices.Contains(d.chose, r.promised)):
		return fmt.Errorf("normalnode: takeover %s goes by what this node had before this file came, and may be done already. If it is not, start another one in its place, and do not approve that before the log of this node says that it has all journals of the lost node", cmp.Or(r.promised, d.chose[0]))
	}
	return nil
}

var errOwnReport = fmt.Errorf("normalnode: this daemon made its report for a takeover already, or began to, so it takes no journals of the lost node any more. Start it again: %w", segment.ErrWorkEnded)

// checkJournals reads all of it, and gives the ends and the work of the frames that the copies here lack.
func (r *nodeReport) checkJournals(ctx context.Context, f io.Reader, size int64, hash record.Hash, d planDisk) (ends []record.NormalRef, work int64, err error) {
	has, seen := map[record.OriginStream]uint64{}, map[record.OriginStream]bool{}
	for _, s := range d.streams {
		if s.stream.Origin == r.self.Node && !onlyErrors(s.err, errOwnUnknown) && !onlyErrors(s.err, errOwnCut) { // the look has to know all of it (mayTake)
			return nil, 0, fmt.Errorf("%w: journal %s: %w", ErrReportDisk, s.stream.Journal, s.err)
		}
		if s.stream.Origin != r.authority.Sequencer.Node || !s.stream.Journal.Valid() {
			continue
		}
		if !onlyErrors(s.err, errOwnUnknown) { // an own journal with a cut end makes the copies doubtful, which adds nothing here
			return nil, 0, fmt.Errorf("%w: the copy of journal %s here: %w", ErrReportDisk, s.stream.Journal, s.err)
		}
		has[s.stream] = s.end
	}
	j, err := readJournals(io.LimitReader(f, size), r.authority, hash)
	if err != nil {
		return nil, 0, err
	}
	for {
		raw, ref, err := j.next()
		if errors.Is(err, errJournalsWhole) {
			break
		}
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return nil, 0, err
		}
		if first := !seen[ref.Stream]; first && ref.Sequence > has[ref.Stream]+1 {
			return nil, 0, fmt.Errorf("journal %s begins at frame %d there, and the copy here ends at frame %d", ref.Stream.Journal, ref.Sequence, has[ref.Stream])
		}
		if seen[ref.Stream] = true; ref.Sequence > has[ref.Stream] {
			work += record.WorkOf(raw)
		}
	}
	began, err := r.began(ctx, d.streams)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %w", ErrReportDisk, err)
	}
	for _, b := range began { // it was sent, so it was on that disk; what the whole frames say comes with the rest of this disk
		if slices.ContainsFunc(j.ends, func(e record.NormalRef) bool { return e.Stream == b.Stream && e.Sequence < b.Sequence }) {
			return nil, 0, fmt.Errorf("the copy here has the beginning of frame %d of journal %s, and the disk of the lost node had less: it was set back, so what it did last is not known", b.Sequence, b.Stream.Journal)
		}
	}
	return j.ends, work, nil
}

// hasJournals is whether the copies have what this node said of the journals of the sequencer, and nothing behind that.
func (d *planDisk) hasJournals() bool {
	return len(d.said) > 0 && !slices.ContainsFunc(d.said, func(e record.NormalRef) bool {
		return !slices.ContainsFunc(d.streams, func(s planStream) bool {
			return s.stream == e.Stream && (s.end == e.Sequence || errors.Is(s.err, errPlanTime))
		})
	})
}

// bringJournals puts the frames behind the ends of the copies into them. The first of them that a copy has goes too, as the receiver holds it
// against its own: a copy with another one is of another history.
func (r *nodeReport) bringJournals(ctx context.Context, f io.Reader, hash record.Hash, d planDisk) error {
	has := map[record.OriginStream]uint64{}
	for _, s := range d.streams {
		has[s.stream] = s.end
	}
	j, err := readJournals(f, r.authority, hash)
	for err == nil {
		var raw []byte
		var ref record.NormalRef
		if raw, ref, err = j.next(); err == nil && ref.Sequence >= has[ref.Stream] {
			err = r.storeFrames(ctx, ref.Stream, [][]byte{raw})
		}
	}
	if errors.Is(err, errJournalsWhole) {
		return nil
	}
	return err
}

// sayJournals writes the record. It is work, so a report covers it, and a launch that made its report does not write it any more.
func (r *nodeReport) sayJournals(ctx context.Context, p record.SequencerJournals) error {
	j, err := r.journals.Journal(ctx, r.own())
	if err != nil {
		return err
	}
	return j.exclusiveWithin(ctx, func() error {
		now := r.now()
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: r.own(), Sequence: j.Next(), Operation: authorityID(p.Authority, "the journals of the sequencer"), Creator: r.self,
			Observed: record.Time{Seconds: now.Unix(), Nanoseconds: uint32(now.Nanosecond())}, Payload: p}) //nolint:gosec // below 1e9
		if err == nil {
			_, err = j.Append(context.WithoutCancel(ctx), raw)
		}
		if errors.Is(err, segment.ErrWorkEnded) {
			return errOwnReport
		}
		return err
	})
}
