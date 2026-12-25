package tornwitness

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"git.buetow.org/homelabfs/internal/journal/record"
	"io"
	"path"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// repairNote is what the scan needs of the plan that journal-repair-tail keeps beside what
// it set aside.
type repairNote struct {
	Node      string    `json:"node"`
	Question  Question  `json:"question"`
	Own       Result    `json:"own_disk"`
	Witnesses []Witness `json:"witnesses"`
}

// note takes the plan of an earlier repair, and reports whether name is one. It has
// journals as text, which would count as a finding for good: no journal could be repaired
// twice, and of two torn ones the second never. What such a plan does say is read here.
func (s *scan) note(name string, raw []byte) bool {
	dir, base := path.Split(name)
	stream, ok := streamOf(path.Clean(dir))
	if !ok || path.Clean(dir) != segment.TornEvidenceDirectory(stream) || !strings.HasSuffix(base, ".json") {
		return false
	}
	var plan repairNote
	whole := json.Unmarshal(raw, &plan) == nil && plan.Question.Stream == stream
	if whole { // whoever was asked then can know of this frame too
		s.askedThen(plan)
	}
	if stream == s.q.Stream {
		return s.own != nil && s.earlier(name, whole, plan.Question.Sequence)
	}
	if !whole {
		return false
	}
	s.cutThen(name, plan.Node, plan.Own)
	for _, w := range plan.Witnesses {
		s.cutThen(name, w.Node, w.Disk)
	}
	return true
}

func (s *scan) askedThen(plan repairNote) {
	for _, text := range append([]string{plan.Node}, nodesOf(plan.Witnesses)...) {
		if node, err := fsapi.ParseUUID(text); err == nil {
			s.nodes[node] = true
		}
	}
}

func nodesOf(witnesses []Witness) (out []string) {
	for _, w := range witnesses {
		out = append(out, w.Node)
	}
	return out
}

// earlier reports whether name is the note of an earlier repair of this journal on its own
// origin. An end before n is settled, since the frame before n is whole. So is an end at n
// that has a whole plan: a trim writes its release into the freed place, and that write can
// be cut too. An end behind n is not: the journal had frame n then. planned is the plan's
// frame; only it tells which one a seal was before, whose name has the seal's number.
func (s *scan) earlier(name string, whole bool, planned uint64) bool {
	base := path.Base(name)
	var sequence uint64
	_, err := fmt.Sscanf(base, "s%020d.", &sequence)
	switch {
	case err == nil && whole && sequence != planned:
		return false
	case err == nil && !whole:
		return sequence < s.q.Sequence
	case !whole || planned > s.q.Sequence:
		return false
	}
	at := strings.LastIndexByte(strings.TrimSuffix(name, ".json"), '.')
	s.settled[name[:at+1]] = true
	return true
}

// cutThen looks whether node had the frame in question, or a part of it, when another one
// was repaired. On the journal's origin that is the cut end itself.
func (s *scan) cutThen(name, node string, r Result) {
	if had := r.Journals[StreamText(s.q.Stream)]; had >= s.q.Sequence {
		s.find(name, fmt.Sprintf("node %s had the journal up to frame %d", node, had))
	}
	for _, c := range r.Cut {
		if c.Journal != StreamText(s.q.Stream) || c.Sequence < s.q.Sequence || c.Sequence == s.q.Sequence && node == s.q.Stream.Origin.String() {
			continue
		}
		s.find(name, fmt.Sprintf("node %s had the beginning of frame %d", node, c.Sequence))
	}
}

// shortMarkName is the file beside the note of a loss that marks an own journal as short
// (receiver.MarkLost writes it; docs/spec/Checkpoints-W3-daemon-retention.md, "An own journal
// that is short").
const shortMarkName = "short"

const (
	shortMarkFormat = "homelabfs.journal-short/1"
	maxShortMark    = 4 << 10
)

// ShortMark says that an operator marked the loss of a frame of an own journal: it ended at
// EndsAt then, at the time Made of the node's clock and after its Starts. Why is for people.
type ShortMark struct {
	Format  string `json:"format"`
	Journal string `json:"journal"`
	EndsAt  uint64 `json:"ends_at"`
	Made    string `json:"made"`
	Starts  string `json:"starts"`
	Why     string `json:"why"`
}

// Encode returns the file.
func (m ShortMark) Encode() ([]byte, error) {
	m.Format = shortMarkFormat
	raw, err := json.MarshalIndent(m, "", " ")
	return append(raw, '\n'), err
}

// DecodeShortMark reads a file of Encode and nothing else.
func DecodeShortMark(raw []byte) (m ShortMark, err error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil {
		return m, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return m, errors.New("something follows the mark")
	}
	if _, err := ParseStream(m.Journal); err != nil || m.Format != shortMarkFormat || !markText.MatchString(m.Starts) || m.Made == "" {
		return m, errors.Join(errors.New("not a mark of format "+shortMarkFormat), err)
	}
	return m, nil
}

// NotedOwnName is the file in replica-lost-v3 that names every own journal of the disk's node
// which has the note of a loss. A noting writes it last, after every note is durable
// (receiver's noteAll; docs/spec/Checkpoints-W3-daemon-retention.md, "A disk that noted a loss
// proves, or is no witness"; REVIEW-cl5.md, M1). Without it, whole, nobody can tell an own
// journal that began after a loss from an older one whose note is missing.
const NotedOwnName = "noted-own"

const notedOwnFormat = "homelabfs.journal-noted-own/1"

// MaxNotedOwn bounds the file: some 60000 journals.
const MaxNotedOwn = 16 << 20

type notedOwn struct {
	Format string   `json:"format"`
	Own    []string `json:"own"`
	Check  string   `json:"check"`
}

func notedOwnCheck(own []string) string {
	sum := sha256.Sum256([]byte(notedOwnFormat + "\n" + strings.Join(own, "\n") + "\n"))
	return hex.EncodeToString(sum[:])
}

// EncodeNotedOwn returns the file for these journals, each once and in order.
func EncodeNotedOwn(own []record.OriginStream) ([]byte, error) {
	names := make([]string, 0, len(own))
	for _, s := range own {
		names = append(names, StreamText(s))
	}
	slices.Sort(names)
	names = slices.Compact(names)
	raw, err := json.MarshalIndent(notedOwn{notedOwnFormat, names, notedOwnCheck(names)}, "", " ")
	if err == nil && len(raw) >= MaxNotedOwn {
		err = fmt.Errorf("%d own journals with a note are more than the list takes", len(names))
	}
	return append(raw, '\n'), err
}

// DecodeNotedOwn reads a file of EncodeNotedOwn and nothing else.
func DecodeNotedOwn(raw []byte) ([]record.OriginStream, error) {
	var n notedOwn
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&n); err != nil {
		return nil, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("something follows the list")
	}
	if n.Format != notedOwnFormat || n.Check != notedOwnCheck(n.Own) || !slices.IsSorted(n.Own) || len(slices.Compact(slices.Clone(n.Own))) != len(n.Own) {
		return nil, errors.New("not a whole list of format " + notedOwnFormat)
	}
	out := make([]record.OriginStream, 0, len(n.Own))
	for _, name := range n.Own {
		s, err := ParseStream(name)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}
