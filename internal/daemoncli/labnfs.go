package daemoncli

// The NFS export of the distributed core for milestone M1: one uncached client
// that confirms every reply (docs/design/Core-client-io.md, "M1 for one
// disposable volume"). A and C have one export each; both lead to the single
// gate at C (normalnode.LabEndpoint). No daemon starts it yet.

import (
	"context"
	"net/netip"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsfront"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// labIOBytes is the largest READ or WRITE of the lab export: what one message
// between A and C carries of a WRITE.
const labIOBytes = 16 << 10

// labService gives the front end the endpoint as its filesystem, its observer
// and its reporter of a final refusal.
type labService struct{ endpoint *normalnode.LabEndpoint }

// Dispatch runs the command to its end before it returns. The front end has one
// connection with one call at a time, so nothing waits behind it.
func (s labService) Dispatch(ctx context.Context, r *fsapi.Request, q fsapi.Command) error {
	if err := r.Validate(); err != nil {
		return err
	}
	xid, ok := nfsfront.ObjectXID(ctx)
	if !ok {
		return fsapi.Unsupported
	}
	return r.Completion().Complete(s.endpoint.Call(ctx, xid, r.Credentials(), q))
}

func (s labService) Observed(ctx context.Context, xid uint32) error {
	return s.endpoint.Observed(ctx, xid)
}

// FinalRefusal is final once the endpoint has ended: a client that is told to
// wait (JUKEBOX) would wait for ever.
func (s labService) FinalRefusal() (fsapi.Errno, bool) { return fsapi.IO, s.endpoint.Failed() }

// newLabNFS returns the front end of this node's lab export for one client
// address. It fails on B, and on A and C before their first READY session.
func newLabNFS(client *normalnode.Client, from netip.Addr, unreserved bool, auth *nfsfront.Authority) (*nfsfront.Server, error) {
	endpoint, err := client.LabEndpoint()
	if err != nil {
		return nil, err
	}
	root, err := client.Root()
	if err != nil {
		return nil, err
	}
	s := labService{endpoint}
	return newNFSFront(nfsfront.Config{Enabled: true, ObjectMode: true, Service: s, ObjectObserver: s, FinalRefusal: s, Volume: root.Home, Root: root,
		IOBytes: labIOBytes, Clients: []netip.Addr{from}, AllowUnreservedPorts: unreserved, Authority: auth})
}
