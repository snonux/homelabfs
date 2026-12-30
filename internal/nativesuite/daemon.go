package nativesuite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/sockpath"
)

const adminWait = 3 * time.Second

// Sample is what one look at a daemon gave. Err is set when it gave nothing.
type Sample struct {
	T            time.Time `json:"t"`    // of the question
	Done         time.Time `json:"done"` // of the answer
	Err          string    `json:"err,omitempty"`
	RSS          int       `json:"rss_kib,omitempty"`
	Converged    bool      `json:"converged,omitempty"`
	Stopped      string    `json:"stopped,omitempty"`
	Disconnected []int     `json:"disconnected,omitempty"`
	Omitted      int       `json:"omitted,omitempty"`
	Refused      []string  `json:"refused,omitempty"`
	Copies       []Copy    `json:"copies,omitempty"`
}

// Copy is how far Replica has the stream (Origin, Journal), as the daemon that
// was asked sees it.
type Copy struct {
	Replica int      `json:"replica"`
	Origin  int      `json:"origin"`
	Journal string   `json:"journal"`
	Through uint64   `json:"through"`
	Behind  uint64   `json:"behind"`
	State   string   `json:"state"`
	Causes  []string `json:"causes,omitempty"`
}

// Seed names a journal that seed wrote, as an earlier lifetime would have.
type Seed struct {
	Node    int    `json:"node"`
	Journal string `json:"journal"`
	Frames  uint64 `json:"frames"`
	SHA256  string `json:"sha256"`
}

// has says that replica holds seed whole, as the daemon that was asked sees it.
func (s Sample) has(seed Seed, replica int) bool {
	return slices.ContainsFunc(s.Copies, func(c Copy) bool {
		return c.Replica == replica && c.Origin == seed.Node && c.Journal == seed.Journal && c.State == "CURRENT" && c.Through >= seed.Frames
	})
}

// delivered says that node owes nothing to anybody: every pass is done and each
// of its own seeds is whole at both others.
func (s Sample) delivered(node int, seeds []Seed) bool {
	if s.Err != "" || !s.Converged || s.Stopped != "" {
		return false
	}
	for _, seed := range seeds {
		for r := range Nodes {
			if seed.Node == node && r != node && !s.has(seed, r) {
				return false
			}
		}
	}
	return true
}

// owes says that node's seeds are whole at every other node but peer, and not at
// peer.
func (s Sample) owes(node, peer int, seeds []Seed) bool {
	if s.Err != "" || s.Converged || s.Stopped != "" {
		return false
	}
	for _, seed := range seeds {
		for r := range Nodes {
			if seed.Node == node && r != node && s.has(seed, r) != (r != peer) {
				return false
			}
		}
	}
	return true
}

// sent is how many frames of node's last seed peer has.
func (s Sample) sent(node, peer int, seeds []Seed) (through, all uint64) {
	for _, seed := range seeds {
		if seed.Node != node {
			continue
		}
		through, all = 0, seed.Frames
		for _, c := range s.Copies {
			if c.Replica == peer && c.Origin == node && c.Journal == seed.Journal {
				through = c.Through
			}
		}
	}
	return through, all
}

// StartDaemon starts replication-serve and what records it. An authority of the
// last lifetime names launches that are gone, so it is put aside first. So is
// the admin socket that a killed daemon leaves: Administration.md has the
// operator inspect and remove it, for the next start refuses it.
// build is empty but in the part upgrade.
func (g Guest) StartDaemon(part, build string) error {
	argv, err := g.startable(part, build)
	if err != nil {
		return err
	}
	if err := g.aside(part, g.authority(part)); err != nil {
		return err
	}
	return g.startDaemon(part, build, argv)
}

// StartAsIs is StartDaemon that leaves an authority where it is, as whoever puts back an
// old copy of a node would.
func (g Guest) StartAsIs(part, build string) error {
	argv, err := g.startable(part, build)
	if err != nil {
		return err
	}
	return g.startDaemon(part, build, argv)
}

// startable is what starts the daemon, once nothing speaks against it.
func (g Guest) startable(part, build string) ([]string, error) {
	if err := sockpath.Check("the admin socket", g.admin(part)); err != nil {
		return nil, err
	}
	return g.daemon(part, build)
}

func (g Guest) startDaemon(part, build string, argv []string) error {
	if _, err := os.Lstat(g.admin(part)); err == nil {
		if c, err := net.DialTimeout("unix", g.admin(part), adminWait); err == nil {
			_ = c.Close()
			return errors.New("a daemon still answers on the admin socket")
		}
		if err := g.aside(part, g.admin(part)); err != nil {
			return err
		}
	}
	if build != "" {
		if err := g.noteBuild(part, build, argv); err != nil {
			return err
		}
	}
	if err := g.Start(part, "daemon", argv); err != nil {
		return err
	}
	if _, err := g.ask("observe", "status"); err == nil {
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return g.Start(part, "observe", []string{self, "observe", "-root", g.Root, "-part", part})
}

// aside renames name to a free name.N.
func (g Guest) aside(part, name string) error {
	if _, err := os.Lstat(name); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for n := 1; n < 100; n++ {
		to := fmt.Sprintf("%s.%d", name, n)
		if _, err := os.Lstat(to); errors.Is(err, os.ErrNotExist) {
			return errors.Join(os.Rename(name, to), g.event(part, Event{What: "note", Name: filepath.Base(name), Text: "put aside for a new lifetime"}))
		}
	}
	return fmt.Errorf("no free name beside %s", name)
}

// Incarnation waits for the daemon's admin socket and returns the incarnation
// of this lifetime. No request tells it, but the audit line of a refused control
// names it: replication-serve has no fault hooks, so it refuses test-fault, always.
func (g Guest) Incarnation(ctx context.Context, part string) (string, error) {
	var last error
	for ctx.Err() == nil {
		if _, err := g.ask("daemon", "status"); err != nil {
			return "", fmt.Errorf("the daemon does not run: %w", err)
		}
		call, cancel := context.WithTimeout(ctx, adminWait)
		_, last = admin.Call(call, g.admin(part), admin.Request{Version: 1, Operation: "status"})
		cancel()
		if last == nil {
			return g.audited(ctx, part)
		}
		pause(ctx, 200*time.Millisecond)
	}
	return "", fmt.Errorf("no answer from the admin socket: %w", last)
}

func (g Guest) audited(ctx context.Context, part string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, adminWait)
	defer cancel()
	asked := time.Now()
	_, refused := admin.Call(ctx, g.admin(part), admin.Request{Version: 1, Operation: "test-fault", Fault: "none"})
	lines, err := readLines[admin.Event](filepath.Join(g.control(part), "replication-admin.audit.jsonl"))
	if err != nil {
		return "", err
	}
	if len(lines) == 0 || lines[len(lines)-1].Time.Before(asked) || lines[len(lines)-1].Outcome != "denied" {
		return "", fmt.Errorf("the admin audit has no line of the refused control (%v)", refused)
	}
	return lines[len(lines)-1].Generation, nil
}

// Install gives the running daemon an authority with node a as A and b as B and
// their incarnations, through homelabfs authority-install of the daemon's build.
func (g Guest) Install(part, build string, a, b int, incarnationA, incarnationB string) error {
	argv, err := g.daemon(part, build)
	if err != nil {
		return err
	}
	auth, err := g.Authority(a, b, incarnationA, incarnationB)
	if err != nil {
		return err
	}
	raw, err := record.EncodeNormalAuthority(auth)
	if err != nil {
		return err
	}
	source := filepath.Join(g.state(part), "authority.source")
	if err := os.WriteFile(source, raw, 0o600); err != nil {
		return err
	}
	// READY may come before the command is back, but not before this line.
	if err := g.event(part, Event{What: "note", Name: "authority-install"}); err != nil {
		return err
	}
	out, err := exec.Command(argv[0], "authority-install", "--config", g.config(part), "--authority", source, "--cluster", g.Cluster).CombinedOutput()
	text := string(bytes.TrimSpace(out))
	if err != nil {
		return errors.Join(fmt.Errorf("authority-install: %w: %s", err, text), g.event(part, Event{What: "note", Name: "authority-install refused", Text: text}))
	}
	return g.event(part, Event{What: "note", Name: "authority", Text: text})
}

// Authority is the authority over the three nodes. Its fence lineage is a
// placeholder, as in the loopback tests: no fence is part of any part.
func (t Topology) Authority(a, b int, incarnationA, incarnationB string) (record.NormalAuthority, error) {
	launch := func(n int, incarnation string) (record.Launch, error) {
		probe := t
		probe.Closure = incarnation
		if n < 0 || n >= Nodes {
			return record.Launch{}, fmt.Errorf("no node %d", n)
		}
		if err := probe.Check(); err != nil {
			return record.Launch{}, err
		}
		return record.Launch{Node: t.uuid(t.Nodes[n].ID), Incarnation: t.uuid(incarnation)}, nil
	}
	sequencer, err := launch(a, incarnationA)
	if err != nil {
		return record.NormalAuthority{}, err
	}
	partner, err := launch(b, incarnationB)
	if err != nil {
		return record.NormalAuthority{}, err
	}
	var ids []record.UUID
	for _, n := range t.Nodes {
		ids = append(ids, t.uuid(n.ID))
	}
	slices.SortFunc(ids, func(x, y record.UUID) int { return bytes.Compare(x[:], y[:]) })
	return record.NormalAuthority{Cluster: t.uuid(t.Cluster), Registry: t.uuid(t.Registry), RegistryRevision: 1, RecoveryGeneration: t.uuid(t.Recovery),
		Closure: t.uuid(t.Closure), ManifestVersion: 1, Admitted: ids,
		Volumes:   []record.NormalVolume{{Volume: t.uuid(t.Volume), Generation: t.uuid(t.Generation), Configuration: t.uuid(t.Configuration), Epoch: 1, Replicas: ids}},
		Sequencer: sequencer, OwnerPartner: partner, FenceLineage: []record.Hash{{1}}}, nil
}

// look asks the daemon once.
func (g Guest) look(ctx context.Context, part string) (s Sample) {
	s.T = time.Now().UTC()
	defer func() { s.Done = time.Now().UTC() }()
	r, err := g.ask("daemon", "status")
	if err != nil {
		s.Err = err.Error()
		return s
	}
	s.RSS = residentKiB(ctx, r.PID)
	ctx, cancel := context.WithTimeout(ctx, adminWait)
	defer cancel()
	response, err := admin.Call(ctx, g.admin(part), admin.Request{Version: 1, Operation: "replication-lag"})
	switch {
	case err != nil:
		s.Err = err.Error()
	case response.ReplicationLag == nil:
		s.Err = "no lag in the reply: " + response.Error
	default:
		g.fill(&s, *response.ReplicationLag)
	}
	return s
}

func (g Guest) fill(s *Sample, lag admin.ReplicationLag) {
	s.Converged, s.Stopped, s.Omitted = lag.Converged, lag.Stopped, lag.Omitted
	for _, id := range lag.Disconnected {
		s.Disconnected = append(s.Disconnected, g.nodeOf(id))
	}
	if lag.Retention != nil {
		s.Refused = lag.Retention.Refused
	}
	for _, e := range lag.Entries {
		s.Copies = append(s.Copies, Copy{Replica: g.nodeOf(e.ReplicaNode), Origin: g.nodeOf(e.StreamOrigin), Journal: e.StreamJournal,
			Through: e.Through, Behind: e.FramesBehind, State: e.State, Causes: e.Causes})
	}
}

// residentKiB is 0 when ps does not say.
func residentKiB(ctx context.Context, pid int) int {
	ctx, cancel := context.WithTimeout(ctx, adminWait)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n
}

// Observe writes a Sample a second until ctx ends.
func (g Guest) Observe(ctx context.Context, part string) error {
	for ctx.Err() == nil {
		if err := appendLine(filepath.Join(g.partDir(part), "observe.jsonl"), g.look(ctx, part)); err != nil {
			return err
		}
		pause(ctx, time.Second)
	}
	return nil
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// daemonLine is what is read of a line of the daemon's log.
type daemonLine struct {
	Time  time.Time `json:"time"`
	Msg   string    `json:"msg"`
	Ready bool      `json:"ready"`
}

// readyLines are the READY changes in a daemon log. A line that is not JSON, a
// crash for one, is none.
func readyLines(name string) ([]daemonLine, error) {
	raw, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	var out []daemonLine
	for line := range bytes.Lines(raw) {
		var l daemonLine
		if json.Unmarshal(line, &l) == nil && l.Msg == "replication READY changed" {
			out = append(out, l)
		}
	}
	return out, nil
}

// errNotSeen: the daemon had its time and did not get there.
var errNotSeen = errors.New("not seen in time")

// Wait looks once a second until want holds: ready, delivered, owes-N (all
// but node N have this node's seeds) or under-way-N (node N has some frames of the last one). It only paces the run; the judge decides
// from the record. So each look goes into it beside those of observe: the driver
// goes on at once after the look that satisfied it, and the stage can be over
// before observe looks again. A daemon that ended is no reason to wait on.
func (g Guest) Wait(ctx context.Context, part, want string) (string, error) {
	seeds, err := readLines[Seed](filepath.Join(g.partDir(part), "seeds.jsonl"))
	if err != nil {
		return "", err
	}
	last := "none"
	for {
		if _, err := g.ask("daemon", "status"); err != nil {
			return "", fmt.Errorf("%w: %s: %w", errNotSeen, want, err)
		}
		s := g.look(ctx, part)
		if err := appendLine(filepath.Join(g.partDir(part), "observe.jsonl"), s); err != nil {
			return "", err
		}
		ok, err := g.holds(part, want, s, seeds)
		if err != nil {
			return "", err
		}
		text, _ := json.Marshal(s)
		if ok {
			return string(text), nil
		}
		if ctx.Err() != nil {
			return "", fmt.Errorf("%w: %s; last look: %s", errNotSeen, want, last)
		}
		last = string(text)
		pause(ctx, time.Second)
	}
}

func (g Guest) holds(part, want string, s Sample, seeds []Seed) (bool, error) {
	var peer int
	switch want {
	case "delivered":
		return s.delivered(g.Self, seeds), nil
	case "ready", "unready":
		lines, err := readyLines(filepath.Join(g.partDir(part), "daemon.log"))
		if err != nil {
			return false, err
		}
		events, err := readLines[Event](filepath.Join(g.partDir(part), "events.jsonl"))
		return readyAt(events, lines, time.Now()) == (want == "ready"), err
	default:
		if _, err := fmt.Sscanf(want, "under-way-%d", &peer); err == nil {
			through, all := s.sent(g.Self, peer, seeds)
			return through > 0 && through < all, nil
		}
		if _, err := fmt.Sscanf(want, "owes-%d", &peer); err != nil {
			return false, fmt.Errorf("nothing to wait for: %q", want)
		}
		return s.owes(g.Self, peer, seeds), nil
	}
}
