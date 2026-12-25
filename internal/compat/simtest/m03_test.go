package simtest_test

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/compat/inventory"
	"git.buetow.org/homelabfs/internal/compat/simtest"
)

const (
	legacy    = compat.FamilyLegacy
	normal    = compat.FamilyNormal
	emergency = compat.FamilyEmergency
	v1Caps    = inventory.V1
	n3Caps    = inventory.V1 | inventory.Normal3
	e2Caps    = inventory.V1 | inventory.Normal3 | inventory.E2
)

var nodes = []string{"N0", "N1", "N2"}

// harness owns one M03 world, its baseline pool hashes and the step checks.
type harness struct {
	t    *testing.T
	w    *simtest.World
	g    simtest.Goldens
	base map[string]string
}

// setup builds the M03 world: N0 v1 only, N1 v1+normal3, N2 v1+normal3+E2;
// U1 an untouched v1 unit on all three; U3 a normal3 unit on N1 and N2 whose
// reader inventory names N0, N1 and N2. Every pool file is hashed.
func setup(t *testing.T) *harness {
	t.Helper()
	g, err := simtest.LoadGoldens("../../journal")
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, w: simtest.NewWorld(t.TempDir()), g: g}
	for i, c := range []inventory.Capabilities{v1Caps, n3Caps, e2Caps} {
		if _, err := h.w.AddNode(nodes[i], c); err != nil {
			t.Fatal(err)
		}
	}
	units := []struct {
		u     *simtest.Unit
		write func(string, simtest.Identity, simtest.Goldens) error
	}{
		{&simtest.Unit{Name: "U1", Family: legacy, Placed: nodes, Readers: nodes}, simtest.WriteV1Unit},
		{&simtest.Unit{Name: "U3", Family: normal, Placed: []string{"N1", "N2"}, Readers: nodes}, simtest.WriteNormal3Unit},
	}
	for _, x := range units {
		if err := h.w.AddUnit(x.u, g, x.write); err != nil {
			t.Fatal(err)
		}
	}
	h.rebase()
	return h
}

func (h *harness) rebase() {
	h.t.Helper()
	b, err := simtest.Hashes(h.w.Dir + "/pools")
	if err != nil {
		h.t.Fatal(err)
	}
	h.base = b
}

func (h *harness) inject(node, unit, rel string, b []byte) {
	h.t.Helper()
	if err := simtest.WriteFile(h.w.UnitDir(node, unit), rel, b); err != nil {
		h.t.Fatal(err)
	}
}

// check runs the M03 checks after one step: every pool file is unchanged,
// every record is well formed and made by its node, no session carries a
// unit of another family, and a crash of every node now restarts to the same
// classification and the same open decisions (run 7).
func (h *harness) check(step string) {
	h.t.Helper()
	after, err := simtest.Hashes(h.w.Dir + "/pools")
	if err != nil {
		h.t.Fatal(err)
	}
	if d := simtest.DiffHashes(h.base, after); len(d) != 0 {
		h.t.Fatalf("%s: pool files changed: %v", step, d)
	}
	for _, n := range h.w.Nodes {
		for _, r := range n.Records {
			if err := wellFormed(n.Name, r); err != nil {
				h.t.Fatalf("%s: %v", step, err)
			}
		}
	}
	if err := h.w.SessionFamilyInvariant(); err != nil {
		h.t.Fatalf("%s: %v", step, err)
	}
	h.crashMatches(step)
}

func wellFormed(node string, r simtest.Record) error {
	switch {
	case r.Node != node:
		return fmt.Errorf("record of %s held by %s", r.Node, node)
	case r.Kind == simtest.KindRefused:
		if r.Peer == "" || r.Family == 0 || r.Surface != "" || r.Path != "" || r.Major != 0 {
			return fmt.Errorf("REFUSED must name only peer and family: %+v", r)
		}
	case r.Surface == "HELLO":
		if r.Peer == "" || r.Family == 0 || r.Major == 0 {
			return fmt.Errorf("handshake refusal without peer, family or found version: %+v", r)
		}
	case r.Surface == "" || r.Path == "":
		return fmt.Errorf("disk refusal without surface or path: %+v", r)
	case r.Kind != simtest.KindCorrupt && r.Major == 0:
		return fmt.Errorf("%s without found version: %+v", r.Kind, r)
	}
	return nil
}

// summary is every node's classification and, with withOpen, its open
// decision for every unit placed on it.
func summary(w *simtest.World, withOpen bool) (map[string]string, error) {
	out := map[string]string{}
	for _, u := range w.Units {
		for _, n := range u.Placed {
			rep, err := w.Classify(n, u.Name)
			if err != nil {
				return nil, err
			}
			var lines []string
			for _, f := range rep.Findings {
				lines = append(lines, f.Path+" "+inventory.OutcomeName(f.Outcome))
			}
			out[n+"/"+u.Name] = strings.Join(lines, "\n")
			if withOpen {
				out[n+"/"+u.Name] += fmt.Sprintf("\nopen=%v", w.CanOpen(n, u.Name) == nil)
			}
		}
	}
	return out, nil
}

func (h *harness) crashMatches(step string) {
	h.t.Helper()
	twin, err := h.w.CrashTwin()
	if err != nil {
		h.t.Fatal(err)
	}
	// Records made by the live world's summary are discarded with the twin.
	saved := map[string][]simtest.Record{}
	for name, n := range h.w.Nodes {
		saved[name] = slices.Clone(n.Records)
	}
	// A crash restarts every node on its installed binary. While an install
	// is pending that legitimately changes open decisions, so only the
	// classification is compared then.
	pending := false
	for name, n := range h.w.Nodes {
		pending = pending || n.Caps != h.w.Installed(name)
	}
	live, err := summary(h.w, !pending)
	if err != nil {
		h.t.Fatal(err)
	}
	for name, n := range h.w.Nodes {
		n.Records = saved[name]
	}
	restarted, err := summary(twin, !pending)
	if err != nil {
		h.t.Fatal(err)
	}
	for k, v := range live {
		if restarted[k] != v {
			h.t.Fatalf("%s: crash changed %s:\nlive:\n%s\nrestarted:\n%s", step, k, v, restarted[k])
		}
	}
}

func records(w *simtest.World, node, kind string) []simtest.Record {
	var out []simtest.Record
	for _, r := range w.Nodes[node].Records {
		if r.Kind == kind {
			out = append(out, r)
		}
	}
	return out
}

func mustClosed(t *testing.T, err error, what string) {
	t.Helper()
	if !errors.Is(err, simtest.ErrClosed) {
		t.Fatalf("%s: want ErrClosed, got %v", what, err)
	}
}

func mustNil(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// dialAll dials once from every node to every other node in every family
// and returns the formed sessions by family.
func dialAll(t *testing.T, w *simtest.World) map[compat.Family][]string {
	t.Helper()
	formed := map[compat.Family][]string{}
	for _, f := range []compat.Family{legacy, normal, emergency} {
		for _, d := range nodes {
			for _, a := range nodes {
				if d == a {
					continue
				}
				s, err := w.Dial(d, a, f)
				switch {
				case err == nil:
					formed[f] = append(formed[f], d+">"+a)
					if s.Family != f {
						t.Fatalf("session %s>%s changed family", d, a)
					}
				case errors.Is(err, simtest.ErrCannotOffer), errors.Is(err, simtest.ErrNoSession):
				default:
					t.Fatal(err)
				}
			}
		}
	}
	return formed
}

// TestM03Negotiation is run 1: every ordered pair dials in every family.
func TestM03Negotiation(t *testing.T) {
	h := setup(t)
	w := h.w
	formed := dialAll(t, w)
	want := map[compat.Family][]string{
		legacy: {"N0>N1", "N0>N2", "N1>N0", "N1>N2", "N2>N0", "N2>N1"},
		normal: {"N1>N2", "N2>N1"},
	}
	for _, f := range []compat.Family{legacy, normal, emergency} {
		if !slices.Equal(formed[f], want[f]) {
			t.Fatalf("family %d sessions %v, want %v", f, formed[f], want[f])
		}
	}
	if len(w.Sessions) != 8 {
		t.Fatalf("%d sessions, want 8", len(w.Sessions))
	}
	// Acceptors classify; dialers whose connection closed record REFUSED.
	if got := records(w, "N0", simtest.KindUnsupported); len(got) != 3 { // normal3 from N1, N2; E2 from N2
		t.Fatalf("N0 unsupported records %+v", got)
	}
	if got := records(w, "N1", simtest.KindUnsupported); len(got) != 1 || got[0].Peer != "N2" || got[0].Family != emergency || got[0].Major != 2 {
		t.Fatalf("N1 unsupported records %+v", got)
	}
	if got := records(w, "N2", simtest.KindRefused); len(got) != 3 {
		t.Fatalf("N2 refused records %+v", got)
	}
	if got := records(w, "N1", simtest.KindRefused); len(got) != 1 || got[0].Peer != "N0" || got[0].Family != normal {
		t.Fatalf("N1 refused records %+v", got)
	}
	// The normal3 session is capability only: U3 is closed and carries no stream.
	mustClosed(t, w.OpenStream("N1", "N2", "U3"), "U3 stream before U3 opens")
	h.check("run 1")
}

// TestM03RollingInstallation is run 2.
func TestM03RollingInstallation(t *testing.T) {
	h := setup(t)
	w := h.w
	for _, n := range nodes {
		mustNil(t, w.OpenUnit(n, "U1"))
	}
	for _, p := range [][2]string{{"N0", "N1"}, {"N1", "N2"}, {"N2", "N0"}} {
		if _, err := w.Dial(p[0], p[1], legacy); err != nil {
			t.Fatal(err)
		}
		mustNil(t, w.OpenStream(p[0], p[1], "U1"))
	}
	h.check("U1 serving")
	// Installing a binary alone changes nothing that runs.
	mustNil(t, w.Install("N0", n3Caps))
	if w.Nodes["N0"].Caps != v1Caps || len(w.Sessions) != 3 {
		t.Fatal("install changed the running node")
	}
	h.check("N0 binary installed")
	w.Restart("N0")
	mustNil(t, w.OpenUnit("N0", "U1"))
	if _, err := w.Dial("N1", "N0", legacy); err != nil {
		t.Fatal(err)
	}
	mustNil(t, w.OpenStream("N1", "N0", "U1"))
	// U1 stays v1 on every node, and its streams stay on 1.0 sessions.
	for _, n := range nodes {
		rep, err := w.Classify(n, "U1")
		mustNil(t, err)
		for _, f := range rep.Findings {
			if f.Outcome != compat.OutcomeSupported || (f.Family != legacy && f.Family != 0) {
				t.Fatalf("%s U1 after rolling install: %v", n, f)
			}
		}
	}
	mustClosed(t, w.OpenStream("N1", "N0", "U3"), "U3 on N0")
	h.check("N0 restarted on the new binary")
}

// TestM03WholeUnitStaysClosed is run 3, both ways to open U3.
func TestM03WholeUnitStaysClosed(t *testing.T) {
	t.Run("upgrade", func(t *testing.T) {
		h := setup(t)
		w := h.w
		_, err := w.Dial("N1", "N2", normal)
		mustNil(t, err)
		mustClosed(t, w.OpenUnit("N1", "U3"), "U3 on N1 with a v1-only reader")
		mustClosed(t, w.OpenUnit("N2", "U3"), "U3 on N2 with a v1-only reader")
		mustClosed(t, w.OpenStream("N1", "N2", "U3"), "U3 stream")
		h.check("U3 closed")
		mustNil(t, w.Upgrade("N0", n3Caps))
		mustNil(t, w.OpenUnit("N1", "U3"))
		mustNil(t, w.OpenUnit("N2", "U3"))
		mustNil(t, w.OpenStream("N1", "N2", "U3"))
		h.check("U3 open after N0 upgrade")
	})
	t.Run("bar", func(t *testing.T) {
		h := setup(t)
		w := h.w
		// A crash before the bar's registry rename leaves no bar.
		mustNil(t, w.Bar("U3", "N0", true))
		mustClosed(t, w.OpenUnit("N1", "U3"), "U3 after a crashed bar")
		h.check("crashed bar")
		mustNil(t, w.Bar("U3", "N0", false))
		mustNil(t, w.OpenUnit("N1", "U3"))
		mustNil(t, w.OpenUnit("N2", "U3"))
		_, err := w.Dial("N1", "N2", normal)
		mustNil(t, err)
		mustNil(t, w.OpenStream("N1", "N2", "U3"))
		h.check("U3 open with N0 barred")
		// Even upgraded, a barred N0 never gets a U3 stream.
		mustNil(t, w.Upgrade("N0", n3Caps))
		_, err = w.Dial("N0", "N1", normal)
		mustNil(t, err)
		mustClosed(t, w.OpenStream("N0", "N1", "U3"), "U3 stream to barred N0")
		mustClosed(t, w.OpenUnit("N0", "U3"), "U3 on barred N0")
		h.check("barred N0 upgraded")
	})
}

// TestM03Downgrade is run 4.
func TestM03Downgrade(t *testing.T) {
	h := setup(t)
	w := h.w
	mustNil(t, w.Upgrade("N0", n3Caps))
	mustNil(t, w.OpenUnit("N1", "U3"))
	h.check("U3 open")
	mustNil(t, w.Upgrade("N1", v1Caps))
	mustClosed(t, w.OpenUnit("N1", "U3"), "U3 on downgraded N1")
	got := records(w, "N1", simtest.KindUnsupported)
	if len(got) != len(h.g.Normal3Frames) {
		t.Fatalf("N1 records %+v", got)
	}
	for _, r := range got {
		if r.Surface != inventory.SurfaceNormal3Origin || !strings.Contains(r.Path, "/origin-v3/") || r.Family != normal || r.Major != 3 {
			t.Fatalf("downgrade record %+v", r)
		}
	}
	if _, err := w.Dial("N1", "N2", normal); !errors.Is(err, simtest.ErrCannotOffer) {
		t.Fatalf("downgraded N1 dialed normal3: %v", err)
	}
	mustClosed(t, w.OpenStream("N1", "N2", "U3"), "U3 stream from downgraded N1")
	h.check("N1 downgraded")
}

// TestM03ForeignIdentity is run 5.
func TestM03ForeignIdentity(t *testing.T) {
	h := setup(t)
	w := h.w
	other := simtest.NewIdentity(0xee)
	h.inject("N2", "U1", "data/format.json", simtest.StoreMarker(other, "data", 1, 0))
	h.inject("N0", "U1", "control/cluster.json", simtest.ClusterBinding(other))
	h.rebase()
	mustClosed(t, w.OpenUnit("N2", "U1"), "U1 with a foreign volume marker")
	mustClosed(t, w.OpenUnit("N0", "U1"), "U1 with a foreign cluster binding")
	mustNil(t, w.OpenUnit("N1", "U1"))
	for node, path := range map[string]string{"N2": "U1/data/format.json", "N0": "U1/control/cluster.json"} {
		got := records(w, node, simtest.KindForeign)
		if len(got) != 1 || got[0].Path != path {
			t.Fatalf("%s foreign records %+v", node, got)
		}
	}
	h.check("foreign identity")
}

func refreshed(b []byte, off int, v uint16) []byte {
	c := slices.Clone(b)
	binary.BigEndian.PutUint16(c[off:], v)
	binary.BigEndian.PutUint32(c[len(c)-4:], crc32.Checksum(c[:len(c)-4], crc32.MakeTable(crc32.Castagnoli)))
	return c
}

func hfsncap(features uint64) []byte {
	b := []byte("HFSNCAP\x00")
	for range 4 {
		b = binary.BigEndian.AppendUint16(b, 3)
	}
	return binary.BigEndian.AppendUint64(b, features)
}

// TestM03UnknownVersions is run 6.
func TestM03UnknownVersions(t *testing.T) {
	h := setup(t)
	w := h.w
	h.inject("N1", "U1", "data/format.json", simtest.StoreMarker(simtest.Identity{Volume: w.Units["U1"].Volume, Root: simtest.NewIdentity(byte(w.Units["U1"].Volume[0])).Root}, "data", 2, 0))
	frame := h.g.Normal3Frames[0]
	dir := simtest.OriginDir(simtest.Identity{Cluster: w.Cluster, Node: w.Nodes["N2"].ID, Volume: w.Units["U3"].Volume, Root: simtest.NewIdentity(byte(w.Units["U3"].Volume[0])).Root})
	h.inject("N2", "U3", dir+"/s90000000000000000001.hfsn", refreshed(frame, 10, 9))  // minor no kind defines
	h.inject("N2", "U3", dir+"/s90000000000000000002.hfsn", refreshed(frame, 10, 1))  // kind 1 labelled 3.1
	h.inject("N2", "U3", dir+"/s90000000000000000003.hfsn", refreshed(frame, 12, 19)) // kind 19 labelled 3.0
	h.inject("N0", "U1", "journal/format.json", []byte(`{"magic":"HOMELABFS-STORE","maj`))
	h.rebase()
	mustNil(t, w.Upgrade("N0", n3Caps)) // so only the injected bytes keep units closed
	mustClosed(t, w.OpenUnit("N1", "U1"), "U1 with a 2.0 marker on N1")
	mustClosed(t, w.OpenUnit("N2", "U3"), "U3 with mislabelled frames on N2")
	mustClosed(t, w.OpenUnit("N0", "U1"), "U1 with a truncated marker on N0")
	if got := records(w, "N1", simtest.KindUnsupported); len(got) != 1 || got[0].Path != "U1/data/format.json" || got[0].Major != 2 {
		t.Fatalf("N1 records %+v", got)
	}
	if got := records(w, "N2", simtest.KindUnsupported); len(got) != 3 {
		t.Fatalf("N2 records %+v", got)
	}
	if got := records(w, "N0", simtest.KindCorrupt); len(got) != 1 || got[0].Path != "U1/journal/format.json" {
		t.Fatalf("N0 records %+v", got)
	}
	h.check("disk versions")
	// HFSNCAP with a feature bit that no family defines: the side that reads it classifies it.
	// It is the highest bit, because the low ones are given out one by one (15 was unknown until
	// r15 defined bit 3), and a bit that is known is a mismatch and not unknown.
	const rogue = 1<<63 | 3
	_, err := w.DialWith("N1", "N2", normal, simtest.Hello{Dialer: hfsncap(rogue)})
	if !errors.Is(err, simtest.ErrNoSession) || len(records(w, "N1", simtest.KindRefused)) != 1 {
		t.Fatalf("rogue dialer: %v", err)
	}
	_, err = w.DialWith("N1", "N2", normal, simtest.Hello{Acceptor: hfsncap(rogue)})
	if !errors.Is(err, simtest.ErrNoSession) {
		t.Fatalf("rogue acceptor: %v", err)
	}
	for _, node := range []string{"N1", "N2"} {
		var hello []simtest.Record
		for _, r := range records(w, node, simtest.KindUnsupported) {
			if r.Surface == "HELLO" {
				hello = append(hello, r)
			}
		}
		if len(hello) != 1 || hello[0].Family != normal || !strings.Contains(hello[0].Detail, "unknown feature") {
			t.Fatalf("%s HELLO records %+v", node, hello)
		}
	}
	if len(w.Sessions) != 0 {
		t.Fatalf("refused HELLOs left sessions %+v", w.Sessions)
	}
	h.check("HFSNCAP with an unknown feature")
}
