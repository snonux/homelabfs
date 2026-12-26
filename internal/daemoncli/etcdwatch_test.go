package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// scriptedEtcd answers as its fields say and counts its calls.
type scriptedEtcd struct {
	observe, local func(call int) error
	found          coord.Observation
	quorum, single int
	closed         atomic.Bool
}

func (e *scriptedEtcd) Observe(context.Context, fsapi.UUID) (coord.Observation, error) {
	e.quorum++
	if err := e.observe(e.quorum); err != nil {
		return coord.Observation{}, err
	}
	return e.found, nil
}

func (e *scriptedEtcd) AnswersLocally(context.Context, fsapi.UUID) error {
	e.single++
	return e.local(e.single)
}

func (e *scriptedEtcd) Close() error { e.closed.Store(true); return nil }

func always(err error) func(int) error { return func(int) error { return err } }

func watchOf(e *scriptedEtcd, endpoints int) (*etcdWatch, *syncBuffer) {
	log := &syncBuffer{}
	w := newEtcdWatch(uuidN(7), endpoints, time.Millisecond, slog.New(slog.NewJSONHandler(log, nil)))
	w.client = e
	w.open = func(context.Context) (etcdReader, error) { return e, nil }
	w.reopened = func(error) {}
	w.installed = func() (record.NormalVolume, record.Hash, bool) {
		return record.NormalVolume{Volume: uuidN(7), Configuration: uuidN(15), Epoch: 4}, record.Hash{0xa}, true
	}
	return w, log
}

func lines(b *syncBuffer) int { return strings.Count(b.String(), "\n") }

// What one round calls, and what it concludes. These are the calls that the spec
// states: one while etcd answers, and at most a majority of the endpoints and
// then each endpoint once.
func TestEtcdWatchRound(t *testing.T) {
	lost, denied, broken := coord.ErrUnavailable, coord.ErrDenied, errors.New("invalid stored closure activation")
	nth := func(n int) func(int) error {
		return func(call int) error {
			if call == n {
				return nil
			}
			return lost
		}
	}
	for name, c := range map[string]struct {
		endpoints      int
		observe, local func(int) error
		state          string
		quorum, single int
	}{
		"answers":                    {3, always(nil), always(nil), etcdAnswers, 1, 0},
		"one member hangs":           {3, nth(2), always(nil), etcdAnswers, 2, 0},
		"no quorum":                  {3, always(lost), always(nil), etcdNoQuorum, 2, 1},
		"no quorum, one member left": {3, always(lost), nth(3), etcdNoQuorum, 2, 3},
		"no answer":                  {3, always(lost), always(lost), etcdNoAnswer, 2, 3},
		"no answer, one endpoint":    {1, always(lost), always(lost), etcdNoAnswer, 1, 1},
		"denied":                     {3, always(denied), always(nil), etcdUnreadable, 1, 0},
		"a damaged record":           {3, always(broken), always(nil), etcdUnreadable, 1, 0},
		"denied by a lone member":    {1, always(lost), always(denied), etcdNoQuorum, 1, 1},
	} {
		t.Run(name, func(t *testing.T) {
			e := &scriptedEtcd{observe: c.observe, local: c.local}
			w, _ := watchOf(e, c.endpoints)
			w.round(t.Context())
			if s := w.observed(); s.State != c.state || e.quorum != c.quorum || e.single != c.single || s.Checked == "" {
				t.Fatalf("%+v after %d quorum and %d local calls, want %s after %d and %d", s, e.quorum, e.single, c.state, c.quorum, c.single)
			}
		})
	}
}

// Which authority etcd names, against the one that is installed. An allocation
// is never called an authority.
func TestEtcdWatchAuthority(t *testing.T) {
	grant := func(configuration byte, epoch uint64) *coord.Allocation {
		return &coord.Allocation{Grant: coord.Grant{History: cluster.History{Configuration: uuidN(configuration), Epoch: epoch}}}
	}
	names := func(h record.Hash) *coord.ActivationRecord {
		return &coord.ActivationRecord{Activation: coord.Activation{Authority: hexHash(h)}}
	}
	mine, other := record.Hash{0xa}, record.Hash{0xb}
	for name, c := range map[string]struct {
		found     coord.Observation
		authority string
		named     string
		warned    bool
	}{
		"nothing stored":           {coord.Observation{}, authorityNone, "", false},
		"its own grant only":       {coord.Observation{Grant: grant(15, 4)}, authorityNone, "", false},
		"its own":                  {coord.Observation{Grant: grant(15, 4), Activation: names(mine)}, authoritySame, "", false},
		"another":                  {coord.Observation{Grant: grant(16, 5), Activation: names(other)}, authorityOther, hexHash(other), true},
		"a later grant only":       {coord.Observation{Grant: grant(16, 5)}, authorityAllocation, uuidN(16).String(), true},
		"its own, a later grant":   {coord.Observation{Grant: grant(16, 5), Activation: names(mine)}, authorityAllocation, uuidN(16).String(), true},
		"an earlier grant is told": {coord.Observation{Grant: grant(14, 3)}, authorityAllocation, uuidN(14).String(), true},
	} {
		t.Run(name, func(t *testing.T) {
			e := &scriptedEtcd{observe: always(nil), found: c.found}
			w, log := watchOf(e, 1)
			for range 3 {
				w.round(t.Context())
			}
			if s := w.observed(); s.Authority != c.authority || s.Named != c.named || s.AuthorityRead == "" {
				t.Fatalf("%+v, want %s %s", s, c.authority, c.named)
			}
			if want := map[bool]int{true: 1}[c.warned]; lines(log) != want {
				t.Fatalf("want %d lines:\n%s", want, log.String())
			}
		})
	}
	t.Run("none installed", func(t *testing.T) {
		w, log := watchOf(&scriptedEtcd{observe: always(nil), found: coord.Observation{Activation: names(other)}}, 1)
		w.installed = func() (v record.NormalVolume, h record.Hash, ok bool) { return }
		w.round(t.Context())
		if s := w.observed(); s.Authority != authorityNotInstalled || lines(log) != 0 {
			t.Fatalf("%+v\n%s", s, log.String())
		}
	})
}

// The log has one line for each change, however many rounds lie between them, and
// an etcd that is gone does not take back what it named before.
func TestEtcdWatchLogsChanges(t *testing.T) {
	var fail error
	e := &scriptedEtcd{local: func(int) error { return fail }}
	e.observe = func(int) error { return fail }
	w, log := watchOf(e, 1)
	rounds := func(want int) {
		t.Helper()
		for range 5 {
			w.round(t.Context())
		}
		if lines(log) != want {
			t.Fatalf("want %d lines:\n%s", want, log.String())
		}
	}
	rounds(0) // nothing to say of an etcd that answers from the start
	e.found.Activation = &coord.ActivationRecord{Activation: coord.Activation{Authority: hexHash(record.Hash{0xb})}}
	rounds(1)
	fail = coord.ErrUnavailable
	rounds(2)
	if s := w.observed(); s.Authority != authorityOther || s.State != etcdNoAnswer {
		t.Fatalf("while etcd is gone: %+v", s)
	}
	fail = nil
	rounds(3)
	e.found.Activation = &coord.ActivationRecord{Activation: coord.Activation{Authority: hexHash(record.Hash{0xc})}}
	rounds(4) // a third authority is a change too
	e.found.Activation = nil
	rounds(5)
}

// An etcd that is away and comes back refusing the certificate stays NO_ANSWER; the
// log gets the new reason once in each outage.
func TestEtcdWatchLateRefusal(t *testing.T) {
	refusal := fmt.Errorf("%w: %w", coord.ErrUnavailable, coord.RefusedTLS("etcd refuses this node's certificate: tls: expired certificate"))
	var fail error
	e := &scriptedEtcd{local: func(int) error { return fail }, observe: func(int) error { return fail }}
	w, log := watchOf(e, 1)
	for n := range 2 {
		for _, step := range []struct {
			fail  error
			lines int
		}{{nil, 0}, {coord.ErrUnavailable, 1}, {refusal, 2}, {coord.ErrUnavailable, 2}, {refusal, 2}} {
			fail = step.fail
			for range 3 {
				w.round(t.Context())
			}
			want := step.lines + 3*n // the lines of the first outage and its end
			if n == 0 || step.fail != nil {
				if lines(log) != want || strings.Count(log.String(), "expired") != n+step.lines/2 {
					t.Fatalf("outage %d, %v: want %d lines:\n%s", n, step.fail, want, log.String())
				}
			}
		}
	}
}

// The hook makes its reply fit before the watch adds its part, so the watch has to
// make it fit again: here with a reply that fills the frame and refused copies in it.
func TestEtcdWatchLargestLagFits(t *testing.T) {
	at, x := stamp(), strings.Repeat("x", 120)
	w, _ := watchOf(&scriptedEtcd{}, 1)
	w.status = admin.EtcdWatch{State: etcdUnreadable, Since: at, Checked: at, Authority: authorityAllocation, AuthoritySince: at, AuthorityRead: at, Named: hexHash(record.Hash{0xb}), Epoch: math.MaxUint64}
	const each = 40
	full := func(context.Context) (admin.ReplicationLag, error) {
		lag := admin.ReplicationLag{Disconnected: []string{}}
		for range each {
			lag.Entries = append(lag.Entries, admin.LagEntry{ReplicaNode: x, StreamOrigin: x, StreamJournal: x, State: x})
			lag.Copies = append(lag.Copies, admin.RefusedCopy{StreamOrigin: x, StreamJournal: x, Reason: x, Needs: x})
		}
		normalnode.FitLag(&lag)
		for lag.Fits() { // to the last byte
			lag.Stopped += "x"
		}
		lag.Stopped = lag.Stopped[1:]
		return lag, nil
	}
	before, _ := full(t.Context())
	crowded := before
	crowded.Etcd = &w.status
	if !before.Fits() || crowded.Fits() {
		t.Fatal("the reply is not at its largest before the watch adds its part")
	}
	lag, err := w.lag(full)(t.Context())
	if err != nil || !lag.Fits() || lag.Etcd == nil || *lag.Etcd != w.status {
		t.Fatalf("fits %v, etcd %+v, %v", lag.Fits(), lag.Etcd, err)
	}
	if len(lag.Copies) == 0 || len(lag.Copies)+lag.CopiesOmitted != each || len(lag.Entries)+lag.Omitted != each {
		t.Fatalf("%d copies and %d omitted, %d entries and %d omitted", len(lag.Copies), lag.CopiesOmitted, len(lag.Entries), lag.Omitted)
	}
}

// Hundreds of failed rounds leave one client: each round closes the one it
// replaces, and one that cannot be opened leaves the old one in use.
func TestEtcdWatchKeepsOneClient(t *testing.T) {
	failing := func() *scriptedEtcd {
		return &scriptedEtcd{observe: always(coord.ErrUnavailable), local: always(coord.ErrUnavailable)}
	}
	first := failing()
	w, log := watchOf(first, 3)
	all, failedOpens := []*scriptedEtcd{first}, 0
	w.reopened = func(err error) {
		if err != nil {
			failedOpens++
		}
	}
	w.open = func(context.Context) (etcdReader, error) {
		if len(all) == 200 {
			return nil, errors.New("no certificate")
		}
		all = append(all, failing())
		return all[len(all)-1], nil
	}
	for range 300 {
		w.round(t.Context())
	}
	open := 0
	for _, e := range all {
		if !e.closed.Load() {
			open++
		}
	}
	if len(all) != 200 || open != 1 || w.client != etcdReader(all[199]) || failedOpens != 101 || lines(log) != 1 {
		t.Fatalf("%d clients, %d open, %d failed opens, %d lines", len(all), open, failedOpens, lines(log))
	}
}

// A round that the daemon's end cuts off reports nothing.
func TestEtcdWatchEndIsNoOutage(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	e := &scriptedEtcd{local: always(context.Canceled)}
	e.observe = func(int) error { cancel(); return context.Canceled }
	w, log := watchOf(e, 3)
	w.run(ctx)
	if s := w.observed(); s.State != etcdUnknown || lines(log) != 0 || e.quorum+e.single != 1 {
		t.Fatalf("%+v after %d calls:\n%s", s, e.quorum+e.single, log.String())
	}
}

// The same with real clients and an endpoint that nobody listens on: sixty
// rounds leave no goroutine, and so no connection, behind.
func TestEtcdWatchLeavesNothingBehind(t *testing.T) {
	ca, cert, key := newEtcdPKI(t).client(t)
	config := coord.EtcdConfig{Cluster: uuidN(1), Capability: coord.Daemon, Endpoints: []string{closedEndpoint(t)}, CAFile: ca, CertFile: cert, KeyFile: key,
		DialTimeout: 30 * time.Millisecond, RequestTimeout: 30 * time.Millisecond, Quiet: true}
	before := goroutines()
	w, _ := watchOf(&scriptedEtcd{}, 1)
	w.open = func(ctx context.Context) (etcdReader, error) { return coord.NewEtcd(ctx, config) }
	w.reopened = func(err error) {
		if err != nil {
			t.Error(err)
		}
	}
	var err error
	if w.client, err = w.open(t.Context()); err != nil {
		t.Fatal(err)
	}
	for range 60 {
		w.round(t.Context())
	}
	if s := w.observed(); s.State != etcdNoAnswer {
		t.Fatalf("%+v", s)
	}
	if err := w.close(); err != nil {
		t.Fatal(err)
	}
	if left := newGoroutines(before, 0); len(left) != 0 {
		t.Fatalf("%d goroutines left:\n%s", len(left), strings.Join(left, "\n\n"))
	}
}

// namedOf is a watch over scripted members, each read of which is noted by member.
func namedOf(members ...*scriptedEtcd) (*etcdWatch, *syncBuffer, *[]int) {
	asked, readers := &[]int{}, make([]etcdReader, len(members))
	for i, m := range members {
		observe, local := m.observe, m.local
		m.observe = func(call int) error { *asked = append(*asked, i); return observe(call) }
		m.local = func(call int) error { *asked = append(*asked, i); return local(call) }
		readers[i] = m
	}
	w, log := watchOf(members[0], len(members))
	w.client = memberReaders(readers)
	return w, log, asked
}

func memberGone() *scriptedEtcd {
	return &scriptedEtcd{observe: always(coord.ErrUnavailable), local: always(coord.ErrUnavailable)}
}

func memberAnswers() *scriptedEtcd { return &scriptedEtcd{observe: always(nil), local: always(nil)} }

// One member of three hangs, and it is the one that is asked first: every round finds
// another one, no member is asked twice in a round, the one that answered is asked again,
// and nothing is logged. With one client of all three the library chose, and after an open
// it sent both reads of a round to the only member it was connected to, the one that hung:
// "NO_QUORUM" with two members that answered (TestEtcdWatchQuorumLost under load).
func TestEtcdWatchNamesTheMemberOfEachRead(t *testing.T) {
	hangs := memberGone()
	w, log, asked := namedOf(hangs, memberAnswers(), memberAnswers())
	for round := range 50 {
		before := len(*asked)
		w.round(t.Context())
		if in := (*asked)[before:]; len(in) > 2 || len(in) == 2 && in[0] == in[1] {
			t.Fatalf("round %d asked %v", round, in)
		}
		if st := w.observed(); st.State != etcdAnswers {
			t.Fatalf("round %d: %+v", round, st)
		}
	}
	if hangs.quorum != 1 || hangs.single != 0 || len(*asked) != 51 || lines(log) != 0 {
		t.Fatalf("the one that hangs was asked %d and %d times, all %v, %d lines", hangs.quorum, hangs.single, *asked, lines(log))
	}
}

// Without a quorum and without any answer the calls are as many as with one client of
// all members, two with a quorum and at most one without for each member, and each kind
// goes to members that differ.
func TestEtcdWatchNamedReadsAreNoMoreThanBefore(t *testing.T) {
	noQuorum := func() *scriptedEtcd { return &scriptedEtcd{observe: always(coord.ErrUnavailable), local: always(nil)} }
	for name, c := range map[string]struct {
		members []*scriptedEtcd
		state   string
		asked   []int
	}{
		"no quorum, the third one answers": {[]*scriptedEtcd{memberGone(), memberGone(), noQuorum()}, etcdNoQuorum, []int{0, 1, 2}},
		"no quorum, every one answers":     {[]*scriptedEtcd{noQuorum(), noQuorum(), noQuorum()}, etcdNoQuorum, []int{0, 1, 2}},
		"no answer":                        {[]*scriptedEtcd{memberGone(), memberGone(), memberGone()}, etcdNoAnswer, []int{0, 1, 2, 0, 1}},
		"five, no answer":                  {[]*scriptedEtcd{memberGone(), memberGone(), memberGone(), memberGone(), memberGone()}, etcdNoAnswer, []int{0, 1, 2, 3, 4, 0, 1, 2}},
	} {
		w, _, asked := namedOf(c.members...)
		_, state, _ := w.look(t.Context())
		if state != c.state || !slices.Equal(*asked, c.asked) {
			t.Errorf("%s: %s, asked %v", name, state, *asked)
		}
	}
}

// One member is its own reader, as before, and Close closes every member.
func TestEtcdWatchMemberReaders(t *testing.T) {
	one := memberAnswers()
	if memberReaders([]etcdReader{one}) != etcdReader(one) {
		t.Fatal("one member is wrapped")
	}
	a, b := memberAnswers(), memberAnswers()
	if err := memberReaders([]etcdReader{a, b}).Close(); err != nil || !a.closed.Load() || !b.closed.Load() {
		t.Fatalf("closed %v %v: %v", a.closed.Load(), b.closed.Load(), err)
	}
}
