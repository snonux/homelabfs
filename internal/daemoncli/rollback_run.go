package daemoncli

// rollback-run and rollback-install (or3; docs/design/Rollback-in-the-daemon.md, "L1 to L7"). The first one is the only command that writes to etcd,
// and reaches no node. The second one does the steps of a new node, beside its daemon, which waits.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
)

type rollbackRunArgs struct {
	config, cert, key, plan, view, dir string
	answers                            []string
}

func parseRollbackRun(args []string, stderr io.Writer) (rollbackRunArgs, error) {
	var a rollbackRunArgs
	f := flag.NewFlagSet("rollback-run", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&a.config, "config", "", "configuration of a new daemon, with the all_origin_etcd keys")
	f.StringVar(&a.cert, "etcd-cert", "", "certificate of an etcd user with the operator's and the controller's rights, not the daemon's")
	f.StringVar(&a.key, "etcd-key", "", "private key of that user")
	f.StringVar(&a.plan, "plan", "", "directory with the plan and its approval")
	f.StringVar(&a.view, "view", "", "file that rollback-check wrote with --view-out")
	f.StringVar(&a.dir, "dir", "", "directory of this rollback: its log, the orders and the answers. The first run makes it, each later one needs the same")
	f.Func("answer", "file that a node wrote for an order; can be repeated", listFlag(&a.answers, "answer"))
	if err := f.Parse(args); err != nil {
		return a, err
	}
	if a.config == "" || a.cert == "" || a.key == "" || a.plan == "" || a.view == "" || a.dir == "" || f.NArg() != 0 {
		return a, errors.New("rollback-run requires --config FILE --etcd-cert FILE --etcd-key FILE --plan DIR --view FILE --dir DIR, and takes --answer FILE for each answer")
	}
	return a, nil
}

func runRollbackRun(ctx context.Context, args []string, output, stderr io.Writer) error {
	a, err := parseRollbackRun(args, stderr)
	if err != nil {
		return err
	}
	c, err := loadConfig(ctx, a.config)
	if err != nil {
		return err
	}
	p, err := goRollback(ctx, c, a)
	if err != nil {
		return fmt.Errorf("rollback-run: %w", err)
	}
	waits := []map[string]string{}
	for _, w := range p.Waits {
		x := map[string]string{"node": w.Node.String(), "order": w.Order, "command": stepCommand(w.Step)}
		if w.Statement != (record.Hash{}) {
			x["statement"] = hexHash(w.Statement)
		}
		waits = append(waits, x)
	}
	says := map[string]any{"reached": p.Reached.String(), "authority_hash": hexHash(p.Authority), "committed": p.Committed, "waits_for": waits}
	switch {
	case p.Committed:
		says["next"] = "the volume belongs to the new daemons: they form now. Do not restart one before the volume has formed. If one stops before that, and no node has a committed.json in its formation directory, begin again with rollback-plan --supersede " + p.Transition.String()
	case p.Hold != "":
		says["hold"] = string(p.Hold)
	default:
		says["next"] = "carry each order to its node, run the command there, and give all answers to the next rollback-run with --answer"
	}
	e := json.NewEncoder(output)
	e.SetIndent("", "  ")
	return e.Encode(says)
}

func stepCommand(s rollback.Step) string {
	if s == rollback.StepShut || s == rollback.StepRetire {
		return "rollback-" + string(s)
	}
	return "rollback-install --" + string(s)
}

func goRollback(ctx context.Context, c Config, a rollbackRunArgs) (p rollback.Progress, retErr error) {
	x := rollback.Approved{}
	var err error
	if x.Planned, err = rollback.LoadPlanned(a.plan); err != nil {
		return p, err
	}
	if x.Approval, err = rollback.ReadFile(filepath.Join(a.plan, rollback.ApprovalFile), maxRollbackPaper); err != nil {
		return p, fmt.Errorf("the plan has no approval: %w", err)
	}
	if x.View, err = readRestoredView(a.view); err != nil {
		return p, err
	}
	var answers [][]byte
	for _, name := range a.answers {
		raw, err := rollback.ReadFile(name, maxRollbackPaper)
		if err != nil {
			return p, err
		}
		answers = append(answers, raw)
	}
	id, err := rollbackCluster(ctx, c)
	if err != nil {
		return p, err
	}
	if id != x.View.Old().Cluster {
		return p, fmt.Errorf("the configuration is of cluster %s, and the plan of %s", id, x.View.Old().Cluster)
	}
	etcd, err := rollbackEtcd(ctx, c, id, a.cert, a.key)
	if err != nil {
		return p, err
	}
	defer func() { retErr = errors.Join(retErr, etcd.Close()) }()
	r, err := rollback.Open(ctx, a.dir, x, etcd)
	if err != nil {
		return p, err
	}
	defer func() { retErr = errors.Join(retErr, r.Close()) }()
	return r.Go(ctx, answers...)
}

type installArgs struct {
	config, order, out, view string
	step                     rollback.Step
}

func parseRollbackInstall(args []string, stderr io.Writer) (installArgs, error) {
	var a installArgs
	f := flag.NewFlagSet("rollback-install", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&a.config, "config", "", "configuration of the new daemon that runs on this host")
	steps := map[rollback.Step]*bool{
		rollback.StepView:      f.Bool("view", false, "the step at A and B: what the volume begins with"),
		rollback.StepRecord:    f.Bool("record", false, "the step at A and B: the record of the loss"),
		rollback.StepAuthority: f.Bool("authority", false, "the last step, at all three nodes"),
	}
	f.StringVar(&a.order, "order", "", "order that rollback-run wrote for this node")
	f.StringVar(&a.view, "view-file", "", "file that rollback-check wrote with --view-out; for --view, and for --authority at C")
	f.StringVar(&a.out, "out", "", "new private file for the answer")
	if err := f.Parse(args); err != nil {
		return a, err
	}
	n := 0
	for step, on := range steps {
		if *on {
			a.step = step
			n++
		}
	}
	if a.config == "" || a.order == "" || a.out == "" || n != 1 || f.NArg() != 0 || a.step == rollback.StepView && a.view == "" {
		return a, errors.New("rollback-install requires --config FILE --order FILE --out FILE and one of --view with --view-file FILE, --record, and --authority, at C with --view-file FILE")
	}
	return a, nil
}

func runRollbackInstall(ctx context.Context, args []string, output, stderr io.Writer) error {
	a, err := parseRollbackInstall(args, stderr)
	if err != nil {
		return err
	}
	c, err := withSockets(loadStatusConfig(ctx, a.config))
	if err != nil {
		return err
	}
	answer, err := installRollback(ctx, c, a)
	if err != nil {
		return fmt.Errorf("rollback-install: %w", err)
	}
	raw, err := answer.Encode()
	if err == nil {
		err = rollback.WriteNew(ctx, a.out, raw)
	}
	if err != nil {
		return fmt.Errorf("rollback-install: the step is done, and the answer is not written; the same command again writes it: %w", err)
	}
	return json.NewEncoder(output).Encode(map[string]string{"step": string(answer.Step), "node_id": answer.Node.String(), "sha256": hexHash(answer.What), "answer": a.out})
}

func installRollback(ctx context.Context, c Config, a installArgs) (rollback.Answer, error) {
	var none rollback.Answer
	if err := newRollbackFile(a.out); err != nil {
		return none, err
	}
	raw, err := rollback.ReadFile(a.order, maxRollbackPaper)
	if err != nil {
		return none, err
	}
	o, err := rollback.DecodeOrder(raw)
	if err != nil {
		return none, fmt.Errorf("%s: %w", a.order, err)
	}
	if o.Step != a.step {
		return none, fmt.Errorf("%w: the order is for %s", fsapi.Invalid, stepCommand(o.Step))
	}
	var view *nextview.View
	if a.view != "" {
		if view, err = readRestoredView(a.view); err != nil {
			return none, err
		}
	}
	self, err := waitingLaunch(ctx, c, o)
	if err != nil {
		return none, err
	}
	files, err := normalnode.NewSuccessorFiles(c.AllOriginAuthority, self.Node)
	if err != nil {
		return none, err
	}
	h, err := files.InstallRestored(o, self, view)
	if err != nil {
		return none, err
	}
	return rollback.Answer{Order: sha256.Sum256(raw), Step: o.Step, Node: o.Node, By: o.Transition, What: h}, nil
}

// waitingLaunch is the one launch of the new directory, whose daemon has to run and to wait: another launch would make the authority one of a
// daemon that is gone.
func waitingLaunch(ctx context.Context, c Config, o rollback.Order) (record.Launch, error) {
	a, err := record.DecodeNormalAuthority(o.Authority)
	if err != nil {
		return record.Launch{}, err
	}
	switch {
	case !c.AllOriginRestored:
		return record.Launch{}, errors.New("the configuration has no all_origin_restored: this daemon takes no authority of a rollback")
	case a.RecoveryGeneration.String() != c.AllOriginPromiseGeneration || len(a.Volumes) != 1 || a.Volumes[0].Volume.String() != c.VolumeID:
		return record.Launch{}, fmt.Errorf("%w: the order is for generation %s, and the configuration for %s and volume %s", fsapi.Stale, a.RecoveryGeneration, c.AllOriginPromiseGeneration, c.VolumeID)
	}
	m, err := firstRegistry(ctx, c, 3)
	if err != nil {
		return record.Launch{}, err
	}
	if m.Cluster != a.Cluster || m.Revision != a.RegistryRevision {
		return record.Launch{}, fmt.Errorf("%w: the order is for cluster %s at registry revision %d", fsapi.Stale, a.Cluster, a.RegistryRevision)
	}
	l, _, err := firstLaunch(ctx, c, m, c.AllOriginReadiness)
	if err != nil {
		return l, fmt.Errorf("the new daemon has to run here and to wait: %w", err)
	}
	return l, nil
}
