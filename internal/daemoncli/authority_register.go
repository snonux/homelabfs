package daemoncli

// The first authority of a volume in etcd (ad5, T17; Static-cluster.md, "The first
// authority in etcd"). authority-first builds the file, authority-install puts it on each
// node's disk; without this command etcd knows nothing of it, and a takeover then has no
// predecessor. An operator runs it once for a formation, on one node, best before the
// installs: a node takes the grant into its promise floor when it installs.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

type registerArgs struct {
	config, source, cert, key string
	cluster                   fsapi.UUID
	also                      []string // the first authorities of the other volumes of the cluster
	spare                     spareNode
}

func parseAuthorityRegister(args []string, stderr io.Writer) (registerArgs, error) {
	var a registerArgs
	f := flag.NewFlagSet("authority-register", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&a.config, "config", "", "configuration of one node of the authority, with the all_origin_etcd keys")
	f.StringVar(&a.source, "authority", "", "the file that authority-install takes or has installed")
	f.StringVar(&a.cert, "etcd-cert", "", "certificate of an etcd user with the operator's and the controller's rights, not the daemon's")
	f.StringVar(&a.key, "etcd-key", "", "private key of that user")
	id := f.String("cluster", "", "UUID of the static cluster the authority must name")
	f.Func("also", "the first authority of another volume of the same cluster, once for each: the policy takes no volume later, so the first registration of the cluster names all. It is not registered itself", func(name string) error {
		if name == "" {
			return errors.New("no file")
		}
		a.also = append(a.also, name)
		return nil
	})
	f.Var(&a.spare, "spare", "the node that authority-first got as --spare")
	if err := f.Parse(args); err != nil {
		return a, err
	}
	if a.config == "" || a.source == "" || a.cert == "" || a.key == "" || *id == "" || f.NArg() != 0 {
		return a, errors.New("authority-register requires --config FILE --authority FILE --cluster UUID --etcd-cert FILE --etcd-key FILE, takes --also FILE, and no positional arguments")
	}
	var err error
	if a.cluster, err = fsapi.ParseUUID(*id); err != nil {
		return a, fmt.Errorf("authority-register --cluster: %w", err)
	}
	return a, nil
}

func runAuthorityRegister(ctx context.Context, args []string, output, stderr io.Writer) error {
	o, err := parseAuthorityRegister(args, stderr)
	if err != nil {
		return err
	}
	c, err := loadConfig(ctx, o.config)
	if err != nil {
		return err
	}
	if !c.AllOrigin || len(c.AllOriginEtcdEndpoints) == 0 {
		return errors.New("authority-register requires all_origin and the all_origin_etcd keys")
	}
	if err := cluster.CheckNotShut(c.ControlDir); err != nil {
		return err
	}
	policy, first, err := firstInEtcd(ctx, c, o)
	if err != nil {
		return fmt.Errorf("authority-register: %w", err)
	}
	found, err := registerFirst(ctx, c, o, policy, first)
	if err != nil {
		return fmt.Errorf("authority-register: %w", err)
	}
	return json.NewEncoder(output).Encode(map[string]any{"volume_id": first.Volume.String(), "authority_hash": first.Authority,
		"epoch": first.History.Epoch, "revision": found.Activation.Revision, "policy_revision": found.Grant.Grant.PolicyRevision})
}

// firstInEtcd is what etcd gets for the authority file, after every check that needs no etcd.
func firstInEtcd(ctx context.Context, c Config, o registerArgs) (coord.Policy, coord.First, error) {
	a, err := readAuthority(o.source)
	if err == nil && a.Cluster != o.cluster {
		err = fmt.Errorf("authority names cluster %s, not %s", a.Cluster, o.cluster)
	}
	if err == nil {
		err = checkAuthorityNode(c, a)
	}
	if err == nil {
		err = checkFirstOfVolume(c, a)
	}
	if err == nil {
		err = checkOwnPromise(ctx, c, a)
	}
	if err != nil {
		return coord.Policy{}, coord.First{}, err
	}
	registry, err := registryOf(ctx, c, a, o.spare)
	if err == nil {
		registry, err = withOthers(registry, a, o.also, o.spare)
	}
	if err != nil {
		return coord.Policy{}, coord.First{}, err
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return coord.Policy{}, coord.First{}, err
	}
	first := coord.First{Volume: a.Volumes[0].Volume, History: registry.Volumes[0].History, Authority: hexHash(hash),
		Sequencer: coord.Launch(a.Sequencer), Partner: coord.Launch(a.OwnerPartner)}
	for _, h := range a.FenceLineage {
		first.Lineage = append(first.Lineage, hexHash(h))
	}
	return coord.Policy{Format: 1, Mode: coord.Normal, Registry: registry}, first, nil
}

// checkFirstOfVolume refuses an authority that does not look like the first one, and any
// where this node knows better. An etcd that was set up anew has nothing to say against
// the first authority after a takeover, so what the node's disk says of one counts.
func checkFirstOfVolume(c Config, a record.NormalAuthority) error {
	if err := checkFirstForm(a); err != nil {
		return err
	}
	stored, err := normalnode.HasSuccessorFiles(c.AllOriginAuthority)
	if err != nil {
		return err
	}
	if stored {
		return fmt.Errorf("a takeover stored a successor beside %s: the first authority is not registered again", c.AllOriginAuthority)
	}
	installed, ok, err := normalnode.LoadAuthorityFile(c.AllOriginAuthority)
	if err != nil || !ok {
		return err
	}
	have, err := record.EncodeNormalAuthority(installed)
	if err != nil {
		return err
	}
	want, err := record.EncodeNormalAuthority(a)
	if err != nil {
		return err
	}
	if !bytes.Equal(have, want) {
		return fmt.Errorf("another authority is installed at %s", c.AllOriginAuthority)
	}
	return nil
}

func checkFirstForm(a record.NormalAuthority) error {
	if a.ManifestVersion != 1 || len(a.Volumes) != 1 || a.Volumes[0].Epoch != 1 {
		return errors.New("only a first authority is registered: manifest version 1 over one volume at epoch 1")
	}
	return nil
}

// checkOwnPromise asks the promise floors in the control root: from C1 on they close the first
// authority, long before a successor is stored. It only reads, beside a running daemon too.
func checkOwnPromise(ctx context.Context, c Config, a record.NormalAuthority) (retErr error) {
	if a.RecoveryGeneration.String() != c.AllOriginPromiseGeneration {
		return fmt.Errorf("the authority has recovery generation %s, not this node's all_origin_promise_generation", a.RecoveryGeneration)
	}
	root, err := vfs.NewOS(ctx, c.ControlDir)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	store, err := promise.Open(ctx, root, promise.Config{Cluster: a.Cluster, Generation: a.RecoveryGeneration})
	if err == nil {
		err = store.Shut(a)
	}
	if err != nil {
		return fmt.Errorf("this node's promises close it, or cannot be read: %w", err)
	}
	return nil
}

// registryOf is the static cluster with the authority's volume: A as primary, its partner as
// the synchronous member. The coordinator term has no place in an authority; it begins at 1.
func registryOf(ctx context.Context, c Config, a record.NormalAuthority, spare spareNode) (cluster.Config, error) {
	m, err := (cluster.JSONFile{Path: c.AllOriginCluster}).Load(ctx)
	if err != nil {
		return m, err
	}
	if m.Cluster != a.Cluster || m.Revision != a.RegistryRevision || len(m.Volumes) != 0 {
		return m, fmt.Errorf("the static cluster file has to be cluster %s at registry revision %d, without volumes", a.Cluster, a.RegistryRevision)
	}
	volume, err := registryVolume(m, a, spare)
	if err != nil {
		return m, err
	}
	m.Volumes = []cluster.Volume{volume}
	_, err = cluster.New(m)
	return m, err
}

// withOthers adds the volumes of the other first authorities of the cluster to m, which has that of a. Each volume of a node has a
// daemon and directories of its own, so what this node's disk says of the others is not asked here: their own registration does.
func withOthers(m cluster.Config, a record.NormalAuthority, files []string, spare spareNode) (cluster.Config, error) {
	for _, name := range files {
		x, err := readAuthority(name)
		if err == nil {
			err = checkFirstForm(x)
		}
		if err == nil && (x.Cluster != a.Cluster || x.RegistryRevision != a.RegistryRevision) {
			err = fmt.Errorf("it is of cluster %s at registry revision %d, not of %s at %d", x.Cluster, x.RegistryRevision, a.Cluster, a.RegistryRevision)
		}
		var volume cluster.Volume
		if err == nil {
			volume, err = registryVolume(m, x, spare)
		}
		if err == nil && slices.ContainsFunc(m.Volumes, func(v cluster.Volume) bool {
			return v.ID == volume.ID || v.History.Configuration == volume.History.Configuration
		}) {
			err = fmt.Errorf("its volume %s or its configuration is there twice", volume.ID)
		}
		if err != nil {
			return m, fmt.Errorf("--also %s: %w", name, err)
		}
		m.Volumes = append(m.Volumes, volume)
	}
	_, err := cluster.New(m)
	return m, err
}

// registryVolume is the volume of a as the registry m has it. spare is admitted there, and not by a.
func registryVolume(m cluster.Config, a record.NormalAuthority, spare spareNode) (cluster.Volume, error) {
	if err := spare.in(m); err != nil {
		return cluster.Volume{}, err
	}
	var admitted []fsapi.UUID
	for _, n := range m.Nodes {
		if n.Admission == cluster.Admitted && n.ID != spare.id {
			admitted = append(admitted, n.ID)
		}
	}
	slices.SortFunc(admitted, func(x, y fsapi.UUID) int { return bytes.Compare(x[:], y[:]) })
	v := a.Volumes[0]
	if !slices.Equal(admitted, a.Admitted) || len(admitted) != 3 && len(admitted) != 4 {
		return cluster.Volume{}, errors.New("the authority has to admit exactly the three admitted nodes of the static cluster file, or all four of them, or with --spare the three others")
	}
	if len(v.Replicas) != 3 || slices.ContainsFunc(append([]fsapi.UUID{a.Sequencer.Node, a.OwnerPartner.Node}, v.Replicas...), func(n fsapi.UUID) bool {
		return !slices.Contains(admitted, n) || !slices.Contains(v.Replicas, n)
	}) {
		return cluster.Volume{}, errors.New("the authority has to name three of these nodes, A and B among them, for the copies of the volume")
	}
	volume := cluster.Volume{ID: v.Volume, History: cluster.History{Generation: a.RecoveryGeneration, Configuration: v.Configuration, Epoch: v.Epoch, CoordinatorTerm: 1}}
	for _, node := range v.Replicas {
		role := cluster.Async
		switch node {
		case a.Sequencer.Node:
			role = cluster.Primary
		case a.OwnerPartner.Node:
			role = cluster.Sync
		}
		volume.Members = append(volume.Members, cluster.Member{Node: node, Role: role})
	}
	return volume, nil
}

// registerFirst uses the endpoints and the trust root of the daemon, and the certificate of
// the operator: the daemon's own may write none of this.
func registerFirst(ctx context.Context, c Config, o registerArgs, p coord.Policy, first coord.First) (_ coord.Observation, retErr error) {
	if err := checkPrivateKeyFile("--etcd-key", o.key); err != nil {
		return coord.Observation{}, err
	}
	config := etcdConfig(c, o.cluster, defaultServeOptions.etcdTimeout)
	config.CertFile, config.KeyFile = o.cert, o.key
	var clients [2]*coord.Client
	for i, capability := range []coord.Capability{coord.Operator, coord.Controller} {
		config.Capability = capability
		client, err := coord.NewEtcd(ctx, config)
		if err != nil {
			return coord.Observation{}, err
		}
		defer func() { retErr = errors.Join(retErr, client.Close()) }()
		clients[i] = client
	}
	return coord.RegisterFirst(ctx, clients[0], clients[1], p, first)
}
