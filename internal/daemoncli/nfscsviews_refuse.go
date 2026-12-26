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

// refuseSet is refuse-all on the extra view ports. The primary port stays
// runNFSRefuseAll's own listener.
type refuseSet struct {
	servers   []*nfsfront.Server
	auths     []*nfsfront.Authority
	listeners []net.Listener
	done      []chan error
	fail      chan error
}

func refuseExtraViews(c Config, n *nfsSettings, volume fsapi.UUID) (*refuseSet, error) {
	if c.NFSCSI == "" {
		return &refuseSet{}, nil
	}
	f, _, err := loadCSI(c)
	if err != nil || len(f.Views) == 0 {
		return &refuseSet{}, nil // a broken file still answers on nfs_listen
	}
	addrs, err := f.extraListen(c)
	if err != nil {
		return nil, err
	}
	r := &refuseSet{}
	for _, addr := range addrs {
		if err := r.listen(n, volume, addr); err != nil {
			return r, errors.Join(err, r.close())
		}
	}
	return r, nil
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
	r.listeners = append(r.listeners, ln)
	r.done = append(r.done, done)
	if r.fail == nil {
		r.fail = make(chan error, 8)
	}
	go func() {
		err := server.Serve(ln)
		done <- err
		if err != nil && r.fail != nil {
			r.fail <- fmt.Errorf("NFS listener: %w", err)
		}
	}()
	return nil
}

func (r *refuseSet) close() error {
	if r == nil {
		return nil
	}
	var err error
	for i, server := range r.servers {
		err = errors.Join(err, server.Close())
		if r.done[i] != nil {
			err = errors.Join(err, <-r.done[i])
		}
		err = errors.Join(err, r.auths[i].Revoke(context.Background()))
	}
	return err
}
