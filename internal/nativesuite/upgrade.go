package nativesuite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/transport"
)

// The first pass of row M03 (task m15): an old and a new build in one cluster. It is
// no part of a lab window; tools/cloud/mixed-versions.sh runs it.

// Extra are the parts that only a script of their own runs.
var Extra = []Part{{"upgrade", []string{"M03"}, checkUpgrade}}

// The builds of a daemon in this part. Any other part has only one, without a name.
const (
	OldBuild = "old" // bin/homelabfs.old, from before the version gate
	NewBuild = "new" // bin/homelabfs with --version-gate
)

// daemon is the program of a build and its arguments.
func (g Guest) daemon(part, build string) ([]string, error) {
	argv := []string{g.bin("homelabfs"), "replication-serve", "--config", g.config(part)}
	switch build {
	case "":
	case OldBuild:
		argv[0] = g.bin("homelabfs.old")
	case NewBuild:
		argv = append(argv, "--version-gate")
	default:
		return nil, fmt.Errorf("no build %q", build)
	}
	return argv, nil
}

// noteBuild records which program the next start runs, by its SHA-256.
func (g Guest) noteBuild(part, build, program string) error {
	raw, err := os.ReadFile(program)
	if err != nil {
		return err
	}
	return g.event(part, Event{What: "build", Name: build, Text: fmt.Sprintf("%x", sha256.Sum256(raw))})
}

// Refusal is one start of the new build over a spoiled copy of this node's state.
type Refusal struct {
	T       time.Time `json:"t"`
	Case    string    `json:"case"`
	Ended   bool      `json:"ended"` // by itself, in time
	Code    int       `json:"code"`
	Text    string    `json:"text"`
	Changed []string  `json:"changed"` // files that differ afterwards
}

// refusals are the cases with the word that the refusal has to have.
var refusals = []struct {
	name, word string
	spoil      func(g Guest, part, control string) error
	volume     func(g Guest) string // nil: this run's
}{
	{name: "cluster-format", word: "UNSUPPORTED_VERSION", spoil: spoilClusterFormat},
	{name: "journal-format", word: "UNSUPPORTED_VERSION", spoil: spoilJournalFormat},
	{name: "other-volume", word: "FOREIGN", volume: func(g Guest) string { return derived("another volume", g.Run).String() }},
}

func spoilClusterFormat(_ Guest, _, control string) error {
	name := filepath.Join(control, "cluster.json")
	var binding map[string]any
	if err := readJSON(name, &binding); err != nil {
		return err
	}
	binding["format_version"] = 17
	return writeJSON(name, binding)
}

// spoilJournalFormat adds a journal of this node in the next major version of the format.
func spoilJournalFormat(g Guest, part, control string) error {
	stream := g.Stream(g.Self, derived("journal of a later format", part, g.Self))
	raw, err := seedFrame(stream, 1)
	if err != nil {
		return err
	}
	binary.BigEndian.PutUint16(raw[8:], binary.BigEndian.Uint16(raw[8:])+1)
	body := raw[:len(raw)-4]
	binary.BigEndian.PutUint32(raw[len(body):], crc32.Checksum(body, crc32.MakeTable(crc32.Castagnoli)))
	dir := filepath.Join(control, "normal-journal", segment.OriginDirectory(stream))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, segment.FrameName(1)), raw, 0o600)
}

// refuseWait is how long a start may take to refuse.
const refuseWait = time.Minute

// Refuse starts the new build over a copy of this node's state for each case and records
// how it ended and what it changed. The state itself is not touched, and the copies stay.
func (g Guest) Refuse(ctx context.Context, part string) ([]Refusal, error) {
	if err := g.gone("daemon"); err != nil {
		return nil, fmt.Errorf("refuse: %w", err)
	}
	var out []Refusal
	for _, c := range refusals {
		root := filepath.Join(g.Root, "state", c.name) // short: a socket goes below it
		control := filepath.Join(root, "control")
		if err := os.Mkdir(root, 0o700); err != nil {
			return out, err
		}
		if err := os.CopyFS(control, os.DirFS(g.control(part))); err != nil {
			return out, err
		}
		if c.spoil != nil {
			if err := c.spoil(g, part, control); err != nil {
				return out, err
			}
		}
		config := g.daemonConfig(part)
		config.ControlDir, config.AllOriginAuthority = control, filepath.Join(root, "authority")
		if c.volume != nil {
			config.VolumeID = c.volume(g)
		}
		name := filepath.Join(root, "config.json")
		if err := writeJSON(name, config); err != nil {
			return out, err
		}
		r, err := g.refused(ctx, control, name)
		if err != nil {
			return out, err
		}
		r.Case = c.name
		if err := appendLine(filepath.Join(g.partDir(part), "refusals.jsonl"), r); err != nil {
			return out, err
		}
		out = append(out, r)
	}
	return out, nil
}

func (g Guest) refused(ctx context.Context, control, config string) (Refusal, error) {
	r := Refusal{T: time.Now().UTC(), Changed: []string{}}
	before, err := treeHashes(control)
	if err != nil {
		return r, err
	}
	ctx, cancel := context.WithTimeout(ctx, refuseWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, g.bin("homelabfs"), "replication-serve", "--config", config, "--version-gate")
	cmd.Dir = "/"
	text, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return r, err
	}
	r.Ended, r.Code = cmd.ProcessState.Exited() && ctx.Err() == nil, cmd.ProcessState.ExitCode()
	r.Text = string(bytes.TrimSpace(text[max(0, len(text)-2000):]))
	after, err := treeHashes(control)
	if err != nil {
		return r, err
	}
	for name := range before {
		if h, ok := after[name]; !ok || h != before[name] {
			r.Changed = append(r.Changed, name)
		}
	}
	for name := range after {
		if _, ok := before[name]; !ok {
			r.Changed = append(r.Changed, name)
		}
	}
	slices.Sort(r.Changed)
	return r, nil
}

// treeHashes has every file below dir with its SHA-256, and every folder.
func treeHashes(dir string) (map[string]string, error) {
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		if !d.Type().IsRegular() {
			out[strings.TrimPrefix(p, dir)] = d.Type().String()
			return nil
		}
		raw, err := os.ReadFile(p)
		sum := sha256.Sum256(raw)
		out[strings.TrimPrefix(p, dir)] = hex.EncodeToString(sum[:])
		return err
	})
	return out, err
}

// laterMajor is a wire version that no build knows.
const laterMajor = 4

// Probe greets the daemon of peer as this node would, in a later major version of the
// wire format. incarnation is this node's running one. OK says that peer closed the
// connection without a word.
func (g Guest) Probe(ctx context.Context, part string, peer int, incarnation string) error {
	launch, err := fsapi.ParseUUID(incarnation)
	if err != nil {
		return err
	}
	wire, err := transport.Encode(transport.Frame{Kind: transport.Hello, Class: transport.Control, Connection: derived("connection", part, time.Now().UnixNano()),
		Source: g.uuid(g.Nodes[g.Self].ID), SourceIncarnation: launch, Destination: g.uuid(g.Nodes[peer].ID), Correlation: derived("correlation", part, time.Now().UnixNano()),
		Body: make([]byte, 72)}, 4096)
	if err != nil {
		return err
	}
	binary.BigEndian.PutUint16(wire[8:], laterMajor)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c, err := g.dialFrom(ctx, g.Nodes[peer].Replication, g.Port)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	if err := c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	if _, err := c.Write(wire); err != nil {
		return err
	}
	answer, err := io.ReadAll(io.LimitReader(c, 4096))
	closed := len(answer) == 0 && !errors.Is(err, os.ErrDeadlineExceeded)
	e := Event{What: "probe", Name: strconv.Itoa(peer), OK: closed, Text: fmt.Sprintf("%d bytes came back (%v)", len(answer), err)}
	if err := g.event(part, e); err != nil {
		return err
	}
	if !closed {
		return fmt.Errorf("node %d did not refuse a greeting of version %d: %s", peer, laterMajor, e.Text)
	}
	return nil
}

// versionRefusal is a line of the daemon's log on a greeting that it refused.
type versionRefusal struct {
	Time    time.Time `json:"time"`
	Msg     string    `json:"msg"`
	Outcome string    `json:"outcome"`
	Reason  string    `json:"reason"`
}

func versionRefusals(name string) ([]versionRefusal, error) {
	raw, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	var out []versionRefusal
	for line := range bytes.Lines(raw) {
		var l versionRefusal
		if json.Unmarshal(line, &l) == nil && l.Msg == "version negotiation refused" {
			out = append(out, l)
		}
	}
	return out, nil
}

// upgradeStages are the steps: which nodes run the new build in each.
var upgradeStages = []struct {
	name     string
	upgraded []int
}{{"all-old", nil}, {"new-C", []int{2}}, {"new-B-C", []int{1, 2}}, {"all-new", []int{0, 1, 2}}}

// checkUpgrade: one node after the other gets the new build, and in each step every node
// gets a new journal that all others must have at the step's end. Then the new build
// refuses what it does not know, on disk and on the wire, and leaves it as it is.
func checkUpgrade(c *Check) {
	programs := map[string]map[string]bool{OldBuild: {}, NewBuild: {}}
	for k, stage := range upgradeStages {
		for n := range Nodes {
			c.ready(n, stage.name, true)
			seeds := c.Nodes[n].Seeds
			if len(seeds) < k+1 {
				if c.complete() {
					c.unproven("node %d, %s: no journal of this step is known", n, stage.name)
				}
				continue
			}
			c.sees(n, stage.name, "all it owes is delivered", func(s Sample) bool { return s.delivered(n, seeds[:k+1]) })
			want := OldBuild
			if slices.Contains(stage.upgraded, n) {
				want = NewBuild
			}
			c.build(n, stage.name, want, programs)
		}
	}
	if len(programs[OldBuild]) > 1 || len(programs[NewBuild]) > 1 {
		c.unproven("more than one program ran under one name")
	}
	for sum := range maps.Keys(programs[OldBuild]) {
		if programs[NewBuild][sum] {
			c.unproven("the old and the new build are the same program")
		}
	}
	c.wire()
	c.refusals()
	c.frames()
}

// build: just this build was started on node n in the stage.
func (c *Check) build(n int, stage, want string, programs map[string]map[string]bool) {
	s, ok := c.span(n, stage)
	if !ok {
		return
	}
	started := false
	for _, e := range c.Nodes[n].Events {
		if e.What != "build" || !s.holds(e.T) {
			continue
		}
		started = true
		if e.Name != want {
			c.unproven("node %d, %s: the %s build was started, not the %s one", n, stage, e.Name, want)
			continue
		}
		programs[want][e.Text] = true
	}
	if !started && c.complete() {
		c.unproven("node %d, %s: which build ran is not on record", n, stage)
	}
}

// wire: node 0 refused the greeting in a later version, which node 2 sent, by that
// reason, and no daemon refused anything else: old and new talk to each other.
func (c *Check) wire() {
	var probed []time.Time
	for _, e := range c.Nodes[2].Events {
		if e.What == "probe" && e.Name == "0" {
			probed = append(probed, e.T)
			if !e.OK {
				c.fail("node 0 did not end a connection of a later wire version: %s", e.Text)
			}
		}
	}
	if len(probed) == 0 && c.complete() {
		c.unproven("nobody tried a later wire version")
	}
	clear := 0
	for n, r := range c.Nodes {
		for _, l := range r.Refused {
			if n == 0 && clear < len(probed) && strings.Contains(l.Outcome, "UNSUPPORTED_VERSION") && r.during("all-new", l.Time) {
				clear++
				continue
			}
			c.fail("node %d refused a session at %s: %s, %s", n, l.Time.Format(time.TimeOnly), l.Outcome, l.Reason)
		}
	}
	if clear < len(probed) {
		c.fail("node 0's log does not say that it refused a later wire version")
	}
}

func (r NodeRecord) during(stage string, t time.Time) bool {
	s, ok := r.stage(stage)
	return ok && s.holds(t)
}

func (c *Check) refusals() {
	for n, r := range c.Nodes {
		if !r.Present {
			continue
		}
		for _, want := range refusals {
			at := slices.IndexFunc(r.Refusals, func(v Refusal) bool { return v.Case == want.name })
			if at < 0 {
				if c.complete() {
					c.unproven("node %d: %s was not tried", n, want.name)
				}
				continue
			}
			v := r.Refusals[at]
			switch {
			case !v.Ended:
				c.fail("node %d, %s: the start was not refused in %v", n, want.name, refuseWait)
			case v.Code == 0 || !strings.Contains(v.Text, "version inventory") || !strings.Contains(v.Text, want.word):
				c.fail("node %d, %s: it ended with status %d and did not say %s: %s", n, want.name, v.Code, want.word, v.Text)
			}
			if len(v.Changed) > 0 {
				c.fail("node %d, %s: the refused start changed %v", n, want.name, v.Changed)
			}
		}
	}
}
