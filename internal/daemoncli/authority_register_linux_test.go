//go:build linux

package daemoncli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
)

// firstOver is the authority that authority-first makes for the three nodes of s.
func firstOver(t *testing.T, s *serveCluster, launches [3]record.Launch) record.NormalAuthority {
	t.Helper()
	ids := sortedIDs(launches[0].Node, launches[1].Node, launches[2].Node)
	return record.NormalAuthority{Cluster: uuidN(1), Registry: uuidN(10), RegistryRevision: 1, RecoveryGeneration: uuidN(11), Closure: uuidN(12), ManifestVersion: 1, Admitted: ids,
		Volumes:   []record.NormalVolume{{Volume: uuidN(7), Generation: uuidN(14), Configuration: uuidN(15), Epoch: 1, Replicas: ids}},
		Sequencer: launches[0], OwnerPartner: launches[1], FenceLineage: []record.Hash{{1}}}
}

// registrar is a node's configuration with the keys of etcd e, and what the command needs beside it.
type registrar struct {
	t         *testing.T
	s         *serveCluster
	a         record.NormalAuthority
	cert, key string
}

func newRegistrar(t *testing.T, endpoint string, pki *etcdPKI) *registrar {
	t.Helper()
	s := newServeCluster(t)
	ca, cert, key := pki.client(t)
	var launches [3]record.Launch
	for m := range s.configs {
		etcdKeys(endpoint, ca, cert, key)(&s.configs[m])
		writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
		launches[m] = record.Launch{Node: nodeOf(t, s.configs[m]), Incarnation: uuidN(byte(40 + m))}
	}
	r := &registrar{t: t, s: s, a: firstOver(t, s, launches)}
	r.cert, r.key = pki.identity(t, "first", false)
	return r
}

func (r *registrar) run(a record.NormalAuthority) (map[string]any, error) {
	r.t.Helper()
	return r.runFile(writeSource(r.t, a, nil))
}

func (r *registrar) runFile(source string, also ...string) (map[string]any, error) {
	r.t.Helper()
	var out bytes.Buffer
	args := []string{"authority-register", "--config", configName(r.s.configs[0]), "--authority", source, "--cluster", uuidN(1).String(), "--etcd-cert", r.cert, "--etcd-key", r.key}
	for _, name := range also {
		args = append(args, "--also", name)
	}
	if err := Run(r.t.Context(), args, &out, io.Discard); err != nil {
		return nil, err
	}
	var said map[string]any
	if err := json.Unmarshal(out.Bytes(), &said); err != nil {
		r.t.Fatal(err)
	}
	return said, nil
}

// The command writes the file's authority into a real etcd once. Again, from the installed
// file too, it changes nothing; another file is refused; and a takeover reserves above it.
func TestAuthorityRegister(t *testing.T) {
	e := startEtcdMembers(t, 1)
	r := newRegistrar(t, e.endpoints[0], e.pki)
	said, err := r.run(r.a)
	if err != nil {
		t.Fatal(err)
	}
	h, err := record.NormalAuthorityHash(r.a)
	if err != nil {
		t.Fatal(err)
	}
	reader := e.client(coord.Daemon)
	o, err := reader.Observe(t.Context(), uuidN(7))
	if err != nil || o.Activation == nil || o.Activation.Activation.Authority != hexHash(h) || said["authority_hash"] != hexHash(h) ||
		said["revision"] != float64(o.Activation.Revision) || said["volume_id"] != uuidN(7).String() {
		t.Fatalf("said %v, has %+v, %v", said, o, err)
	}
	if n := compareAuthority(o, r.a.Volumes[0], h, true); n.authority != authoritySame {
		t.Fatalf("the watch says %+v", n)
	}
	if err := normalnode.InstallAuthorityFile(r.s.configs[0].AllOriginAuthority, r.a); err != nil {
		t.Fatal(err)
	}
	if again, err := r.runFile(r.s.configs[0].AllOriginAuthority); err != nil || again["revision"] != said["revision"] {
		t.Fatalf("again: %v, %v", again, err)
	}
	other := r.a
	other.Closure = uuidN(13)
	if _, err := r.run(other); err == nil || !strings.Contains(err.Error(), "another authority is installed") {
		t.Fatalf("another file here: %v", err)
	}
	r.s.configs[0], r.s.configs[1] = r.s.configs[1], r.s.configs[0] // a node without an installed file
	if _, err := r.run(other); !errors.Is(err, coord.ErrOtherAuthority) {
		t.Fatalf("another file elsewhere: %v", err)
	}
	attempt, err := e.client(coord.Controller).Reserve(t.Context(), coord.ReserveRequest{Attempt: uuidN(60), Controller: coord.Launch(r.a.OwnerPartner), Trigger: coord.TriggerSequencer,
		Members: []coord.MemberRevision{{Volume: uuidN(7), Revision: o.Grant.Revision}}, Predecessors: []string{hexHash(h)}, PolicyRevision: o.Grant.Grant.PolicyRevision})
	if err != nil || attempt.Attempt.Reserved[0].History.Epoch <= r.a.Volumes[0].Epoch {
		t.Fatalf("%+v, %v", attempt, err)
	}
}

// ofVolume is another first authority of the same cluster: volume n with the roles moved on by one node.
func (r *registrar) ofVolume(n byte) record.NormalAuthority {
	x := r.a
	x.Closure = uuidN(n + 40)
	x.Volumes = slices.Clone(r.a.Volumes)
	x.Volumes[0].Volume, x.Volumes[0].Configuration = uuidN(n), uuidN(n+60)
	third := slices.IndexFunc(r.a.Admitted, func(id record.UUID) bool { return id != r.a.Sequencer.Node && id != r.a.OwnerPartner.Node })
	x.Sequencer, x.OwnerPartner = r.a.OwnerPartner, record.Launch{Node: r.a.Admitted[third], Incarnation: uuidN(n + 80)}
	return x
}

// Three volumes in one cluster: the first registration names all, and each is registered by its own. Without that the second one has
// no place in the policy, and a repeat that names it does not say that all is well.
func TestAuthorityRegisterSeveralVolumes(t *testing.T) {
	e := startEtcdMembers(t, 1)
	r := newRegistrar(t, e.endpoints[0], e.pki)
	all := []record.NormalAuthority{r.a, r.ofVolume(8), r.ofVolume(9)}
	var files []string
	for _, a := range all {
		files = append(files, writeSource(t, a, nil))
	}
	first, err := r.runFile(files[0], files[1], files[2])
	if err != nil {
		t.Fatal(err)
	}
	reader := e.client(coord.Daemon)
	if o, err := reader.Observe(t.Context(), uuidN(8)); err == nil && o.Activation != nil {
		t.Fatalf("the volume of --also is registered itself: %+v", o)
	}
	for i, a := range all[1:] {
		r.s.configs[0].VolumeID = a.Volumes[0].Volume.String()
		writeAllOrigin(t, configName(r.s.configs[0]), r.s.configs[0])
		said, err := r.runFile(files[i+1])
		if err != nil {
			t.Fatal(err)
		}
		h, err := record.NormalAuthorityHash(a)
		if err != nil {
			t.Fatal(err)
		}
		o, err := reader.Observe(t.Context(), a.Volumes[0].Volume)
		if err != nil || o.Activation == nil || o.Activation.Activation.Authority != hexHash(h) || said["policy_revision"] != first["policy_revision"] {
			t.Fatalf("said %v, has %+v, %v", said, o, err)
		}
	}
	r.s.configs[0].VolumeID = uuidN(7).String()
	writeAllOrigin(t, configName(r.s.configs[0]), r.s.configs[0])
	if again, err := r.runFile(files[0], files[1], files[2]); err != nil || again["revision"] != first["revision"] {
		t.Fatalf("again: %v, %v", again, err)
	}
	if _, err := r.runFile(files[0], writeSource(t, r.ofVolume(10), nil)); !errors.Is(err, coord.ErrOtherPolicy) {
		t.Fatalf("a volume that the policy lacks: %v", err)
	}
}

func TestAuthorityRegisterRefusesOthers(t *testing.T) {
	for name, c := range map[string]struct {
		change func(x *record.NormalAuthority)
		want   string
	}{
		"the same volume":        {func(x *record.NormalAuthority) { x.Volumes[0].Volume = uuidN(7) }, "there twice"},
		"the same configuration": {func(x *record.NormalAuthority) { x.Volumes[0].Configuration = uuidN(15) }, "there twice"},
		"cluster":                {func(x *record.NormalAuthority) { x.Cluster = uuidN(2) }, "it is of cluster"},
		"registry revision":      {func(x *record.NormalAuthority) { x.RegistryRevision = 2 }, "at registry revision 2"},
		"epoch":                  {func(x *record.NormalAuthority) { x.Volumes[0].Epoch = 2 }, "only a first authority"},
		"another node": {func(x *record.NormalAuthority) {
			ids := sortedIDs(x.Sequencer.Node, x.OwnerPartner.Node, uuidN(99))
			x.Admitted, x.Volumes[0].Replicas = ids, ids
		}, "exactly the three admitted nodes"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRegistrar(t, closedEndpoint(t), newEtcdPKI(t))
			x := r.ofVolume(8)
			c.change(&x)
			if _, err := r.runFile(writeSource(t, r.a, nil), writeSource(t, x, nil)); err == nil || !strings.Contains(err.Error(), c.want) || errors.Is(err, coord.ErrUnavailable) {
				t.Fatal(err)
			}
		})
	}
}

// Every refusal that needs no etcd comes before one is asked: its endpoint is dead here, and
// a refusal by it would be another error.
func TestAuthorityRegisterRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*registrar)
		want   string
	}{
		"epoch":            {func(r *registrar) { r.a.Volumes[0].Epoch = 2 }, "only a first authority"},
		"manifest version": {func(r *registrar) { r.a.ManifestVersion = 2 }, "only a first authority"},
		"two volumes": {func(r *registrar) {
			v := r.a.Volumes[0]
			v.Volume, v.Configuration = uuidN(8), uuidN(16)
			r.a.Volumes = append(r.a.Volumes, v)
		}, "only a first authority"},
		"cluster":           {func(r *registrar) { r.a.Cluster = uuidN(2) }, "names cluster"},
		"registry revision": {func(r *registrar) { r.a.RegistryRevision = 2 }, "static cluster file"},
		"another node": {func(r *registrar) {
			ids := sortedIDs(r.a.Sequencer.Node, r.a.OwnerPartner.Node, uuidN(99))
			r.a.Admitted, r.a.Volumes[0].Replicas = ids, ids
		}, "exactly the three admitted nodes"},
		"volume": {func(r *registrar) { r.a.Volumes[0].Volume = uuidN(8) }, "does not name volume"},
		"successor": {func(r *registrar) {
			if err := os.WriteFile(r.s.configs[0].AllOriginAuthority+".successor-"+strings.Repeat("a", 64), []byte("torn"), 0o600); err != nil {
				r.t.Fatal(err)
			}
		}, "a takeover stored a successor"},
		"key open to all": {func(r *registrar) {
			if err := os.Chmod(r.key, 0o644); err != nil {
				r.t.Fatal(err)
			}
		}, "--etcd-key"},
		"no etcd in the configuration": {func(r *registrar) {
			c := &r.s.configs[0]
			c.AllOriginEtcdEndpoints, c.AllOriginEtcdCA, c.AllOriginEtcdCert, c.AllOriginEtcdKey = nil, "", "", ""
			writeAllOrigin(r.t, configName(*c), *c)
		}, "requires all_origin and the all_origin_etcd keys"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRegistrar(t, closedEndpoint(t), newEtcdPKI(t))
			c.change(r)
			if _, err := r.run(r.a); err == nil || !strings.Contains(err.Error(), c.want) || errors.Is(err, coord.ErrUnavailable) {
				t.Fatal(err)
			}
		})
	}
}

func TestAuthorityRegisterWithoutEtcd(t *testing.T) {
	r := newRegistrar(t, closedEndpoint(t), newEtcdPKI(t))
	if _, err := r.run(r.a); !errors.Is(err, coord.ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(r.s.configs[0].ControlDir, "authority")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("it wrote the authority file")
	}
}

// With the first authority in etcd before the installs, the nodes take its grant into their
// promise floors and the ordered formation ends in SERVING: no takeover is needed for that.
func TestFormationOverARegisteredAuthority(t *testing.T) {
	register := func(t *testing.T, s *serveCluster, m *coord.Memory) record.NormalAuthority {
		t.Helper()
		var launches [3]record.Launch
		for i := range launches {
			id := s.serves[i].node.Identity()
			launches[i] = record.Launch{Node: id.Node, Incarnation: id.Incarnation}
		}
		a := firstOver(t, s, launches)
		source := writeSource(t, a, nil)
		p, first, err := firstInEtcd(t.Context(), s.configs[0], registerArgs{source: source, cluster: fsapi.UUID(a.Cluster)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := coord.RegisterFirst(t.Context(), orderedConnection(t, m, coord.Operator), orderedConnection(t, m, coord.Controller), p, first); err != nil {
			t.Fatal(err)
		}
		for _, cfg := range s.configs {
			if err := runAuthorityInstall(t.Context(), []string{"--config", configName(cfg), "--cluster", a.Cluster.String(), "--authority", source}, io.Discard, io.Discard); err != nil {
				t.Fatal(err)
			}
		}
		return a
	}
	s, m, _, a := coordinatedBy(t, false, register)
	checkOrderedFloors(t, s, orderedConnection(t, m, coord.Daemon))
	for i, srv := range s.serves {
		if st, known := srv.node.Readiness().Status(a.Closure); !known || st.Phase != recovery.Serving {
			t.Errorf("member %d: %+v", i, st)
		}
	}
}
