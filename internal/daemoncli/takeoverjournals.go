package daemoncli

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// takeover-journals (r15; docs/spec/Transactions/19-the-disk-of-the-lost-node.md) writes what the lost node did last into a file, for a
// takeover of an authority with transactions whose B was started again. It asks no daemon: that of its node is stopped.

const takeoverJournalsHelp = `usage: homelabfs takeover-journals --config FILE --authority HASH

At the node that the takeover replaces (the first one of the authority), with its replication
stopped: writes the journals of this node beside its authority file, under a name of their own.
It changes nothing else, but if a journal is shorter than its last clean stop noted, that
is recorded as a loss, as at a start. HASH is the authority, as takeover-plan prints it.

A takeover with all_origin_transactions needs this if the daemon of the second node was started
again since the authority was installed, for example after a power cut of all nodes. The plan
then says TRANSACTION. What the first node did last is on its disk alone.

Copy the file under its name beside the authority file of the second node, owned by the user of
that daemon and with mode 0600. The daemon there takes it within a minute, and its log says so
or why not. Then make the plan again. Do not start this node before the takeover is over.

The file holds data of the volume. Delete both copies once the takeover is over.
`

func runTakeoverJournals(ctx context.Context, args []string, output, stderr io.Writer) (retErr error) {
	f := flag.NewFlagSet("takeover-journals", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.Usage = func() { _, _ = fmt.Fprint(stderr, takeoverJournalsHelp) }
	config := f.String("config", "", "this node's configuration file")
	text := f.String("authority", "", "the authority that the takeover ends")
	if err := f.Parse(args); err != nil {
		return err
	}
	var hash record.Hash
	raw, err := hex.DecodeString(*text)
	if *config == "" || f.NArg() != 0 || err != nil || len(raw) != len(hash) {
		return errors.New("takeover-journals requires --config FILE and --authority with 64 hex digits, and no positional arguments")
	}
	copy(hash[:], raw)
	j, err := openStoppedJournal(ctx, *config)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, j.close()) }()
	a, err := j.authorityOf(hash)
	if err != nil {
		return err
	}
	if err := checkEnds(ctx, j.c.ControlDir, j.root); err != nil { // a journal that is shorter than its note leaves the trace
		return err
	}
	if hasTrace(filepath.Join(j.c.ControlDir, "normal-journal")) {
		return errors.New("this disk lost frames once, so it does not say what this node did last, and no file was written")
	}
	saved, err := normalnode.SaveSequencerJournals(ctx, j.c.AllOriginAuthority, a, j.root, segment.OriginLimits{})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(output, "wrote %d frames of %d journals to %s\nCopy it under this name beside the authority file of node %s, with mode 0600, and make the plan there again a minute later.\n",
		saved.Frames, len(saved.Ends), saved.File, a.OwnerPartner.Node)
	return err
}

// authorityOf is the authority with hash, installed or the successor of a takeover, if this node is its sequencer.
func (j *stoppedJournal) authorityOf(hash record.Hash) (none record.NormalAuthority, err error) {
	installed := j.c.AllOriginAuthority
	for _, name := range []string{installed, normalnode.SuccessorName(installed, hash)} {
		a, ok, err := normalnode.LoadAuthorityFile(name)
		if err != nil {
			return none, fmt.Errorf("%s: %w", name, err)
		}
		if !ok {
			continue
		}
		if got, err := record.NormalAuthorityHash(a); err != nil || got != hash {
			if err != nil {
				return none, err
			}
			continue
		}
		if a.Sequencer.Node != j.node {
			return none, fmt.Errorf("the first node of this authority is %s, and this is %s: give the command there", a.Sequencer.Node, j.node)
		}
		return a, nil
	}
	return none, fmt.Errorf("there is no authority %x at this node, installed or from a takeover", hash)
}
