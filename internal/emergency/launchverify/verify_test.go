package launchverify_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/emergency/launchverify"
	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func id(b byte) em.UUID {
	var u em.UUID
	for i := range u {
		u[i] = b
	}
	return u
}

func rid(b byte) record.UUID { return record.UUID(id(b)) }

func hash(b byte) [32]byte {
	var h [32]byte
	for i := range h {
		h[i] = b
	}
	return h
}

func testKey(seed byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
}

// The fixture cluster: nodes 20, 21, 22 on VMs 10, 11, 12. Node 20 is the
// designated survivor; the old launches of 21 and 22 are fenced.
var (
	hostBoot = id(0x82)
	volume   = id(0x51)
	view     = id(0x5e)
)

func oldLaunch(i byte) em.NodeLaunch {
	return em.NodeLaunch{Node: id(0x20 + i), Incarnation: id(0x60 + i), Launch: id(0x68 + i)}
}

type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }
func (c *clock) Sleep(_ context.Context, d time.Duration) error {
	c.now = c.now.Add(d)
	return nil
}

// host is the fake supervisor: every signalled VM exits at once.
type host struct {
	clock *clock
	boot  record.UUID
}

func (h host) Stop(context.Context, fencebroker.Call) error { return nil }
func (h host) Observe(_ context.Context, c fencebroker.Call) (fencebroker.Observation, error) {
	return fencebroker.Observation{Launch: c.Launch, Exited: true, NoDomain: true, NoReplacement: true, Continuous: true,
		HostBoot: h.boot, Stopped: h.clock.Now()}, nil
}
func (h host) Roles(context.Context, codec.Allowlist, codec.EnrolledTarget, codec.Request) (fencebroker.Found, error) {
	return fencebroker.Found{Roles: collateral(), Evidence: "inventory"}, nil
}

type allow struct{}

func (allow) Authorize(context.Context, codec.Request) (string, error) { return "authorization", nil }

func collateral() []fencebroker.Role {
	return []fencebroker.Role{{Kind: fencebroker.RoleSequencer, Subject: record.UUID(volume)}, {Kind: fencebroker.RoleMount, Subject: record.UUID(view)}}
}

// world is one Plan, the broker machine that fenced its old launches with
// a test key, and the evidence built from the broker's own records.
type world struct {
	t        *testing.T
	store    *fencebroker.MemStore
	broker   *fencebroker.Broker
	pins     launchverify.Pins
	plan     em.Plan
	planObj  []byte
	planRef  em.ObjectRef
	signed   [][]byte // one attestation per old launch, in the Plan's order
	evidence em.LaunchEvidence
}

type option func(*worldConfig)

type worldConfig struct {
	transition, recovery em.UUID
	key                  ed25519.PrivateKey
	request              func(*codec.Request)        // changes what the broker is asked to sign
	before               func(*world, codec.Request) // runs before each request is sent
}

func planOf(t *testing.T, transition em.UUID) (em.Plan, []byte) {
	t.Helper()
	members := []em.UUID{id(0x20), id(0x21), id(0x22)}
	pred := em.PredecessorAuthority{Volume: volume, Authority: em.AuthorityRef{Tag: em.AuthorityNormalV1,
		NormalV1: em.NormalAuthorityV1{Volume: volume, Generation: id(0x52), Configuration: id(0x53), Epoch: 7,
			Owner: id(0x20), Partner: id(0x21), Members: members, CoordinatorTerm: 9,
			OwnerIncarnation: id(0x5f), PartnerIncarnation: id(0x61)}}}
	newLaunch := em.NodeLaunch{Node: id(0x20), Incarnation: id(0x79), Launch: id(0x7a)}
	closure := em.ClosureKey{Closure: id(0x99), Version: 1, Volumes: []em.UUID{volume}}
	selected := em.Position{Volume: volume, Generation: id(0x52), Configuration: id(0x53), Epoch: 7, Sequence: 1}
	tail := selected
	tail.Sequence = 2
	succ := em.SuccessorDescriptor{Tag: em.AuthorityEmergency, Emergency: em.EmergencySuccessor{
		Volume: volume, Cluster: id(1), Run: id(2), Generation: id(0x54), Transition: transition,
		Designated: id(0x20), Incarnation: newLaunch.Incarnation, Launch: newLaunch.Launch, Closure: closure,
		Histories: []em.Position{{Volume: volume, Generation: id(0x54), Configuration: id(0x55), Epoch: 8}},
		Members:   members, Predecessors: []em.PredecessorAuthority{pred}}}
	suffix := em.RecordRef{Encoding: em.EncodingV1, Protection: em.ProtectionNormal, Frame: em.FrameRefV1{
		StreamKind: em.StreamOwner, Position: tail, SHA256: hash(0xaa)}}
	olds := []em.NodeLaunch{oldLaunch(1), oldLaunch(2)}
	var domains []em.ViewDomain
	for _, l := range olds {
		domains = append(domains, em.ViewDomain{Launch: l, ServingGenerations: []em.UUID{id(0x52)}, Views: []em.UUID{view}})
	}
	p := em.Plan{Cluster: id(1), Run: id(2), Transition: transition, Action: em.ActionActivate,
		ExpectedControl: em.ObjectRef{Kind: em.KindControl, Length: 400, SHA256: hash(0xc4)}, Generation: id(0x54), Designated: id(0x20),
		Scope:        em.Scope{Closures: []em.ClosureKey{closure}},
		Predecessors: []em.History{{Volume: volume, Selected: selected, Suffix: []em.RecordRef{suffix}}},
		Members:      members, OldLaunches: olds, OldDomains: domains,
		PolicySHA256: hash(0xb1), EnrollmentSHA256: hash(0xb2), VerifierSHA256: hash(0xb3),
		ProposedLaunches: []em.NodeLaunch{newLaunch}, FencePredecessors: []em.PredecessorAuthority{pred},
		Successors: []em.SuccessorDescriptor{succ}, Selected: []em.Position{selected},
		Coordination: em.Coordination{Lineage: id(0x0c), Predecessors: []em.UUID{id(0x0b)}, ConfigurationSHA256: hash(0xcf)},
		Budget: em.Budget{TotalBytes: 1000, PerVolume: []em.VolumeBudget{{Volume: volume, Ceiling: 500, StopAt: 400, Reserve: 50}},
			ReserveBytes: 10, QueueBytes: 10, GraphBytes: 10, ArchiveBytes: 10, StagingBytes: 10, Deadline: em.Time{Seconds: 1700000900}},
		RequiredFeatures: em.PlanFeatures20}
	obj, err := em.EncodePlanObject(p, em.Minor20)
	if err != nil {
		t.Fatal(err)
	}
	return p, obj
}

func newWorld(t *testing.T, opts ...option) *world {
	t.Helper()
	cfg := worldConfig{transition: id(0x31), key: testKey(0x11)}
	for _, o := range opts {
		o(&cfg)
	}
	if cfg.recovery == (em.UUID{}) {
		cfg.recovery = cfg.transition
	}
	w := &world{t: t, store: fencebroker.NewMemStore()}
	w.plan, w.planObj = planOf(t, cfg.transition)
	w.planRef = em.ObjectRef{Kind: em.KindPlan, Length: uint32(len(w.planObj)), SHA256: sha256.Sum256(w.planObj)}
	var key [32]byte
	copy(key[:], cfg.key.Public().(ed25519.PublicKey))
	list := codec.Allowlist{HostKeySHA256: hash(0xa1), Datastore: codec.Datastore, Root: codec.DatastoreRoot, AttestationKey: key}
	var targets []fencebroker.PlanTarget
	for i, name := range codec.EnrolledNames {
		n := byte(i)
		list.Targets = append(list.Targets, codec.EnrolledTarget{Name: name, VM: rid(0x10 + n), Node: rid(0x20 + n), Cluster: rid(1),
			ConfigPath: "/zroot/bhyve/homelabfs-lab/" + name + "/" + name + ".conf", ConfigSHA256: hash(0xc0 + n),
			Datasets: []uint64{1000 + uint64(n)}, Disks: []record.Hash{hash(0xd0 + n)}})
		targets = append(targets, fencebroker.PlanTarget{VM: rid(0x10 + n), Collateral: collateral()})
	}
	rawAllow, err := codec.EncodeAllowlist(list)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.store.Put(fencebroker.AllowlistPath, rawAllow); err != nil {
		t.Fatal(err)
	}
	w.pins = launchverify.Pins{Run: w.plan.Run, HostBoot: hostBoot, PolicySHA256: codec.PolicyDigest(),
		AllowlistSHA256: sha256.Sum256(rawAllow), AttestationKeySHA256: sha256.Sum256(key[:])}
	planRef := codec.ObjectRef{Kind: 2, Length: w.planRef.Length, SHA256: w.planRef.SHA256}
	c := &clock{now: time.Unix(1_800_000_000, 0)}
	h := host{clock: c, boot: record.UUID(hostBoot)}
	w.broker, err = fencebroker.New(fencebroker.Config{Profile: fencebroker.ProfileNative, Store: w.store, Executor: h, Collateral: h,
		Authorizer: allow{}, Clock: c, Key: cfg.key, HostBoot: record.UUID(hostBoot), Boot: rid(0x83),
		Plans: []fencebroker.Plan{{Run: record.UUID(w.plan.Run), Recovery: record.UUID(cfg.recovery), Form: codec.Form2, Plan: planRef, Targets: targets}}})
	if err != nil {
		t.Fatal(err)
	}
	desc, err := w.plan.Successors[0].Encode(em.Minor20)
	if err != nil {
		t.Fatal(err)
	}
	n := w.plan.FencePredecessors[0].Authority.NormalV1
	form2 := codec.Form2Binding{Plan: planRef,
		FencePredecessors: []codec.PredecessorAuthority{{Volume: record.UUID(volume), Authority: codec.AuthorityRef{Tag: 1, Normal: record.Authority{
			Volume: record.UUID(n.Volume), Generation: record.UUID(n.Generation), Configuration: record.UUID(n.Configuration), Epoch: n.Epoch,
			Owner: record.UUID(n.Owner), Partner: record.UUID(n.Partner), Members: []record.UUID{rid(0x20), rid(0x21), rid(0x22)},
			CoordinatorTerm: n.CoordinatorTerm, OwnerIncarnation: record.UUID(n.OwnerIncarnation), PartnerIncarnation: record.UUID(n.PartnerIncarnation)}}}},
		SuccessorRefs: []codec.ProspectiveRef{{Index: 0, DescriptorSHA256: sha256.Sum256(desc)}}, Descriptors: [][]byte{desc}}
	for i, l := range w.plan.OldLaunches {
		r := codec.Request{Form: codec.Form2, Run: record.UUID(w.plan.Run), PolicySHA256: codec.PolicyDigest(),
			AllowlistSHA256: w.pins.AllowlistSHA256, Recovery: record.UUID(cfg.recovery),
			Target: codec.Target{VM: rid(0x11 + byte(i)), Launch: codec.NodeLaunch{Node: record.UUID(l.Node), Incarnation: record.UUID(l.Incarnation), Launch: record.UUID(l.Launch)}},
			Form2:  form2, ServingGenerations: []record.UUID{rid(0x52)}, Views: []record.UUID{record.UUID(view)},
			Nonce: hash(0xe0 + byte(i)), Authorization: record.Artifact{Kind: 6, ID: rid(0x77), Length: 512, SHA256: hash(0x66)}}
		if cfg.request != nil {
			cfg.request(&r)
		}
		if cfg.before != nil {
			cfg.before(w, r)
		}
		req, err := codec.EncodeRequest(r)
		if err != nil {
			t.Fatal(err)
		}
		res, err := w.broker.Submit(t.Context(), req)
		if err != nil || res.Outcome != fencebroker.Completed {
			t.Fatalf("the broker did not attest launch %d: %v %v", i, res.Outcome, err)
		}
		w.signed = append(w.signed, res.Attestation)
	}
	w.evidence = em.LaunchEvidence{Registry: id(0x0a), Cluster: w.plan.Cluster, Transition: w.plan.Transition, Plan: w.planRef,
		PolicySHA256: w.plan.PolicySHA256, Node: w.plan.ProposedLaunches[0], OldLaunches: w.plan.OldLaunches,
		ServingGenerations: []em.UUID{id(0x52)}, Views: []em.UUID{view}, Mechanism: em.UUID(codec.Mechanism),
		RequestMajor: 2, CoverageForm: em.CoverageProspective, VerifierVersion: 2,
		SuccessorRefs: []em.ProspectiveRef{em.ProspectiveOf(0, desc)}}
	w.attach(w.signed...)
	w.evidence.GuardRevision, w.evidence.GuardSHA256, err = launchverify.PlanGuard(w.pins, w.store, w.plan)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// put stores set as the attestation artifact of the evidence.
func (w *world) put(set []byte) {
	w.t.Helper()
	sum := sha256.Sum256(set)
	if err := w.store.Put(fencebroker.AttestationPath(sum), set); err != nil {
		w.t.Fatal(err)
	}
	w.evidence.Attestation = em.ArtifactV1{Kind: em.ArtifactFenceAttestation, ID: id(0x62), Length: uint64(len(set)), SHA256: sum}
}

// attach makes the given attestations the evidence's attestation set.
func (w *world) attach(attestations ...[]byte) {
	w.t.Helper()
	set, err := launchverify.EncodeSet(attestations)
	if err != nil {
		w.t.Fatal(err)
	}
	w.put(set)
}

func (w *world) check() error {
	return em.CheckLaunchEvidence(w.evidence, w.planObj, em.Minor20, launchverify.New(w.pins, w.store))
}

// TestLaunchVerifierAcceptsPinnedForm2: a form-2 evidence whose two old
// launches were fenced and attested by the broker machine with the pinned
// key is accepted, and verifying writes nothing.
func TestLaunchVerifierAcceptsPinnedForm2(t *testing.T) {
	w := newWorld(t)
	puts := w.store.Puts()
	if err := w.check(); err != nil {
		t.Fatalf("pinned form-2 evidence refused: %v", err)
	}
	if w.store.Puts() != puts {
		t.Fatal("the verifier wrote to the broker store")
	}
	// Without the verifier the same evidence is refused by the default.
	if err := em.CheckLaunchEvidence(w.evidence, w.planObj, em.Minor20, nil); !errors.Is(err, em.ErrVerifierUnimplemented) {
		t.Fatalf("default verifier: %v", err)
	}
}

func (w *world) guardNames() []string {
	w.t.Helper()
	names, err := w.store.List("guard/")
	if err != nil || len(names) != 2 {
		w.t.Fatalf("tombstones %v, %v", names, err)
	}
	return names
}

func TestLaunchVerifierRefusals(t *testing.T) {
	other := func(t *testing.T, opts ...option) *world { return newWorld(t, opts...) }
	for _, tc := range []struct {
		name string
		mut  func(t *testing.T, w *world)
		want string
	}{
		// Rule 1: coverage.
		{"one old launch not covered", func(_ *testing.T, w *world) { w.attach(w.signed[0]) }, "1 attestations for 2 old launches"},
		{"an extra attestation", func(_ *testing.T, w *world) { w.attach(w.signed[0], w.signed[1], w.signed[1]) }, "3 attestations for 2 old launches"},
		{"one attestation twice", func(_ *testing.T, w *world) { w.attach(w.signed[0], w.signed[0]) }, "covers another launch"},
		{"attestations in another order", func(_ *testing.T, w *world) { w.attach(w.signed[1], w.signed[0]) }, "covers another launch"},
		{"attestation set not in the store", func(_ *testing.T, w *world) { w.evidence.Attestation.SHA256 = hash(0x01) }, "unresolved attestation set"},
		{"artifact length differs", func(_ *testing.T, w *world) { w.evidence.Attestation.Length++ }, "differs from its artifact reference"},
		{"truncated set", func(_ *testing.T, w *world) {
			set, _ := launchverify.EncodeSet(w.signed)
			w.put(set[:len(set)-1])
		}, "truncated attestation set"},
		{"trailing byte after the set", func(_ *testing.T, w *world) {
			set, _ := launchverify.EncodeSet(w.signed)
			w.put(append(set, 0))
		}, "trailing bytes"},
		{"a bare attestation instead of a set", func(_ *testing.T, w *world) { w.put(w.signed[0]) }, "not an attestation set"},
		{"truncated attestation", func(_ *testing.T, w *world) { w.attach(w.signed[0], w.signed[1][:len(w.signed[1])-1]) }, "attestation:"},
		{"trailing byte in an attestation", func(_ *testing.T, w *world) { w.attach(w.signed[0], append(slices.Clone(w.signed[1]), 0)) }, "attestation:"},
		{"bad signature", func(_ *testing.T, w *world) {
			bad := slices.Clone(w.signed[1])
			bad[len(bad)-1] ^= 1
			w.attach(w.signed[0], bad)
		}, "attestation:"},
		// The pinned key, policy, allowlist and host boot.
		{"signed by another key", func(t *testing.T, w *world) {
			o := other(t, func(c *worldConfig) { c.key = testKey(0x22) })
			w.attach(o.signed...)
		}, "unknown attestation key"},
		{"another attestation key pinned", func(_ *testing.T, w *world) { w.pins.AttestationKeySHA256 = hash(0x02) }, "attestation key differs"},
		{"another policy pinned", func(_ *testing.T, w *world) { w.pins.PolicySHA256 = hash(0x03) }, "pinned broker policy"},
		{"another allowlist pinned", func(_ *testing.T, w *world) { w.pins.AllowlistSHA256 = hash(0x04) }, "allowlist differs"},
		{"another host boot", func(_ *testing.T, w *world) { w.pins.HostBoot = id(0x05) }, "another host boot"},
		{"another mechanism", func(_ *testing.T, w *world) { w.evidence.Mechanism = id(0x06) }, "not native-vm-stop-v1"},
		// Rule 3: run and recovery.
		{"another run enrolled", func(_ *testing.T, w *world) { w.pins.Run = id(0x07) }, "plan run differs"},
		{"recovery is not the plan's transition", func(t *testing.T, w *world) {
			o := other(t, func(c *worldConfig) { c.recovery = id(0x32) })
			w.attach(o.signed...)
		}, "binding mismatch"},
		// Another plan: the evidence of an earlier transition replayed.
		{"evidence of an earlier transition", func(t *testing.T, w *world) {
			o := other(t, func(c *worldConfig) { c.transition = id(0x30) })
			w.attach(o.signed...)
		}, "binding mismatch"},
		{"right node and VM, another incarnation", func(t *testing.T, w *world) {
			o := other(t, func(c *worldConfig) {
				c.request = func(r *codec.Request) { r.Target.Launch.Incarnation = rid(0x5a) }
			})
			w.attach(o.signed...)
		}, "attestation covers another launch"},
		{"right node and VM, another launch ID", func(t *testing.T, w *world) {
			o := other(t, func(c *worldConfig) {
				c.request = func(r *codec.Request) { r.Target.Launch.Launch = rid(0x5b) }
			})
			w.attach(o.signed...)
		}, "attestation covers another launch"},
		{"request binds other fence predecessors", func(t *testing.T, w *world) {
			o := other(t, func(c *worldConfig) {
				c.request = func(r *codec.Request) {
					p := slices.Clone(r.Form2.FencePredecessors)
					p[0].Authority.Normal.Epoch++
					r.Form2.FencePredecessors = p
				}
			})
			w.attach(o.signed...)
		}, "request binding differs"},
		{"request covers other serving generations", func(t *testing.T, w *world) {
			o := other(t, func(c *worldConfig) {
				c.request = func(r *codec.Request) { r.ServingGenerations = []record.UUID{rid(0x56)} }
			})
			w.attach(o.signed...)
		}, "request covers other serving generations"},
		{"other views than the plan's domain", func(_ *testing.T, w *world) { w.evidence.Views = []em.UUID{id(0x5d)} }, "serving generations or views"},
		// Rule 2: the guard.
		{"evidence guard revision above the tombstones", func(_ *testing.T, w *world) { w.evidence.GuardRevision++ }, "guard revision"},
		{"evidence guard revision below the tombstones", func(_ *testing.T, w *world) { w.evidence.GuardRevision-- }, "guard revision"},
		{"evidence guard digest differs", func(_ *testing.T, w *world) { w.evidence.GuardSHA256 = hash(0x08) }, "guard revision"},
		{"a tombstone is missing", func(_ *testing.T, w *world) { w.store.Delete(w.guardNames()[1]) }, "has no tombstone"},
		{"a tombstone is corrupt", func(t *testing.T, w *world) {
			if err := w.store.Put(w.guardNames()[0], []byte("torn")); err != nil {
				t.Fatal(err)
			}
		}, "guard:"},
		{"tombstones swapped between VMs", func(t *testing.T, w *world) {
			names := w.guardNames()
			a, _ := w.store.Get(names[0])
			b, _ := w.store.Get(names[1])
			if w.store.Put(names[0], b) != nil || w.store.Put(names[1], a) != nil {
				t.Fatal("swap")
			}
		}, "guard:"},
		{"a tombstone moved after the attestation", func(t *testing.T, w *world) {
			l := codec.NodeLaunch{Node: rid(0x21), Incarnation: rid(0x91), Launch: rid(0x92)}
			if err := w.broker.AuthorizeRecoveryLaunch(t.Context(), rid(0x11), l, record.Artifact{Kind: 6, ID: rid(0x93), Length: 64, SHA256: hash(0x94)}); err != nil {
				t.Fatal(err)
			}
		}, "attested"},
		{"allowlist unreadable", func(_ *testing.T, w *world) { w.store.Delete(fencebroker.AllowlistPath) }, "unreadable broker allowlist"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			tc.mut(t, w)
			puts := w.store.Puts()
			err := w.check()
			if !errors.Is(err, launchverify.ErrRefused) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want a refusal with %q", err, tc.want)
			}
			if w.store.Puts() != puts {
				t.Fatal("a refusal wrote to the broker store")
			}
		})
	}
}

// Every other verifier version or form is unimplemented, whatever the
// evidence carries.
func TestLaunchVerifierAdmitsOnlyVersion2Form2(t *testing.T) {
	w := newWorld(t)
	v := launchverify.New(w.pins, w.store)
	for name, mut := range map[string]func(*em.LaunchEvidence){
		"version 1": func(e *em.LaunchEvidence) { e.VerifierVersion = 1 },
		"version 3": func(e *em.LaunchEvidence) { e.VerifierVersion = 3 },
		"form 1":    func(e *em.LaunchEvidence) { e.CoverageForm = em.CoverageFlatNormal },
		"form 3":    func(e *em.LaunchEvidence) { e.CoverageForm = 3 },
		"request 1": func(e *em.LaunchEvidence) { e.RequestMajor = 1 },
		"minor 1":   func(e *em.LaunchEvidence) { e.RequestMinor = 1 },
	} {
		e := w.evidence
		mut(&e)
		if err := v.VerifyLaunchEvidence(e, w.plan, em.Minor20); !errors.Is(err, em.ErrVerifierUnimplemented) {
			t.Fatalf("%s: %v", name, err)
		}
		if err := em.CheckLaunchEvidence(e, w.planObj, em.Minor20, v); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

// The verifier comes only from the pins (D11): the one constructor takes
// the pins and the broker store to read, and every incomplete pin set, or
// no store, is the refusing default.
func TestVerifierComesOnlyFromPins(t *testing.T) {
	w := newWorld(t)
	for name, mut := range map[string]func(*launchverify.Pins){
		"no run":             func(p *launchverify.Pins) { p.Run = em.UUID{} },
		"no host boot":       func(p *launchverify.Pins) { p.HostBoot = em.UUID{} },
		"no policy":          func(p *launchverify.Pins) { p.PolicySHA256 = [32]byte{} },
		"no allowlist":       func(p *launchverify.Pins) { p.AllowlistSHA256 = [32]byte{} },
		"no attestation key": func(p *launchverify.Pins) { p.AttestationKeySHA256 = [32]byte{} },
	} {
		p := w.pins
		mut(&p)
		if err := em.CheckLaunchEvidence(w.evidence, w.planObj, em.Minor20, launchverify.New(p, w.store)); !errors.Is(err, em.ErrVerifierUnimplemented) {
			t.Fatalf("%s: %v", name, err)
		}
		if _, _, err := launchverify.PlanGuard(p, w.store, w.plan); err == nil {
			t.Fatalf("%s: a guard was derived", name)
		}
	}
	if err := em.CheckLaunchEvidence(w.evidence, w.planObj, em.Minor20, launchverify.New(w.pins, nil)); !errors.Is(err, em.ErrVerifierUnimplemented) {
		t.Fatalf("no broker store: %v", err)
	}
}

// The derived guard is deterministic, independent of order, and has no
// value for an empty set, a duplicate VM or a revision 0.
func TestDeriveGuard(t *testing.T) {
	a := launchverify.VMGuard{VM: rid(0x11), Guard: codec.GuardBinding{Guard: rid(0x41), Revision: 2, SHA256: hash(0x51)}}
	b := launchverify.VMGuard{VM: rid(0x12), Guard: codec.GuardBinding{Guard: rid(0x42), Revision: 5, SHA256: hash(0x52)}}
	r1, d1, err := launchverify.DeriveGuard([]launchverify.VMGuard{a, b})
	r2, d2, err2 := launchverify.DeriveGuard([]launchverify.VMGuard{b, a})
	if err != nil || err2 != nil || r1 != 7 || r1 != r2 || d1 != d2 {
		t.Fatalf("derivation: %d %d %v %v", r1, r2, err, err2)
	}
	moved := b
	moved.Guard.SHA256 = hash(0x53)
	if _, d3, _ := launchverify.DeriveGuard([]launchverify.VMGuard{a, moved}); d3 == d1 {
		t.Fatal("the digest does not cover the tombstone digest")
	}
	if _, d4, _ := launchverify.DeriveGuard([]launchverify.VMGuard{a}); d4 == d1 {
		t.Fatal("the digest does not cover the set")
	}
	zero := a
	zero.Guard.Revision = 0
	for name, set := range map[string][]launchverify.VMGuard{"empty": nil, "duplicate VM": {a, a}, "revision 0": {zero, b}} {
		if _, _, err := launchverify.DeriveGuard(set); err == nil {
			t.Fatalf("%s has a guard", name)
		}
	}
}

func FuzzDecodeSet(f *testing.F) {
	good, _ := launchverify.EncodeSet([][]byte{{1, 2, 3}, {4}})
	f.Add(good)
	f.Add(good[:len(good)-1])
	f.Add(append(slices.Clone(good), 0))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		set, err := launchverify.DecodeSet(b)
		if err != nil {
			return
		}
		again, err := launchverify.EncodeSet(set)
		if err != nil || !bytes.Equal(again, b) {
			t.Fatalf("an accepted set has a second encoding: %v", err)
		}
	})
}

func (host) Present(context.Context, codec.Allowlist, codec.EnrolledTarget, record.UUID) ([]codec.GuestViews, string, error) {
	return nil, "", errors.New("no inventory of views here")
}
