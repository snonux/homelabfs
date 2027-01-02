package nativesuite

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Outcome is what the driver says about its own way through a part: complete,
// failed (a step or a wait did not succeed) or no-answer (ssh or a guest was gone).
type Outcome struct {
	Outcome string `json:"outcome"`
	Why     string `json:"why,omitempty"`
}

// NodeRecord is what one guest recorded in one part.
type NodeRecord struct {
	Present bool   // the guest's files were fetched
	Damaged string // what of them cannot be read
	Events  []Event
	Samples []Sample
	Ready   []daemonLine
	Seeds   []Seed
	Frames  []OnDisk
	Etcd    []EtcdLook
	Stream  []StreamLook
	// Only the part upgrade has these.
	Refusals []Refusal
	Refused  []versionRefusal
	// Restored is the disk of node 0 as this node read it from a backup (the security suite).
	Restored []OnDisk
	Security []securityLine // of the security suite, whose daemons have that log
	Ways     []wayLine      // of the part interface-key
}

// PartRecord is one part of a run.
type PartRecord struct {
	Name string
	Outcome
	Run   bool    // the driver began it
	Test  *string // what the test of a part row-* said, if its log is there
	Nodes [Nodes]NodeRecord
}

// LoadPart reads DIR/parts/NAME: part.json and node0 to node2.
func LoadPart(dir, name string) (PartRecord, error) {
	p := PartRecord{Name: name}
	root := filepath.Join(dir, "parts", name)
	if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
		return p, nil
	} else if err != nil {
		return p, err
	}
	p.Run = true
	err := readJSON(filepath.Join(root, "part.json"), &p.Outcome)
	if errors.Is(err, fs.ErrNotExist) {
		p.Outcome = Outcome{"no-answer", "the driver ended before the part did"}
	} else if err != nil {
		p.Outcome = Outcome{"no-answer", "the driver's own word cannot be read"}
	}
	if raw, err := os.ReadFile(filepath.Join(root, "test.log")); err == nil { //nolint:gosec // in the evidence that the caller names
		said := string(raw)
		p.Test = &said
	} else if !errors.Is(err, fs.ErrNotExist) {
		return p, err
	}
	for n := range p.Nodes {
		p.Nodes[n] = loadNode(filepath.Join(root, fmt.Sprintf("node%d", n)))
	}
	return p, nil
}

func loadNode(dir string) (r NodeRecord) {
	if _, err := os.Stat(filepath.Join(dir, "events.jsonl")); errors.Is(err, fs.ErrNotExist) {
		return r
	}
	r.Present = true
	lines := func(name string) string { return filepath.Join(dir, name) }
	var errs [12]error
	r.Events, errs[0] = readLines[Event](lines("events.jsonl"))
	r.Samples, errs[1] = readLines[Sample](lines("observe.jsonl"))
	r.Seeds, errs[2] = readLines[Seed](lines("seeds.jsonl"))
	r.Etcd, errs[3] = readLines[EtcdLook](lines("etcd.jsonl"))
	r.Stream, errs[4] = readLines[StreamLook](lines("stream.jsonl"))
	if r.Ready, errs[5] = readyLines(lines("daemon.log")); errors.Is(errs[5], fs.ErrNotExist) {
		errs[5] = nil
	}
	if errs[6] = readJSON(lines("frames.json"), &r.Frames); errors.Is(errs[6], fs.ErrNotExist) {
		errs[6] = nil
	}
	r.Refusals, errs[7] = readLines[Refusal](lines("refusals.jsonl"))
	if r.Refused, errs[8] = versionRefusals(lines("daemon.log")); errors.Is(errs[8], fs.ErrNotExist) {
		errs[8] = nil
	}
	if errs[9] = readJSON(lines("restored.json"), &r.Restored); errors.Is(errs[9], fs.ErrNotExist) {
		errs[9] = nil
	}
	if r.Security, errs[10] = securityLines(lines("daemon.log")); errors.Is(errs[10], fs.ErrNotExist) {
		errs[10] = nil
	}
	if r.Ways, errs[11] = wayLines(lines("daemon.log")); errors.Is(errs[11], fs.ErrNotExist) {
		errs[11] = nil
	}
	if err := errors.Join(errs[:]...); err != nil {
		r.Damaged = strings.ReplaceAll(err.Error(), "\n", "; ")
	}
	return r
}

// span is a stage's time on one guest: from its own event to the next stage.
type span struct{ from, to time.Time }

func (s span) holds(t time.Time) bool { return !t.Before(s.from) && t.Before(s.to) }

func (r NodeRecord) stage(name string) (span, bool) {
	at := slices.IndexFunc(r.Events, func(e Event) bool { return e.What == "stage" && e.Name == name })
	if at < 0 {
		return span{}, false
	}
	s := span{from: r.Events[at].T, to: r.Events[at].T.Add(24 * time.Hour)}
	for _, e := range r.Events[at+1:] {
		if e.What == "stage" {
			s.to = e.T
			break
		}
	}
	return s, true
}

// last says that no stage began after name.
func (r NodeRecord) last(name string) bool {
	latest := ""
	for _, e := range r.Events {
		if e.What == "stage" {
			latest = e.Name
		}
	}
	return latest == name
}

// first is the first sample of the stage that satisfies ok.
func (r NodeRecord) first(s span, ok func(Sample) bool) (time.Duration, bool) {
	for _, v := range r.Samples {
		if s.holds(v.T) && ok(v) {
			return v.T.Sub(s.from), true
		}
	}
	return 0, false
}

// ready is READY of the daemon that ran last before at: a line of an earlier
// lifetime does not count.
func (r NodeRecord) ready(at time.Time) bool {
	return readyAt(r.Events, r.Ready, at)
}

// readySince: the daemon that runs at the end was READY at some time from then on.
func (r NodeRecord) readySince(from, to time.Time) bool {
	if born := bornBefore(r.Events, to); born.After(from) {
		from = born // what was before it is the last lifetime's READY
	} else if r.ready(from) {
		return true
	}
	return slices.ContainsFunc(r.Ready, func(l daemonLine) bool { return l.Ready && l.Time.After(from) && l.Time.Before(to) })
}

// lawless is a time at which a daemon was READY though nobody had begun to give its
// lifetime an authority.
func (r NodeRecord) lawless() (time.Time, bool) {
	for _, l := range r.Ready {
		if !l.Ready {
			continue
		}
		born := bornBefore(r.Events, l.Time)
		if !slices.ContainsFunc(r.Events, func(e Event) bool {
			return e.What == "note" && e.Name == "authority-install" && !e.T.Before(born) && !e.T.After(l.Time)
		}) {
			return l.Time, true
		}
	}
	return time.Time{}, false
}

func bornBefore(events []Event, at time.Time) (born time.Time) {
	for _, e := range events {
		if e.What == "start" && e.Name == "daemon" && e.T.Before(at) {
			born = e.T
		}
	}
	return born
}

func readyAt(events []Event, lines []daemonLine, at time.Time) bool {
	born := bornBefore(events, at)
	ready := false
	for _, l := range lines {
		if l.Time.After(born) && l.Time.Before(at) {
			ready = l.Ready
		}
	}
	return ready
}
