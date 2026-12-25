package smokeadapter

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// A script is a command with several parts. Its last words say how it ended, so that no
// other program's status is taken for its own.
type script struct {
	name string
	// body is a constant of this package and goes to sh in single quotes, whatever the
	// login shell is: it has no such quote, no backslash, exclamation mark or line break
	// (csh). "no WHERE" ends it as failed, "busy" as having changed nothing.
	body string
	args []string // $1 and so on; checked by plainArgument
	// tag is $0 and begins the last words. script makes one for each time that something is
	// sent, so an answer of another run, volume, step or attempt is not taken for this one.
	tag     string
	stdin   []byte
	effects bool
	daemon  bool // command.daemon
	output  int  // command.output
	// check looks at what it printed before its last words, when it did its work. An error
	// leaves the end uncertain.
	check func(said string) error
}

// The statuses with which a script itself ends.
const scriptDone, scriptFailed, scriptBusy = 0, 10, 11

// plainArgument is what every shell takes literally.
var plainArgument = regexp.MustCompile(`^[A-Za-z0-9/:=,._-]+$`)

func (s script) words(end string) string {
	return cmp.Or(s.tag, plainTag) + " " + s.name + " " + end
}

// plainTag is the tag of a script that is written out to be run by hand.
const plainTag = "hfs-smoke"

// newTag is for one sending of a script: whose it is, and a number that no other has.
func (t *Transport) newTag() (string, error) {
	once := make([]byte, 8)
	if _, err := rand.Read(once); err != nil {
		return "", refused("%w", err)
	}
	return fmt.Sprintf("%s:%.12s:%s:%s:%x", plainTag, t.req.PlanHash, t.req.Step.ID, t.req.Volume, once), nil
}

func (s script) command() (command, error) {
	for _, a := range append([]string{cmp.Or(s.tag, plainTag)}, s.args...) {
		if !plainArgument.MatchString(a) {
			return command{}, refused("%s: not a plain argument: %q", s.name, a)
		}
	}
	line := fmt.Sprintf(`sh -c 'no() { echo "$0 %[1]s failed: $*"; exit %[2]d; }; busy() { echo "$0 %[1]s busy"; exit %[3]d; }; %[4]s; echo "$0 %[1]s done"' %[5]s`,
		s.name, scriptFailed, scriptBusy, s.body, cmp.Or(s.tag, plainTag))
	return command{name: s.name, line: strings.Join(append([]string{line}, s.args...), " "), ends: []int{scriptDone, scriptFailed, scriptBusy},
		effects: s.effects, daemon: s.daemon, output: s.output, proof: s.proof, busy: func(r Result) bool { return r.Exit == scriptBusy }}, nil
}

// proof accepts only a script's own last words for its status.
func (s script) proof(r Result) error {
	said, last := lastLine(string(r.Stdout))
	switch {
	case r.Exit == scriptDone && last == s.words("done"):
		if s.check != nil {
			return s.check(said)
		}
		return nil
	case r.Exit == scriptFailed && strings.HasPrefix(last, s.words("failed:")), r.Exit == scriptBusy && last == s.words("busy"):
		return nil
	}
	return fmt.Errorf("status %d without the script's own last words: %.300q", r.Exit, last)
}

// lastLine splits off the last line, which must be whole.
func lastLine(out string) (before, last string) {
	text, whole := strings.CutSuffix(out, "\n")
	if !whole {
		return out, ""
	}
	i := strings.LastIndexByte(text, '\n') + 1
	return text[:i], text[i:]
}

// errBusy is in the error of a script that found something in use and changed nothing.
var errBusy = errors.New("in use")

// script runs s and returns what it printed before its last words.
func (t *Transport) script(ctx context.Context, m Machine, s script) (string, error) {
	tag, err := t.newTag()
	if err != nil {
		return "", err
	}
	s.tag = tag
	c, err := s.command()
	if err != nil {
		return "", err
	}
	r, err := t.run(ctx, m, c, s.stdin)
	if err != nil {
		return "", err
	}
	said, last := lastLine(string(r.Stdout))
	switch r.Exit {
	case scriptBusy:
		return said, refused("%s on the %s: %w", s.name, m, errBusy)
	case scriptFailed:
		return said, refused("%s on the %s: %.300s: %q", s.name, m, strings.TrimPrefix(last, tag+" "), r.Stderr[max(0, len(r.Stderr)-500):])
	}
	return said, nil
}
