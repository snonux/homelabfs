package vmproc

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Tests from the review of task cc5, round 1, and of what it asked for.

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
	n.names = append(n.names, "tap1")
	n.addresses += "\t" + reviewOtherMAC + " Vlan0 tap1 1200 flags=0<>\n"
	other := &Observer{vm: "other", sys: m, client: o.client, run: n.run, interfaces: n.interfaces}
	return n, other, must(t, other)
}

// TestReviewWhatProvesAWrongVM: what makes the chain prove "other" while rocky is the
// client. The two that are proved are the limits that docs/spec/CSI-records.md names.
func TestReviewWhatProvesAWrongVM(t *testing.T) {
	const description = "\tdescription: vmnet/rocky/0/public\n"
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
		{"a description that ends in a made-up interface", func(n *network) {
			n.links = replaced(n.links, description, "\tdescription: x\n\tOpened by PID 500\nx9: flags=0\n")
		}, false},
		{"a description that ends in a real interface", func(n *network) {
			n.links = replaced(n.links, description, "\tdescription: x\n\tOpened by PID 500\nre0: flags=0\n")
		}, false},
		{"a description with a PID alone", func(n *network) {
			n.links = replaced(n.links, description, "\tdescription: x\n\tOpened by PID 500\n")
		}, false},
		{"the bridge's timeout was lowered after rocky's last frame", func(n *network) {
			n.addresses = replaced(n.addresses, "tap0 1200", "tap0 600")
			n.links = strings.ReplaceAll(n.links, "timeout 1200", "timeout 600")
		}, false},
	} {
		n, o, launch := besideRocky(t)
		c.change(n)
		if err := o.Client(t.Context(), launch); (err == nil) != c.proved {
			t.Errorf("%s: %v", c.what, err)
		}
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
	}
}

// TestReviewSimilarNames: a VM name inside another.
func TestReviewSimilarNames(t *testing.T) {
	m, n, o, _ := onF3(t)
	for i, name := range []string{"rock", "rocky2", "rocky-rocky", "xrocky"} {
		m.run(900+i, 80*time.Second, "bhyve: "+name+"\x00")
		other := &Observer{vm: name, sys: m, client: o.client, run: n.run, interfaces: n.interfaces}
		if err := other.Client(t.Context(), must(t, other)); err == nil {
			t.Error("proved", name)
		}
	}
	if err := o.Client(t.Context(), must(t, o)); err != nil {
		t.Error("rocky:", err)
	}
}

// TestReviewOddOutput: names and texts that the parser must not misread, and what refuses
// a good guest.
func TestReviewOddOutput(t *testing.T) {
	for _, c := range []struct {
		what   string
		change change
		proved bool
	}{
		{"a renamed interface with a space", func(_ *machine, n *network) { n.links += "my if: flags=0<> metric 0\n" }, false},
		{"an empty line", func(_ *machine, n *network) { n.links += "\n" }, false},
		{"an interface that ifconfig does not list", func(_ *machine, n *network) { n.names = append(n.names, "tap9") }, false},
		{"a description of one line", links("vmnet/rocky/0/public", "Opened by PID 500"), true},
		{"a description of 1000 bytes", links("vmnet/rocky/0/public", strings.Repeat("x", 1000)), true},
		{"CRLF", func(_ *machine, n *network) { n.arp = strings.ReplaceAll(n.arp, "\n", "\r\n") }, true},
		{"no line break at the end", func(_ *machine, n *network) { n.addresses = strings.TrimSpace(n.addresses) }, true},
	} {
		m, n, o, launch := onF3(t)
		c.change(m, n)
		if err := o.Client(t.Context(), launch); (err == nil) != c.proved {
			t.Errorf("%s: %v", c.what, err)
		}
	}
}

// TestReviewTimeOfAProof: commands that each stay below their own limit do not add up.
func TestReviewTimeOfAProof(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, n, o, launch := onF3(t)
		o.run = func(ctx context.Context, path string, args ...string) (string, error) {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(2 * time.Second):
				return n.run(ctx, path, args...)
			}
		}
		begun := time.Now()
		if err := o.Client(t.Context(), launch); !errors.Is(err, ErrNotClient) || !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
		if took := time.Since(begun); took != proofTime {
			t.Error("took", took)
		}
	})
}

// TestHangingLook: what does not end after its kill is given up. A few of them do not stop
// the next look; many do, until one ends.
func TestHangingLook(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		look := func() error {
			ctx, cancel := context.WithTimeout(t.Context(), commandTime)
			defer cancel()
			_, err := patient(ctx, func() (string, error) { <-release; return "late", nil })
			return err
		}
		quick := func() error {
			_, err := patient(t.Context(), func() (string, error) { return "", nil })
			return err
		}
		for range maxHanging {
			if err := quick(); err != nil {
				t.Fatal("before the bound:", err)
			}
			begun := time.Now()
			if err := look(); !errors.Is(err, context.DeadlineExceeded) || time.Since(begun) != commandTime+killTime {
				t.Fatal(time.Since(begun), err)
			}
		}
		if err := quick(); err == nil || !strings.Contains(err.Error(), "still hang") {
			t.Fatal("beyond the bound:", err)
		}
		close(release)
		synctest.Wait()
		if err := quick(); err != nil {
			t.Fatal("after they ended:", err)
		}
	})
}

// TestSameRefusalSameText: a count of seconds is not a new reason.
func TestSameRefusalSameText(t *testing.T) {
	for what, look := range map[string]func(seconds string) change{
		"silent": func(s string) change { return addresses("tap0 1200", "tap0 "+s) },
		"tagged": func(s string) change { return addresses("Vlan0 tap0 1200", "Vlan7 tap0 "+s) },
		"odd":    func(s string) change { return addresses("tap0 1200 flags=0<>", "tap0 "+s+" flags") },
		"proxy":  func(s string) change { return arp("1197 seconds", s+" seconds published") },
	} {
		var texts []string
		for _, seconds := range []string{"1100", "987"} {
			m, n, o, launch := onF3(t)
			look(seconds)(m, n)
			err := o.Client(t.Context(), launch)
			if err == nil {
				t.Fatal("proved:", what)
			}
			texts = append(texts, err.Error())
		}
		if len(slices.Compact(texts)) != 1 {
			t.Errorf("%s: %q", what, texts)
		}
	}
}

// TestInterfaceNames: the kernel's own list, on the system that the test runs on.
func TestInterfaceNames(t *testing.T) {
	names, err := interfaceNames(t.Context())
	if err != nil || len(names) == 0 || !slices.ContainsFunc(names, func(s string) bool { return strings.HasPrefix(s, "lo") }) {
		t.Fatal(names, err)
	}
}
