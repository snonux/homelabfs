package authz

import (
	"testing"

	"git.buetow.org/homelabfs/internal/transport"
)

// A mount beside transactions is a descriptor of its own: such a node has a session with its like alone, and the rules of both hold in it.
func TestTheFrontendBesideTheOneOrder(t *testing.T) {
	auth := authority()
	auth.Admitted = auth.Volumes[0].Replicas
	made := func(order, requests bool) *Authorizer {
		a, err := New(auth.Sequencer)
		if err != nil {
			t.Fatal(err)
		}
		a.AdmitClientBarriers()
		if order {
			a.AdmitOneOrder()
		} else if requests {
			a.AdmitTransactionRequests()
		}
		if err := a.AdmitLabFrontend(); (err != nil) != requests {
			t.Fatalf("requests alone %t: %v", requests, err)
		} else if err != nil {
			return nil
		}
		if err := a.Install(auth); err != nil {
			t.Fatal(err)
		}
		if err := a.ExpectIncarnation(nodeC); err != nil {
			t.Fatal(err)
		}
		return a
	}
	made(false, true) // transactions without the one order have no mount
	a := made(true, false)
	want, err := transport.EncodeNormalCapability(transport.NormalCapability{Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: transport.OrderFrontendFeatures})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := a.Advertise(); err != nil || string(got) != string(want) {
		t.Fatalf("%x, %v", got, err)
	}
	for _, features := range []uint64{3, 7, 15, transport.FrontendFeatures, transport.OrderFrontendFeatures} {
		raw, err := transport.EncodeNormalCapability(transport.NormalCapability{Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: features})
		if err != nil {
			t.Fatal(err)
		}
		same := features == transport.OrderFrontendFeatures
		if err := a.Negotiate(ident(nodeC), id(90), raw); (err == nil) != same {
			t.Errorf("features %d: %v", features, err)
		}
		if err := made(false, false).Negotiate(ident(nodeC), id(90), raw); (err == nil) != (features == transport.FrontendFeatures) {
			t.Errorf("features %d at a mount without transactions: %v", features, err)
		}
	}
	if b := a.sessions[id(90)]; b == nil || !b.order || !b.transactions || !b.frontend {
		t.Fatalf("%+v", b)
	}
}
