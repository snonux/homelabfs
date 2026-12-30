package transport

import (
	"context"
	"encoding/binary"
	"testing"
)

// FINDING (gate): a healthy greeting at a node without its authority is still an event.
// FINDING (rubbish): twelve bytes of a header hide any claim and any rubbish at such a node.
func TestReviewO15UnreadyNode(t *testing.T) {
	good := normalConfig(t, 2, 7)
	for name, v := range map[string]struct {
		gate, rubbish bool
		want          int
	}{"healthy": {false, false, 0}, "healthy, version gate": {true, false, 0}, "rubbish behind the header": {false, true, 1}} {
		t.Run(name, func(t *testing.T) {
			network := newMemNet()
			cfg := secConfig(t, network, 3, n3v6)
			var ev events
			cfg.Normal, cfg.Authorizer, cfg.VersionGate, cfg.SecurityEvents = true, &refusingNegotiator{}, v.gate, ev.hook
			b := endpoint(t, cfg)
			if v.rubbish {
				addr, _ := b.Address()
				c, err := network.raw(context.Background(), n2v6, addr)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = c.Close() }()
				x := make([]byte, HeaderSize+40)
				for i := range x {
					x[i] = 0xee
				}
				binary.BigEndian.PutUint32(x, uint32(len(x)))
				copy(x[4:], "HFST")
				binary.BigEndian.PutUint16(x[8:], 3)
				_ = writeAll(c, x)
			} else {
				a := secConfig(t, network, 2, n2v6)
				a.Normal, a.Authorizer = true, good.Authorizer
				a.VersionGate = v.gate
				if c, err := dialTo(endpoint(t, a), b); err == nil {
					_ = c.Close()
					t.Fatal("a session")
				}
			}
			waitEvents(t, &ev, v.want)
		})
	}
}
