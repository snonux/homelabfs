package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsfront"
)

// refuseSet answers IO on every configured port without opening the CSI file.
type refuseSet struct {
	servers []*nfsfront.Server
	auths   []*nfsfront.Authority
	done    []chan error
	fail    chan error
}

func (r *refuseSet) listen(n *nfsSettings, volume fsapi.UUID, addr netip.AddrPort) error {
	auth := nfsfront.NewAuthority()
	server, err := newNFSFront(nfsfront.Config{Enabled: true, Service: refusedVolume{}, FinalRefusal: refusedVolume{}, Volume: volume, Root: fsapi.ObjectID{Home: volume, Allocation: volume}, IOBytes: 1 << 20,
		Clients: []netip.Addr{n.client}, AllowUnreservedPorts: n.unreservedPorts, MaxConnections: n.maxConnections, Authority: auth})
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", addr.String())
	if err != nil {
		_ = server.Close()
		return err
	}
	done := make(chan error, 1)
	r.servers = append(r.servers, server)
	r.auths = append(r.auths, auth)
	r.done = append(r.done, done)
	go func() {
		err := server.Serve(ln)
		done <- err
		if err != nil {
			r.fail <- fmt.Errorf("NFS listener: %w", err)
		}
	}()
	return nil
}

func (r *refuseSet) close() error {
	var err error
	for i, server := range r.servers {
		err = errors.Join(err, server.Close(), <-r.done[i], r.auths[i].Revoke(context.Background()))
	}
	return err
}
