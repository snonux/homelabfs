package gate

import (
	"errors"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/transport"
)

// Review round 1 non-blocking item b: one case per deny branch that a
// surviving mutant showed untested.

// TestAdmitGrantsDenyBranches feeds one cited grant to admitGrants and
// expects it to be left out.
func TestAdmitGrantsDenyBranches(t *testing.T) {
	act := active(7)
	cref := ref(em.KindControl, 6)
	cases := map[string]func(*em.Grant){
		"source not designated": func(g *em.Grant) { g.Source = id(nodeC) },
		"other generation":      func(g *em.Grant) { g.Generation = id(0x24) },
		"other registry":        func(g *em.Grant) { g.Registry = id(0x0b) },
		"designated serving role": func(g *em.Grant) {
			g.Role, g.Capabilities = em.GrantDesignatedServing, em.CapWorkloadServe
		},
		"grantee is designated": func(g *em.Grant) { g.Launch = launch(nodeA); g.Source = id(nodeA) },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			grantee := byte(nodeB)
			gb, gref, _ := grantWith(t, act, cref, grantee, mutate)
			c := act
			c.Grants = []em.ObjectRef{gref}
			p := Policy{Minor: em.Minor20, Objects: map[em.ObjectRef][]byte{gref: gb}, Mirror: mirror(peerB())}
			grants, byNode, err := admitGrants(p, c)
			if err != nil {
				t.Fatal(err)
			}
			if len(grants) != 0 || len(byNode) != 0 {
				t.Fatalf("grant admitted: %+v", grants)
			}
		})
	}
	t.Run("control admits the unmutated grant", func(t *testing.T) {
		gb, gref, _ := grant(t, act, cref, nodeB)
		c := act
		c.Grants = []em.ObjectRef{gref}
		grants, _, err := admitGrants(Policy{Minor: em.Minor20, Objects: map[em.ObjectRef][]byte{gref: gb}, Mirror: mirror(peerB())}, c)
		if err != nil || len(grants) != 1 {
			t.Fatalf("%v %v", grants, err)
		}
	})
}

func TestMirrorOtherServingNodeDenies(t *testing.T) {
	g := grantFor(t, nodeB)
	g.policy.Mirror.ServingNode = fid(nodeC)
	a := newAuthz(t, nodeA)
	if err := a.Install(g.policy, &recCloser{}); err != nil {
		t.Fatal(err)
	}
	if err := check(a, nodeA, frame(transport.Data, nodeA, nodeB, g.grant)); err == nil {
		t.Fatal("grant admitted under a mirror of another serving node")
	}
}

func TestTwoCurrentGrantsForOneNodeRefused(t *testing.T) {
	act := active(7)
	cref := ref(em.KindControl, 6)
	b1, r1, _ := grant(t, act, cref, nodeB)
	b2, r2, _ := grantWith(t, act, cref, nodeB, func(g *em.Grant) { g.Grant = id(0x79) })
	act.Grants = []em.ObjectRef{r1, r2}
	if r2.SHA256[0] < r1.SHA256[0] || r2.SHA256 == r1.SHA256 {
		act.Grants = []em.ObjectRef{r2, r1}
	}
	cb, _ := encode(t, act)
	a := newAuthz(t, nodeA)
	err := a.Install(Policy{Minor: em.Minor20, Control: cb, Objects: map[em.ObjectRef][]byte{r1: b1, r2: b2}, Mirror: mirror(peerB())}, &recCloser{})
	if !errors.Is(err, ErrControl) || a.Mode() != DenyAll {
		t.Fatalf("two grants for one node: %v mode %v", err, a.Mode())
	}
}

func TestCitedObjectMustMatchRef(t *testing.T) {
	act := active(7)
	cref := ref(em.KindControl, 6)
	_, r1, _ := grant(t, act, cref, nodeB)
	other, _, _ := grantWith(t, act, cref, nodeB, func(g *em.Grant) { g.Staging = id(0x7a) })
	act.Grants = []em.ObjectRef{r1}
	cb, _ := encode(t, act)
	a := newAuthz(t, nodeA)
	err := a.Install(Policy{Minor: em.Minor20, Control: cb, Objects: map[em.ObjectRef][]byte{r1: other}, Mirror: mirror(peerB())}, &recCloser{})
	if !errors.Is(err, ErrControl) || a.Mode() != DenyAll {
		t.Fatalf("decodable object under another ref installed: %v", err)
	}
}

func TestInstallIdentityAndLineage(t *testing.T) {
	p := buildPolicies(t)
	other := genesis()
	other.Cluster = id(9)
	ob, _ := encode(t, other)
	a := newAuthz(t, nodeA)
	if err := a.Install(Policy{Minor: em.Minor20, Control: ob}, &recCloser{}); !errors.Is(err, ErrIdentity) || a.Mode() != DenyAll {
		t.Fatalf("control of another cluster: %v", err)
	}

	sameRev := active(7)
	sameRev.Transition = id(0x32)
	sb, _ := encode(t, sameRev)
	otherReg := active(8)
	otherReg.Registry = id(0x0b)
	rb, _ := encode(t, otherReg)
	for name, pol := range map[string]Policy{
		"another record at the installed revision": {Minor: em.Minor20, Control: sb, Mirror: mirror()},
		"another registry":                         {Minor: em.Minor20, Control: rb, Mirror: mirror()},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAuthz(t, nodeA)
			if err := a.Install(p.emergency, &recCloser{}); err != nil {
				t.Fatal(err)
			}
			if err := a.Install(pol, &recCloser{}); !errors.Is(err, ErrLineage) || a.Mode() != DenyAll {
				t.Fatalf("%v mode %v", err, a.Mode())
			}
		})
	}
}

func TestInvalidNormalMirrorDenies(t *testing.T) {
	p := buildPolicies(t)
	pol := p.normal
	bad := *normalMirror()
	bad.Format = 2
	pol.Mirror = &bad
	a := newAuthz(t, nodeA)
	if err := a.Install(pol, &recCloser{}); err != nil {
		t.Fatal(err)
	}
	if a.Mode() != DenyAll {
		t.Fatalf("invalid normal mirror gave mode %v", a.Mode())
	}
	if err := check(a, nodeA, frame(transport.OpenStream, nodeA, nodeB, id(5))); err == nil {
		t.Fatal("stream admitted under an invalid mirror")
	}
}

// TestGrantBoundAlone pins grantBound without the mirror, which already
// refuses the designated node as a recovery peer and would mask its checks.
func TestGrantBoundAlone(t *testing.T) {
	act := active(7)
	_, _, ok := grant(t, act, ref(em.KindControl, 6), nodeB)
	if !grantBound(ok, act) {
		t.Fatal("valid grant not bound")
	}
	self := ok
	self.Launch = launch(nodeA)
	serving := ok
	serving.Role = em.GrantDesignatedServing
	source := ok
	source.Source = id(nodeC)
	for name, g := range map[string]em.Grant{"grantee is designated": self, "serving role": serving, "other source": source} {
		if grantBound(g, act) {
			t.Fatalf("%s bound", name)
		}
	}
}
