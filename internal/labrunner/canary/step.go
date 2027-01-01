package canary

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Exercise is one thing to do with the volume, from its first to its last step.
type Exercise string

// The exercises. Deploy is the first, and Remove the last.
const (
	Deploy  Exercise = "deploy"  // three nodes become one volume that a takeover can follow on, and a client reads at one node what it wrote at another
	Restore Exercise = "restore" // a snapshot set is taken, kept apart and forgotten, and its files come back on a machine that never knew the volume
	Load    Exercise = "load"    // a client begins to write at C, and writes on: before a power-off
	Fence   Exercise = "fence"   // A is cut off below a client that has files open and mapped, C takes over, and A comes back
	Join    Exercise = "join"    // the files of takeover-base go from C to A: for a power-on
	Remove  Exercise = "remove"  // the daemons end and the datasets of the run go, if everything that began has passed
)

// Step is one script on one machine, or one piece of work on this one. Whoever reads a plan reads all that is ever sent.
type Step struct {
	Name string `json:"name"`
	At   string `json:"at"`   // the name of a machine, or "here"
	Does string `json:"does"` // for a person
	// Script has names such as ${authority}: values that an earlier step found. ${input} is the SHA-256 of what it reads.
	Script string `json:"script,omitempty"`
	// Text, File and From are what the script reads: written here, a file of this machine, or what an earlier step kept.
	Text string `json:"text,omitempty"`
	File *Paper `json:"file,omitempty"`
	From string `json:"from,omitempty"`
	Keep string `json:"keep,omitempty"` // the name under which its output is kept
	// Check looks at the output. Without one the exit code alone counts.
	Check string `json:"check,omitempty"`
	Limit int    `json:"limit"` // in seconds
	// Until is for a question: it is asked again until Check is content.
	Until bool `json:"until,omitempty"`
	// Seen is for an effect that must not be had twice. Behind a try without an end it says "yes" if the effect is there, or SeenCheck is
	// content with what it says.
	Seen      string `json:"seen,omitempty"`
	SeenCheck string `json:"seen_check,omitempty"`
	// Person is what somebody has to do meanwhile. If the time is over the call ends, and the next one goes on here.
	Person string `json:"person,omitempty"`
	// Judge is for a step whose failure is a result, and not a reason to try again.
	Judge bool `json:"judge,omitempty"`
	// Group is for neighbours that run side by side.
	Group string `json:"group,omitempty"`
}

// Plan is one exercise with every command in it. Its hash is what a person approves.
type Plan struct {
	Version  int      `json:"version"`
	Site     string   `json:"site_sha256"`
	Exercise Exercise `json:"exercise"`
	Attempt  int      `json:"attempt"` // an exercise that did not pass can be done again under the next number
	Shows    string   `json:"shows"`
	NotShown []string `json:"does_not_show"`
	Steps    []Step   `json:"steps"`
}

const maxAttempt = 9

// PlanOf writes the plan of an exercise. The same site gives the same plan.
func PlanOf(s Site, e Exercise, attempt int) (Plan, error) {
	if err := s.Validate(); err != nil {
		return Plan{}, err
	}
	if attempt < 1 || attempt > maxAttempt {
		return Plan{}, fmt.Errorf("attempt %d is not in 1 to %d", attempt, maxAttempt)
	}
	hash, err := s.Hash()
	if err != nil {
		return Plan{}, err
	}
	p := Plan{Version: 1, Site: hash, Exercise: e, Attempt: attempt}
	b := builder{Site: s, attempt: attempt}
	switch e {
	case Deploy:
		if attempt != 1 {
			return Plan{}, errors.New("a deployment has one try: one cluster ID takes one first authority. Write a new site with new UUIDs and directories")
		}
		err = b.deploys()
	case Restore:
		if s.Keep == nil {
			return Plan{}, errors.New("the site has no keep: nobody says where the set goes")
		}
		err = b.restores()
	case Load:
		b.loads()
	case Fence:
		b.fences()
	case Join:
		b.joins()
		b.moves()
	case Remove:
		b.removes()
	default:
		return Plan{}, fmt.Errorf("no exercise %q", e)
	}
	p.Shows, p.NotShown, p.Steps = b.shows, b.not, b.steps
	return p, errors.Join(err, p.check(s))
}

// Hash is over the whole plan, and by it over the site.
func (p Plan) Hash() (string, error) { return hashOf(p) }

// check finds a mistake in this package, not one of a person.
func (p Plan) check(s Site) error {
	names, machines := map[string]bool{}, s.machines()
	for _, x := range p.Steps {
		_, known := machines[x.At]
		_, checked := checks[x.Check]
		_, looks := checks[x.SeenCheck]
		sources := 0
		for _, has := range []bool{x.Text != "", x.File != nil, x.From != ""} {
			if has {
				sources++
			}
		}
		if names[x.Name] || x.Name == "" || x.Does == "" || x.Limit < 1 || sources > 1 || !known && x.At != here || (x.At == here) != (x.Script == "") || x.Check != "" && !checked || x.SeenCheck != "" && (!looks || x.Seen == "") ||
			(x.Until || x.At == here) && x.Check == "" || x.Until && x.Seen != "" || x.Person != "" && !x.Until || x.Group != "" && (x.Until || x.Seen != "") {
			return fmt.Errorf("the step %q is no whole one", x.Name)
		}
		names[x.Name] = true
	}
	return nil
}

const here = "here"

// machines are the logins by the name of the machine.
func (s Site) machines() map[string][]string {
	m := map[string][]string{s.Client.Name: s.Client.Login}
	for _, n := range s.Nodes {
		m[n.Name] = n.Login
	}
	if s.Keep != nil {
		m[s.Keep.Sealer.Name], m[s.Keep.Store.Name] = s.Keep.Sealer.Login, s.Keep.Store.Login
	}
	return m
}

var variable = regexp.MustCompile(`\$\{([a-z][a-z0-9_]*)\}`)

// fill puts the values into a script. A value is a word, as all that a script has.
func fill(script string, values map[string]string) (string, error) {
	var errs []error
	out := variable.ReplaceAllStringFunc(script, func(at string) string {
		v, ok := values[at[2:len(at)-1]]
		if !ok || !word.MatchString(v) {
			errs = append(errs, fmt.Errorf("nobody has found %s yet", at))
		}
		return v
	})
	return out, errors.Join(errs...)
}

// builder puts the steps of a plan together.
type builder struct {
	Site
	attempt int
	steps   []Step
	shows   string
	not     []string
}

func (b *builder) add(s Step) {
	if s.Limit == 0 {
		s.Limit = b.Limits.Command
		if s.Until {
			s.Limit = b.Limits.Settle
		}
	}
	if s.Script != "" {
		s.Script = "set -eu; " + s.Script
	}
	if s.Seen != "" {
		s.Seen = "set -eu; " + s.Seen
	}
	b.steps = append(b.steps, s)
}

func (b *builder) a() Node { return b.Nodes[0] }
func (b *builder) c() Node { return b.Nodes[2] }

// letter of a node in the names of steps and values.
func letter(i int) string { return string(rune('a' + i)) }

// file writes content that the plan has to a file of root's, whole or not at all.
func (b *builder) file(name, at, does, path, text string) {
	b.add(Step{Name: name, At: at, Does: does, Text: text, Script: put(path)})
}

// put writes what it reads to a file that only its owner can read, once all of it is there: a script goes on behind an end that came too early.
func put(path string) string {
	return "umask 077; t=" + path + ".part$$; cat >$t; [ \"$(" + sum("$t") + ")\" = ${input} ] || { rm -f $t; echo 'it did not come whole' >&2; exit 1; }; mv $t " + path
}

// sum prints the SHA-256 of a file, on FreeBSD and on Linux.
func sum(file string) string {
	return "{ sha256 -q " + file + " 2>/dev/null || sha256sum " + file + " | cut -c1-64; }"
}

// unpacks unpacks an archive that it reads into dir, once all of it is there.
func unpacks(dir, flags string) string {
	return "mkdir -p -m 700 " + dir + "; " + put(dir+"/.archive") + "; tar -C " + dir + " " + flags + " " + dir + "/.archive; rm -f " + dir + "/.archive"
}

// mounted is a condition on the client that asks no server: behind a dead one every look at the directory itself hangs.
func mounted(at string) string { return "grep -qsF ' " + at + " ' /proc/mounts" }

// status asks a daemon what it knows.
func (b *builder) status(n Node) string {
	return `echo '{"version":1,"operation":"replication-lag"}' | nc -N -U ` + n.Dir + "/control/replication-admin.sock"
}

// named are the options of every command of a takeover from A.
func (b *builder) named(n Node) string {
	return " --config " + b.config(n) + " --volume " + b.Volume + " --lost-node " + b.a().ID + " --authority ${authority}"
}

// runs is a condition that holds as long as the daemon of this run is there: the number in its file belongs to a process that has its configuration.
func (b *builder) runs(n Node) string {
	return "{ [ -s " + n.Dir + "/pid ] && ps -ww -p $(cat " + n.Dir + "/pid) -o args= | grep -q ' replication-serve .*--config " + b.config(n) + "$'; }"
}

// mine ends a script on a node whose directory is of another run, or of none.
func (b *builder) mine(n Node) string {
	text, _ := b.configText(n) // deploys would have failed
	hash := sha256.Sum256([]byte(text))
	return "[ \"$(sha256 -q " + b.config(n) + ")\" = " + hex.EncodeToString(hash[:]) + " ] || { echo '" + n.Dir + " is not of this run' >&2; exit 1; }; "
}

// starts starts a daemon whose log is a new file. daemon(8) keeps its number in the file pid.
func (b *builder) starts(n Node, log, more string) string {
	return "daemon -f -p " + n.Dir + "/pid -o " + n.Dir + "/" + log + " " + b.Program + " replication-serve" + more + " --config " + b.config(n) +
		"; for i in $(jot 30); do " + b.runs(n) + " && exit 0; sleep 1; done; tail -n 20 " + n.Dir + "/" + log + " >&2; exit 1"
}

// mounts mounts the volume at the nodes A and C on the client, if they are not mounted.
func (b *builder) mounts(which string) {
	for i, n := range b.Nodes {
		if !strings.Contains(which, letter(i)) {
			continue
		}
		at := b.Client.Dir + "/" + letter(i)
		b.add(Step{Name: "mount-" + letter(i), At: b.Client.Name, Does: "mount the volume at " + n.Name, Until: true, Check: "up",
			Script: "umask 022; " + mounted(at) + " || { mkdir -p " + at + "; timeout 60 mount -t nfs -o " + b.mountOptions() + " " + b.server(n) + " " + at + "; }; " + mounted(at) + " && echo up"})
	}
}

func (b *builder) server(n Node) string {
	if strings.Contains(n.Address, ":") {
		return "[" + n.Address + "]:/"
	}
	return n.Address + ":/"
}

// mountOptions are those of a client that trusts no cache of names and attributes: what it reads is what the node says.
func (b *builder) mountOptions() string {
	port := fmt.Sprint(b.NFSPort)
	return "vers=3,proto=tcp,port=" + port + ",mountport=" + port + ",mountproto=tcp,nolock,hard,timeo=600,retrans=2,noac,lookupcache=none"
}

// unmounts ends the mounts in order, at the end of an exercise that went well.
func (b *builder) unmounts(which string) {
	for i := range b.Nodes {
		if strings.Contains(which, letter(i)) {
			at := b.Client.Dir + "/" + letter(i)
			b.add(Step{Name: "unmount-" + letter(i), At: b.Client.Name, Does: "unmount it again", Script: "! " + mounted(at) + " || umount " + at})
		}
	}
}

// python runs a program of this package on the client.
func (b *builder) python(name string) string {
	return "python3 " + b.Client.Dir + "/" + name
}

// Names are all exercises, for a message.
func Names() string {
	var all []string
	for _, e := range []Exercise{Deploy, Restore, Load, Fence, Join, Remove} {
		all = append(all, string(e))
	}
	return strings.Join(all, "|")
}

// String is for a person who reads the plan.
func (p Plan) String() string {
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err.Error()
	}
	for _, x := range [][2]string{{`\u0026`, "&"}, {`\u003c`, "<"}, {`\u003e`, ">"}} {
		raw = []byte(strings.ReplaceAll(string(raw), x[0], x[1]))
	}
	return string(raw)
}

func (p Plan) index(name string) int {
	return slices.IndexFunc(p.Steps, func(s Step) bool { return s.Name == name })
}
