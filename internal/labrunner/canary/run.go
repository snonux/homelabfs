package canary

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
	"git.buetow.org/homelabfs/internal/labrunner/powercycle"
)

// Result is how an exercise stands.
type Result string

// The results. An exercise that nobody began is NOT_RUN, and one that did not end is no result.
const (
	Pass       Result = "PASS"
	Fail       Result = "FAIL"
	Incomplete Result = "INCOMPLETE"
	NotRun     Result = "NOT_RUN"
)

// Errors of a call. Without one of them an error is INCOMPLETE too: the same call may go on.
var (
	ErrFail    = errors.New("FAIL")                          // a judgement: the same attempt never passes
	ErrWaiting = errors.New("WAITING")                       // for a person
	ErrOther   = errors.New("the state is of another plan")  // or of another site
	errOrder   = errors.New("this exercise does not fit in") // what has to be before is missing
)

const maxTries = 3 // of one step that failed, over all calls; then a person looks first

// Executor runs a script on a machine, from in to out. An error says nothing about its effect.
type Executor interface {
	Run(ctx context.Context, machine, script string, in io.Reader, out io.Writer) error
}

// Done is one step of an attempt.
type Done struct {
	Name  string    `json:"name"`
	Begun time.Time `json:"begun"`
	Ended time.Time `json:"ended,omitzero"` // there once it has done what it should
	Tries int       `json:"tries"`
	Error string    `json:"error,omitempty"`
	Said  string    `json:"said,omitempty"`
}

// Record is one attempt of an exercise.
type Record struct {
	Exercise Exercise  `json:"exercise"`
	Attempt  int       `json:"attempt"`
	Plan     string    `json:"plan_sha256"`
	Begun    time.Time `json:"begun"`
	Ended    time.Time `json:"ended,omitzero"`
	Result   Result    `json:"result"`
	Why      string    `json:"why,omitempty"`
	Steps    []Done    `json:"steps"`
}

// State is all that a run knows, in one file that is replaced before and behind each step.
type State struct {
	Version int               `json:"version"`
	Site    string            `json:"site_sha256"`
	Run     string            `json:"run"`
	Values  map[string]string `json:"values"`
	Records []*Record         `json:"records"`
}

// Runner does one call.
type Runner struct {
	Site     Site
	Executor Executor
	Say      func(string)
	Now      func() time.Time
	Pause    time.Duration // between two questions
	// Again is the name of a step that a person looked at, which is tried again.
	Again string

	mu    sync.Mutex // State and its file
	lock  *os.File
	state State
	plan  Plan
	hash  string
}

func (r *Runner) say(format string, a ...any) {
	if r.Say != nil {
		r.Say(fmt.Sprintf(format, a...))
	}
}

func (r *Runner) path(name string) string { return filepath.Join(r.Site.StateDir, name) }

func (r *Runner) kept(name string) string { return filepath.Join(r.Site.StateDir, "kept", name) }

// open takes the lock and the state. Only Run makes them.
func (r *Runner) open(create bool) (err error) {
	hash, err := r.Site.Hash()
	if err != nil {
		return err
	}
	if create {
		if err := os.MkdirAll(r.kept(""), 0o700); err != nil {
			return err
		}
	}
	if r.lock, err = os.OpenFile(r.path("canary.lock"), os.O_CREATE|os.O_RDWR, 0o600); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, r.lock.Close())
		}
	}()
	if err := syscall.Flock(int(r.lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("another call is at work on this run")
	}
	r.state = State{}
	err = labrunner.ReadJSON(r.path("canary.json"), &r.state)
	if errors.Is(err, os.ErrNotExist) && create {
		r.state = State{Version: 1, Site: hash, Run: r.Site.Run, Values: map[string]string{}}
		return r.save()
	}
	if err == nil && (r.state.Version != 1 || r.state.Site != hash || r.state.Run != r.Site.Run) {
		err = fmt.Errorf("%w: %s", ErrOther, r.path("canary.json"))
	}
	return err
}

func (r *Runner) save() error { return labrunner.ReplaceJSON(r.path("canary.json"), r.state) }

func (r *Runner) record(e Exercise, attempt int) *Record {
	if i := slices.IndexFunc(r.state.Records, func(x *Record) bool { return x.Exercise == e && x.Attempt == attempt }); i >= 0 {
		return r.state.Records[i]
	}
	return nil
}

func (r *Runner) passed(e Exercise) bool {
	return slices.ContainsFunc(r.state.Records, func(x *Record) bool { return x.Exercise == e && x.Result == Pass })
}

// fits holds the order of the exercises.
func (r *Runner) fits(e Exercise, attempt int) error {
	_, moved := r.state.Values["moved"]
	for _, x := range r.state.Records {
		mine := x.Exercise == e && x.Attempt == attempt
		switch {
		case x.Exercise == Remove && e != Remove:
			return fmt.Errorf("%w: the volume of this run was removed", errOrder)
		case !mine && x.Result == Incomplete:
			return fmt.Errorf("%w: %s, attempt %d, has no end yet: end it first, or give it up with canary-give-up", errOrder, x.Exercise, x.Attempt)
		case e == Remove && x.Result == Fail:
			return fmt.Errorf("%w: %s failed, so everything stays as it is for a person to look at", errOrder, x.Exercise)
		case x.Exercise == Fence && e != Remove && !mine:
			return fmt.Errorf("%w: a takeover was begun on this volume, and the plans of this run name its first owner: use a new run", errOrder)
		case x.Exercise == Load && x.Result == Pass && !mine && e != Join && e != Remove:
			return fmt.Errorf("%w: a client is at work for a power-off, and behind that the owner is another one: use a new run", errOrder)
		}
	}
	if c := r.power(); e == Remove && c.Result != Pass && c.Result != NotRun {
		return fmt.Errorf("%w: the power-off is %s (%s), so everything stays as it is for a person to look at", errOrder, c.Result, c.Why)
	}
	switch {
	case e == Deploy:
	case !r.passed(Deploy):
		return fmt.Errorf("%w: the volume is not deployed", errOrder)
	case moved && e != Join && e != Remove:
		return fmt.Errorf("%w: the owner has moved, and the plans of this run name the first one", errOrder)
	case attempt > 1 && e != Remove && r.record(e, attempt-1) == nil:
		return fmt.Errorf("%w: there was no attempt %d", errOrder, attempt-1)
	}
	return nil
}

// Run does an exercise, from where an earlier call ended. hash is that of the plan that a person read.
func (r *Runner) Run(ctx context.Context, e Exercise, attempt int, hash string) (rec Record, err error) {
	if r.plan, err = PlanOf(r.Site, e, attempt); err != nil {
		return Record{}, err
	}
	if r.hash, err = r.plan.Hash(); err != nil {
		return Record{}, err
	}
	if r.hash != hash {
		return Record{}, fmt.Errorf("the plan has SHA-256 %s, and not the one that was read", r.hash)
	}
	if err := r.open(true); err != nil {
		return Record{}, err
	}
	defer func() { err = errors.Join(err, r.lock.Close()) }()
	if err := r.fits(e, attempt); err != nil {
		return Record{}, err
	}
	x := r.record(e, attempt)
	switch {
	case x == nil:
		x = &Record{Exercise: e, Attempt: attempt, Plan: r.hash, Begun: r.Now(), Result: Incomplete}
		r.state.Records = append(r.state.Records, x)
	case x.Plan != r.hash:
		return *x, fmt.Errorf("%w: it began with %s", ErrOther, x.Plan)
	case x.Result != Incomplete:
		return *x, fmt.Errorf("this attempt has ended: %s", x.Result)
	}
	if r.Again != "" {
		i := slices.IndexFunc(x.Steps, func(d Done) bool { return d.Name == r.Again && d.Ended.IsZero() })
		if i < 0 {
			return *x, fmt.Errorf("no step %q without an end", r.Again)
		}
		x.Steps[i].Tries = 0
	}
	r.state.Values["plan"] = r.hash
	if err := r.save(); err != nil {
		return *x, err
	}
	err = r.steps(ctx, x)
	x.Why = ""
	if err != nil {
		x.Why = err.Error()
	}
	if err == nil || errors.Is(err, ErrFail) {
		x.Ended, x.Result = r.Now(), Pass
		if err != nil {
			x.Result = Fail
		}
	}
	return *x, errors.Join(err, r.save())
}

// steps does what is left of the plan. Neighbours of one group run side by side, and all of them end before one of their errors counts.
func (r *Runner) steps(ctx context.Context, x *Record) error {
	for i := 0; i < len(r.plan.Steps); {
		end := i + 1
		for g := r.plan.Steps[i].Group; g != "" && end < len(r.plan.Steps) && r.plan.Steps[end].Group == g; {
			end++
		}
		errs := make([]error, end-i)
		var all sync.WaitGroup
		for j := i; j < end; j++ {
			all.Go(func() { errs[j-i] = r.step(ctx, x, r.plan.Steps[j]) })
		}
		all.Wait()
		if err := errors.Join(errs...); err != nil {
			return err
		}
		i = end
	}
	return nil
}

// at is the record of a step. The caller has the lock.
func (x *Record) at(name string) *Done {
	return &x.Steps[slices.IndexFunc(x.Steps, func(d Done) bool { return d.Name == name })]
}

// step does one step, unless it is done.
func (r *Runner) step(ctx context.Context, x *Record, s Step) error {
	r.mu.Lock()
	i := slices.IndexFunc(x.Steps, func(d Done) bool { return d.Name == s.Name })
	if i >= 0 && !x.Steps[i].Ended.IsZero() {
		r.mu.Unlock()
		return nil
	}
	tried := i >= 0
	if !tried {
		x.Steps = append(x.Steps, Done{Name: s.Name, Begun: r.Now()})
	}
	err := ctx.Err()
	if d := x.at(s.Name); err == nil && d.Tries >= maxTries && s.Person == "" {
		err = fmt.Errorf("%s failed %d times (%s): look at it, and give -again %s", s.Name, d.Tries, d.Error, s.Name)
	}
	err = errors.Join(err, r.save())
	r.mu.Unlock()
	if err != nil {
		return err
	}
	r.say("%s, %s: %s", s.Name, s.At, s.Does)
	if s.Person != "" {
		r.say("TO DO by a person: %s", s.Person)
	}
	values, said, err := r.tries(ctx, s, tried)

	r.mu.Lock()
	defer r.mu.Unlock()
	d := x.at(s.Name)
	d.Said, d.Error = said, ""
	if err == nil {
		maps.Copy(r.state.Values, values)
		d.Ended = r.Now()
		return r.save()
	}
	d.Error = err.Error()
	if ctx.Err() == nil { // a call that a person ended is no try
		d.Tries++
	}
	switch {
	case ctx.Err() != nil:
	case s.Judge && !errors.Is(err, errNoAnswer):
		err = fmt.Errorf("%w: %w", ErrFail, err)
	case s.Person != "" && !errors.Is(err, ErrFail):
		err = fmt.Errorf("%w: %s (%w)", ErrWaiting, s.Person, err)
	}
	return errors.Join(fmt.Errorf("%s at %s: %w", s.Name, s.At, err), r.save())
}

// tries gives the script, and looks first if it was given before and its effect must not be had twice.
func (r *Runner) tries(ctx context.Context, s Step, tried bool) (values map[string]string, said string, err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(s.Limit)*time.Second)
	defer cancel()
	if s.At == here {
		values, err = checks[s.Check](r, nil)
		return values, "", err
	}
	if s.Seen != "" && tried {
		out, err := r.ask(ctx, s.At, s.Seen)
		if err != nil {
			return nil, "", fmt.Errorf("nobody can say whether an earlier try had its effect: %w", err)
		}
		if s.SeenCheck != "" {
			if values, err := checks[s.SeenCheck](r, out); err == nil {
				return values, "it was done", nil
			}
		} else if strings.TrimSpace(string(out)) == "yes" {
			return nil, "it was done", nil
		}
	}
	for {
		values, said, err = r.once(ctx, s)
		if err == nil || !s.Until || errors.Is(err, ErrFail) || errors.Is(err, powercycle.ErrChanged) {
			return values, said, err
		}
		select {
		case <-ctx.Done():
			return nil, said, err
		case <-time.After(r.Pause):
		}
	}
}

const maxSaid = 2000

// once gives the script once, with what it reads, and keeps what it says.
func (r *Runner) once(ctx context.Context, s Step) (values map[string]string, said string, err error) {
	in, input, done, err := r.reads(s)
	if err != nil {
		return nil, "", err
	}
	defer done()
	var out bytes.Buffer
	if s.Keep == "" {
		if err := r.run(ctx, s.At, s.Script, input, in, &limited{w: &out, left: maxOutput}); err != nil {
			return nil, tail(out.Bytes()), err
		}
	} else if err := r.keeps(ctx, s, input, in, &out); err != nil {
		return nil, "", err
	}
	if s.Check != "" {
		values, err = checks[s.Check](r, out.Bytes())
	}
	if s.Keep != "" {
		return values, "", err
	}
	return values, tail(out.Bytes()), err
}

// reads gives what the script of a step reads, and the SHA-256 of that.
func (r *Runner) reads(s Step) (in io.Reader, input string, done func(), err error) {
	done = func() {}
	hash := sha256.New()
	switch {
	case s.Text != "":
		_, _ = io.WriteString(hash, s.Text)
		return strings.NewReader(s.Text), hex.EncodeToString(hash.Sum(nil)), done, nil
	case s.File == nil && s.From == "":
		return nil, "", done, nil
	}
	path := r.kept(s.From)
	if s.File != nil {
		path = s.File.Path
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, "", done, err
	}
	_, err = io.Copy(hash, f)
	input = hex.EncodeToString(hash.Sum(nil))
	if _, again := f.Seek(0, io.SeekStart); errors.Join(err, again) != nil {
		return nil, "", done, errors.Join(err, again, f.Close())
	}
	if s.File != nil && input != s.File.SHA256 {
		return nil, "", done, errors.Join(fmt.Errorf("%w: %s", powercycle.ErrChanged, path), f.Close())
	}
	return f, input, func() { _ = f.Close() }, nil
}

// keeps puts the output into a file, which has its name only once it is whole, and the beginning of it into out.
func (r *Runner) keeps(ctx context.Context, s Step, input string, in io.Reader, out io.Writer) (err error) {
	name := r.kept(s.Keep)
	f, err := os.OpenFile(name+".part", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	err = r.run(ctx, s.At, s.Script, input, in, io.MultiWriter(&limited{w: f, left: maxKept, strict: true}, &limited{w: out, left: maxOutput}))
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(name+".part", name)
}

// ask is a short question, whose answer is small.
func (r *Runner) ask(ctx context.Context, at, script string) ([]byte, error) {
	var out bytes.Buffer
	err := r.run(ctx, at, script, "", nil, &limited{w: &out, left: maxOutput})
	return out.Bytes(), err
}

func (r *Runner) run(ctx context.Context, at, script, input string, in io.Reader, out io.Writer) error {
	r.mu.Lock()
	text, err := fill(strings.ReplaceAll(script, "${input}", input), r.state.Values)
	r.mu.Unlock()
	if err != nil {
		return err
	}
	return r.Executor.Run(ctx, at, text, in, out)
}

func tail(b []byte) string {
	text := strings.ToValidUTF8(strings.TrimSpace(string(b)), "?")
	if len(text) > maxSaid {
		text = text[:maxSaid] + "..."
	}
	return text
}

// GiveUp ends an attempt that shall not go on. It touches no machine: what the attempt left is there, and a later Remove needs every other
// exercise to have passed.
func (r *Runner) GiveUp(e Exercise, attempt int) (rec Record, err error) {
	if err := r.open(false); err != nil {
		return Record{}, err
	}
	defer func() { err = errors.Join(err, r.lock.Close()) }()
	x := r.record(e, attempt)
	if x == nil || x.Result != Incomplete {
		return Record{}, fmt.Errorf("%s, attempt %d, is not at work", e, attempt)
	}
	x.Result, x.Ended, x.Why = Fail, r.Now(), "given up by a person: "+x.Why
	return *x, r.save()
}
