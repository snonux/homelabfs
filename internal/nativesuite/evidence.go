package nativesuite

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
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
	Present bool // the guest's files were fetched
	Events  []Event
	Samples []Sample
	Ready   []daemonLine
	Seeds   []Seed
	Frames  []OnDisk
	Etcd    []EtcdLook
	Stream  []StreamLook
}

// PartRecord is one part of a run.
type PartRecord struct {
	Name string
	Outcome
	Run   bool // the driver began it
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
		return p, err
	}
	for n := range p.Nodes {
		if p.Nodes[n], err = loadNode(filepath.Join(root, fmt.Sprintf("node%d", n))); err != nil {
			return p, err
		}
	}
	return p, nil
}

func loadNode(dir string) (r NodeRecord, err error) {
	if _, err := os.Stat(filepath.Join(dir, "events.jsonl")); errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	r.Present = true
	lines := func(name string) string { return filepath.Join(dir, name) }
	var errs [7]error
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
	return r, errors.Join(errs[:]...)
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
	born := bornBefore(r.Events, to)
	if born.After(from) {
		from = born
	}
	if r.ready(from) {
		return true
	}
	return slices.ContainsFunc(r.Ready, func(l daemonLine) bool { return l.Ready && l.Time.After(from) && l.Time.Before(to) })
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
