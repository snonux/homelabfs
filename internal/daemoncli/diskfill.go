package daemoncli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/diskfill"
)

// disk-fill (docs/design/Fill-an-older-disk.md) brings the older disk of a stopped node C to where C was, before it starts on it. Nobody but the
// operator calls it, and it needs all_origin_takeover, which is off by default.

// diskFillLimits are the size limits of the journals. Zero is what every daemon has. Only tests set them, as serveOptions.journals.
var diskFillLimits segment.OriginLimits

type diskFillFlags struct {
	config, a, b string
	own          []string
	starts       string
	newDisk      bool
	confirm      bool
}

func parseDiskFill(args []string, stderr io.Writer) (v diskFillFlags, err error) {
	f := flag.NewFlagSet("disk-fill", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&v.config, "config", "", "this node's configuration file; its control_dir is the disk that is filled")
	f.StringVar(&v.a, "a", "", "the control directory of A, the sequencer now: a snapshot or a copy from after the stop of this node")
	f.StringVar(&v.b, "b", "", "the same of B, its partner; of the third node if this node is that partner and the volume never served since the last takeover")
	f.Func("own", "another disk of this node itself, on which it ran before; may be given more than once", func(dir string) error {
		v.own = append(v.own, dir)
		return nil
	})
	f.StringVar(&v.starts, "starts", "", "the disk of this node that it ran on last, if its journals are damaged: only its starts are read, and what it promised")
	f.BoolVar(&v.newDisk, "new-disk", false, "the disk of this node is gone, and control_dir is a new one: only its node.json and an empty normal-journal")
	f.BoolVar(&v.confirm, "confirm", false, "write; without it the command only says what is missing")
	if err := f.Parse(args); err != nil {
		return v, err
	}
	if v.config == "" || v.a == "" || v.b == "" || f.NArg() != 0 {
		return v, errors.New("disk-fill requires --config FILE --a DIR --b DIR, and takes --own DIR, --starts DIR or --new-disk, and --confirm")
	}
	dirs := append([]string{v.a, v.b}, v.own...)
	if v.starts != "" {
		dirs = append(dirs, v.starts)
	}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
			return v, fmt.Errorf("%s: a directory is given as a clean absolute path", dir)
		}
	}
	return v, nil
}

func runDiskFill(ctx context.Context, args []string, output, stderr io.Writer) (retErr error) {
	v, err := parseDiskFill(args, stderr)
	if err != nil {
		return err
	}
	c, err := loadConfig(ctx, v.config)
	if err != nil {
		return err
	}
	if !c.AllOrigin || !c.AllOriginTakeover || c.AllOriginAuthority == "" {
		return errors.New("disk-fill is for a node with all_origin_takeover and all_origin_authority: without a takeover it does not come back behind the fill")
	}
	if c.AllOriginNFSLabRestart || c.AllOriginRestored || c.AllOriginTransactions {
		return errors.New("disk-fill is not built for a node with all_origin_nfs_lab_restart, all_origin_restored or all_origin_transactions")
	}
	d, err := oldDirectory(ctx, c, v.config)
	if err != nil {
		return err
	}
	h, err := diskfill.Hold(ctx, diskfill.Input{Control: c.ControlDir, Authority: c.AllOriginAuthority, Node: d.Node, Cluster: d.Cluster, A: v.a, B: v.b, Own: v.own, Starts: v.starts, NewDisk: v.newDisk,
		Named: append(namedFiles(c, v.config), c.VolumeDir, c.Mountpoint, c.AllOriginTakeoverFenceDir, c.AllOriginAdminRecoveryDir), Limits: diskFillLimits})
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, h.Close()) }()
	p, err := h.Plan(ctx)
	if err != nil {
		if len(v.own) > 0 && v.starts == "" && strings.Contains(err.Error(), "of --own") {
			err = fmt.Errorf("%w. (If it is the journals of that disk that are damaged, and this node ran on it last, name it by --starts)", err)
		}
		return err
	}
	if err := printDiskFill(output, p, d.Node); err != nil {
		return err
	}
	if p.Empty() {
		_, err = fmt.Fprintln(output, "This disk lacks nothing that the others have. Nothing was changed.")
		return err
	}
	if !v.confirm {
		_, err = fmt.Fprintln(output, "Nothing was changed. The same command with --confirm brings it.")
		return err
	}
	if _, err := fmt.Fprintln(output, "It is written now, frame by frame, and then all disks are read once more. That can take a while."); err != nil {
		return err
	}
	if err := h.Run(ctx, p); err != nil {
		return fmt.Errorf("the fill did not end, and this node does not start on this disk until it did. Give the same command again: %w", err)
	}
	next, keep := "Start replication, and bring this node back by takeover-start --stops-recorded.", "Keep the other disks of this node, and never start it on one of them again."
	const began = " But if a takeover that this node led was under way, nobody serves, and it takes takeover-start --stops-recorded here to go on."
	follows := p.Successor && len(p.Attempts) == 0 && p.Promise == "" // else the other two are stopped
	if follows {
		next = "Start replication. This node follows the other two then, without a takeover." + began
	}
	if v.newDisk {
		next = "Start replication. Once all three nodes run, give takeover-floors here: without it this node can be of no takeover. Then bring this node back by takeover-start --stops-recorded. " +
			"If that says ATTEMPT_LIVE, an attempt of the disk that is gone is still open: name that one by --supersede, and no other."
		keep = "If the old disk turns up again, never start this node on it."
		if follows {
			next = "Start replication. This node follows the other two then, without a takeover. Once all three nodes run, give takeover-floors here: without it this node can be of no takeover." + began
		}
	}
	if p.Unserved {
		next = "Start replication. Once all three nodes run, give takeover-floors here, and then takeover-start --cold here or at the third node: the sequencer is the lost one. Nobody serves until that is FINISHED."
	}
	_, err = fmt.Fprintf(output, "Everything is there that these disks can show. %s\n%s\n", next, keep)
	return err
}

func printDiskFill(output io.Writer, p diskfill.Plan, self fsapi.UUID) (err error) {
	say := func(format string, args ...any) {
		if err == nil {
			_, err = fmt.Fprintf(output, format+"\n", args...)
		}
	}
	if p.Unserved {
		say("The sequencer A is node %s now, and this node is its partner. Nobody was ever served under this authority, so this disk lacks nothing that a client was told of. Node %s is the third one.", p.A, p.B)
	} else {
		say("The sequencer A is node %s now, and its partner B node %s.", p.A, p.B)
	}
	if p.Begun {
		say("An earlier fill of this disk did not end.")
	}
	for _, name := range p.Files {
		say("The new disk gets %s from the disk of A.", name)
	}
	for _, id := range p.Attempts {
		say("The takeover %s was under way, and this node may have answered it on the disk that is gone. It cannot go on. The next takeover-start here gives up the last one: it names that by ATTEMPT_LIVE, and then wants it by --supersede.", id)
	}
	if p.Promise != "" {
		say("This disk gets the promise that the others gave for it, %s.", p.Promise)
	}
	for _, j := range p.Journals {
		what := "its copy of the journal " + j.Stream.Journal.String() + " of node " + j.Stream.Origin.String()
		if j.Stream.Origin == self {
			what = "its own journal " + j.Stream.Journal.String()
		}
		if j.Ends > j.Has {
			say("%s ends at frame %d. Frames %d to %d come from %s.", what, j.Has, j.Has+1, j.Ends, j.From)
		} else {
			say("%s ends at frame %d. No other disk has more.", what, j.Has)
		}
		if j.Half() {
			say("Behind it is half a frame, which was never written whole. It stays, and the takeover leaves it out.")
		}
	}
	if p.NoStarts {
		say("The disk of --starts knows no start of this node that this disk lacks.")
	}
	for _, id := range p.Launches {
		say("This disk does not know the start %s of this node. It is recorded.", id)
	}
	for _, j := range p.Joins {
		say("The join record of launch %s of node %s comes from another disk.", j.Daemon.Incarnation, j.Daemon.Node)
	}
	for _, id := range p.Silent {
		say("No disk has a frame of the start %s of this node, and A granted it nothing (since the last takeover).", id)
	}
	for _, id := range p.Sets {
		say("Snapshot set %s is not on this disk any more: restore nothing from this node's part of it.", id)
	}
	for _, ref := range p.Unseen {
		say("Frame %d of the journal %s of B was certified and is on none of these disks. If B runs, it has it. If B is down, make sure that this is its disk since its stop.", ref.Sequence, ref.Stream.Journal)
	}
	if p.Bytes > 0 {
		say("In all %d bytes.", p.Bytes)
	}
	return err
}
