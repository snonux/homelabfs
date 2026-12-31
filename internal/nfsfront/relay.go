package nfsfront

import (
	"context"
	"fmt"
	"net/netip"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// A relay front end owns the client's connections, their admission and its
// authority, and no volume: every NFS call that reads or changes something goes
// as a whole RPC record to another node's Server, which answers it (Relayed).
// So both ends have the same file handles, cookies and write verifier. Only
// the lab export of the distributed core uses it (daemoncli, labmount.go).

// relayHeader is the room for an RPC call's header and arguments beside its data.
const relayHeader = 1024

// Relayer hands one RPC call record to the serving node and returns its reply
// record. An empty reply means that there is none, and the client's connection
// ends. After an error the call may have run; the client gets IO, never a
// retry, so the Relayer must refuse every later call too (FinalRefusal).
type Relayer interface {
	Relay(ctx context.Context, record []byte) ([]byte, error)
}

func (c *Config) checkRelay() error {
	if c.Relay == nil {
		return nil
	}
	if c.Service != nil || c.ObjectMode || c.Authority == nil || c.FinalRefusal == nil || c.View != (View{}) || c.Claim != nil {
		return fmt.Errorf("nfsfront: %w: a relay needs explicit authority and refusal, the whole volume and no service", fsapi.Invalid)
	}
	return nil
}

// relay runs an admitted call at the serving node.
func (s *Server) relay(ctx context.Context, c *call) []byte {
	if len(c.record) > s.c.IOBytes+relayHeader {
		return refused(c, nfs3ErrInval)
	}
	if s.failedForGood() {
		return refused(c, nfs3ErrIO)
	}
	reply, err := s.c.Relay.Relay(ctx, c.record)
	if err != nil {
		return refused(c, nfs3ErrIO)
	}
	if len(reply) == 0 {
		return nil
	}
	return reply
}

// Relayed answers one RPC record that a relay front end of another node
// admitted, as if its client were connected here. nil means no reply: this
// server does not serve, or stopped to while the call ran. It keeps no answer
// for a retransmission, since it does not know which client asked: two clients
// of the relay may use one transaction ID for the same call. The relay front
// end knows them and answers the retransmission of a call that changes something
// itself, from its own duplicate request cache, which cannot be turned off.
// The service gets ctx with each command of the call.
func (s *Server) Relayed(ctx context.Context, record []byte) []byte {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed || s.c.Relay != nil || s.c.ObjectMode {
		return nil
	}
	reply, epoch, held, _ := s.answer(ctx, nil, netip.Addr{}, record)
	if held {
		defer s.auth.done()
		if !s.auth.current(epoch) {
			s.counters.dropped.Add(1)
			return nil
		}
	}
	return reply
}
