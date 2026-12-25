package tornwitness

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"reflect"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// ErrUnread reports something on the disk that could not be read, decoded or placed. It
// can hide an answer, so there is none.
var ErrUnread = errors.New("the disk cannot be read as a whole")

// maxFound bounds the findings that a Result lists; More counts the rest.
const maxFound = 16

// Finding is one file that names a frame at or past the question's.
type Finding struct {
	File string `json:"file"`
	What string `json:"what"`
}

// Result is what a scan of one node's disk says.
type Result struct {
	Files  uint64 `json:"files"`
	Frames uint64 `json:"frames"`
	Bytes  uint64 `json:"bytes"`
	// Held is the last frame of the stream that lies on this disk below the question's.
	Held uint64 `json:"held"`
	// Named is the highest frame below the question's that anything here names.
	Named uint64    `json:"named"`
	Found []Finding `json:"found"`
	More  uint64    `json:"more"`
	// Confirmed says how far each other node has the stream durably, by its own word or by
	// a coverage that names it as the holder. A node whose disk has less lost something.
	Confirmed map[string]uint64 `json:"confirmed"`
	// Nodes are the origins of all streams that lie on this disk or that something here
	// names beside the stream in question.
	Nodes []string `json:"nodes"`
	// Journals has the last whole frame of every journal on this disk, or of a copy. A copy
	// comes from frames that its origin had synced, so an origin that has less lost data.
	Journals map[string]uint64 `json:"journals"`
	// Cut are the last frames of other journals that a cut write left. They count for what
	// their bytes name; what the rest would have named nobody can say.
	Cut []CutRecord `json:"cut"`
	// Lost is the note that this disk once lost confirmed frames, of whichever journal, while it
	// had the journal in question (receiver, lostnote.go). It stays when they are back: what else
	// was lost with them nobody can say, so the disk is no witness for a later frame.
	Lost string `json:"lost,omitempty"`
	// Short are the journals of which this disk has less than its own node confirmed: such a
	// loss, whether a daemon has seen it or not.
	Short []ShortCopy `json:"short,omitempty"`
	// Marked are the own journals of this disk's node of which an operator marked the loss, each
	// with the frame at which it ended then (ShortMark). The plan leaves such a journal out while
	// it still ends there.
	Marked map[string]ShortMark `json:"marked,omitempty"`
	// Emergency is what the emergency tools left on this disk, for any journal: a copy that
	// begins at a resync anchor, and whole frames that were set aside
	// (docs/spec/Checkpoints-W3-daemon-retention.md, "What the emergency tools leave"). The repair
	// cannot judge them and refuses the disk. At most maxEmergency are listed.
	Emergency []Emergency `json:"emergency,omitempty"`
	// Noted counts the journals of which this disk has the note of a loss, a daemon's or a mark's.
	// Such a disk can have lost whole copies without a trace, so it is a witness for another
	// node's journal only with Younger (docs/spec/Checkpoints-W3-daemon-retention.md, "A disk
	// that noted a loss proves, or is no witness").
	Noted int `json:"noted,omitempty"`
	// Incomplete says, on a disk with a note, why its notes prove nothing: the list of the noted
	// own journals (NotedOwnName) is not there or not whole, names a journal whose note is gone,
	// or lacks an own journal that has a note. Then a journal without a note can be an old one.
	// A start of the daemon finishes the noting. Empty if the noting is whole.
	Incomplete string `json:"incomplete,omitempty"`
	// Younger is the proof that this disk's copy of the journal in question, from Frame on, was
	// written after every loss that the disk noted; nil without one, with an incomplete noting,
	// and on a disk without a note, which has nothing to prove.
	Younger *Younger `json:"younger,omitempty"`
}

// Younger: frame Frame of the copy, which is whole and before the cut frame, names Journal, a
// journal of this disk's own node that is on the disk and has no note. A note is written for
// every journal that a disk has, and only the node itself begins its own journals, each under
// a new name; so Journal began after the last noted loss, and the frame was written after that.
type Younger struct {
	Frame   uint64 `json:"frame"`
	Journal string `json:"journal"`
}

// naming is a frame of the copy in question and a journal that it names.
type naming struct {
	frame  uint64
	stream record.OriginStream
}

// streamsNamed collects every journal that a decoded value names in a field of its own. Bytes
// within it are not opened: a proof that is missed only refuses.
func streamsNamed(v reflect.Value, out map[record.OriginStream]bool) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			streamsNamed(v.Elem(), out)
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			if v.Type().Elem().Kind() == reflect.Uint8 {
				return
			}
			streamsNamed(v.Index(i), out)
		}
	case reflect.Struct:
		if v.Type() == streamType {
			out[v.Interface().(record.OriginStream)] = true
			return
		}
		for i := range v.NumField() {
			streamsNamed(v.Field(i), out)
		}
	default: // numbers, texts, flags; no record has a map
	}
}

// names notes which journals frame n of the copy in question names.
func (s *scan) namesOf(n uint64, raw []byte) {
	r, err := record.DecodeNormal(raw)
	if err != nil {
		return // the scan refuses it elsewhere
	}
	found := map[record.OriginStream]bool{}
	streamsNamed(reflect.ValueOf(r.Payload), found)
	for stream := range found {
		s.naming = append(s.naming, naming{n, stream})
	}
}

// incomplete says what is wrong with the noting of a disk that has notes.
func (s *scan) incomplete() string {
	const list = lostTree + "/" + NotedOwnName
	if s.listed == nil {
		return "it has no whole " + list + ", the list of this node's own journals that have a note: " + cmp.Or(s.listBad, "there is no such file, as on every disk whose notes a build before this rule wrote")
	}
	for _, name := range s.listed {
		if !s.noted[name] {
			return list + " names journal " + name.Journal.String() + ", and the note of that journal is gone"
		}
	}
	for _, name := range slices.SortedFunc(maps.Keys(s.noted), func(x, y record.OriginStream) int { return strings.Compare(StreamText(x), StreamText(y)) }) {
		if s.here[name.Origin] && !slices.Contains(s.listed, name) {
			return "this node's own journal " + name.Journal.String() + " has a note that " + list + " does not name: the noting was cut off"
		}
	}
	return ""
}

// younger sets Result.Noted, Result.Incomplete and Result.Younger.
func (s *scan) younger() {
	if s.out.Noted = len(s.noted); s.out.Noted == 0 {
		return // nothing to prove (REVIEW-cl5.md, M2)
	}
	if s.out.Incomplete = s.incomplete(); s.out.Incomplete != "" {
		return
	}
	slices.SortFunc(s.naming, func(x, y naming) int {
		return cmp.Or(cmp.Compare(x.frame, y.frame), strings.Compare(StreamText(x.stream), StreamText(y.stream)))
	})
	for _, n := range s.naming {
		if s.ownHere[n.stream] && !s.noted[n.stream] && n.stream != s.q.Stream && n.frame <= s.out.Held {
			s.out.Younger = &Younger{Frame: n.frame, Journal: StreamText(n.stream)}
			return
		}
	}
}

// Emergency is one file of Result.Emergency.
type Emergency struct {
	Journal string `json:"journal"`
	Path    string `json:"path"`
	Kind    string `json:"kind"`
}

// The kinds of Emergency.
const (
	EmergencyResync   = "a copy that was resynced: it begins at a checkpoint, not at its origin's frames"
	EmergencySetAside = "frames of this journal that an emergency tool set aside"
)

const maxEmergency = 16

// divergentTree is where segment.QuarantineOriginSuffix puts the frames it sets aside.
const divergentTree = "divergent-evidence"

// emergency notes one file that an emergency tool left.
func (s *scan) emergency(stream record.OriginStream, name, kind string) {
	if len(s.out.Emergency) < maxEmergency {
		s.out.Emergency = append(s.out.Emergency, Emergency{Journal: StreamText(stream), Path: name, Kind: kind})
	}
}

// divergent notes name if it lies in divergentTree. A file there whose journal cannot be told
// is not read as one: the disk cannot be judged.
func (s *scan) divergent(name string) error {
	if !slices.Contains(strings.Split(path.Dir(name), "/"), divergentTree) {
		return nil
	}
	stream, ok := streamOf(path.Dir(name))
	if !ok {
		return unread(name, errors.New("a file that was set aside outside of a stream's directory"))
	}
	s.emergency(stream, name, EmergencySetAside)
	return nil
}

// ShortCopy is a journal that ends at Held on this disk, and which its node had up to Confirmed.
type ShortCopy struct {
	Journal   string `json:"journal"`
	Held      uint64 `json:"held"`
	Confirmed uint64 `json:"confirmed"`
}

// CutRecord is the beginning of a last frame.
type CutRecord struct {
	Journal  string `json:"journal"`
	Sequence uint64 `json:"sequence"`
	Kind     string `json:"kind"`
}

// Clear reports whether nothing names the frame.
func (r Result) Clear() bool { return len(r.Found) == 0 && r.More == 0 }

// Extra is one file outside the journal root that also holds records.
type Extra struct {
	Name string
	Data []byte
}

// Scan reads all of root, a stopped node's journal root, and extra. own is the cut end
// itself if this is the disk of the stream's origin, and nil on any other node: there a
// file of the stream at or past the question's frame is a finding.
func Scan(ctx context.Context, root segment.Backend, q Question, own *segment.OwnCutEnd, extra ...Extra) (Result, error) {
	s := &scan{root: root, q: q, own: own, archived: map[record.OriginStream][]span{}, trimmed: map[record.OriginStream]uint64{}, nodes: map[fsapi.UUID]bool{}, settled: map[string]bool{},
		here: map[fsapi.UUID]bool{}, covered: map[record.OriginStream]uint64{}, noted: map[record.OriginStream]bool{}, ownHere: map[record.OriginStream]bool{},
		out: Result{Confirmed: map[string]uint64{}, Journals: map[string]uint64{}}}
	if err := s.directory(ctx, "."); err != nil {
		return Result{}, err
	}
	for _, e := range extra {
		s.count(e.Data)
		if err := s.take(e.Name, func(n *names) error { n.loose("a record", e.Data); return nil }); err != nil {
			return Result{}, err
		}
	}
	if err := s.trimsArchived(); err != nil {
		return Result{}, err
	}
	s.short()
	s.younger()
	for node := range s.nodes {
		s.out.Nodes = append(s.out.Nodes, node.String())
	}
	slices.Sort(s.out.Nodes)
	return s.out, nil
}

// short lists the journals that this disk has less of than its node confirmed. The words of
// other nodes, in the copies of their journals, say nothing about this disk.
func (s *scan) short() {
	confirmed := maps.Clone(s.covered)
	for _, w := range s.words {
		if s.here[w.node] {
			confirmed[w.stream] = max(confirmed[w.stream], w.through)
		}
	}
	for stream, n := range confirmed {
		text := StreamText(stream)
		if held := s.out.Journals[text]; held < n {
			s.out.Short = append(s.out.Short, ShortCopy{text, held, n})
		}
	}
	slices.SortFunc(s.out.Short, func(x, y ShortCopy) int { return strings.Compare(x.Journal, y.Journal) })
}

func unread(name string, err error) error { return fmt.Errorf("%w: %s: %w", ErrUnread, name, err) }

type span struct{ first, last uint64 }

type scan struct {
	root segment.Backend
	q    Question
	own  *segment.OwnCutEnd
	out  Result

	archived map[record.OriginStream][]span
	trimmed  map[record.OriginStream]uint64 // the first frame that is still there
	nodes    map[fsapi.UUID]bool
	here     map[fsapi.UUID]bool // the node of this disk, by its own journals
	words    []word
	covered  map[record.OriginStream]uint64 // by the closure checkpoints on this disk
	settled  map[string]bool                // what an earlier repair of the journal set aside, without "partial"
	noted    map[record.OriginStream]bool   // the journals with a note of a loss
	ownHere  map[record.OriginStream]bool   // the own journals of this disk's node that are on it
	naming   []naming                       // what the whole frames of the copy in question name
	listed   []record.OriginStream          // NotedOwnName, if it is whole; not nil then
	listBad  string                         // why NotedOwnName is not whole, if it is there
}

// has notes that frames of stream up to n are on this disk, or were until a trim.
func (s *scan) has(stream record.OriginStream, n uint64) {
	text := StreamText(stream)
	s.out.Journals[text] = max(s.out.Journals[text], n)
}

func (s *scan) count(raw []byte) {
	s.out.Files++
	s.out.Bytes += uint64(len(raw))
}

func (s *scan) find(file, what string) {
	if len(s.out.Found) == maxFound {
		s.out.More++
		return
	}
	s.out.Found = append(s.out.Found, Finding{file, what})
}

// take lets look collect what file names.
func (s *scan) take(file string, look func(*names) error) error {
	n := newNames(s.q)
	if err := look(n); err != nil {
		return unread(file, err)
	}
	s.out.Named = max(s.out.Named, n.highest)
	maps.Copy(s.nodes, n.nodes)
	s.words = append(s.words, n.words...)
	for node, sequence := range n.confirmed {
		s.out.Confirmed[node.String()] = max(s.out.Confirmed[node.String()], sequence)
	}
	slices.Sort(n.found)
	for _, what := range slices.Compact(n.found) {
		s.find(file, what)
	}
	return nil
}

// lostTree has a directory for each journal of which this node lost confirmed frames.
const lostTree = "replica-lost-v3"

// trees are the directories that this version writes below the journal root.
var trees = []string{"origin-v3", "replica-v3", "replica-quarantine-v3", "replica-gated-v3", lostTree, "origin-reclaim-v3", segment.OriginSpool, closurestore.Root}

func (s *scan) directory(ctx context.Context, dir string) error {
	entries, err := readEntries(ctx, s.root, dir)
	if err != nil {
		return unread(dir, err)
	}
	if dir != "." && slices.ContainsFunc(entries, isStreamFile) {
		return s.stream(ctx, dir, entries)
	}
	if stream, ok := streamOf(dir); ok && len(entries) == 0 && strings.HasPrefix(dir, lostTree+"/") {
		s.nodes[stream.Origin], s.noted[stream] = true, true // a note that was begun, like a file in it
	}
	if err := s.currentStore(ctx, dir); err != nil {
		return err
	}
	for _, e := range entries {
		name := path.Join(dir, e.Name)
		switch {
		case dir == "." && e.Info.Mode.IsDir() && !slices.Contains(trees, e.Name):
			return unread(name, errors.New("a directory that this version does not know"))
		case e.Info.Mode.IsDir():
			err = s.directory(ctx, name)
		default:
			err = s.file(ctx, name, e.Info)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func readEntries(ctx context.Context, root segment.Backend, dir string) (out []vfs.Entry, err error) {
	d, err := root.OpenDir(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	for {
		entries, err := d.ReadDir(ctx, 256)
		out = append(out, entries...)
		if errors.Is(err, io.EOF) || err == nil && len(entries) == 0 {
			slices.SortFunc(out, func(x, y vfs.Entry) int { return strings.Compare(x.Name, y.Name) })
			return out, nil
		}
		if err != nil {
			return out, err
		}
	}
}

// file takes a file outside of the stream directories.
func (s *scan) file(ctx context.Context, name string, info vfs.Info) error {
	raw, err := s.read(ctx, name, info)
	if err != nil {
		return err
	}
	s.count(raw)
	if strings.HasPrefix(name, lostTree+"/") {
		return s.lostNote(name, raw)
	}
	if s.note(name, raw) {
		return nil
	}
	if err := s.divergent(name); err != nil {
		return err
	}
	if evidence, own := s.setAside(name); own {
		return nil // an earlier run of the repair made it
	} else if evidence >= s.q.Sequence {
		s.find(name, fmt.Sprintf("the beginning of frame %d, set aside", evidence))
	} else if evidence > 0 && strings.HasSuffix(name, ".partial") && cut(raw) {
		s.out.Named = max(s.out.Named, evidence)
		return nil // the name says which frame it was, also if the bytes end before that
	}
	if strings.HasPrefix(name, closurestore.Root+"/") {
		return s.closure(ctx, name, raw)
	}
	return s.take(name, func(n *names) error { n.loose("the file", raw); return nil })
}

// lostNote takes a file below lostTree. That it is there is enough: one that a power cut left
// unfinished was begun because of a loss too.
func (s *scan) lostNote(name string, raw []byte) error {
	if name == lostTree+"/"+NotedOwnName {
		listed, err := DecodeNotedOwn(raw)
		if err != nil || len(raw) > MaxNotedOwn {
			s.listBad = fmt.Sprintf("the file is there and cannot be read (%d bytes: %v)", len(raw), err)
			return nil // the disk is read; its notes prove nothing
		}
		s.listed = append([]record.OriginStream{}, listed...)
		return nil
	}
	if path.Dir(name) == lostTree && strings.HasPrefix(path.Base(name), "tmp-") {
		return nil // a list that was begun; the one with the name counts
	}
	stream, ok := streamOf(path.Dir(name))
	if !ok {
		return unread(name, errors.New("a note of a loss outside of a stream's directory"))
	}
	s.nodes[stream.Origin] = true
	s.noted[stream] = true
	if stream == s.q.Stream {
		s.out.Lost = name
	}
	if path.Base(name) != shortMarkName {
		return nil
	}
	mark, err := DecodeShortMark(raw)
	if err != nil || len(raw) > maxShortMark || mark.Journal != StreamText(stream) {
		return unread(name, errors.Join(fmt.Errorf("no whole mark of this journal. What to do: move that file out of the journal root, keep it, and make the mark again (homelabfs journal-repair-tail --config FILE --disposable-validation --mark-lost %s --ends-at N --stream %s, with the journal's last whole frame, 0 if it has none); the notes beside it stay, so until then the disk counts as it did before the mark", stream.Journal, StreamText(stream)), err))
	}
	if s.out.Marked == nil {
		s.out.Marked = map[string]ShortMark{}
	}
	s.out.Marked[mark.Journal] = mark
	return nil
}

// setAside returns the sequence of a frame of the stream that lies in an evidence tree.
// own: it is the question's own frame or seal, or the note of it, on the origin's disk, or
// what an earlier repair set aside there. Its note is read first: digits sort before "partial".
func (s *scan) setAside(name string) (sequence uint64, own bool) {
	dir, base := path.Split(name)
	stream, ok := streamOf(path.Clean(dir))
	if !ok || stream != s.q.Stream || !strings.Contains(dir, "-evidence/") {
		return 0, false
	}
	if s.own != nil && path.Clean(dir) == segment.TornEvidenceDirectory(stream) && (strings.HasPrefix(name, strings.TrimSuffix(s.own.Path, "partial")) || s.settled[strings.TrimSuffix(name, "partial")]) {
		return 0, true
	}
	if _, err := fmt.Sscanf(base, "s%020d.", &sequence); err != nil {
		return 0, false
	}
	return sequence, false
}

func (s *scan) read(ctx context.Context, name string, info vfs.Info) ([]byte, error) {
	if !info.Mode.IsRegular() {
		return nil, unread(name, fmt.Errorf("mode %v", info.Mode))
	}
	raw, err := readAll(ctx, s.root, name, info.Size)
	if err != nil {
		return nil, unread(name, err)
	}
	return raw, nil
}

func readAll(ctx context.Context, root vfs.FS, name string, size int64) ([]byte, error) {
	if size < 0 || size > closurestore.MaxArtifact {
		return nil, fmt.Errorf("%d bytes", size)
	}
	f, err := root.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	raw := make([]byte, size)
	n, err := f.ReadAt(ctx, raw, 0)
	if n == len(raw) && errors.Is(err, io.EOF) {
		err = nil
	}
	return raw, errors.Join(err, f.Close())
}

// streamOf returns the stream whose directory dir is, in whichever tree.
func streamOf(dir string) (s record.OriginStream, ok bool) {
	parts := strings.Split(dir, "/")
	if len(parts) < 8 {
		return s, false
	}
	parts = parts[len(parts)-7:]
	for i, id := range []*record.UUID{&s.Cluster, &s.Volume, &s.Generation, &s.Configuration, nil, &s.Origin, &s.Journal} {
		if id == nil {
			if _, err := fmt.Sscanf(parts[i], "e%020d", &s.Epoch); err != nil {
				return s, false
			}
			continue
		}
		got, err := fsapi.ParseUUID(parts[i])
		if err != nil {
			return s, false
		}
		*id = got
	}
	return s, strings.HasSuffix(segment.OriginDirectory(s), "/"+strings.Join(parts, "/"))
}

// LossTree is where the notes of a loss and the marks lie, each in its journal's directory.
const LossTree = lostTree

// ShortMarkName is the name of a ShortMark in that directory; every other file is a note.
const ShortMarkName = shortMarkName

// StreamOfDirectory returns the journal whose directory in one of the trees dir is.
func StreamOfDirectory(dir string) (record.OriginStream, bool) { return streamOf(path.Clean(dir)) }

func isStreamFile(e vfs.Entry) bool {
	_, _, ok := streamFile(e.Name)
	return ok
}

// streamFile splits the name of a frame ('s'), a seal ('x') or an anchor ('a').
func streamFile(name string) (kind byte, number uint64, ok bool) {
	for kind, form := range map[byte]string{'s': "s%020d.hfsn", 'x': "x%020d.seal", 'a': "a%020d.anchor"} {
		if _, err := fmt.Sscanf(name, form, &number); err == nil && name == fmt.Sprintf(form, number) {
			return kind, number, true
		}
	}
	return 0, 0, false
}

// stream takes the directory of one stream, or of a copy of one. Every frame must be
// whole, of this stream and in its place, up to a last one that a cut write left.
func (s *scan) stream(ctx context.Context, dir string, entries []vfs.Entry) error {
	stream, ok := streamOf(dir)
	if !ok {
		return unread(dir, errors.New("frames outside of a stream's directory"))
	}
	s.nodes[stream.Origin] = true
	if dir == segment.OriginDirectory(stream) {
		s.here[stream.Origin] = true
		s.ownHere[stream] = true
	}
	var frames []vfs.Entry
	for _, e := range entries {
		kind, _, ok := streamFile(e.Name)
		switch {
		case !ok:
			return unread(path.Join(dir, e.Name), errors.New("a foreign name among a stream's files"))
		case kind == 's':
			frames = append(frames, e)
			continue
		}
		if err := s.beside(ctx, stream, path.Join(dir, e.Name), kind, e.Info); err != nil {
			return err
		}
	}
	if len(frames) == 0 {
		if s.trimmed[stream] == 0 {
			return unread(dir, errors.New("seals without a frame or an anchor"))
		}
		return nil
	}
	_, first, _ := streamFile(frames[0].Name)
	if first > 1 {
		s.trimmed[stream] = max(s.trimmed[stream], first)
	}
	for i, e := range frames {
		if err := s.streamFrame(ctx, stream, dir, e, first+uint64(i), i == len(frames)-1); err != nil {
			return err
		}
	}
	return nil
}

// beside takes a seal or an anchor.
func (s *scan) beside(ctx context.Context, stream record.OriginStream, name string, kind byte, info vfs.Info) error {
	raw, err := s.read(ctx, name, info)
	if err != nil {
		return err
	}
	s.count(raw)
	const lastAt = 32 // of a seal: the last frame of its instance
	if kind == 'x' && stream == s.q.Stream && len(raw) >= lastAt+8 {
		if last := binary.BigEndian.Uint64(raw[lastAt:]); last >= s.q.Sequence && !s.isOwn(name) {
			s.find(name, fmt.Sprintf("the seal of frames up to %d", last))
		}
	}
	if kind == 'x' {
		return nil // it names no stream
	}
	anchor, err := segment.DecodeOriginAnchor(raw)
	if err != nil {
		return unread(name, err)
	}
	if anchor.Basis == segment.AnchorResync {
		s.emergency(stream, name, EmergencyResync)
	}
	s.trimmed[stream] = max(s.trimmed[stream], anchor.First)
	s.has(stream, max(anchor.First, 1)-1)
	if stream == s.q.Stream {
		if anchor.First > s.q.Sequence {
			s.find(name, fmt.Sprintf("the copy had the frames before %d and let them go", anchor.First))
		} else if anchor.First > 0 {
			s.out.Held = max(s.out.Held, anchor.First-1)
		}
	}
	return s.take(name, func(n *names) error { n.walk(anchor.Ref); return nil })
}

// isOwn reports whether name is the cut end in question.
func (s *scan) isOwn(name string) bool {
	return s.own != nil && name == segment.OriginDirectory(s.own.Stream)+"/"+s.own.Name
}

// streamFrame takes the file e, which must be frame n of stream. The last file may be a
// cut one: it was never durable. It still counts for what its bytes name.
func (s *scan) streamFrame(ctx context.Context, stream record.OriginStream, dir string, e vfs.Entry, n uint64, last bool) error {
	name := path.Join(dir, e.Name)
	raw, err := s.read(ctx, name, e.Info)
	if err != nil {
		return err
	}
	s.count(raw)
	if s.isOwn(name) {
		return nil
	}
	if _, number, _ := streamFile(e.Name); number != n {
		return unread(name, fmt.Errorf("frame %d is missing before it", n))
	}
	if stream == s.q.Stream {
		if n >= s.q.Sequence {
			s.find(name, fmt.Sprintf("the file of frame %d itself", n))
		}
	}
	if last && cut(raw) {
		_, kind := cutKind(raw)
		s.out.Cut = append(s.out.Cut, CutRecord{Journal: StreamText(stream), Sequence: n, Kind: kind})
		if stream == s.q.Stream && n < s.q.Sequence {
			return nil // an older frame of the journal; the bytes can end within its number
		}
		return s.take(name, func(n *names) error { n.cutFrame(raw); return nil })
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		return unread(name, err)
	}
	if ref.Stream != stream || ref.Sequence != n {
		return unread(name, errors.New("it is a frame of another place"))
	}
	if stream == s.q.Stream && n < s.q.Sequence {
		s.out.Held = max(s.out.Held, n)
		if dir == strings.Replace(segment.OriginDirectory(stream), "origin-v3", "replica-v3", 1) {
			s.namesOf(n, raw)
		}
	}
	s.has(stream, n)
	s.out.Frames++
	return s.take(name, func(n *names) error { return n.frame(raw) })
}

// cut reports whether raw is the beginning of a frame, as segment.partialNormalFrame does.
func cut(raw []byte) bool {
	const magic, envelope = "HFSNREC\x00", 24
	if len(raw) < envelope {
		return bytes.HasPrefix([]byte(magic), raw[:min(len(raw), len(magic))])
	}
	_, err := record.DecodeNormal(raw)
	var e *record.Error
	return errors.As(err, &e) && e.Kind == record.Torn
}

// cutKind returns the record kind that the beginning of a frame shows, and its name.
func cutKind(raw []byte) (uint16, string) {
	const at = 12
	if len(raw) < at+2 {
		return 0, "too short to show the kind"
	}
	kind := binary.BigEndian.Uint16(raw[at:])
	return kind, record.NormalKindName(kind)
}

// trimsArchived wants every frame that a trim removed in an archive on this disk, where
// it was read. Another one could have named the frame. The stream in question is not
// asked: what it lost is older than the frame.
func (s *scan) trimsArchived() error {
	for stream, first := range s.trimmed {
		if stream == s.q.Stream {
			continue
		}
		spans, next := s.archived[stream], uint64(1)
		slices.SortFunc(spans, func(x, y span) int { return cmp.Compare(x.first, y.first) })
		for _, in := range spans {
			if in.first <= next {
				next = max(next, in.last+1)
			}
		}
		if next < first && slices.ContainsFunc(s.out.Emergency, func(e Emergency) bool { return e.Kind == EmergencyResync && e.Journal == StreamText(stream) }) {
			return unread(segment.OriginDirectory(stream), fmt.Errorf("%s. It never had the frames from %d to %d, and no archive here has them, so this disk cannot say what they named", EmergencyResync, next, first-1))
		}
		if next < first {
			return unread(segment.OriginDirectory(stream), fmt.Errorf("frames from %d on were trimmed and are in no archive here", next))
		}
	}
	return nil
}
