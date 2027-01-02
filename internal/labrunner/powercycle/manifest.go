// Package powercycle powers a disposable three-node lab cluster off and on again in order (docs/Power-cycle-harness.md, and the
// rules in docs/spec/Power-lifecycle.md). It runs outside of the cluster and touches only what its manifest names, by the commands that stand there. It proves nothing to a
// daemon and grants nothing: the takeover of the cold start asks the fence broker and a person itself.
package powercycle

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Kind is what a target is.
type Kind string

// The kinds of targets.
const (
	Client       Kind = "client"
	Coordination Kind = "coordination"
	Guest        Kind = "guest"
	Daemon       Kind = "daemon"
)

// The roles of the three daemons under the authority that is in force at the beginning. The leader is the one that takes over at the cold start
// behind a power-off. If one node is maintained, the same node is the third: it has no role, or is the one that gets the role that is given away.
const (
	Sequencer = "sequencer"
	Partner   = "partner"
	Leader    = "leader"
	Third     = "third"
)

// The operations. Observe prints "down", or "up" with the identity of what runs.
const (
	Observe  = "observe"
	Stop     = "stop"
	Start    = "start"
	Verify   = "verify"   // a client compares what it finds with what was confirmed to it
	Status   = "status"   // a daemon's answer to replication-lag, as it is
	Takeover = "takeover" // takeover-start, as it is: --cold at the leader, or --stops-recorded (and --owner-stays) for one node
	Join     = "join"     // brings the node that the takeover replaced the files of takeover-base
	Plan     = "plan"     // takeover-plan at this node, with the names that takeover has, as it is
)

// Target is one thing that the harness may touch, with every command that it may give there. A command is run without a shell.
type Target struct {
	Name     string              `json:"name"`
	Kind     Kind                `json:"kind"`
	Node     string              `json:"node,omitempty"`   // of a daemon and of its guest; of a client, if one node is maintained: where it is mounted now
	Role     string              `json:"role,omitempty"`   // of a daemon
	Volume   string              `json:"volume,omitempty"` // of a daemon and of a client, if the manifest has more than one
	Commands map[string][]string `json:"commands"`
}

// Limits are how long each kind of step may take, in seconds.
type Limits struct {
	Observe      int `json:"observe"`
	Client       int `json:"client"`
	Drain        int `json:"drain"`
	Daemon       int `json:"daemon"`
	Coordination int `json:"coordination"`
	Guest        int `json:"guest"`
	GuestStart   int `json:"guest_start"`
	Recover      int `json:"recover"`
	Copies       int `json:"copies"`
}

// Manifest is what a person reviewed for one power-off and the start behind it, or for the maintenance of one node. Its hash is in the state from
// the first step on.
type Manifest struct {
	Version    int    `json:"version"`
	Disposable bool   `json:"disposable"`
	Run        string `json:"run"`
	Volume     string `json:"volume"`
	StateDir   string `json:"state_dir"` // outside of the cluster
	Seconds    int    `json:"seconds"`   // for one call of the harness
	Limits     Limits `json:"limits"`
	// Files are the programs and scripts on this machine that the commands run, but for those of the system. Each is compared before it runs.
	Files   []File   `json:"files,omitempty"`
	Targets []Target `json:"targets"`
	// Also are more volumes with daemons of their own in the same three guests. A guest ends only once it has no daemon of any of them any more.
	Also []string `json:"also,omitempty"`
	// Maintain is the one node that goes away and comes back, while the two others serve. Without it the manifest is for a power-off.
	Maintain string `json:"maintain,omitempty"`
	// WritesStop says that the users know that a volume with transactions can take no writes while a node is away.
	WritesStop bool `json:"writes_stop,omitempty"`

	idle bool // of a view: the node that goes has no role in any volume, so nobody has to prove its end
}

// File is one file of this machine that a person reviewed.
type File struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

const (
	maxGuestStop = 120 // seconds: native-vm-stop-v1
	maxSeconds   = 24 * 60 * 60
	maxTargets   = 32
)

var (
	nameRule = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
	// forbidden is a lint, not a proof: a command can call a script that does any of this.
	forbidden = regexp.MustCompile(`(?i)\b(p?kill|killall)\s+(-\S+\s+)*-?(9|KILL|SIGKILL)\b|\bumount\s+(-\S+\s+)*-(\w*[fl]|-force|-lazy)|\bvm\s+(-\S+\s+)*poweroff\b|\bpoweroff\s+(-\S+\s+)*-\w*f|\bdestroy\b|\breset\b|\bsystem_reset\b|\bf3sctl\b|\bapc(upsd|access|test)\b|\bshelly\b|\bzpool\s+export\s+-f`)
	reserved  = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_-])(r2|rocky)($|[^A-Za-z0-9_-])`)
)

// operations are what each kind must have, and what it may have.
var operations = map[Kind]struct{ must, may []string }{
	Client:       {[]string{Observe, Stop, Start}, []string{Verify}},
	Coordination: {[]string{Observe, Stop, Start}, nil},
	Guest:        {[]string{Observe, Stop, Start}, nil},
	Daemon:       {[]string{Observe, Stop, Start, Status}, []string{Takeover, Plan, Join}},
}

// Hash is over the whole manifest.
func (m Manifest) Hash() (string, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// Validate refuses a manifest that is not complete, or names what no harness of this project may touch.
func (m Manifest) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if m.Version != 1 {
		bad("version %d is not 1", m.Version)
	}
	if !m.Disposable {
		bad("disposable is not true: this is for lab volumes only")
	}
	for what, id := range map[string]string{"run": m.Run, "volume": m.Volume} {
		if err := isUUID(id); err != nil {
			bad("%s: %w", what, err)
		}
	}
	if !filepath.IsAbs(m.StateDir) || filepath.Clean(m.StateDir) != m.StateDir || m.StateDir == "/" {
		bad("state_dir %q is no clean absolute path", m.StateDir)
	}
	if m.Seconds < 1 || m.Seconds > maxSeconds {
		bad("seconds %d is not in 1 to %d", m.Seconds, maxSeconds)
	}
	l := m.Limits
	for what, n := range map[string]int{"observe": l.Observe, "client": l.Client, "drain": l.Drain, "daemon": l.Daemon, "coordination": l.Coordination,
		"guest": l.Guest, "guest_start": l.GuestStart, "recover": l.Recover, "copies": l.Copies} {
		if n < 1 || n > maxSeconds {
			bad("limits: %s %d is not in 1 to %d", what, n, maxSeconds)
		}
	}
	if l.Guest > maxGuestStop {
		bad("limits: a guest gets %d s to end, never more than %d", l.Guest, maxGuestStop)
	}
	if len(m.Targets) > maxTargets {
		bad("%d targets are more than %d", len(m.Targets), maxTargets)
	}
	errs = append(errs, m.checkVolumes()...)
	for i, v := range m.views() {
		errs = append(errs, v.checkTargets(i == 0)...)
		errs = append(errs, v.checkClients()...)
	}
	errs = append(errs, m.checkFiles()...)
	if need := 0; len(errs) == 0 && m.Maintain != "" {
		if need = m.closing() + m.stopping(); need > m.Seconds {
			bad("seconds %d is less than the %d that the limits allow to a node that goes, up to the end of the takeover", m.Seconds, need)
		}
	}
	return errors.Join(errs...)
}

// checkTargets is for the view of one volume. What the volumes share is only checked with the first.
func (m Manifest) checkTargets(first bool) (errs []error) {
	guests, daemons, roles := map[string]bool{}, map[string]bool{}, map[string]bool{}
	kinds := map[Kind]int{}
	for _, t := range m.Targets {
		kinds[t.Kind]++
		if err := m.checkTarget(t); err != nil && (first || t.Kind == Daemon || t.Kind == Client) {
			errs = append(errs, fmt.Errorf("target %q: %w", t.Name, err))
		}
		switch t.Kind {
		case Guest:
			guests[t.Node] = true
		case Daemon:
			daemons[t.Node], roles[t.Role] = true, true
		case Client, Coordination:
		}
	}
	third := Leader
	if m.Maintain != "" {
		third = Third
	}
	if kinds[Daemon] != 3 || len(daemons) != 3 || !roles[Sequencer] || !roles[Partner] || !roles[third] {
		errs = append(errs, fmt.Errorf("the daemons are not one sequencer, one partner and one %s on three nodes", third))
	}
	if m.Maintain != "" && !daemons[m.Maintain] {
		errs = append(errs, fmt.Errorf("maintain: %q is not the node of a daemon", m.Maintain))
	}
	if kinds[Guest] != 3 || !maps.Equal(guests, daemons) {
		errs = append(errs, errors.New("the guests are not those of the three nodes"))
	}
	if kinds[Coordination] == 0 {
		errs = append(errs, errors.New("no coordination target"))
	}
	if kinds[Client] == 0 {
		errs = append(errs, errors.New("no client target: say who used the volume"))
	}
	return errs
}

// system are the folders whose programs come with the machine.
var system = []string{"/bin/", "/sbin/", "/usr/bin/", "/usr/sbin/"}

// hides are the programs that run another one, which files would not see.
var hides = regexp.MustCompile(`^(a?sh|bash|dash|zsh|m?ksh|t?csh|fish|busybox|env|python[0-9.]*|perl[0-9.]*|ruby|lua|tclsh|expect|php|node|[gmn]?awk|sudo|doas|su|xargs|find|nohup|timeout|time|setsid|nice|stdbuf|script|daemon)$`)

// CheckProgram is for every tool that runs the commands of a reviewed file: program is one of the system, or files names it, and it does not
// run another one that nobody would compare.
func CheckProgram(program string, files []File) error {
	if hides.MatchString(filepath.Base(program)) {
		return fmt.Errorf("%s runs what it is handed, and nobody would compare that; call the script by its own name", program)
	}
	if !slices.ContainsFunc(files, func(f File) bool { return f.Path == program }) && !slices.ContainsFunc(system, func(dir string) bool { return strings.HasPrefix(filepath.Clean(program), dir) }) {
		return fmt.Errorf("files does not name %s", program)
	}
	return nil
}

func (m Manifest) checkFiles() (errs []error) {
	has := map[string]bool{}
	for _, f := range m.Files {
		if raw, err := hex.DecodeString(f.SHA256); err != nil || len(raw) != sha256.Size || !filepath.IsAbs(f.Path) || filepath.Clean(f.Path) != f.Path || has[f.Path] {
			errs = append(errs, fmt.Errorf("files: %q is no clean absolute path with a SHA-256, or is there twice", f.Path))
		}
		has[f.Path] = true
	}
	for _, t := range m.Targets {
		for op, argv := range t.Commands {
			if len(argv) != 0 {
				if err := CheckProgram(argv[0], m.Files); err != nil {
					errs = append(errs, fmt.Errorf("target %q: %s: %w", t.Name, op, err))
				}
			}
		}
	}
	return errs
}

// has is what t must have, and what it may have. If one node is maintained, a target has only the operations that are used: nothing that stays up
// has a command that stops it.
func (m Manifest) has(t Target) (must, may []string, err error) {
	ops, ok := operations[t.Kind]
	if !ok {
		return nil, nil, fmt.Errorf("unknown kind %q", t.Kind)
	}
	if m.Maintain != "" {
		return m.hasForOne(t)
	}
	must = slices.Clone(ops.must)
	switch {
	case t.Kind == Daemon && t.Role == Leader:
		must = append(must, Takeover, Plan)
	case t.Kind == Daemon && t.Role == Sequencer:
		must = append(must, Join)
	case t.Kind == Daemon && t.Role == Partner:
	case t.Kind == Daemon || t.Role != "":
		return must, ops.may, fmt.Errorf("role %q", t.Role)
	}
	if t.Kind != Daemon { // that one has what its role says
		may = ops.may
	}
	return must, may, nil
}

func (m Manifest) checkTarget(t Target) error {
	var errs []error
	if !nameRule.MatchString(t.Name) || reserved.MatchString(t.Name) {
		errs = append(errs, errors.New("this name is not allowed"))
	}
	must, may, err := m.has(t)
	if err != nil {
		errs = append(errs, err)
	}
	if must == nil {
		return errors.Join(errs...)
	}
	if t.Kind == Daemon || t.Kind == Guest || t.Kind == Client && m.Maintain != "" {
		if err := isUUID(t.Node); err != nil {
			errs = append(errs, fmt.Errorf("node: %w", err))
		}
	} else if t.Node != "" {
		errs = append(errs, errors.New("only a daemon and a guest have a node"))
	}
	for _, op := range must {
		if len(t.Commands[op]) == 0 {
			errs = append(errs, fmt.Errorf("no command for %s", op))
		}
	}
	for op, argv := range t.Commands {
		if !slices.Contains(must, op) && !slices.Contains(may, op) {
			errs = append(errs, fmt.Errorf("a %s has no operation %q here", t.Kind, op))
		}
		if err := CheckCommand(argv); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", op, err))
		}
	}
	return errors.Join(errs...)
}

// CheckCommand refuses a command that ends something by force or names a machine of production. It finds a slip, and no script that hides one.
func CheckCommand(argv []string) error {
	if len(argv) == 0 || !filepath.IsAbs(argv[0]) {
		return errors.New("a command begins with the absolute path of a program")
	}
	line := strings.Join(argv, " ")
	if len(argv) > 64 || len(line) > 16<<10 || strings.ContainsRune(line, 0) {
		return errors.New("the command is too long, or has a zero byte")
	}
	if at := forbidden.FindString(line); at != "" {
		return fmt.Errorf("%q: nothing here is ended by force", at)
	}
	if reserved.MatchString(line) {
		return errors.New("the command names a machine of production")
	}
	return nil
}

func isUUID(text string) error {
	u, err := fsapi.ParseUUID(text)
	if err == nil && u == (fsapi.UUID{}) {
		err = errors.New("the zero UUID")
	}
	return err
}

// of gives the targets of one kind, in the order of the manifest.
func (m Manifest) of(kind Kind) (out []Target) {
	for _, t := range m.Targets {
		if t.Kind == kind {
			out = append(out, t)
		}
	}
	return out
}

// daemon is the one with this role.
func (m Manifest) daemon(role string) Target {
	return m.Targets[slices.IndexFunc(m.Targets, func(t Target) bool { return t.Kind == Daemon && t.Role == role })]
}

// guest is the one that a daemon runs in.
func (m Manifest) guest(node string) Target {
	return m.Targets[slices.IndexFunc(m.Targets, func(t Target) bool { return t.Kind == Guest && t.Node == node })]
}
