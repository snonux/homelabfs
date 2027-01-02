package powercycle

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

const usage = "usage: hfs-lab {power-check|power-off|power-on|node-down|node-up|power-status} -manifest FILE [-sha256 HASH] [-remaining DURATION] [-again NAME,...]"

// CLI is the part of hfs-lab for a power-off in order, and for the maintenance of one node. Nothing calls it by itself.
func CLI(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("manifest", "", "the reviewed manifest")
	hash := flags.String("sha256", "", "what power-check printed when a person reviewed it (for all that changes anything)")
	remaining := flags.Duration("remaining", 0, "a shorter time for this call, as of a battery")
	again := flags.String("again", "", "names of targets that a person looked at, whose steps are tried again")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || *path == "" || *remaining < 0 {
		return errors.New(usage)
	}
	var m Manifest
	if err := labrunner.ReadJSON(*path, &m); err != nil {
		return err
	}
	if err := m.Validate(); err != nil {
		return err
	}
	is, err := m.Hash()
	if err != nil {
		return err
	}
	r := &Runner{Manifest: m, Executor: Commands{m}, Clock: Wall{}, Remaining: *remaining,
		Say: func(text string) { _, _ = fmt.Fprintln(stderr, time.Now().UTC().Format(time.TimeOnly), text) }}
	if *again != "" {
		r.Again = strings.Split(*again, ",")
	}
	var rep Report
	switch args[0] {
	case "power-check":
		_, err := fmt.Fprintln(out, is)
		return err
	case "power-status":
		r.Again = nil
		rep, err = r.Look(ctx)
	case "power-off", "power-on", "node-down", "node-up":
		if *hash != is {
			return fmt.Errorf("the manifest has SHA-256 %s, and not the one that was reviewed", is)
		}
		rep, err = map[string]func(context.Context) (Report, error){"power-off": r.Off, "power-on": r.On, "node-down": r.Down, "node-up": r.Back}[args[0]](ctx)
	default:
		return errors.New(usage)
	}
	if rep.Run == "" {
		return err
	}
	e := json.NewEncoder(out)
	e.SetIndent("", "  ")
	return errors.Join(err, e.Encode(rep))
}
