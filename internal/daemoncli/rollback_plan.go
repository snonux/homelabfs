package daemoncli

// The commands of a rollback to a snapshot set that no old directory needs (or3; docs/design/Rollback-in-the-daemon.md, "The steps"):
// rollback-check, rollback-plan and rollback-approve. Only rollback-check reads a set, and none of the three changes anything but the new files
// that it is told to write.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
)

const (
	maxRollbackView  = 4 << 30   // as the node takes it (normalnode, a base)
	maxRollbackPaper = 256 << 20 // a statement has every record of a set and every authority
)

// listFlag takes a flag that can be given more than once.
func listFlag(dst *[]string, key string) func(string) error {
	return func(s string) error {
		if s == "" {
			return fmt.Errorf("--%s needs a value", key)
		}
		*dst = append(*dst, s)
		return nil
	}
}

type checkArgs struct {
	dir, signer, view, report string
	statements, live          []string
	content                   bool
}

func runRollbackCheck(ctx context.Context, args []string, output, stderr io.Writer) error {
	var a checkArgs
	f := flag.NewFlagSet("rollback-check", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&a.dir, "set-dir", "", "directory with the received set")
	f.StringVar(&a.signer, "signer", "", "Ed25519 public key that has to have sealed the set, 64 lowercase hex digits")
	f.Func("statement", "file of rollback-state, once for each old control directory", listFlag(&a.statements, "statement"))
	f.Func("live", "directory of a daemon on this host, which no part of the set may touch; can be repeated", listFlag(&a.live, "live"))
	f.BoolVar(&a.content, "content", false, "check without the state of the nodes, before the daemons are stopped; no plan takes the report")
	f.StringVar(&a.view, "view-out", "", "new private file for what the volume begins with")
	f.StringVar(&a.report, "report-out", "", "new private file for rollback-plan")
	if err := f.Parse(args); err != nil {
		return err
	}
	signer := snapshotSigner(a.signer)
	if a.dir == "" || a.view == "" || a.report == "" || a.view == a.report || signer == nil || f.NArg() != 0 || !a.content && len(a.statements) == 0 {
		return errors.New("rollback-check requires --set-dir DIR --signer KEY --view-out FILE --report-out FILE, and --statement FILE for each old directory or --content")
	}
	for _, name := range []string{a.view, a.report} {
		if err := newRollbackFile(name); err != nil {
			return fmt.Errorf("rollback-check: %w", err)
		}
	}
	statements, err := readStatements(a.statements)
	if err != nil {
		return fmt.Errorf("rollback-check: %w", err)
	}
	limits := largeViewLimits // the set does not say which its volume had; rollback-plan holds the files to those of the new daemons
	limits.Ledger = ledgerLimit
	v, c, err := rollback.CheckSet(ctx, rollback.SetInput{Dir: a.dir, Signer: signer, Statements: statements, Content: a.content, Live: a.live, View: limits, Journals: segment.OriginLimits{}})
	if err != nil {
		return fmt.Errorf("rollback-check: %w", err)
	}
	var view bytes.Buffer
	if err := v.WriteBase(&view, nextview.Unowned); err != nil {
		return fmt.Errorf("rollback-check: %w", err)
	}
	report, err := c.Encode()
	if err != nil {
		return fmt.Errorf("rollback-check: %w", err)
	}
	if err := rollback.WriteNew(ctx, a.view, view.Bytes()); err != nil {
		return fmt.Errorf("rollback-check: %w", err)
	}
	if err := rollback.WriteNew(ctx, a.report, report); err != nil {
		return fmt.Errorf("rollback-check: %w", err)
	}
	says := map[string]any{"set": c.Set.String(), "set_sha256": hexHash(c.SetDigest), "checkpoint": hexHash(c.Checkpoint), "last_slot": c.Cut.Selected.Slot.Serial, "view": hexHash(c.View), "whole": c.Whole}
	if !c.Whole {
		says["note"] = "the state of the nodes was not checked: rollback-plan refuses this report"
	}
	return json.NewEncoder(output).Encode(says)
}

// newRollbackFile is asked before the long work. The write itself refuses once more.
func newRollbackFile(name string) error {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name {
		return fmt.Errorf("%q is no clean absolute path", name)
	}
	if present(name) {
		return fmt.Errorf("%s is there already, and nothing is written over", name)
	}
	return privateDir(filepath.Dir(name))
}

func readStatements(names []string) (all []rollback.Statement, _ error) {
	for _, name := range names {
		raw, err := rollback.ReadFile(name, maxRollbackPaper)
		if err != nil {
			return nil, err
		}
		s, err := rollback.DecodeStatement(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		all = append(all, s)
	}
	return all, nil
}

func readRestoredView(name string) (*nextview.View, error) {
	raw, err := rollback.ReadFile(name, maxRollbackView)
	if err != nil {
		return nil, err
	}
	v, err := nextview.ReadBase(raw, nextview.Unowned)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return v, nil
}

type planArgs struct {
	config, cert, key, view, checked, out string
	gone, replaced                        string
	statements, served, supersedes        []string
	nodes                                 [3]string
}

func parseRollbackPlan(args []string, stderr io.Writer) (planArgs, error) {
	var a planArgs
	f := flag.NewFlagSet("rollback-plan", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&a.config, "config", "", "configuration of the new daemon on this host")
	f.StringVar(&a.cert, "etcd-cert", "", "certificate of an etcd user with the operator's rights, not the daemon's")
	f.StringVar(&a.key, "etcd-key", "", "private key of that user")
	f.StringVar(&a.view, "view", "", "file that rollback-check wrote with --view-out")
	f.StringVar(&a.checked, "checked", "", "file that it wrote with --report-out")
	f.Func("statement", "file of rollback-state, once for each old control directory; the same that rollback-check had", listFlag(&a.statements, "statement"))
	for i, key := range []string{"a", "b", "c"} {
		f.Func(key, "file of authority-first-identity --ordered of the new daemon that becomes "+key, onceFlag(&a.nodes[i], key))
	}
	f.Func("served", "SHA-256 of an authority that served in a volume of an earlier rollback, or that etcd does not know, and whose writes are given up; can be repeated", listFlag(&a.served, "served"))
	f.Func("supersede", "UUID of an earlier rollback that this one replaces, or of a takeover that can never end; can be repeated", listFlag(&a.supersedes, "supersede"))
	f.StringVar(&a.gone, "gone", "", "UUID of the one node whose disk is lost for good, of a volume that no takeover opens any more. With --superseded-plan: lost since the rollback that this one supersedes; its statement of then is given all the same")
	f.StringVar(&a.replaced, "superseded-plan", "", "with --gone: directory of the plan of that rollback")
	f.StringVar(&a.out, "out", "", "new directory for the plan")
	if err := f.Parse(args); err != nil {
		return a, err
	}
	if a.config == "" || a.cert == "" || a.key == "" || a.view == "" || a.checked == "" || a.out == "" || len(a.statements) == 0 || a.nodes[0] == "" || a.nodes[1] == "" || a.nodes[2] == "" || f.NArg() != 0 {
		return a, errors.New("rollback-plan requires --config FILE --etcd-cert FILE --etcd-key FILE --view FILE --checked FILE --statement FILE for each old directory, --a FILE --b FILE --c FILE and --out DIR")
	}
	if a.replaced != "" && (a.gone == "" || len(a.supersedes) == 0) {
		return a, errors.New("rollback-plan takes --superseded-plan DIR only with --gone NODE and --supersede UUID")
	}
	return a, nil
}

func runRollbackPlan(ctx context.Context, args []string, output, stderr io.Writer) error {
	a, err := parseRollbackPlan(args, stderr)
	if err != nil {
		return err
	}
	c, err := loadConfig(ctx, a.config)
	if err != nil {
		return err
	}
	p, err := planRollback(ctx, c, a)
	if err != nil {
		return fmt.Errorf("rollback-plan: %w", err)
	}
	if err := p.Save(ctx, a.out); err != nil {
		return fmt.Errorf("rollback-plan: %w", err)
	}
	return saysPlan(output, p, map[string]any{"plan": a.out, "next": "rollback-approve --plan " + a.out})
}

func planRollback(ctx context.Context, c Config, a planArgs) (_ rollback.Planned, retErr error) {
	var none rollback.Planned
	if err := newRollbackFile(a.out); err != nil {
		return none, err
	}
	in := rollback.PlanInput{Now: time.Now().UTC().Truncate(time.Second)}
	var err error
	if in.New, err = newDaemons(ctx, c, a.nodes); err != nil {
		return none, err
	}
	if in.Statements, err = readStatements(a.statements); err != nil {
		return none, err
	}
	if in.View, err = readRestoredView(a.view); err != nil {
		return none, err
	}
	raw, err := rollback.ReadFile(a.checked, maxRollbackPaper)
	if err != nil {
		return none, err
	}
	if in.Checked, err = rollback.DecodeChecked(raw); err != nil {
		return none, fmt.Errorf("%s: %w", a.checked, err)
	}
	for _, s := range a.served {
		h, err := parseHash(s)
		if err != nil {
			return none, fmt.Errorf("--served: %w", err)
		}
		in.Served = append(in.Served, h)
	}
	for _, s := range a.supersedes {
		id, err := fsapi.ParseUUID(s)
		if err != nil {
			return none, fmt.Errorf("--supersede: %w", err)
		}
		in.Supersedes = append(in.Supersedes, id)
	}
	if a.gone != "" {
		if in.Gone, err = fsapi.ParseUUID(a.gone); err != nil || !in.Gone.Valid() {
			return none, errors.Join(errors.New("--gone takes the UUID of a node"), err)
		}
	}
	if a.replaced != "" {
		if in.Replaced, err = rollback.LoadPlanned(a.replaced); err != nil {
			return none, fmt.Errorf("--superseded-plan: %w", err)
		}
	}
	if in.Transition, err = freshID(); err != nil {
		return none, err
	}
	etcd, err := rollbackEtcd(ctx, c, in.New.Cluster, a.cert, a.key)
	if err != nil {
		return none, err
	}
	defer func() { retErr = errors.Join(retErr, etcd.Close()) }()
	return rollback.MakePlan(ctx, etcd, in)
}

// newDaemons reads what the three new daemons say of themselves, and holds it to the configuration of the one on this host.
func newDaemons(ctx context.Context, c Config, names [3]string) (d rollback.Daemons, _ error) {
	m, err := firstRegistry(ctx, c, 3)
	if err != nil {
		return d, err
	}
	registry, err := registryHash(m)
	if err != nil {
		return d, err
	}
	var first firstNode
	here := false
	for i, name := range names {
		x, err := readFirstIdentity(name, true, 3)
		if err != nil {
			return d, fmt.Errorf("identity file %s: %w", name, err)
		}
		if i == 0 {
			first = x
		}
		if d.Cluster, d.Launches[i], err = x.parse(); err == nil {
			err = x.agree(first)
		}
		if err != nil {
			return d, fmt.Errorf("identity file %s: %w", name, err)
		}
		here = here || x.Node == c.NodeID
	}
	if err := first.terms().agree(firstTermsOf(c)); err != nil {
		return d, fmt.Errorf("the configuration and the identity files differ: %w", err)
	}
	if !here || first.Registry != registry {
		return d, errors.New("the configuration is not that of one of the three new daemons")
	}
	d.Volume, _ = fsapi.ParseUUID(first.Volume)      // parse
	d.Generation, _ = fsapi.ParseUUID(first.Promise) // parse
	d.RegistryRevision, d.NamelessEnd, d.Restored, d.Bytes = first.Revision, first.Ends, first.restored, labLogicalBytes(c)
	return d, nil
}

func parseHash(s string) (h record.Hash, err error) {
	raw, err := hex.DecodeString(s)
	if err != nil || copy(h[:], raw) != len(h) || hexHash(h) != s {
		return h, fmt.Errorf("%q is no SHA-256 in lowercase hex", s)
	}
	return h, nil
}

// rollbackEtcd uses the endpoints and the trust root of the daemon, and the certificate of the operator.
func rollbackEtcd(ctx context.Context, c Config, id fsapi.UUID, cert, key string) (*coord.Client, error) {
	if !c.AllOrigin || len(c.AllOriginEtcdEndpoints) == 0 {
		return nil, errors.New("the configuration needs all_origin and the all_origin_etcd keys")
	}
	if err := checkPrivateKeyFile("--etcd-key", key); err != nil {
		return nil, err
	}
	config := etcdConfig(c, id, defaultServeOptions.etcdTimeout)
	config.CertFile, config.KeyFile, config.Capability = cert, key, coord.Operator
	return coord.NewEtcd(ctx, config)
}

func rollbackCluster(ctx context.Context, c Config) (fsapi.UUID, error) {
	m, err := (cluster.JSONFile{Path: c.AllOriginCluster}).Load(ctx)
	return m.Cluster, err
}

func runRollbackApprove(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("rollback-approve", flag.ContinueOnError)
	f.SetOutput(stderr)
	dir := f.String("plan", "", "directory that rollback-plan made")
	confirm := f.String("confirm", "", "the text that a run without this flag prints; with it the approval is written")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *dir == "" || f.NArg() != 0 {
		return errors.New("rollback-approve requires --plan DIR, and takes --confirm TEXT")
	}
	p, err := rollback.LoadPlanned(*dir)
	if err != nil {
		return fmt.Errorf("rollback-approve: %w", err)
	}
	if *confirm == "" {
		s, err := rollback.Summarize(p)
		if err != nil {
			return fmt.Errorf("rollback-approve: %w", err)
		}
		return saysPlan(output, p, map[string]any{"approved": false, "next": fmt.Sprintf("rollback-approve --plan %s --confirm %q", *dir, s.Confirm)})
	}
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	pid := int32(os.Getpid())                                                                                                     //nolint:gosec // a process ID
	token, err := rollback.Approve(p, *confirm, admin.Peer{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), PID: &pid}, nonce) //nolint:gosec // not negative here
	if err != nil {
		return fmt.Errorf("rollback-approve: %w", err)
	}
	name := filepath.Join(*dir, rollback.ApprovalFile)
	if err := rollback.WriteNew(ctx, name, token); err != nil {
		return fmt.Errorf("rollback-approve: %w", err)
	}
	return json.NewEncoder(output).Encode(map[string]any{"approved": true, "approval": name})
}

// saysPlan prints what is lost and what comes, beside more.
func saysPlan(output io.Writer, p rollback.Planned, more map[string]any) error {
	s, err := rollback.Summarize(p)
	if err != nil {
		return err
	}
	lost := []map[string]any{}
	for _, x := range s.Streams {
		lost = append(lost, map[string]any{"journal": x.Stream.Journal.String(), "of_node": x.Stream.Origin.String(), "epoch": x.Stream.Epoch, "behind_frame": x.After})
	}
	directories, gone, fenced := []map[string]any{}, []map[string]any{}, []string{}
	for _, d := range s.Directories {
		x := map[string]any{"node": d.Node.String(), "launches": texts(d.Launches)}
		if d.Statement != (record.Hash{}) {
			x["statement"] = hexHash(d.Statement)
		}
		if d.Gone != (record.Hash{}) {
			gone = append(gone, x)
		} else {
			directories = append(directories, x)
		}
	}
	for _, l := range s.Fenced {
		fenced = append(fenced, l.Node.String()+" "+l.Incarnation.String())
	}
	ends := []string{}
	for _, h := range s.Ends {
		ends = append(ends, hexHash(h))
	}
	tops := []map[string]any{}
	for _, t := range s.Tops {
		tops = append(tops, map[string]any{"authority": hexHash(t.Authority), "highest_slot": t.Slot, "lost": t.Lost})
	}
	launches := map[string]string{}
	for i, l := range s.Launches {
		launches[string("abc"[i])] = l.Node.String() + " " + l.Incarnation.String()
	}
	for key, x := range map[string]any{
		"closure": s.Closure.String(), "volume": s.Volume.String(), "set": s.Set.String(), "set_sha256": s.SetDigest, "last_slot_that_stays": s.Cut, "slots_lost_at_most": s.Slots, "slots_of_each_authority": tops,
		"lost_frames": lost, "authorities_that_end": ends, "directories_that_are_shut_for_good": directories, "directories_that_are_gone_by_your_word": gone, "launches_of_lost_disks_that_ended_before": fenced, "supersedes": texts(s.Supersedes),
		"transition": s.Transition.String(), "generation": s.Generation.String(), "epoch": s.Epoch, "new_launches": launches, "view": hexHash(s.View),
		"plan_sha256": s.PlanSHA256, "evidence_sha256": s.EvidenceSHA256, "confirm": s.Confirm,
		"warning": "every write behind the last slot that stays is lost for good, also one that a client was told is on the disk",
	} {
		more[key] = x
	}
	e := json.NewEncoder(output)
	e.SetIndent("", "  ")
	return e.Encode(more)
}

func texts(ids []record.UUID) []string {
	all := []string{}
	for _, id := range ids {
		all = append(all, id.String())
	}
	return all
}
