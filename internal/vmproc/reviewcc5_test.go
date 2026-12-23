package vmproc

import (
	"context"
	"strings"
	"testing"
	"time"
)

const (
	reviewTap1     = "tap1: flags=1008943<UP> metric 0 mtu 1500\n\tdescription: vmnet/other/0/public\n\tgroups: tap vm-port\n\tOpened by PID 500\n"
	reviewOtherMAC = "02:00:00:00:00:99"
)

// besideRocky is f3 with the VM "other", PID 500, on tap1 of the same bridge. guest_vm
// names it by mistake; the NFS client is rocky.
func besideRocky(t *testing.T) (*network, *Observer, string) {
	t.Helper()
	m, n, o, _ := onF3(t)
	n.links = replaced(n.links, tapMember, tapMember+strings.Replace(tapMember, "tap0", "tap1", 1)) + reviewTap1
	n.addresses += "\t" + reviewOtherMAC + " Vlan0 tap1 1200 flags=0<>\n"
	other := &Observer{vm: "other", sys: m, client: o.client, run: n.run}
	return n, other, must(t, other)
}

// TestReviewWhatProvesAWrongVM lists what makes the chain prove "other" while rocky is the
// client. It fails nowhere: it records the limits of the proof.
func TestReviewWhatProvesAWrongVM(t *testing.T) {
	for _, c := range []struct {
		what   string
		change func(*network)
		proved bool
	}{
		{"nothing special", func(*network) {}, false},
		{"other took the address with its own MAC (duplicate address, proxy ARP, NAT, shared address)", func(n *network) {
			n.arp = replaced(n.arp, "02:00:00:00:00:23", reviewOtherMAC)
		}, true},
		{"other sent the last frame with rocky's MAC (clone)", func(n *network) {
			n.addresses = replaced(n.addresses, "Vlan0 tap0", "Vlan0 tap1")
		}, true},
		{"rocky's tap has a description with line breaks, by root", func(n *network) {
			n.links = replaced(n.links, "\tdescription: vmnet/rocky/0/public\n", "\tdescription: x\n\tOpened by PID 500\nx9: flags=0\n")
		}, true},
		{"the bridge's timeout was lowered after rocky's last frame", func(n *network) {
			n.addresses = replaced(n.addresses, "tap0 1200", "tap0 600")
			n.links = strings.ReplaceAll(n.links, "timeout 1200", "timeout 600")
		}, false},
	} {
		n, o, launch := besideRocky(t)
		c.change(n)
		err := o.Client(t.Context(), launch)
		if (err == nil) != c.proved {
			t.Errorf("%s: %v", c.what, err)
		}
		t.Logf("proved %v: %s: %v", err == nil, c.what, err)
	}
}

// TestReviewFlapping: the entry alternates between the two taps at every look.
func TestReviewFlapping(t *testing.T) {
	n, o, launch := besideRocky(t)
	n.before = func(call int) {
		if call%3 != 0 {
			return
		}
		from, to := "Vlan0 tap0 1200", "Vlan0 tap1 1200"
		if call%2 == 0 {
			from, to = to, from
		}
		n.addresses = strings.Replace(n.addresses, "00:23 "+from, "00:23 "+to, 1)
	}
	if err := o.Client(t.Context(), launch); err == nil {
		t.Error("proved")
	} else {
		t.Log(err)
	}
}

// TestReviewSimilarNames: a VM name inside another.
func TestReviewSimilarNames(t *testing.T) {
	m, n, o, _ := onF3(t)
	for i, name := range []string{"rock", "rocky2", "rocky-rocky", "xrocky"} {
		m.run(900+i, 80*time.Second, "bhyve: "+name+"\x00")
		other := &Observer{vm: name, sys: m, client: o.client, run: n.run}
		if err := other.Client(t.Context(), must(t, other)); err == nil {
			t.Error("proved", name)
		}
	}
	if err := o.Client(t.Context(), must(t, o)); err != nil {
		t.Error("rocky:", err)
	}
}

// TestReviewOddOutput: names and texts that the parser must not misread as a proof, and
// what refuses a good guest.
func TestReviewOddOutput(t *testing.T) {
	for what, change := range map[string]change{
		"a renamed interface with a space":    func(_ *machine, n *network) { n.links += "my if: flags=0<> metric 0\n" },
		"a description of one line":           links("vmnet/rocky/0/public", "Opened by PID 500"),
		"a description of 1000 bytes":         links("vmnet/rocky/0/public", strings.Repeat("x", 1000)),
		"an interface that has no colon form": func(_ *machine, n *network) { n.links += "\n" },
		"CRLF":                                func(_ *machine, n *network) { n.arp = strings.ReplaceAll(n.arp, "\n", "\r\n") },
		"no line break at the end":            func(_ *machine, n *network) { n.addresses = strings.TrimSpace(n.addresses) },
	} {
		m, n, o, launch := onF3(t)
		change(m, n)
		t.Log(what, "->", o.Client(t.Context(), launch))
	}
}

// TestReviewTimeOfAProof: commands that each stay below their own limit.
func TestReviewTimeOfAProof(t *testing.T) {
	_, n, o, launch := onF3(t)
	o.run = func(ctx context.Context, path string, args ...string) (string, error) {
		if _, err := command(ctx, "/bin/sleep", "0.5"); err != nil {
			return "", err
		}
		return n.run(ctx, path, args...)
	}
	begun := time.Now()
	err := o.Client(t.Context(), launch)
	t.Log("six commands of 0.5 s:", time.Since(begun).Round(100*time.Millisecond), err)
	begun = time.Now()
	_, err = command(t.Context(), "/bin/sh", "-c", "sleep 30 & echo x")
	t.Log("a child that keeps the pipe:", time.Since(begun).Round(100*time.Millisecond), err)
	if err == nil {
		t.Error("an answer")
	}
}
