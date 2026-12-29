package gate

import (
	"errors"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/transport"
)

// allowAll is the inner normal-mode authorizer stand-in.
type allowAll struct{}

func (allowAll) Check(cluster.Identity, transport.Frame, transport.Direction) error { return nil }

// recCloser records the session-closing calls an Install makes.
type recCloser struct {
	mu      sync.Mutex
	revoked []fsapi.UUID
	pinned  map[fsapi.UUID]fsapi.UUID
	fail    bool
}

func (c *recCloser) Revoke(peer fsapi.UUID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.revoked = append(c.revoked, peer)
}

func (c *recCloser) ExpectIncarnation(peer, inc fsapi.UUID) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail {
		return errors.New("refused")
	}
	if c.pinned == nil {
		c.pinned = make(map[fsapi.UUID]fsapi.UUID)
	}
	c.pinned[peer] = inc
	return nil
}

// barred lists the peers whose latest pin is BarredIncarnation.
func (c *recCloser) barred() []fsapi.UUID {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []fsapi.UUID
	for p, inc := range c.pinned {
		if inc == BarredIncarnation {
			out = append(out, p)
		}
	}
	return out
}

func newAuthz(t *testing.T, local byte) *Authorizer {
	t.Helper()
	var peers []fsapi.UUID
	for _, n := range []byte{nodeA, nodeB, nodeC} {
		if n != local {
			peers = append(peers, fid(n))
		}
	}
	a, err := New(Config{Local: ident(local), Peers: peers, Normal: allowAll{}})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// policies builds the named policy variants over active(7).
type policies struct {
	normal, exited, emergency, granted, revoked, noMirror, normalMirror, wrongMirror, mirrorOnly, corrupt Policy
	grant                                                                                                 em.Grant
}

func buildPolicies(t *testing.T) policies {
	t.Helper()
	var p policies
	g0, _ := encode(t, genesis())
	p.normal = Policy{Minor: em.Minor20, Control: g0, Mirror: normalMirror()}
	p.mirrorOnly = Policy{Minor: em.Minor20, Control: g0, Mirror: mirror()}

	act := active(7)
	b, _ := encode(t, act)
	p.emergency = Policy{Minor: em.Minor20, Control: b, Mirror: mirror()}

	ex := active(9)
	ex.Phase, ex.Exit, ex.Current = em.PhaseExitCommitted, refp(em.KindExitCommitted, 0xe1), nil
	xb, _ := encode(t, ex)
	p.exited = Policy{Minor: em.Minor20, Control: xb, Mirror: normalMirror()}

	gb, gref, g := grant(t, act, ref(em.KindControl, 6), nodeB)
	p.grant = g
	withGrant := act
	withGrant.Grants = []em.ObjectRef{gref}
	wb, _ := encode(t, withGrant)
	objects := map[em.ObjectRef][]byte{gref: gb}
	p.granted = Policy{Minor: em.Minor20, Control: wb, Objects: objects, Mirror: mirror(peerB())}
	p.noMirror = Policy{Minor: em.Minor20, Control: wb, Objects: objects}
	p.normalMirror = Policy{Minor: em.Minor20, Control: wb, Objects: objects, Mirror: normalMirror()}
	wrong := mirror(peerB())
	wrong.EmergencyGeneration = fid(0x24)
	p.wrongMirror = Policy{Minor: em.Minor20, Control: wb, Objects: objects, Mirror: wrong}

	vb, vref := revocation(t, withGrant, gref)
	rev := withGrant
	rev.Revision, rev.Previous = 8, refp(em.KindControl, 8)
	rev.Revocations = []em.ObjectRef{vref}
	rb, _ := encode(t, rev)
	p.revoked = Policy{Minor: em.Minor20, Control: rb, Objects: map[em.ObjectRef][]byte{gref: gb, vref: vb}, Mirror: mirror(peerB())}

	bad := append([]byte(nil), wb...)
	bad[30] ^= 0xff
	p.corrupt = Policy{Minor: em.Minor20, Control: bad, Objects: objects, Mirror: mirror(peerB())}
	return p
}

// frame is one stream message from node src to node dst bound to binding.
func frame(kind transport.Kind, src, dst byte, binding em.UUID) transport.Frame {
	class := transport.Control
	switch kind {
	case transport.Data:
		class = transport.Live
	case transport.ArtifactChunk:
		class = transport.Bulk
	}
	return transport.Frame{Kind: kind, Class: class, Session: fid(0xc0), Connection: fid(0xc1),
		Source: fid(src), SourceIncarnation: fid(src + 1), Destination: fid(dst), DestinationIncarnation: fid(dst + 1),
		Correlation: fid(0xc2), Binding: fsapi.UUID(binding)}
}

// check runs f at local, deriving the peer and direction from f.
func check(a *Authorizer, local byte, f transport.Frame) error {
	if f.Source == fid(local) {
		return a.Check(ident(byte(f.Destination[0])), f, transport.Outgoing)
	}
	return a.Check(ident(byte(f.Source[0])), f, transport.Incoming)
}

func TestAuthorizerRoleModeTable(t *testing.T) {
	p := buildPolicies(t)
	g := p.grant.Grant
	data := func(src, dst byte) transport.Frame { return frame(transport.Data, src, dst, g) }
	tests := []struct {
		name   string
		local  byte
		policy *Policy
		f      transport.Frame
		allow  bool
	}{
		{"no policy denies", nodeA, nil, data(nodeA, nodeB), false},
		{"normal delegates designated", nodeA, &p.normal, frame(transport.AcceptRequest, nodeA, nodeB, id(5)), true},
		{"normal delegates barred", nodeC, &p.normal, frame(transport.OpenStream, nodeA, nodeC, id(5)), true},
		{"registry normal etcd emergency denies", nodeA, &p.mirrorOnly, frame(transport.OpenStream, nodeA, nodeB, id(5)), false},
		{"emergency denies normal open from barred", nodeA, &p.emergency, frame(transport.OpenStream, nodeC, nodeA, id(5)), false},
		{"emergency denies normal accept to barred", nodeA, &p.emergency, frame(transport.AcceptRequest, nodeA, nodeC, id(5)), false},
		{"emergency denies control at barred", nodeC, &p.emergency, frame(transport.NormalControl, nodeA, nodeC, id(5)), false},
		{"emergency without grant denies data", nodeA, &p.emergency, data(nodeA, nodeB), false},
		{"grant admits data designated out", nodeA, &p.granted, data(nodeA, nodeB), true},
		{"grant admits data grantee in", nodeB, &p.granted, data(nodeA, nodeB), true},
		{"grant admits artifact chunk", nodeB, &p.granted, frame(transport.ArtifactChunk, nodeA, nodeB, g), true},
		{"grant admits need report", nodeA, &p.granted, frame(transport.Need, nodeB, nodeA, g), true},
		{"grant admits fetch report", nodeB, &p.granted, frame(transport.Fetch, nodeB, nodeA, g), true},
		{"grant admits progress report", nodeA, &p.granted, frame(transport.Progress, nodeB, nodeA, g), true},
		{"grantee cannot send data", nodeA, &p.granted, data(nodeB, nodeA), false},
		{"designated cannot send report", nodeB, &p.granted, frame(transport.Need, nodeA, nodeB, g), false},
		{"grantee never acks protection", nodeA, &p.granted, frame(transport.Accepted, nodeB, nodeA, g), false},
		{"grantee never receipts", nodeA, &p.granted, frame(transport.Receipt, nodeB, nodeA, g), false},
		{"grantee no normal open", nodeA, &p.granted, frame(transport.OpenStream, nodeB, nodeA, g), false},
		{"grantee no normal control", nodeA, &p.granted, frame(transport.NormalControl, nodeB, nodeA, g), false},
		{"grant does not admit other barred", nodeA, &p.granted, data(nodeA, nodeC), false},
		{"grant does not admit barred pair", nodeC, &p.granted, data(nodeB, nodeC), false},
		{"wrong binding denied", nodeA, &p.granted, frame(transport.Data, nodeA, nodeB, id(0x76)), false},
		{"revoked grant denied", nodeA, &p.revoked, data(nodeA, nodeB), false},
		{"grant without mirror denied", nodeA, &p.noMirror, data(nodeA, nodeB), false},
		{"grant with normal mirror denied", nodeA, &p.normalMirror, data(nodeA, nodeB), false},
		{"normal mirror keeps emergency restrictions", nodeA, &p.normalMirror, frame(transport.OpenStream, nodeA, nodeB, id(5)), false},
		{"grant with other generation mirror denied", nodeB, &p.wrongMirror, data(nodeA, nodeB), false},
		{"corrupt control denies", nodeA, &p.corrupt, data(nodeA, nodeB), false},
		{"corrupt control denies normal", nodeA, &p.corrupt, frame(transport.OpenStream, nodeA, nodeB, id(5)), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := newAuthz(t, tc.local)
			if tc.policy != nil {
				_ = a.Install(*tc.policy, &recCloser{})
			}
			err := check(a, tc.local, tc.f)
			if tc.allow != (err == nil) {
				t.Fatalf("allow %v, err %v", tc.allow, err)
			}
			if err != nil && !errors.Is(err, ErrDenied) {
				t.Fatalf("denial %v is not ErrDenied", err)
			}
		})
	}
}

func TestAuthorizerIdentityBinding(t *testing.T) {
	p := buildPolicies(t)
	g := p.grant.Grant
	a := newAuthz(t, nodeA)
	if err := a.Install(p.granted, &recCloser{}); err != nil {
		t.Fatal(err)
	}
	ok := frame(transport.Data, nodeA, nodeB, g)
	staleInc := ok
	staleInc.DestinationIncarnation = fid(0xef)
	if err := a.Check(ident(nodeB), staleInc, transport.Outgoing); err == nil {
		t.Fatal("old grantee incarnation admitted")
	}
	oldPeer := ident(nodeB)
	oldPeer.Incarnation = fid(0xef)
	if err := a.Check(oldPeer, ok, transport.Outgoing); err == nil {
		t.Fatal("peer identity with an old incarnation admitted")
	}
	if err := a.Check(ident(nodeC), ok, transport.Outgoing); err == nil {
		t.Fatal("frame for B admitted on C's session")
	}
	if err := a.Check(ident(nodeB), ok, transport.Incoming); err == nil {
		t.Fatal("outgoing frame admitted as incoming")
	}
	otherCluster := ident(nodeB)
	otherCluster.Cluster = fid(9)
	if err := a.Check(otherCluster, ok, transport.Outgoing); err == nil {
		t.Fatal("peer of another cluster admitted")
	}
	staleSrc := ok
	staleSrc.SourceIncarnation = fid(0xee)
	if err := a.Check(ident(nodeB), staleSrc, transport.Outgoing); err == nil {
		t.Fatal("old designated incarnation admitted")
	}
	if err := a.Check(ident(nodeB), ok, transport.Outgoing); err != nil {
		t.Fatal(err)
	}
}

func TestInstallClosesSessions(t *testing.T) {
	p := buildPolicies(t)
	t.Run("normal install closes nothing", func(t *testing.T) {
		a, c := newAuthz(t, nodeA), &recCloser{}
		if err := a.Install(p.normal, c); err != nil {
			t.Fatal(err)
		}
		if len(c.revoked) != 0 || len(c.pinned) != 0 {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("emergency bars every peer at designated", func(t *testing.T) {
		a, c := newAuthz(t, nodeA), &recCloser{}
		if err := a.Install(p.normal, c); err != nil {
			t.Fatal(err)
		}
		if err := a.Install(p.emergency, c); err != nil {
			t.Fatal(err)
		}
		if !sameSet(c.barred(), fid(nodeB), fid(nodeC)) || len(c.revoked) != 0 {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("grant pins grantee and bars the rest", func(t *testing.T) {
		a, c := newAuthz(t, nodeA), &recCloser{}
		if err := a.Install(p.granted, c); err != nil {
			t.Fatal(err)
		}
		if !sameSet(c.barred(), fid(nodeC)) || c.pinned[fid(nodeB)] != fid(nodeB+1) || len(c.revoked) != 0 {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("grantee pins designated current launch", func(t *testing.T) {
		a, c := newAuthz(t, nodeB), &recCloser{}
		if err := a.Install(p.granted, c); err != nil {
			t.Fatal(err)
		}
		if !sameSet(c.barred(), fid(nodeC)) || c.pinned[fid(nodeA)] != fid(nodeA+1) || len(c.revoked) != 0 {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("barred node bars everyone", func(t *testing.T) {
		a, c := newAuthz(t, nodeC), &recCloser{}
		if err := a.Install(p.granted, c); err != nil {
			t.Fatal(err)
		}
		if !sameSet(c.barred(), fid(nodeA), fid(nodeB)) || len(c.revoked) != 0 {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("revocation bars the grantee", func(t *testing.T) {
		a, c := newAuthz(t, nodeA), &recCloser{}
		if err := a.Install(p.granted, c); err != nil {
			t.Fatal(err)
		}
		c.pinned = nil
		if err := a.Install(p.revoked, c); err != nil {
			t.Fatal(err)
		}
		if !sameSet(c.barred(), fid(nodeB), fid(nodeC)) {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("failed pin falls back to revoke", func(t *testing.T) {
		a, c := newAuthz(t, nodeA), &recCloser{fail: true}
		if err := a.Install(p.granted, c); err == nil {
			t.Fatal("failed pin not reported")
		}
		if !sameSet(c.revoked, fid(nodeB), fid(nodeC)) {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("exit to normal bars every peer", func(t *testing.T) {
		a, c := newAuthz(t, nodeA), &recCloser{}
		if err := a.Install(p.granted, c); err != nil {
			t.Fatal(err)
		}
		c.pinned = nil
		if err := a.Install(p.exited, c); err != nil {
			t.Fatal(err)
		}
		if !sameSet(c.barred(), fid(nodeB), fid(nodeC)) || a.Mode() != NormalMode {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("rolled back install keeps the emergency policy", func(t *testing.T) {
		a, c := newAuthz(t, nodeA), &recCloser{}
		if err := a.Install(p.granted, c); err != nil {
			t.Fatal(err)
		}
		if err := a.Install(p.normal, c); !errors.Is(err, ErrRollback) {
			t.Fatalf("older control installed: %v", err)
		}
		if err := a.Barred(); a.Mode() != EmergencyMode || !errors.Is(err, ErrDenied) || !errors.Is(err, ErrInEmergency) {
			t.Fatalf("mode %v: %v", a.Mode(), err)
		}
		if err := check(a, nodeA, frame(transport.OpenStream, nodeA, nodeB, id(5))); err == nil {
			t.Fatal("rollback reopened normal sessions")
		}
	})
	t.Run("corrupt install denies all and bars", func(t *testing.T) {
		a, c := newAuthz(t, nodeA), &recCloser{}
		if err := a.Install(p.normal, c); err != nil {
			t.Fatal(err)
		}
		if err := a.Install(p.corrupt, c); err == nil {
			t.Fatal("corrupt control installed")
		}
		if !sameSet(c.barred(), fid(nodeB), fid(nodeC)) || a.Mode() != DenyAll {
			t.Fatalf("%+v mode %v", c, a.Mode())
		}
	})
	t.Run("unchanged pairing keeps the grantee's sessions", func(t *testing.T) {
		a, c := newAuthz(t, nodeA), &recCloser{}
		if err := a.Install(p.granted, c); err != nil {
			t.Fatal(err)
		}
		c.pinned = nil
		if err := a.Install(grantAt(t, 8, nodeB).policy, c); err != nil {
			t.Fatal(err)
		}
		if _, repinned := c.pinned[fid(nodeB)]; repinned || !sameSet(c.barred(), fid(nodeC)) {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("deny-all after a failed install still refuses rollback", func(t *testing.T) {
		a, c := newAuthz(t, nodeA), &recCloser{}
		if err := a.Install(p.granted, c); err != nil {
			t.Fatal(err)
		}
		if err := a.Install(p.corrupt, c); err == nil {
			t.Fatal("corrupt control installed")
		}
		if err := a.Install(p.normal, c); !errors.Is(err, ErrRollback) || a.Mode() != DenyAll {
			t.Fatalf("older control installed after deny-all: %v %v", err, a.Mode())
		}
		if err := a.Install(p.revoked, c); err != nil || a.Mode() != EmergencyMode {
			t.Fatalf("newer control refused: %v", err)
		}
	})
	t.Run("nil closer refused", func(t *testing.T) {
		a := newAuthz(t, nodeA)
		if err := a.Install(p.normal, nil); err == nil {
			t.Fatal("install without closer")
		}
		if a.Mode() != DenyAll {
			t.Fatal("install without closer changed the mode")
		}
	})
}

func TestInstallRejectsBadGrantObjects(t *testing.T) {
	p := buildPolicies(t)
	missing := p.granted
	missing.Objects = nil
	tampered := p.granted
	tampered.Objects = map[em.ObjectRef][]byte{}
	for r, b := range p.granted.Objects {
		x := append([]byte(nil), b...)
		x[40] ^= 1
		tampered.Objects[r] = x
	}
	for name, pol := range map[string]Policy{"missing": missing, "tampered": tampered} {
		t.Run(name, func(t *testing.T) {
			a := newAuthz(t, nodeA)
			if err := a.Install(pol, &recCloser{}); err == nil {
				t.Fatal("installed")
			}
			if a.Mode() != DenyAll {
				t.Fatal("not deny-all")
			}
		})
	}
}

func TestMirrorMustCoverEveryGrantVolume(t *testing.T) {
	p := buildPolicies(t)
	pol := p.granted
	pol.Mirror = mirror(coord.RecoveryPeer{Node: fid(nodeC), Volumes: []fsapi.UUID{fid(0x11)}})
	a := newAuthz(t, nodeA)
	if err := a.Install(pol, &recCloser{}); err != nil {
		t.Fatal(err)
	}
	if err := check(a, nodeA, frame(transport.Data, nodeA, nodeB, p.grant.Grant)); err == nil {
		t.Fatal("grant admitted without its etcd mirror peer")
	}
}

func TestNewValidates(t *testing.T) {
	for name, cfg := range map[string]Config{
		"zero local":    {},
		"self as peer":  {Local: ident(nodeA), Peers: []fsapi.UUID{fid(nodeA)}},
		"zero peer":     {Local: ident(nodeA), Peers: []fsapi.UUID{{}}},
		"duplicate":     {Local: ident(nodeA), Peers: []fsapi.UUID{fid(nodeB), fid(nodeB)}},
		"no cluster id": {Local: cluster.Identity{Node: fid(nodeA), Incarnation: fid(nodeA + 1)}},
	} {
		if _, err := New(cfg); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	a, err := New(Config{Local: ident(nodeA)})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Install(buildPolicies(t).normal, &recCloser{}); err != nil {
		t.Fatal(err)
	}
	if err := check(a, nodeA, frame(transport.OpenStream, nodeA, nodeB, id(5))); err == nil {
		t.Fatal("normal mode without an inner authorizer admitted a stream")
	}
}

func sameSet(got []fsapi.UUID, want ...fsapi.UUID) bool {
	g := slices.Clone(got)
	slices.SortFunc(g, func(a, b fsapi.UUID) int { return slices.Compare(a[:], b[:]) })
	g = slices.Compact(g)
	slices.SortFunc(want, func(a, b fsapi.UUID) int { return slices.Compare(a[:], b[:]) })
	return slices.Equal(g, want)
}
