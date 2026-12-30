package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// knownAttempts is an etcd that has these attempts, and gives err for every other one.
type knownAttempts struct {
	has []record.UUID
	err error
}

func (k knownAttempts) GetAttempt(_ context.Context, id fsapi.UUID) (coord.AttemptRecord, error) {
	for _, h := range k.has {
		if h == id {
			return coord.AttemptRecord{}, nil
		}
	}
	return coord.AttemptRecord{}, k.err
}

// Each thing that a node can know against an etcd has its name, and what a node of a volume that serves says is nothing.
func TestWhatANodeSaysAgainstAnEtcd(t *testing.T) {
	nodes := []record.UUID{uuidN(2), uuidN(3), uuidN(4)}
	a := record.NormalAuthority{Cluster: uuidN(1), Registry: uuidN(8), RegistryRevision: 1, RecoveryGeneration: uuidN(5), Closure: uuidN(9), ManifestVersion: 1, Admitted: nodes,
		Volumes:   []record.NormalVolume{{Volume: uuidN(7), Generation: uuidN(5), Configuration: uuidN(6), Epoch: 3, Replicas: nodes}},
		Sequencer: record.Launch{Node: uuidN(2), Incarnation: uuidN(12)}, OwnerPartner: record.Launch{Node: uuidN(3), Incarnation: uuidN(13)}, FenceLineage: []record.Hash{{1}}}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	named := etcdgate.Etcd{Store: 77, Revision: 5}
	look := coord.GateLook{Observation: coord.Observation{Grant: &coord.Allocation{Grant: coord.Grant{History: cluster.History{Epoch: 3, CoordinatorTerm: 4}}}}}
	forgot, away := fmt.Errorf("x: %w", coord.ErrNotFound), fmt.Errorf("x: %w", coord.ErrUnavailable)
	for what, c := range map[string]struct {
		change func(*takeover.Facts)
		etcd   knownAttempts
		want   string
	}{
		"nothing": {func(f *takeover.Facts) { f.Answered = []record.UUID{uuidN(60)} }, knownAttempts{has: []record.UUID{uuidN(60)}, err: forgot}, ""},
		"blocks of a takeover alone": {func(f *takeover.Facts) {
			f.Blocks = []takeover.Line{{Name: takeover.BlockFrontEnd}, {Name: takeover.BlockDiscovery}}
		}, knownAttempts{}, ""},
		"another authority":            {func(f *takeover.Facts) { f.Authority.ManifestVersion++ }, knownAttempts{}, takeover.BlockAuthority},
		"no authority":                 {func(f *takeover.Facts) { f.Authority = record.NormalAuthority{} }, knownAttempts{}, takeover.BlockAuthority},
		"no gate":                      {func(f *takeover.Facts) { f.Gate, f.Etcd = false, 0 }, knownAttempts{}, takeover.BlockNoGate},
		"another etcd":                 {func(f *takeover.Facts) { f.Etcd = 78 }, knownAttempts{}, etcdgate.OtherEtcd},
		"no etcd":                      {func(f *takeover.Facts) { f.Etcd = 0 }, knownAttempts{}, etcdgate.OtherEtcd},
		"a promise of a later epoch":   {func(f *takeover.Facts) { f.Epoch = 4 }, knownAttempts{}, blockPromise},
		"a promise of a later term":    {func(f *takeover.Facts) { f.Term = 5 }, knownAttempts{}, blockPromise},
		"an emergency":                 {func(f *takeover.Facts) { f.Blocks = []takeover.Line{{Name: takeover.BlockEmergency}} }, knownAttempts{}, takeover.BlockEmergency},
		"an answer that is not read":   {func(f *takeover.Facts) { f.Blocks = []takeover.Line{{Name: takeover.BlockAnswerUnread}} }, knownAttempts{}, takeover.BlockAnswerUnread},
		"an attempt that is not there": {func(f *takeover.Facts) { f.Answered = []record.UUID{uuidN(60), uuidN(61)} }, knownAttempts{has: []record.UUID{uuidN(60)}, err: forgot}, takeover.BlockRestored},
		"an attempt that is not read":  {func(f *takeover.Facts) { f.Answered = []record.UUID{uuidN(60)} }, knownAttempts{err: away}, etcdgate.NoAnswer},
	} {
		f := takeover.Facts{Authority: a, Gate: true, Etcd: 77, Epoch: 3, Term: 4}
		c.change(&f)
		lines := againstEtcd(t.Context(), named, uuidN(2), hash, f, look, c.etcd)
		if c.want == "" && len(lines) == 0 {
			continue
		}
		if len(lines) != 1 || lines[0].Name != c.want || lines[0].Needs == "" && c.want != takeover.BlockEmergency && c.want != takeover.BlockAnswerUnread {
			t.Errorf("%s: %+v, want %q", what, lines, c.want)
		}
	}
	if lines := againstEtcd(t.Context(), named, uuidN(2), hash, takeover.Facts{Authority: a, Gate: true, Etcd: 77, Epoch: 1, Term: 1}, coord.GateLook{}, knownAttempts{}); len(lines) != 1 || lines[0].Name != blockPromise {
		t.Errorf("an etcd without a grant: %+v", lines)
	}
}

// A node that looks for somebody else runs, so nobody is sent to start its daemon.
func TestANodeThatLooksForSomebodyElse(t *testing.T) {
	for err, want := range map[error]string{fmt.Errorf("x: %w", takeover.ErrLookRuns): takeover.BlockOtherLook, errors.New("no route"): blockNodeSilent} {
		a := acceptance{facts: func(context.Context, record.UUID) (takeover.Facts, error) { return takeover.Facts{}, err }}
		lines := a.nodeSays(t.Context(), uuidN(2), record.Hash{}, coord.GateLook{}, nil)
		if len(lines) != 1 || lines[0].Name != want || strings.Contains(lines[0].Needs, "start the daemon") == (want == takeover.BlockOtherLook) {
			t.Errorf("%v: %+v", err, lines)
		}
	}
}

func TestTheIDOfAnEtcdIsExact(t *testing.T) {
	for text, want := range map[string]uint64{"00000000000000ff": 255, "cdf818194e3a8c32": 0xcdf818194e3a8c32, "ff": 0, "00000000000000FF": 0, "0x000000000000ff": 0, "00000000000000fff": 0, "+0000000000000ff": 0} {
		e, err := namedEtcd(admin.TakeoverRequest{Etcd: text, Revision: 3})
		if (err == nil) != (want != 0) || err == nil && (e.Store != want || e.Revision != 3) {
			t.Errorf("%s: %+v, %v", text, e, err)
		}
	}
}
