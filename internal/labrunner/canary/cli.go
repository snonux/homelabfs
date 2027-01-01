package canary

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

const usage = "usage: hfs-lab canary-plan -site FILE -exercise NAME [-attempt N]\n" +
	"       hfs-lab canary-run -site FILE -exercise NAME [-attempt N] -sha256 HASH [-again STEP]\n" +
	"       hfs-lab canary-give-up -site FILE -exercise NAME [-attempt N]\n" +
	"       hfs-lab {canary-report|canary-power-manifest|canary-join} -site FILE\n" +
	"exercises: "

// CLI is the part of hfs-lab for the canary on three nodes. Nothing calls it by itself.
func CLI(ctx context.Context, args []string, out, stderr io.Writer) error {
	fail := errors.New(usage + Names())
	if len(args) == 0 {
		return fail
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("site", "", "the file that says which machines there are")
	exercise := flags.String("exercise", "", Names())
	attempt := flags.Int("attempt", 1, "the number of the try; each one has its own files")
	hash := flags.String("sha256", "", "what canary-plan printed when a person read the plan")
	again := flags.String("again", "", "a step that a person looked at, which is tried again")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || *path == "" {
		return fail
	}
	var s Site
	if err := labrunner.ReadJSON(*path, &s); err != nil {
		return err
	}
	if err := s.Validate(); err != nil {
		return err
	}
	r := &Runner{Site: s, Executor: Commands{s}, Now: time.Now, Pause: 5 * time.Second, Again: *again,
		Say: func(text string) { _, _ = fmt.Fprintln(stderr, time.Now().UTC().Format(time.TimeOnly), text) }}
	show := func(v any, err error) error {
		e := json.NewEncoder(out)
		e.SetEscapeHTML(false)
		e.SetIndent("", "  ")
		return errors.Join(err, e.Encode(v))
	}
	switch args[0] {
	case "canary-plan":
		p, err := PlanOf(s, Exercise(*exercise), *attempt)
		if err != nil {
			return err
		}
		is, err := p.Hash()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "%s\n", p)
		_, err2 := fmt.Fprintln(stderr, "SHA-256", is)
		return errors.Join(err, err2)
	case "canary-run":
		return show(r.Run(ctx, Exercise(*exercise), *attempt, *hash))
	case "canary-join": // a command of the manifest of a power-off, whose reader read the site
		return show(r.joinsAgain(ctx))
	case "canary-give-up":
		return show(r.GiveUp(Exercise(*exercise), *attempt))
	case "canary-report":
		rep, err := r.Report()
		if err != nil {
			return err
		}
		return show(rep, nil)
	case "canary-power-manifest":
		m, err := r.Manifest()
		if err != nil {
			return err
		}
		return show(m, nil)
	}
	return fail
}

// joinsAgain brings the files of the last takeover to A, whatever an earlier call did: it goes on with an attempt that has no end, and else
// begins the next one.
func (r *Runner) joinsAgain(ctx context.Context) (Record, error) {
	if err := r.open(false); err != nil {
		return Record{}, err
	}
	attempt := 1
	for x := r.record(Join, attempt); x != nil && x.Result != Incomplete; x = r.record(Join, attempt) {
		attempt++
	}
	if err := r.lock.Close(); err != nil {
		return Record{}, err
	}
	p, err := PlanOf(r.Site, Join, attempt)
	if err != nil {
		return Record{}, err
	}
	hash, err := p.Hash()
	if err != nil {
		return Record{}, err
	}
	return r.Run(ctx, Join, attempt, hash)
}
