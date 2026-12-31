package sshexec

import (
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"

	"git.buetow.org/homelabfs/internal/fencebroker/collateral"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// inventory writes the inventory of one run from what "homelabfs fence-statement" said in each guest. It asks no guest and no
// store, and never replaces a file.
func (c cli) inventory(args []string) error {
	var run, allow, static, out string
	var files []string
	if err := parse("inventory", args, func(f *flag.FlagSet) {
		f.StringVar(&run, "run", "", "")
		f.StringVar(&allow, "allowlist", "", "")
		f.StringVar(&static, "cluster", "", "")
		f.StringVar(&out, "out", "", "")
		f.Func("statement", "", func(v string) error { files = append(files, v); return nil })
	}); err != nil {
		return err
	}
	if run == "" || allow == "" || static == "" || out == "" || len(files) == 0 {
		return errors.New(usage)
	}
	if name, ok := namesGuest(args); ok {
		return fmt.Errorf("the command line names %s: the helper would take this process for that guest; use other paths", name)
	}
	id, err := fsapi.ParseUUID(run)
	if err != nil {
		return fmt.Errorf("-run: %w", err)
	}
	var raws [][]byte
	for _, name := range append([]string{allow, static}, files...) {
		raw, err := c.file(name)
		if err != nil {
			return err
		}
		raws = append(raws, raw)
	}
	raw, err := collateral.Compose(record.UUID(id), raws[0], raws[1], raws[2:]...)
	if err != nil {
		return err
	}
	if err := writeNew(out, raw); err != nil {
		return err
	}
	_, err = fmt.Fprintf(c.out, "inventory of run %s: %d guest(s), sha256 %x\n", id, len(files), sha256.Sum256(raw))
	return err
}
