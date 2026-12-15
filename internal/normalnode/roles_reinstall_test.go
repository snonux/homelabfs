package normalnode

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/storage"
)

// failingJournals fails Open while fail is set.
type failingJournals struct {
	Journals
	fail bool
}

func (j *failingJournals) Open(ctx context.Context, s record.OriginStream) (origin.Source, uint64, error) {
	if j.fail {
		return nil, 0, errors.New("journal unavailable")
	}
	return j.Journals.Open(ctx, s)
}

// publish runs one create of name from C to publication.
func (b *roleBus) publish(name string) Planning {
	q, p := b.claim(roleC, name)
	b.request(q, p)
	if err := b.drain(); err != nil {
		b.w.t.Fatalf("%s: %v", name, err)
	}
	return p
}

// A re-install of the identical authority keeps A's closure (its Machine,
// view and published history) and rebuilds C's origin, revoked with its
// session, on the next READY session: the next create is published at the
// following serial. A different authority releases A's previous closure
// (its journal is fenced) and builds a new one.
func TestReinstallRebuildsRoles(t *testing.T) {
	for seed := uint64(1); seed <= 3; seed++ {
		w, b := newRoleWorld(t, seed)
		w.install()
		b.connectAll()
		b.publish("file")
		a := w.nodes[roleA].r
		oldClosure, _ := a.roles.closureFor(a.hash)
		oldOrigin, _ := w.nodes[roleC].r.Origin()
		oldBound := w.nodes[roleC].r.roles.origin
		w.install() // the same authority again
		if !oldBound.source.fenced.Load() {
			t.Fatal("the released origin can still write C's journal")
		}
		b.connectAll()
		newOrigin, err := w.nodes[roleC].r.Origin()
		if err != nil || newOrigin == oldOrigin {
			t.Fatalf("C kept its revoked origin: %v", err)
		}
		if kept, _ := a.roles.closureFor(a.hash); kept != oldClosure {
			t.Fatal("A rebuilt its closure for the identical authority")
		}
		b.publish("again")
		if cut, _ := oldClosure.published.Newest(); cut.Slot.Serial != 2 {
			t.Fatalf("create after re-install published at %d", cut.Slot.Serial)
		}
	}
}

// A different authority releases A's previous closure: its journal is
// fenced and its committed view (with no retained claim) is closed, which
// returns its budget, so the new closure fits; a create then publishes
// through the new roles. A view that still retains published claims cannot
// close before their retirement (RC/W): its reservation stays, and an
// install that does not fit fails closed (TestNewAuthorityAfterPublication).
func TestNewAuthorityReleasesClosure(t *testing.T) {
	w, b := newRoleWorld(t, 4)
	w.install()
	a := w.nodes[roleA].r
	old, _ := a.roles.closureFor(a.hash)
	used := a.roles.cfg.Budget.Usage()
	w.authority.ManifestVersion++
	w.install()
	if fresh, err := a.roles.closureFor(a.hash); err != nil || fresh == old || !old.source.fenced.Load() {
		t.Fatalf("a new authority kept A's closure or its journal: %v", err)
	}
	if a.roles.cfg.Budget.Usage() != used {
		t.Fatal("the released view kept its budget")
	}
	b.connectAll()
	b.publish("file")
}

// After a publication, the old view's retained claims keep it open until
// retirement (RC/W). An authority change does not leak it: the released
// closure is held (journal fenced, reservation still counted) and A builds
// no second view beside it, so the install fails closed with fsapi.Busy even
// when the budget would fit, with no authority and no closure left. Each
// later install retries the held closure and is refused the same way, and
// Close reports it (x25 review must-do 1).
func TestNewAuthorityAfterPublication(t *testing.T) {
	w, b := newRoleWorld(t, 5)
	w.install()
	b.connectAll()
	b.publish("file")
	a := w.nodes[roleA].r
	old, _ := a.roles.closureFor(a.hash)
	used := a.roles.cfg.Budget.Usage()
	w.authority.ManifestVersion++
	installPeers(t, w)
	for range 2 {
		if err := a.Install(w.authority); !errors.Is(err, fsapi.Busy) {
			t.Fatalf("install beside a held view: %v", err)
		}
		if a.roles.closure != nil || len(a.roles.held) != 1 || a.roles.held[0] != old || !old.source.fenced.Load() {
			t.Fatal("the released closure was not held and fenced")
		}
		if a.roles.cfg.Budget.Usage() != used {
			t.Fatal("the held view's reservation changed")
		}
		w.wantUninstalled(roleA)
	}
	if err := a.Close(); !errors.Is(err, fsapi.Busy) {
		t.Fatalf("Close with a held closure: %v", err)
	}
}

// A failed install releases the closure it built and the previous one: the
// budget is back to empty, and the next install succeeds.
func TestFailedInstallReleasesClosure(t *testing.T) {
	var journals *failingJournals
	var budget *admission.Budget
	w, _ := newRoleWorldWith(t, 4, func(role int, c *RoleConfig) {
		if role == roleA {
			journals = &failingJournals{Journals: c.Journals}
			c.Journals, budget = journals, c.Budget
		}
	})
	empty := budget.Usage()
	w.install()
	journals.fail = true
	w.authority.ManifestVersion++ // a new authority builds a new closure
	if err := w.nodes[roleA].r.Install(w.authority); err == nil {
		t.Fatal("install with a failing journal succeeded")
	}
	if r := w.nodes[roleA].r; r.roles.closure != nil || budget.Usage() != empty {
		t.Fatalf("failed install kept a closure or its budget: %+v", budget.Usage())
	}
	journals.fail = false
	if err := w.nodes[roleA].r.Install(w.authority); err != nil {
		t.Fatalf("install after a failed one: %v", err)
	}
}

// Budget and Limits have no built-in default (owner default: no calibrated
// capacity profile exists), so role state without them is refused; with
// only the required fields set (no Carrier), A installs.
func TestRoleConfigRequiresBudgetAndLimits(t *testing.T) {
	for name, edit := range map[string]func(*RoleConfig){
		"no budget": func(c *RoleConfig) { c.Budget = nil },
		"no limits": func(c *RoleConfig) { c.Limits = logicalview.Limits{} },
	} {
		c := roleConfig(t)
		edit(&c)
		r, err := NewReplication(record.Launch{Node: id(5), Incarnation: id(6)}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.AttachRoles(c); err == nil {
			t.Fatalf("%s: attached", name)
		}
	}
	w, _ := newRoleWorldWith(t, 5, func(_ int, c *RoleConfig) { c.Carrier = nil })
	w.install()
}

// A nil Carrier refuses every send: A's Machine issues no grant and nothing
// is published.
func TestNilCarrierFailsClosed(t *testing.T) {
	for _, err := range []error{noCarrier{}.Reply(t.Context(), record.Launch{}, record.RequestReply{}), noCarrier{}.Grant(t.Context(), record.Launch{}, nil),
		noCarrier{}.Selected(t.Context(), record.Launch{}, nil), noCarrier{}.Published(t.Context(), record.Launch{}, record.Published{}),
		noCarrier{}.Data(t.Context(), record.Launch{}, nil), noCarrier{}.Control(t.Context(), record.Launch{}, record.NormalControl{})} {
		if !errors.Is(err, errNoCarrier) {
			t.Fatalf("send without a carrier: %v", err)
		}
	}
	w, b := newRoleWorldWith(t, 6, func(_ int, c *RoleConfig) { c.Carrier = nil })
	w.install()
	b.connectAll()
	q, p := b.claim(roleC, "file")
	if _, err := w.nodes[roleA].r.Request(t.Context(), record.NormalControl{Header: b.header(roleC, roleA), Payload: q}, p); !errors.Is(err, errNoCarrier) {
		t.Fatalf("request without a carrier: %v", err)
	}
	cl, _ := w.nodes[roleA].r.roles.closureFor(w.nodes[roleA].r.hash)
	if _, ok := cl.published.Newest(); ok {
		t.Fatal("published without a carrier")
	}
}

// An origin is built only on the session with its memory recipient: a READY
// B-C session builds none on either side.
func TestOriginBuiltOnlyWithMemoryRecipient(t *testing.T) {
	w, _ := newRoleWorld(t, 7)
	w.install()
	if _, errs := w.connect(roleB, roleC); errs[0] != nil || errs[1] != nil {
		t.Fatal(errs)
	}
	for _, i := range []int{roleB, roleC} {
		if _, err := w.nodes[i].r.Origin(); !errors.Is(err, ErrNotReady) {
			t.Fatalf("role %d built an origin on a session without M: %v", i, err)
		}
	}
}

// The baseline hash is a SHA-256 over the domain separator and the
// length-prefixed canonical image and payloads.
func TestBaselineHashIsDomainSeparated(t *testing.T) {
	cfg := roleConfig(t)
	snapshot, limits, err := cfg.Committed.Baseline(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	snapshot.Data = append(snapshot.Data, []byte("payload"))
	got, err := baselineHash(snapshot, limits)
	if err != nil {
		t.Fatal(err)
	}
	image, err := storage.EncodeImage(snapshot.Image, limits)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	h.Write([]byte("HOMELABFS-NORMAL-BASELINE\x00"))
	for _, part := range [][]byte{image, []byte("payload")} {
		_ = binary.Write(h, binary.BigEndian, uint64(len(part)))
		h.Write(part)
	}
	if want := record.Hash(h.Sum(nil)); got != want {
		t.Fatalf("baseline hash %x, want %x", got, want)
	}
}

// A builds its closure before the authorizer sees the authority: during the
// build nothing is installed there yet.
func TestClosureBuiltBeforeAuthorizerInstall(t *testing.T) {
	w := newSimWorld(t, 8)
	r := w.nodes[roleA].r
	checked := false
	if err := r.AttachReads(ReadSourceFunc(func(record.NormalAuthority) (_ sequencer.ReadConfig, err error) {
		_, adv := r.Authorizer().Advertise()
		checked = adv != nil
		return sequencer.ReadConfig{}, errors.New("stop")
	})); err != nil {
		t.Fatal(err)
	}
	if err := r.Install(w.authority); err == nil || !checked {
		t.Fatal("the authorizer saw the authority before A's build")
	}
}

// closingFloor refuses every authority whose manifest version is above max.
type closingFloor struct{ max uint64 }

func (f closingFloor) Closed(a record.NormalAuthority) error {
	if a.ManifestVersion > f.max {
		return errors.New("closed")
	}
	return nil
}

// An install that A's closure build passes but the authorizer refuses
// releases the closure it built: nothing is left, and the budget is empty.
func TestAuthorizerRefusalReleasesClosure(t *testing.T) {
	w, _ := newRoleWorld(t, 6)
	a := w.nodes[roleA].r
	if err := a.Authorizer().SetPromiseFloor(closingFloor{max: 1}); err != nil {
		t.Fatal(err)
	}
	empty := a.roles.cfg.Budget.Usage()
	w.authority.ManifestVersion = 2
	installPeers(t, w)
	if err := a.Install(w.authority); err == nil {
		t.Fatal("a closed authority installed")
	}
	if a.roles.closure != nil || a.roles.cfg.Budget.Usage() != empty {
		t.Fatal("the refused install kept A's closure or its budget")
	}
	w.wantUninstalled(roleA)
}
