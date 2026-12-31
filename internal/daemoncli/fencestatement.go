package daemoncli

// What the fence broker has to know of a guest, said inside it while it runs (task mb5; docs/spec/Takeover/11-broker-process.md,
// "Who writes the inventory"). The command only reads. hfs-fence inventory makes the document of a run from the statements of all guests.

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"syscall"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/collateral"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
)

const fenceStatementHelp = `usage: homelabfs fence-statement --config FILE [--config FILE]... --by NAME --nothing-else
                                 [--view UUID]... [--etcd-member UUID]... [--workload UUID]...

Says what runs in this guest, for the inventory of the fence broker: a stop of the guest ends all of
it. Give it inside each guest after each start of the guest, while everything runs, and keep what it prints on the host:
when a takeover needs it, the guest may answer nothing. It changes nothing.

--config       every configuration of a homelabfs daemon in this guest, also of one that is off. Those with
               all_origin need all_origin_takeover and its keys. They are compared with the daemons that run
               and with the policy in etcd: a volume that this node has there and no configuration here refuses.
--view, --etcd-member, --workload
               what no configuration names: a mount with a view, a member of etcd (by the UUID that the
               run gave it), another workload.
--by           your short name in lower case. You answer for what no file shows.
--nothing-else your word that nothing else runs here, and that nothing is added before the statement is made anew.

Prints one JSON object. Do not change the static cluster file while a daemon starts.
`

func runFenceStatement(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("fence-statement", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.Usage = func() { _, _ = io.WriteString(stderr, fenceStatementHelp) }
	var configs []string
	s := collateral.Statement{}
	f.Func("config", "", intoList(&configs))
	f.Func("view", "", intoList(&s.Guest.Mounts))
	f.Func("etcd-member", "", intoList(&s.Guest.EtcdMembers))
	f.Func("workload", "", intoList(&s.Guest.Workloads))
	f.StringVar(&s.StatedBy, "by", "", "")
	f.BoolVar(&s.Guest.Complete, "nothing-else", false, "")
	if err := f.Parse(args); err != nil {
		return err
	}
	if len(configs) == 0 || s.StatedBy == "" || f.NArg() != 0 {
		return errors.New("fence-statement requires --config FILE and --by NAME, and no positional arguments")
	}
	if !s.Guest.Complete {
		return errors.New("fence-statement needs your word that nothing else runs in this guest: --nothing-else")
	}
	look := guestLook{statement: &s}
	for _, name := range configs {
		if err := look.at(ctx, name); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	if len(s.Guest.AllOriginVolumes) == 0 {
		return errors.New("none of these configurations has all_origin_takeover, so nothing says which launch of which guest this is")
	}
	if err := look.policy(); err != nil {
		return err
	}
	raw, err := s.Encode()
	if err != nil {
		return err
	}
	_, err = output.Write(raw)
	return err
}

// guestLook collects a statement from the configurations of a guest.
type guestLook struct {
	statement *collateral.Statement
	target    codec.Target
	policies  []namedPolicy
}

type namedPolicy struct {
	config  string
	cluster cluster.Config
}

func (l *guestLook) at(ctx context.Context, name string) error {
	c, err := withSockets(loadStatusConfig(ctx, name))
	if err != nil {
		return err
	}
	g := &l.statement.Guest
	if slices.Contains(g.OwnVolumes, c.VolumeID) || slices.Contains(g.AllOriginVolumes, c.VolumeID) {
		return fmt.Errorf("volume %s has two configurations here", c.VolumeID)
	}
	if !c.AllOrigin {
		g.OwnVolumes = append(g.OwnVolumes, c.VolumeID)
		return nil
	}
	if err := checkNode(c); err != nil {
		return err
	}
	if !c.AllOriginTakeover || !c.AllOriginAdmin || !hasFenceKey(c) || len(c.AllOriginEtcdEndpoints) == 0 {
		return fmt.Errorf("a daemon with all_origin needs all_origin_takeover, all_origin_admin, %s, %s and the etcd keys here", fenceDirField, guestField)
	}
	if err := l.launch(c); err != nil {
		return err
	}
	registry, sum, err := (cluster.JSONFile{Path: c.AllOriginCluster}).LoadSum(ctx)
	if err != nil {
		return fmt.Errorf("the static cluster file: %w", err)
	}
	file := hex.EncodeToString(sum[:])
	if g.ClusterSHA256 != "" && g.ClusterSHA256 != file {
		return errors.New("its static cluster file is not that of the configurations before, byte for byte")
	}
	g.ClusterSHA256, g.LoadedClusterSHA256 = file, file // a daemon that is off loads it at its next start
	if err := l.daemon(ctx, c, file); err != nil {
		return err
	}
	g.AllOriginVolumes = append(g.AllOriginVolumes, c.VolumeID)
	client, err := coord.NewEtcd(ctx, etcdConfig(c, registry.Cluster, defaultServeOptions.etcdTimeout))
	if err != nil {
		return fmt.Errorf("all_origin_etcd: %w", err)
	}
	snapshot, err := client.GetPolicy(ctx)
	if err = errors.Join(err, client.Close()); err != nil {
		return fmt.Errorf("the policy in etcd, which names the volumes of this node: %w", err)
	}
	l.policies = append(l.policies, namedPolicy{name, snapshot.Policy.Registry})
	return nil
}

// launch takes what the host handed in at this start of the guest. All daemons of a guest are one node in one launch.
func (l *guestLook) launch(c Config) error {
	node, err := fsapi.ParseUUID(c.NodeID)
	if err != nil {
		return err
	}
	t, err := exclusion.ReadGuest(c.AllOriginTakeoverGuestLaunch, node)
	if err != nil {
		return fmt.Errorf("%s: %w", guestField, err)
	}
	if l.target != (codec.Target{}) && l.target != t {
		return fmt.Errorf("%s: it names another node or launch than the configurations before", guestField)
	}
	l.target = t
	l.statement.VM = t.VM.String()
	l.statement.Guest.Node, l.statement.Guest.Incarnation, l.statement.Guest.Launch = t.Launch.Node.String(), t.Launch.Incarnation.String(), t.Launch.Launch.String()
	return nil
}

// daemon compares the files with what the daemon of c has loaded, if it runs. One that runs and does not answer is an error: nobody
// knows then what it loaded.
func (l *guestLook) daemon(ctx context.Context, c Config, file string) error {
	r, err := admin.Call(ctx, filepath.Join(c.ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "replication-lag"})
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return nil // it is off, or was killed and left its socket
	}
	if err != nil {
		return fmt.Errorf("its daemon runs and does not say what it loaded: %w", err)
	}
	if r.ReplicationLag == nil || r.ReplicationLag.Takeover == nil || r.ReplicationLag.Takeover.Loaded == nil {
		return errors.New("its daemon runs and does not say what it loaded: it is of an older build, or has no all_origin_takeover: start it with this configuration and build")
	}
	loaded := r.ReplicationLag.Takeover.Loaded
	if loaded.ClusterSHA256 != file {
		return errors.New("its daemon runs with another static cluster file than the one that is there now: put the old one back, or start the daemon again")
	}
	if loaded.VM != l.target.VM.String() || loaded.GuestIncarnation != l.target.Launch.Incarnation.String() || loaded.GuestLaunch != l.target.Launch.Launch.String() {
		return fmt.Errorf("its daemon runs with another launch of the guest than %s says now", guestField)
	}
	return nil
}

// policy refuses if etcd knows a volume of this node that has no configuration here. The other way round it is none's fault: a volume
// counts from its configuration on, also before it is registered.
func (l *guestLook) policy() error {
	for _, p := range l.policies {
		for _, v := range p.cluster.Volumes {
			mine := slices.ContainsFunc(v.Members, func(m cluster.Member) bool { return m.Node == fsapi.UUID(l.target.Launch.Node) })
			if id := v.ID.String(); mine && !slices.Contains(l.statement.Guest.AllOriginVolumes, id) {
				return fmt.Errorf("%s: etcd says that this node has volume %s too, and no configuration given here is for it", p.config, id)
			}
		}
	}
	return nil
}

// loaded is what fence-statement asks a running daemon for.
func (t *takeoverControl) loaded() *admin.TakeoverLoaded {
	if t == nil {
		return nil
	}
	sum, ok := t.static.Sum()
	if !ok {
		return nil
	}
	out := &admin.TakeoverLoaded{ClusterSHA256: hex.EncodeToString(sum[:])}
	if t.fence != nil {
		g := t.fence.node.Guest
		out.VM, out.GuestIncarnation, out.GuestLaunch = g.VM.String(), g.Launch.Incarnation.String(), g.Launch.Launch.String()
	}
	return out
}
