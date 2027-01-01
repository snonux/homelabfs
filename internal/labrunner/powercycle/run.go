package powercycle

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

// Executor gives one command of a target. An error says nothing about its effect: that is looked at.
type Executor interface {
	Run(ctx context.Context, t Target, op string) ([]byte, error)
}

// Clock is the time of a run. Now has to have a monotonic part.
type Clock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

// Why a call ended before its last phase.
var (
	ErrDeadline = errors.New("INCOMPLETE(deadline)")         // the time was over, or was too short for the next step
	ErrWaiting  = errors.New("WAITING")                      // the same call again may go on
	ErrOperator = errors.New("NEEDS_OPERATOR")               // a person has to look first
	errPhase    = errors.New("this run is at another phase") // the command does not fit
)

// Runner does one call of a power-off or a start.
type Runner struct {
	Manifest Manifest
	Executor Executor
	Clock    Clock
	Say      func(string)
	// Remaining shortens the time of the manifest, as a battery that has only so much left. Zero is none.
	Remaining time.Duration
	// Again names targets that a person has looked at: their steps that showed no effect are tried again.
	Again []string

	*store
	*Part          // of the volume that is at work (each)
	whole Manifest // of all volumes
	end   time.Time
	// changed is the first file that was found to be another one than the reviewed. Nothing that it was to say is known.
	changed error
}

// Report is how a call ended.
type Report struct {
	Run      string `json:"run"`
	Phase    Phase  `json:"phase"`
	Complete bool   `json:"complete"`
	Why      string `json:"why,omitempty"`
	// Drained: every write was on all three disks. Behind that nothing went on in a power-off. If one node goes, it is every write from before its clients
	// were closed, and the others write on.
	Drained bool     `json:"drained"`
	Unclean []string `json:"unclean,omitempty"`
	// Roles are who has which role of each volume now, if one node is maintained. The manifest for the next node needs them.
	Roles    map[string]map[string]string `json:"roles,omitempty"`
	Up       []string                     `json:"up"`
	Down     []string                     `json:"down"`
	Unknown  []string                     `json:"unknown"`
	Verified []string                     `json:"verified,omitempty"`
	Notes    []string                     `json:"notes,omitempty"`
}

type seen struct {
	up, known bool
	id        string
	why       string // it is not known
}

func (s seen) String() string {
	switch {
	case !s.known && s.why != "":
		return "unknown: " + s.why
	case !s.known:
		return "unknown"
	case s.up:
		return "up " + s.id
	}
	return "down"
}

var identity = regexp.MustCompile(`^up ([A-Za-z0-9._:/+-]{1,200})$`)

// begin opens the state, and begins the time of this call.
func (r *Runner) begin(create bool) error {
	if err := r.Manifest.Validate(); err != nil {
		return err
	}
	now := r.Clock.Now()
	r.end = now.Add(time.Duration(r.Manifest.Seconds) * time.Second)
	if r.Remaining > 0 && now.Add(r.Remaining).Before(r.end) {
		r.end = now.Add(r.Remaining)
	}
	r.Part, r.whole = nil, r.Manifest
	s, err := openStore(r.Manifest, now, create)
	if err != nil {
		return err
	}
	r.store = s
	for _, name := range r.Again {
		if !slices.ContainsFunc(r.Manifest.Targets, func(t Target) bool { return t.Name == name }) {
			return errors.Join(fmt.Errorf("no target has the name %q", name), s.close())
		}
		delete(r.Now, name) // what runs there now is what the person started
		for i := range r.Steps {
			if r.Steps[i].Target == name && r.Steps[i].Saw == "" {
				r.Steps[i].Aside = true
			}
		}
	}
	return nil
}

func (r *Runner) say(format string, a ...any) {
	if r.Say != nil {
		r.Say(fmt.Sprintf(format, a...))
	}
}

// phase enters p, unless the run is there.
func (r *Runner) phase(p Phase) error {
	if r.Phase == p {
		return nil
	}
	r.say("%s", p)
	return r.enter(p, r.Clock.Now())
}

// observe asks whether t runs. Whatever is no clear word is unknown, and unknown is never down. A daemon whose guest is down is down.
func (r *Runner) observe(ctx context.Context, t Target) seen {
	if t.Kind == Daemon {
		if g := r.observe(ctx, r.Manifest.guest(t.Node)); g.known && !g.up {
			return g
		}
	}
	ctx, cancel := context.WithTimeout(ctx, seconds(r.Manifest.Limits.Observe))
	defer cancel()
	out, err := r.Executor.Run(ctx, t, Observe)
	if err != nil {
		r.reviewed(err)
		return seen{why: err.Error()}
	}
	switch text := strings.TrimSpace(string(out)); {
	case text == "down":
		return seen{known: true}
	case identity.MatchString(text):
		return seen{known: true, up: true, id: text[3:]}
	}
	return seen{}
}

func (r *Runner) reviewed(err error) {
	if r.changed == nil && errors.Is(err, ErrChanged) {
		r.changed = fmt.Errorf("%w: %w", ErrOperator, err)
	}
}

func seconds(n int) time.Duration { return time.Duration(n) * time.Second }

// room holds that a step of at most this many seconds ends before the time does. Without it nothing begins.
func (r *Runner) room(limit int, what string) error {
	if left := r.end.Sub(r.Clock.Now()); left < seconds(limit) {
		return fmt.Errorf("%w: %s can take %d s, and %d are left", ErrDeadline, what, limit, max(0, int(left.Seconds())))
	}
	return nil
}

// until asks is again and again, for at most limit seconds.
func (r *Runner) until(ctx context.Context, limit int, is func() bool) (bool, error) {
	for end := r.Clock.Now().Add(seconds(limit)); ; {
		if is() {
			return true, nil
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if !r.Clock.Now().Before(end) {
			return false, nil
		}
		if err := r.Clock.Sleep(ctx, 2*time.Second); err != nil {
			return false, err
		}
	}
}

// brings gives op at t unless t is so already, and waits until it is: down for a stop, up for a start. The intent is on the disk before the
// command goes out, so whoever comes behind a crash looks first. A command that fails can have done its work, and one that goes well can not.
func (r *Runner) brings(ctx context.Context, t Target, op string, limit int) (seen, error) {
	want := op == Start
	is := func(s seen) bool { return s.known && s.up == want }
	now := r.observe(ctx, t)
	if !now.known && want { // as in a guest that boots
		if _, err := r.until(ctx, r.left(limit), func() bool { now = r.observe(ctx, t); return now.known || r.changed != nil }); err != nil {
			return now, err
		}
	}
	if is(now) {
		return now, r.found(op, t, now)
	}
	if !now.known && want {
		return now, fmt.Errorf("%w: nobody can say whether %s runs, so it is not started: %s", ErrOperator, t.Name, now)
	}
	if r.tries(op, t.Name) >= maxTries {
		return now, fmt.Errorf("%w: %s of %s showed no effect %d times", ErrOperator, op, t.Name, maxTries)
	}
	if err := r.room(limit, op+" of "+t.Name); err != nil {
		return now, err
	}
	r.Steps = append(r.Steps, Done{Op: op, Target: t.Name, Begun: r.Clock.Now()})
	if err := r.save(); err != nil {
		return now, err
	}
	r.say("%s %s", op, t.Name)
	end := r.Clock.Now().Add(seconds(limit))
	bounded, cancel := context.WithTimeout(ctx, seconds(limit))
	_, failed := r.Executor.Run(bounded, t, op)
	cancel()
	if failed != nil && want { // it says so at once, as without the grant of a person, and what it began all the same shows soon
		if soon := r.Clock.Now().Add(seconds(r.Manifest.Limits.Observe)); soon.Before(end) {
			end = soon
		}
	}
	done, err := r.until(ctx, int(end.Sub(r.Clock.Now()).Seconds()), func() bool { now = r.observe(ctx, t); return is(now) })
	last := &r.Steps[len(r.Steps)-1]
	last.Ended = r.Clock.Now()
	if failed != nil {
		last.Error = failed.Error()
	}
	if done {
		last.Saw = now.String()
	}
	if err := errors.Join(err, r.save()); err != nil {
		return now, err
	}
	if !done {
		return now, errors.Join(fmt.Errorf("%w: %s of %s had no effect in %d s, it is %s; nothing is forced", ErrWaiting, op, t.Name, limit, now), failed)
	}
	return now, nil
}

// found ends the steps of an earlier call whose effect is there now.
func (r *Runner) found(op string, t Target, now seen) error {
	changed := false
	for i := range r.Steps {
		if d := &r.Steps[i]; d.Op == op && d.Target == t.Name && d.Saw == "" {
			d.Saw, changed = now.String(), true
			if d.Ended.IsZero() {
				d.Ended = r.Clock.Now()
			}
		}
	}
	if !changed {
		return nil
	}
	return r.save()
}

// status is what the daemon t says of itself.
func (r *Runner) status(ctx context.Context, t Target) (admin.ReplicationLag, error) {
	ctx, cancel := context.WithTimeout(ctx, seconds(r.Manifest.Limits.Observe))
	defer cancel()
	raw, err := r.Executor.Run(ctx, t, Status)
	if err != nil {
		r.reviewed(err)
		return admin.ReplicationLag{}, err
	}
	return readStatus(raw)
}

// looks asks these daemons, each about what the two others have of it.
func (r *Runner) looks(ctx context.Context, daemons []Target) map[string]look {
	out := map[string]look{}
	for _, t := range daemons {
		lag, err := r.status(ctx, t)
		if err != nil {
			out[t.Node] = look{holds: []string{"it gives no status"}}
			continue
		}
		var others []string
		for _, o := range r.Manifest.of(Daemon) {
			if o.Node != t.Node {
				others = append(others, o.Node)
			}
		}
		out[t.Node] = lookAt(lag, t.Node, others)
	}
	return out
}

// against is what stands against a clean stop, by the names of the daemons.
func (r *Runner) against(looks map[string]look) (out []string) {
	for _, t := range r.Manifest.of(Daemon) {
		for _, h := range looks[t.Node].holds {
			out = append(out, t.Name+": "+h)
		}
	}
	return out
}

// report is how the call ended, with a last look at every target.
func (r *Runner) report(ctx context.Context, last Phase, err error) (Report, error) {
	behind := !slices.Contains([]Phase{Planned, Quiescing, Draining}, r.Phase)
	var unclean []string
	roles := map[string]map[string]string{}
	for _, m := range r.Manifest.views() {
		part := r.Parts[m.Volume]
		behind = behind && part.Cut != nil && len(part.Unclean) == 0
		for _, text := range part.Unclean {
			if !slices.Contains(unclean, text) {
				unclean = append(unclean, text)
			}
		}
		if r.Manifest.Maintain != "" && r.Phase != Planned {
			s, p, t := roleNow(m, r.Phase)
			roles[m.Volume] = map[string]string{Sequencer: s.Name, Partner: p.Name, Third: t.Name}
		}
	}
	rep := Report{Run: r.Run, Phase: r.Phase, Drained: behind, Unclean: unclean,
		Roles: roles, Up: []string{}, Down: []string{}, Unknown: []string{}, Verified: r.Verified, Notes: r.Notes}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*seconds(r.Manifest.Limits.Observe)) // for all of them: what did not answer by then is unknown
	defer cancel()
	for _, t := range r.Manifest.Targets {
		switch s := r.observe(ctx, t); {
		case !s.known:
			rep.Unknown = append(rep.Unknown, t.Name)
		case s.up:
			rep.Up = append(rep.Up, t.Name)
		default:
			rep.Down = append(rep.Down, t.Name)
		}
	}
	if err = errors.Join(r.changed, err); err != nil {
		rep.Why = err.Error()
	}
	rep.Complete = err == nil && r.Phase == last
	return rep, errors.Join(err, r.close())
}

// Look reports where the run is, and changes nothing.
func (r *Runner) Look(ctx context.Context) (Report, error) {
	if err := r.begin(false); err != nil {
		return Report{}, err
	}
	rep, err := r.report(ctx, r.Phase, nil)
	rep.Complete = rep.Complete && r.Done
	return rep, err
}

// ends is behind the last look of a power-off or of a start.
func (r *Runner) ends() error {
	r.Done = true
	return r.save()
}

func (r *Runner) note(text string) {
	if !slices.Contains(r.Notes, text) {
		r.say("note: %s", text)
		r.Notes = append(r.Notes, text)
	}
}

func (r *Runner) unclean(text string) error {
	if slices.Contains(r.Unclean, text) {
		return nil
	}
	r.say("not clean: %s", text)
	r.Unclean = append(r.Unclean, text)
	return r.save()
}

// names is for a message.
func names(m map[string]bool) string { return strings.Join(slices.Sorted(maps.Keys(m)), ", ") }
