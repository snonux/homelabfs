package transport

import (
	"errors"
	"net"
	"net/netip"

	"git.buetow.org/homelabfs/internal/secevent"
)

// refusedError marks the end of a handshake for what the other side sent or claimed. A
// connection that broke, a time that ran out and two sessions that crossed are none: they are
// ordinary, and would bury the others in the log.
type refusedError struct{ error }

func (e *refusedError) Unwrap() error { return e.error }

// errUnready ends the greeting of a node that has its authority at one that has none yet. In
// the first start of a cluster that is ordinary too, and no word about the other.
var errUnready = errors.New("no authority yet for a normal session")

func refused(err error) error { return &refusedError{err} }

// tellsOfHandshake emits the event of a handshake that ended with err, if it was a refusal. It
// names the node that has the address: who sent the claim is not known. The caller holds no lock.
func (e *Endpoint) tellsOfHandshake(err error, at netip.Addr, opened Direction) {
	_, claim := errors.AsType[*refusedError](err)
	_, frame := errors.AsType[*frameError](err)
	if !claim && !frame || errors.Is(err, errUnready) || errors.Is(err, net.ErrClosed) { // the last is this node's own end
		return
	}
	e.mu.Lock()
	owner, _ := e.cfg.Registry.AdmittedAt(at)
	hook := e.cfg.SecurityEvents
	e.mu.Unlock()
	hook.Emit(secevent.Event{Reason: secevent.TransportHandshakeRefused, Cluster: e.cfg.Identity.Cluster, Peer: owner, Source: secevent.SourceOf(at), Direction: uint8(opened)})
}
