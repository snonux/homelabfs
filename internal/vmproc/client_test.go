package vmproc

import (
	"context"
	_ "embed"
	"errors"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// f3Links is the real output of "ifconfig -a" on f3 (FreeBSD 15.1-RELEASE-p2), recorded
// on 2026-12-23 before window NFS7 r8, with made-up addresses. One VM runs: rocky, PID
// 6387, on tap0.
//
//go:embed testdata/f3-ifconfig-a.txt
var f3Links string

const f3Recording = "../../docs/lab/results/20261223-nfs7-r8/W0-preflight/f3.txt"

// The lines of the ARP table and of the bridge's address table have the form and the
// numbers that f3 printed on 2026-12-23, with made-up addresses: a silent station at 384,
// and the guest right after it sent a frame.
const (
	guestARP = "? (192.0.2.123) at 02:00:00:00:00:23 on vm-public expires in 1197 seconds [bridge]\n"
	f3ARP    = "? (192.0.2.1) at 02:00:00:00:00:11 on vm-public expires in 1100 seconds [bridge]\n" +
		guestARP +
		"? (192.0.2.50) at (incomplete) on vm-public expired [bridge]\n" +
		"? (192.0.2.133) at 02:00:00:00:00:02 on vm-public permanent [bridge]\n"
	guestAddress = "\t02:00:00:00:00:23 Vlan0 tap0 1200 flags=0<>\n"
	f3Addresses  = "\t02:00:00:00:00:11 Vlan0 re0 384 flags=0<>\n" + guestAddress
)

// network answers the three commands, and no other.
type network struct {
	arp, links, addresses string
	fail                  string // the command that fails
	calls                 int
	before                func(call int)
	names                 []string // the interfaces that the kernel has
}

func (n *network) interfaces(context.Context) ([]string, error) { return n.names, nil }

func (n *network) run(_ context.Context, path string, args ...string) (string, error) {
	n.calls++
	if n.before != nil {
		n.before(n.calls)
	}
	command := path + " " + strings.Join(args, " ")
	if n.fail != "" && strings.HasSuffix(command, n.fail) {
		return "", errors.New("failed")
	}
	switch command {
	case "/usr/sbin/arp -n -a":
		return n.arp, nil
	case "/sbin/ifconfig -n -a":
		return n.links, nil
	case "/sbin/ifconfig -n vm-public addr":
		return n.addresses, nil
	}
	return "", errors.New("unexpected command: " + command)
}

// onF3 is f3 as recorded, with the launch of rocky.
func onF3(t *testing.T) (*machine, *network, *Observer, string) {
	t.Helper()
	m, o := newMachine()
	m.end(700)
	m.run(6387, 70*time.Second, "bhyve: rocky\x00")
	n := &network{arp: f3ARP, links: f3Links, addresses: f3Addresses, names: []string{"re0", "lo0", "vm-public", "pflog0", "vm-hfslab", "wg0", "tap0"}}
	o.client, o.run, o.interfaces = testClient, n.run, n.interfaces
	return m, n, o, must(t, o)
}

var anyAddress = regexp.MustCompile(`[0-9a-f]*(?::[0-9a-f]*){2,}|[0-9]+(?:\.[0-9]+){3}`)

// TestFixtureIsTheRecording: but for the addresses, the fixture is the lab's record, byte
// for byte.
func TestFixtureIsTheRecording(t *testing.T) {
	masked := func(s string) string { return anyAddress.ReplaceAllString(s, "ADDRESS") }
	raw, err := os.ReadFile(f3Recording)
	if err != nil {
		t.Skip("no checkout:", err)
	}
	_, rest, _ := strings.Cut(string(raw), "\n== ifconfig\n")
	if got, _, ok := strings.Cut(rest, "== routes\n"); !ok || masked(got) != masked(f3Links) {
		t.Fatal("the fixture differs from", f3Recording)
	}
}

// TestClientIsTheVM: the whole chain holds, by the recorded interfaces.
func TestClientIsTheVM(t *testing.T) {
	_, n, o, launch := onF3(t)
	if err := o.Client(t.Context(), launch); err != nil {
		t.Fatal(err)
	}
	if n.calls != 6 {
		t.Errorf("%d commands, want the chain twice", n.calls)
	}
	// The host's address can be on a member instead of the bridge.
	n.arp = strings.ReplaceAll(f3ARP, "on vm-public", "on re0")
	if err := o.Client(t.Context(), launch); err != nil {
		t.Error("address on a member:", err)
	}
	// Before FreeBSD 15 the table calls untagged frames Vlan1.
	n.addresses = strings.ReplaceAll(f3Addresses, "Vlan0", "Vlan1")
	if err := o.Client(t.Context(), launch); err != nil {
		t.Error("Vlan1:", err)
	}
}

var testClient = netip.MustParseAddr("192.0.2.123")

type change = func(*machine, *network)

func arp(old, text string) change {
	return func(_ *machine, n *network) { n.arp = replaced(n.arp, old, text) }
}

func links(old, text string) change {
	return func(_ *machine, n *network) { n.links = replaced(n.links, old, text) }
}

func addresses(old, text string) change {
	return func(_ *machine, n *network) { n.addresses = replaced(n.addresses, old, text) }
}

func replaced(s, old, text string) string {
	if !strings.Contains(s, old) {
		panic("not in the text: " + old)
	}
	return strings.Replace(s, old, text, 1)
}

const tapMember = "\tmember: tap0 flags=143<LEARNING,DISCOVER,AUTOEDGE,AUTOPTP>\n"

// TestDoubtIsNoProof: each link that is missing, old, ambiguous or another's refuses.
func TestDoubtIsNoProof(t *testing.T) {
	for what, change := range map[string]change{
		"arp fails":            func(_ *machine, n *network) { n.fail = "arp -n -a" },
		"ifconfig fails":       func(_ *machine, n *network) { n.fail = "ifconfig -n -a" },
		"address table fails":  func(_ *machine, n *network) { n.fail = " addr" },
		"no ARP table":         func(_ *machine, n *network) { n.arp = "" },
		"no ARP entry":         arp(guestARP, ""),
		"ARP incomplete":       arp(guestARP, "? (192.0.2.123) at (incomplete) on vm-public expired [bridge]\n"),
		"ARP expired":          arp("expires in 1197 seconds", "expired"),
		"ARP at its end":       arp("expires in 1197 seconds", "expires in 0 seconds"),
		"ARP set by hand":      arp("expires in 1197 seconds", "permanent"),
		"ARP by proxy":         arp("1197 seconds", "1197 seconds published"),
		"ARP twice":            arp(guestARP, guestARP+strings.Replace(guestARP, "vm-public", "vm-hfslab", 1)),
		"ARP twice, one odd":   arp(guestARP, guestARP+"? (192.0.2.123) at (incomplete) on re0 expired [ethernet]\n"),
		"ARP off the bridges":  arp("00:23 on vm-public", "00:23 on wg0"),
		"ARP on no interface":  arp("00:23 on vm-public", "00:23 on em9"),
		"ARP names the host":   arp("at 02:00:00:00:00:23", "at 02:00:00:00:00:02"),
		"no interfaces":        func(_ *machine, n *network) { n.links = "" },
		"interface twice":      func(_ *machine, n *network) { n.links += n.links[strings.Index(n.links, "tap0: "):] },
		"text before the list": func(_ *machine, n *network) { n.links = "\tOpened by PID 6387\n" + n.links },
		"odd line in the list": func(_ *machine, n *network) { n.links = "warning\n" + n.links },
		"not a member":         links(tapMember, ""),
		"on two bridges":       links("\tgroups: bridge vm-switch viid-abfbe@\n", tapMember+"\tgroups: bridge vm-switch viid-abfbe@\n"),
		"two bridges fit":      links("\tgroups: bridge vm-switch viid-abfbe@\n", "\tmember: vm-public flags=143<>\n\tgroups: bridge vm-switch viid-abfbe@\n"),
		"no timeout":           links("maxaddr 2000 timeout 1200", "maxaddr 2000"),
		"addresses never age":  links("timeout 1200", "timeout 0"),
		"nobody opened it":     links("\tOpened by PID 6387\n", ""),
		"opened twice":         links("\tOpened by PID 6387\n", "\tOpened by PID 6387\n\tOpened by PID 6387\n"),
		"opened by another":    links("Opened by PID 6387", "Opened by PID 500"),
		"opened by a helper":   links("Opened by PID 6387", "Opened by PID 6388"),
		"no addresses":         func(_ *machine, n *network) { n.addresses = "" },
		"address not there":    addresses(guestAddress, ""),
		"on the uplink":        addresses("Vlan0 tap0", "Vlan0 re0"),
		"address twice":        addresses(guestAddress, guestAddress+strings.Replace(guestAddress, "Vlan0", "Vlan7", 1)),
		"tagged":               addresses("00:23 Vlan0", "00:23 Vlan7"),
		"silent for 11 s":      addresses("tap0 1200", "tap0 1189"),
		"nearly forgotten":     addresses("tap0 1200", "tap0 3"),
		"from the future":      addresses("tap0 1200", "tap0 1201"),
		"set by hand":          addresses("tap0 1200 flags=0<>", "tap0 0 flags=1<STATIC>"),
		"sticky":               addresses("tap0 1200 flags=0<>", "tap0 1200 flags=2<STICKY>"),
		"odd line":             addresses(guestAddress, guestAddress+"\tmore\n"),
		"the VM ended":         func(m *machine, _ *network) { m.end(6387) },
		"a new run":            func(m *machine, _ *network) { m.run(6387, 99*time.Second, "bhyve: rocky\x00") },
		"two such VMs":         func(m *machine, _ *network) { m.run(800, 80*time.Second, "bhyve: rocky\x00") },
	} {
		m, n, o, launch := onF3(t)
		change(m, n)
		if err := o.Client(t.Context(), launch); err == nil {
			t.Error("proved although:", what)
		} else if !errors.Is(err, ErrNotClient) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// TestQuietGuest: the last frame may be ten seconds old, not more. A guest that was quiet
// for longer is refused, as on f3 (1186 and 1189), and its next frame makes it provable.
func TestQuietGuest(t *testing.T) {
	_, n, o, launch := onF3(t)
	for _, c := range []struct {
		left   string
		proved bool
	}{{"1200", true}, {"1190", true}, {"1189", false}, {"1186", false}, {"1200", true}} {
		n.addresses = strings.Replace(f3Addresses, "tap0 1200", "tap0 "+c.left, 1)
		if err := o.Client(t.Context(), launch); (err == nil) != c.proved || err != nil && !errors.Is(err, ErrNotClient) {
			t.Error(c.left, err)
		}
	}
}

// TestWrongVMIsNotTheClient is the mistake that this exists for: guest_vm names another
// VM, which runs on the same bridge.
func TestWrongVMIsNotTheClient(t *testing.T) {
	m, n, o, rocky := onF3(t)
	n.links = strings.Replace(n.links, tapMember, tapMember+strings.Replace(tapMember, "tap0", "tap1", 1), 1) +
		"tap1: flags=1008943<UP> metric 0 mtu 1500\n\tgroups: tap vm-port\n\tOpened by PID 500\n"
	n.names = append(n.names, "tap1")
	other := &Observer{vm: "other", sys: m, client: o.client, run: n.run, interfaces: n.interfaces}
	if err := other.Client(t.Context(), must(t, other)); !errors.Is(err, ErrNotClient) {
		t.Error("the other VM:", err)
	}
	if err := o.Client(t.Context(), rocky); err != nil {
		t.Error("the right one:", err)
	}
	for _, launch := range []string{must(t, other), "", "x"} {
		if err := o.Client(t.Context(), launch); !errors.Is(err, ErrNotClient) {
			t.Errorf("launch %q: %v", launch, err)
		}
	}
}

// TestChangeDuringTheLook: whatever changes between the first command and the last one
// refuses, also if each single answer is right.
func TestChangeDuringTheLook(t *testing.T) {
	for what, change := range map[string]change{
		"the address moves":   addresses("Vlan0 tap0", "Vlan0 re0"),
		"another tap":         func(_ *machine, n *network) { swapTap(n) },
		"the VM starts again": func(m *machine, _ *network) { m.run(6387, 99*time.Second, "bhyve: rocky\x00") },
	} {
		for at := 3; at <= 6; at++ {
			m, n, o, launch := onF3(t)
			n.before = func(call int) {
				if call == at {
					change(m, n)
				}
			}
			if err := o.Client(t.Context(), launch); !errors.Is(err, ErrNotClient) {
				t.Errorf("%s at command %d: %v", what, at, err)
			}
		}
	}
}

// swapTap moves the guest's address to a second tap of the same process.
func swapTap(n *network) {
	n.links = strings.ReplaceAll(n.links, "tap0", "tap3")
	n.addresses = strings.ReplaceAll(n.addresses, "tap0", "tap3")
	n.names = append(slices.Clone(n.names[:len(n.names)-1]), "tap3")
}

// TestNewNeedsIPv4: a client that ARP cannot find is refused before anything starts.
func TestNewNeedsIPv4(t *testing.T) {
	for _, client := range []netip.Addr{{}, netip.MustParseAddr("fd02::1"), netip.MustParseAddr("::ffff:10.0.0.1")} {
		if _, err := New("rocky", client); err == nil || errors.Is(err, ErrUnsupported) {
			t.Error(client, err)
		}
	}
}

// TestCommand: a command that fails, complains, talks too much or hangs is no answer.
func TestCommand(t *testing.T) {
	// The daemon's own environment does not reach it.
	t.Setenv("IFCONFIG_FORMAT", "ether:dash")
	if out, err := command(t.Context(), "/bin/sh", "-c", "echo $IFCONFIG_FORMAT $LC_ALL"); err != nil || out != "C\n" {
		t.Errorf("%q %v", out, err)
	}
	for _, script := range []string{"echo x; exit 1", "echo x; echo bad >&2", "while :; do echo 0123456789012345678901234567890123456789; done"} {
		if out, err := command(t.Context(), "/bin/sh", "-c", script); err == nil || out != "" {
			t.Errorf("%s: %d bytes, %v", script, len(out), err)
		}
	}
	// Too much output ends it at once, not only at the time limit.
	if _, err := command(t.Context(), "/bin/sh", "-c", "while :; do echo 0123456789012345678901234567890123456789; done"); errors.Is(err, context.DeadlineExceeded) || err == nil || strings.Contains(err.Error(), "killed") {
		t.Error("not bounded by size:", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := command(ctx, "/bin/sleep", "60"); err == nil {
		t.Error("a command that hangs")
	}
	if _, err := command(t.Context(), "/nonexistent/arp"); err == nil {
		t.Error("no such command")
	}
}
