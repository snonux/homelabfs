package daemoncli

// The commands of a rollback at an old control directory (docs/design/Rollback-in-the-daemon.md, "The steps"). None of them asks a daemon: each
// takes the locks of one, so a daemon that runs refuses it. What they do is in internal/recovery/rollback/olddir.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/recovery/rollback/olddir"
	"git.buetow.org/homelabfs/internal/vfs"
)

// maxOrder bounds an order. It has two frames and the authorities that the rollback ends.
const maxOrder = 256 << 20

func runRollbackState(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("rollback-state", flag.ContinueOnError)
	f.SetOutput(stderr)
	config := f.String("config", "", "the configuration of the stopped node, with its old control directory")
	out := f.String("out", "", "new file for the statement, outside of that directory")
	setID := f.String("set", "", "UUID of the snapshot set whose records are wanted")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *config == "" || *out == "" || f.NArg() != 0 {
		return errors.New("rollback-state requires --config FILE --out FILE and takes --set UUID")
	}
	var set fsapi.UUID
	if *setID != "" {
		var err error
		if set, err = fsapi.ParseUUID(*setID); err != nil || !set.Valid() {
			return errors.Join(errors.New("rollback-state --set takes the UUID of a set"), err)
		}
	}
	return atOldDirectory(ctx, *config, *out, output, func(h *olddir.Held) ([]byte, any, error) {
		s, err := h.State(ctx, set)
		if err != nil {
			return nil, nil, err
		}
		digest, err := s.Digest()
		if err != nil {
			return nil, nil, err
		}
		raw, err := s.Encode()
		slots := map[string]uint64{}
		for _, x := range s.Slots {
			slots[hexHash(x.Authority)] = x.Slot
		}
		return raw, map[string]any{"node_id": s.Node.String(), "authorities": len(s.Authorities), "highest_slots": slots, "digest": hex.EncodeToString(digest[:]), "launches": len(s.Launches), "journals": len(s.Streams),
			"shut": len(s.Shut) > 0, "emergency": s.Emergency, "left_out": s.LeftOut}, err
	})
}

func runRollbackShut(ctx context.Context, args []string, output, stderr io.Writer) error {
	return runRollbackOrder(ctx, "rollback-shut", args, output, stderr, (*olddir.Held).Shut)
}

func runRollbackRetire(ctx context.Context, args []string, output, stderr io.Writer) error {
	return runRollbackOrder(ctx, "rollback-retire", args, output, stderr, (*olddir.Held).Retire)
}

func runRollbackOrder(ctx context.Context, name string, args []string, output, stderr io.Writer, do func(*olddir.Held, context.Context, rollback.Order) (rollback.Answer, error)) error {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(stderr)
	config := f.String("config", "", "the configuration of the stopped node, with its old control directory")
	order := f.String("order", "", "the order that rollback-run wrote for this node and this step")
	out := f.String("out", "", "new file for the answer, outside of that directory")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *config == "" || *order == "" || *out == "" || f.NArg() != 0 {
		return fmt.Errorf("%s requires --config FILE --order FILE --out FILE and no positional arguments", name)
	}
	return atOldDirectory(ctx, *config, *out, output, func(h *olddir.Held) ([]byte, any, error) {
		raw, err := readRegular(*order, maxOrder)
		if err != nil {
			return nil, nil, fmt.Errorf("the order: %w", err)
		}
		o, err := rollback.DecodeOrder(raw)
		if err != nil {
			return nil, nil, fmt.Errorf("the order %s: %w", *order, err)
		}
		a, err := do(h, ctx, o)
		if err != nil {
			return nil, nil, err
		}
		raw, err = a.Encode()
		return raw, map[string]any{"node_id": a.Node.String(), "step": a.Step, "by": a.By.String()}, err
	})
}

// atOldDirectory runs do under the locks of the old directory, writes what it gives into the new file out, and tells the operator the rest.
func atOldDirectory(ctx context.Context, config, out string, output io.Writer, do func(*olddir.Held) (file []byte, told any, err error)) (retErr error) {
	c, err := loadConfig(ctx, config)
	if err != nil {
		return err
	}
	if !c.AllOrigin || c.AllOriginCluster == "" || c.AllOriginAuthority == "" {
		return errors.New("a rollback is of an all-origin volume: the configuration needs all_origin, all_origin_cluster and all_origin_authority")
	}
	if err := checkRollbackOut(c, out); err != nil { // before anything changes
		return err
	}
	d, err := oldDirectory(ctx, c, config)
	if err != nil {
		return err
	}
	h, err := olddir.Hold(ctx, d)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, h.Close()) }()
	raw, told, err := do(h)
	if err != nil {
		return err
	}
	if err := writeNew(ctx, out, raw); err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(told)
}

// checkRollbackOut wants a new file in a private directory that is no part of what the statement is about.
func checkRollbackOut(c Config, out string) error {
	if !filepath.IsAbs(out) || filepath.Clean(out) != out {
		return errors.New("--out takes a clean absolute path")
	}
	dir := filepath.Dir(out)
	if err := privateDir(dir); err != nil {
		return fmt.Errorf("--out: %w", err)
	}
	if containsPath(c.ControlDir, out) || dir == filepath.Dir(c.AllOriginAuthority) {
		return fmt.Errorf("--out: %s is in the old directory, or beside its authority: nothing is added there", out)
	}
	if _, err := os.Lstat(out); !errors.Is(err, fs.ErrNotExist) {
		return errors.Join(fmt.Errorf("--out: %s is there already", out), err)
	}
	return nil
}

func oldDirectory(ctx context.Context, c Config, config string) (d olddir.Dir, err error) {
	registry, err := cluster.JSONFile{Path: c.AllOriginCluster}.Load(ctx)
	if err != nil {
		return d, err
	}
	d = olddir.Dir{Control: c.ControlDir, Authority: c.AllOriginAuthority, Cluster: registry.Cluster, Named: namedFiles(c, config), Waits: c.AllOriginRestored,
		Shorter: func() (string, error) { return shorterThanNoted(c.ControlDir) }}
	var bad error
	d.Node, err = fsapi.ParseUUID(c.NodeID)
	d.Volume, bad = fsapi.ParseUUID(c.VolumeID)
	if err = errors.Join(err, bad); err != nil {
		return d, err
	}
	in, err := installEmergencyControl(ctx, c)
	if in == nil || err != nil {
		return d, err
	}
	now, _, err := in.Registry.Current()
	d.Emergency = now.Phase != emergency.PhaseEnrolled // also one that has ended
	return d, errors.Join(err, in.Close())
}

func writeNew(ctx context.Context, name string, raw []byte) error {
	if _, err := os.Lstat(name); err == nil {
		return fmt.Errorf("write %s: %w", name, fs.ErrExist)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	dir, err := vfs.NewOS(ctx, filepath.Dir(name))
	if err != nil {
		return err
	}
	base := filepath.Base(name)
	return errors.Join(vfs.PublishFile(ctx, dir, base+".tmp", base, raw, nil), dir.Close())
}
