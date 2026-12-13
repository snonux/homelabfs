package emergency

import (
	"bytes"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/loss"
)

func TestGoldenRequestIDs(t *testing.T) {
	cases := []struct {
		name  string
		minor uint16
		tag   uint8
	}{
		{"old_id", Minor20, RequestTagV1},
		{"new_id", Minor20, RequestTagEmergency},
		{"later_id", Minor20, RequestTagEmergency},
		{"old_id", Minor21, RequestTagV1},
		{"new_id", Minor21, RequestTagEmergency},
		{"v21/request_id_tag3", Minor21, RequestTagNormal3},
	}
	for _, c := range cases {
		raw := golden(t, c.name)
		id, err := DecodeRequestID2(raw, c.minor)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if id.Tag != c.tag || id.ID.Anchor != fill(0x11) || id.ID.Nonce != fill(0x33) || id.ID.Number != 1 || string(id.ID.Principal.Subject) != "u" {
			t.Fatalf("%s: decoded %+v", c.name, id)
		}
		back, err := id.Encode(c.minor)
		if err != nil || !bytes.Equal(back, raw) {
			t.Fatalf("%s: round trip %v", c.name, err)
		}
	}
	newID, _ := DecodeRequestID2(golden(t, "new_id"), Minor20)
	later, _ := DecodeRequestID2(golden(t, "later_id"), Minor20)
	if newID.Cluster != fill(1) || newID.Namespace != (Namespace{Registry: fill(0x70), Serial: 2}) || later.Namespace.Serial != 3 {
		t.Fatalf("tag-2 namespaces %+v %+v", newID.Namespace, later.Namespace)
	}
	tag3, _ := DecodeRequestID2(golden(t, "v21/request_id_tag3"), Minor21)
	if tag3.Normal != (record.NormalNamespace{Registry: rfill(0x0a), Generation: rfill(0x24), Serial: 1}) {
		t.Fatalf("tag-3 namespace %+v", tag3.Normal)
	}
	if _, err := DecodeRequestID2(golden(t, "v21/request_id_tag3"), Minor20); !errors.Is(err, ErrUnsupportedTag) {
		t.Fatalf("tag 3 in 2.0: %v", err)
	}
	if _, err := tag3.Encode(Minor20); !errors.Is(err, ErrUnsupportedTag) {
		t.Fatalf("tag 3 encoded as 2.0: %v", err)
	}
}

func TestRequestIDNegatives(t *testing.T) {
	newRaw := golden(t, "new_id")
	newID, _ := DecodeRequestID2(newRaw, Minor20)
	zeroSerial := newID
	zeroSerial.Namespace.Serial = 0
	zeroRegistry := newID
	zeroRegistry.Namespace.Registry = UUID{}
	zeroCluster := newID
	zeroCluster.Cluster = UUID{}
	zeroNumber := newID
	zeroNumber.ID.Number = 0
	zeroAnchor := newID
	zeroAnchor.ID.Anchor = UUID{}
	noSubject := newID
	noSubject.ID.Principal.Subject = nil
	for name, c := range map[string]struct {
		id   RequestID2
		want error
	}{
		"serial 0":      {zeroSerial, ErrValue},
		"zero registry": {zeroRegistry, ErrZeroUUID},
		"zero cluster":  {zeroCluster, ErrZeroUUID},
		"number 0":      {zeroNumber, ErrValue},
		"zero anchor":   {zeroAnchor, ErrZeroUUID},
		"empty subject": {noSubject, ErrBound},
	} {
		if _, err := c.id.Encode(Minor20); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
	for name, c := range map[string]struct {
		in   []byte
		want error
	}{
		"tag 0":    {cat([]byte{0}, newRaw[1:]), ErrUnsupportedTag},
		"tag 4":    {cat([]byte{4}, newRaw[1:]), ErrUnsupportedTag},
		"trailing": {cat(newRaw, []byte{0}), ErrTrailing},
		"short":    {newRaw[:len(newRaw)-1], ErrTruncated},
		"empty":    {nil, ErrTruncated},
	} {
		if _, err := DecodeRequestID2(c.in, Minor21); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
}

// fixtureIdentity is the control state of the generator's may_register
// fixture: registry 0x70, frontier 3, bars {1, 2}.
func fixtureIdentity(frontier uint64, continuity, history bool) IdentityControl {
	return IdentityControl{
		Registry:   fill(0x70),
		Serial:     frontier,
		Bars:       []Namespace{{fill(0x70), 1}, {fill(0x70), 2}},
		DenyV1:     true,
		Continuity: continuity,
		History:    history,
	}
}

func fixtureID(t *testing.T, tag uint8, registry byte, serial uint64) RequestID2 {
	t.Helper()
	id, err := DecodeRequestID2(golden(t, "old_id"), Minor20)
	if err != nil {
		t.Fatal(err)
	}
	if tag == RequestTagEmergency {
		id.Tag, id.Cluster, id.Namespace = tag, fill(1), Namespace{fill(registry), serial}
	}
	return id
}

// TestMayRegisterFixture copies every may_register assert of the 2.0
// generator (Emergency-format.md, "Control lost prior unknown-ID history").
func TestMayRegisterFixture(t *testing.T) {
	cases := []struct {
		name               string
		tag                uint8
		registry           byte
		serial, frontier   uint64
		continuity, histOK bool
		ok                 bool
	}{
		{"tag 1", RequestTagV1, 0x70, 0, 3, true, true, false},
		{"barred serial", RequestTagEmergency, 0x70, 2, 3, true, true, false},
		{"wrong registry", RequestTagEmergency, 0x71, 3, 3, true, true, false},
		{"lost continuity", RequestTagEmergency, 0x70, 3, 3, false, true, false},
		{"missing history", RequestTagEmergency, 0x70, 3, 3, true, false, false},
		{"current namespace", RequestTagEmergency, 0x70, 3, 3, true, true, true},
	}
	for _, c := range cases {
		err := MayRegister(fixtureID(t, c.tag, c.registry, c.serial), fixtureIdentity(c.frontier, c.continuity, c.histOK))
		if (err == nil) != c.ok {
			t.Errorf("%s: MayRegister = %v, want ok=%v", c.name, err, c.ok)
		}
	}
}

// TestMayRegisterErrors pins the refusal classes and the cases the fixture
// does not enumerate.
func TestMayRegisterErrors(t *testing.T) {
	good := fixtureIdentity(3, true, true)
	incomplete := good
	incomplete.Bars = good.Bars[1:]
	foreignBar := good
	foreignBar.Bars = []Namespace{{fill(0x70), 1}, {fill(0x71), 2}}
	enrolled := IdentityControl{Registry: fill(0x70), Continuity: true, History: true}
	noRegistry := good
	noRegistry.Registry = UUID{}
	tag3, _ := DecodeRequestID2(golden(t, "v21/request_id_tag3"), Minor21)
	cases := []struct {
		name string
		id   RequestID2
		c    IdentityControl
		want error
	}{
		{"tag 1", fixtureID(t, RequestTagV1, 0, 0), good, ErrUnsupportedNamespace},
		{"tag 3", tag3, good, ErrUnsupportedNamespace},
		{"barred serial", fixtureID(t, RequestTagEmergency, 0x70, 1), good, ErrBarredNamespace},
		{"future serial", fixtureID(t, RequestTagEmergency, 0x70, 4), good, ErrUnsupportedNamespace},
		{"wrong registry", fixtureID(t, RequestTagEmergency, 0x71, 3), good, ErrUnsupportedNamespace},
		{"lost continuity", fixtureID(t, RequestTagEmergency, 0x70, 3), fixtureIdentity(3, false, true), ErrIndeterminate},
		{"missing history", fixtureID(t, RequestTagEmergency, 0x70, 3), fixtureIdentity(3, true, false), ErrIndeterminate},
		{"missing bar", fixtureID(t, RequestTagEmergency, 0x70, 3), incomplete, ErrIndeterminate},
		{"bar of another registry", fixtureID(t, RequestTagEmergency, 0x70, 3), foreignBar, ErrIndeterminate},
		{"enrolled, nothing allocated", fixtureID(t, RequestTagEmergency, 0x70, 1), enrolled, ErrUnsupportedNamespace},
		{"no registry", fixtureID(t, RequestTagEmergency, 0x70, 3), noRegistry, ErrIndeterminate},
	}
	for _, c := range cases {
		if err := MayRegister(c.id, c.c); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, err, c.want)
		}
	}
	first := IdentityControl{Registry: fill(0x70), Serial: 1, Continuity: true, History: true}
	if err := MayRegister(fixtureID(t, RequestTagEmergency, 0x70, 1), first); err != nil {
		t.Fatalf("serial 1 after the initial upgrade: %v", err)
	}
}

// lossGate adapts the normal3 namespace set of recovery/loss to
// NormalIdentityGate without editing that package.
type lossGate struct {
	set   loss.NamespaceSet
	calls int
}

func (g *lossGate) AdmitNormal(id NormalIdentity) error {
	g.calls++
	return g.set.Admit(loss.RequestID{
		Tag: id.Tag, Cluster: record.UUID(id.Cluster), Namespace: id.Namespace,
		ID: fsapi.TransactionID{Number: id.ID.Number},
	})
}

func TestRouteIdentity(t *testing.T) {
	normalNS := record.NormalNamespace{Registry: rfill(0x0a), Generation: rfill(0x24), Serial: 1}
	tag3, _ := DecodeRequestID2(golden(t, "v21/request_id_tag3"), Minor21)
	otherTag3 := tag3
	otherTag3.Normal.Serial = 2
	tag1 := fixtureID(t, RequestTagV1, 0, 0)
	afterNormalLoss := loss.AfterLoss(rfill(1), normalNS)
	noLoss := loss.InitialSet(rfill(1))
	nonLoss := fixtureIdentity(3, true, true)
	nonLoss.DenyV1 = false
	cases := []struct {
		name  string
		id    RequestID2
		c     IdentityControl
		gate  *loss.NamespaceSet
		route Route
		want  error
	}{
		{"tag 2 current", fixtureID(t, RequestTagEmergency, 0x70, 3), fixtureIdentity(3, true, true), nil, RouteCurrent, nil},
		{"tag 2 barred", fixtureID(t, RequestTagEmergency, 0x70, 2), fixtureIdentity(3, true, true), nil, RouteExcluded, nil},
		{"tag 2 future serial", fixtureID(t, RequestTagEmergency, 0x70, 4), fixtureIdentity(3, true, true), nil, 0, ErrUnsupportedNamespace},
		{"tag 2 unknown registry", fixtureID(t, RequestTagEmergency, 0x71, 3), fixtureIdentity(3, true, true), nil, 0, ErrUnsupportedNamespace},
		{"tag 2 lost continuity", fixtureID(t, RequestTagEmergency, 0x70, 3), fixtureIdentity(3, false, true), nil, 0, ErrIndeterminate},
		{"tag 2 missing history", fixtureID(t, RequestTagEmergency, 0x70, 3), fixtureIdentity(3, true, false), nil, 0, ErrIndeterminate},
		{"tag 1 after emergency loss", tag1, fixtureIdentity(3, true, true), &noLoss, RouteExcluded, nil},
		{"tag 1 non-loss, tag 1 allowed", tag1, nonLoss, &noLoss, RouteNormal, nil},
		{"tag 1 non-loss, normal loss barred it", tag1, nonLoss, &afterNormalLoss, RouteExcluded, nil},
		{"tag 1 without a normal gate", tag1, nonLoss, nil, 0, ErrIndeterminate},
		{"tag 3 after emergency loss", tag3, fixtureIdentity(3, true, true), &afterNormalLoss, RouteExcluded, nil},
		{"tag 3 in the normal3 set", tag3, nonLoss, &afterNormalLoss, RouteNormal, nil},
		{"tag 3 outside the normal3 set", otherTag3, nonLoss, &afterNormalLoss, RouteExcluded, nil},
		{"tag 3 without a normal gate", tag3, nonLoss, nil, 0, ErrIndeterminate},
		{"tag 3 lost continuity", tag3, func() IdentityControl { c := nonLoss; c.Continuity = false; return c }(), &afterNormalLoss, 0, ErrIndeterminate},
	}
	for _, c := range cases {
		var gate NormalIdentityGate
		if c.gate != nil {
			gate = &lossGate{set: *c.gate}
		}
		route, err := RouteIdentity(c.id, c.c, gate)
		if route != c.route || !errors.Is(err, c.want) || (c.want == nil && err != nil) {
			t.Errorf("%s: got (%v, %v), want (%v, %v)", c.name, route, err, c.route, c.want)
		}
	}
}

// TestNamespacesDisjoint keeps the E2 and normal3 namespaces disjoint: a
// tag-2 identity never consults the normal3 set, and a tag-3 identity never
// consults the emergency serial or bars, even when the registry UUID and
// serial are equal.
func TestNamespacesDisjoint(t *testing.T) {
	shared := record.NormalNamespace{Registry: rfill(0x70), Generation: rfill(0x24), Serial: 2}
	gate := &lossGate{set: loss.AfterLoss(rfill(1), shared)}
	c := fixtureIdentity(3, true, true)
	c.DenyV1 = false
	barred := fixtureID(t, RequestTagEmergency, 0x70, 2)
	route, err := RouteIdentity(barred, c, gate)
	if route != RouteExcluded || err != nil || gate.calls != 0 {
		t.Fatalf("tag 2 barred serial: (%v, %v), normal gate calls %d", route, err, gate.calls)
	}
	if err := MayRegister(barred, c); !errors.Is(err, ErrBarredNamespace) {
		t.Fatalf("tag 2 registration under a barred serial: %v", err)
	}
	normal := barred
	normal.Tag, normal.Namespace, normal.Normal = RequestTagNormal3, Namespace{}, shared
	route, err = RouteIdentity(normal, c, gate)
	if route != RouteNormal || err != nil || gate.calls != 1 {
		t.Fatalf("tag 3 in the normal3 set: (%v, %v), calls %d", route, err, gate.calls)
	}
	a, _ := barred.Encode(Minor21)
	b, _ := normal.Encode(Minor21)
	if bytes.Equal(a, b) {
		t.Fatal("tag 2 and tag 3 encode equal")
	}
}

func rfill(b byte) record.UUID { return record.UUID(fill(b)) }
