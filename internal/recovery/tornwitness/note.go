package tornwitness

import (
	"encoding/json"
	"fmt"
	"path"
	"strings"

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
	var sequence uint64
	_, err := fmt.Sscanf(base, "s%020d.", &sequence)
	if err == nil && s.own != nil && stream == s.q.Stream && sequence < s.q.Sequence {
		return true // an end before this one: the frame before n is whole, so that is settled
	}
	var plan repairNote
	if json.Unmarshal(raw, &plan) != nil || plan.Question.Stream != stream {
		return false
	}
	if stream == s.q.Stream {
		return s.own != nil && plan.Question.Sequence < s.q.Sequence // of a seal, which has another name
	}
	s.cutThen(name, plan.Node, plan.Own)
	for _, w := range plan.Witnesses {
		s.cutThen(name, w.Node, w.Disk)
	}
	return true
}

// cutThen looks whether node had a cut frame of the journal in question when another one
// was repaired. On the journal's origin that is the cut end itself.
func (s *scan) cutThen(name, node string, r Result) {
	for _, c := range r.Cut {
		if c.Journal != StreamText(s.q.Stream) || c.Sequence < s.q.Sequence || c.Sequence == s.q.Sequence && node == s.q.Stream.Origin.String() {
			continue
		}
		s.find(name, fmt.Sprintf("node %s had the beginning of frame %d", node, c.Sequence))
	}
}
