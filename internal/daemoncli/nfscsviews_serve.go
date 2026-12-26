package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/csihost"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nfsfront"
)

// extraView is one extra whole-volume view of this daemon lifetime.
type extraView struct {
	file     csiView
	listen   netip.AddrPort
	auth     *nfsfront.Authority
	gate     *csihost.Gate
	server   *nfsfront.Server
	listener net.Listener
	done     chan error
}

func (d *csiServe) extraFronts() ([]nfsfront.Config, error) {
	addrs, err := d.h.file.extraListen(d.c)
	if err != nil {
		return nil, err
	}
	var fronts []nfsfront.Config
	for i, v := range d.h.file.Views {
		x := extraView{file: v, listen: addrs[i], auth: nfsfront.NewAuthority(), gate: &csihost.Gate{}}
		front := nfsFrontConfig(d.l.local, d.n, x.auth)
		front.Claim = x.gate
		front.View = nfsfront.View{ReadOnly: v.ReadOnly}
		d.extras = append(d.extras, x)
		fronts = append(fronts, front)
	}
	return fronts, nil
}

func (d *csiServe) bindServers(servers []*nfsfront.Server) {
	d.l.server = servers[0]
	for i := range d.extras {
		d.extras[i].server = servers[i+1]
	}
}

func (d *csiServe) peers(view string) []csihost.Peer {
	var peers []csihost.Peer
	for _, v := range d.h.file.views() {
		if v.View != view {
			peers = append(peers, csihost.Peer{Name: v.View, ReadOnly: v.ReadOnly})
		}
	}
	return peers
}

func (d *csiServe) viewBackend(view string, readOnly bool, gate *csihost.Gate, auth *nfsfront.Authority, server *nfsfront.Server, export netip.AddrPort) (*csihost.Backend, error) {
	h := d.h
	b := csihost.Config{Volume: csirecord.ID(d.info.Volume), View: view, ReadOnly: readOnly, Peers: d.peers(view), Worker: h.file.Worker, Closure: closureDigest(d.identity),
		Records: h.records, Claims: h.claims, Gate: gate, Authority: auth, Drop: server.DropReferences, Export: export, RootFileID: server.RootFileID(),
		Health: serviceHealth(d.l.local.service), Stop: h.stop, Launches: h.launches, Boots: h.boots, Retry: csiRetry, Log: d.logger}
	if d.tell != nil {
		b.Refusing = d.tell.no
	}
	return csihost.New(b)
}

func (d *csiServe) listenExtra() error {
	for i := range d.extras {
		x := &d.extras[i]
		ln, err := net.Listen("tcp", x.listen.String())
		if err != nil {
			return err
		}
		x.listener = ln
		x.done = make(chan error, 1)
		go func(x *extraView) {
			err := x.server.Serve(x.listener)
			x.done <- err
			if err != nil && d.extraDone != nil {
				d.extraDone <- err
			}
		}(x)
	}
	return nil
}

func (d *csiServe) closeExtras() error {
	var err error
	for i := range d.extras {
		x := &d.extras[i]
		if x.server != nil {
			err = errors.Join(err, x.server.Close())
			if x.done != nil {
				err = errors.Join(err, <-x.done)
			}
		}
		if x.auth != nil {
			if rerr := x.auth.Revoke(context.Background()); rerr != nil {
				err = errors.Join(err, fmt.Errorf("NFS cache domain not closed for view %s: %w", x.file.View, rerr))
			}
		}
	}
	return err
}

func (d *csiServe) extrasQuiesced() bool {
	for i := range d.extras {
		if d.extras[i].auth != nil && !d.extras[i].auth.Quiesced() {
			return false
		}
	}
	return true
}

// observe follows the one active domain, including while it drains. With
// no active domain it reports the primary, as for a single-view daemon.
func (d *csiServe) observe(ctx context.Context) (admin.NFS, error) {
	for i := range d.extras {
		x := &d.extras[i]
		if !x.auth.Quiesced() {
			n, err := nfsObservation(d.n, x.server, x.auth, d.l.local)(ctx)
			n.Listen = x.listen.String()
			n.DomainClosed = n.DomainClosed && d.l.auth.Quiesced() && d.extrasQuiesced()
			return n, err
		}
	}
	return nfsObservation(d.n, d.l.server, d.l.auth, d.l.local)(ctx)
}

func (d *csiServe) anyServing() bool {
	if d.l.serving() && d.gate.ClaimState() == nfsfront.ClaimCurrent {
		return true
	}
	for i := range d.extras {
		x := &d.extras[i]
		_, serving := x.auth.Serving()
		if serving && !x.auth.ListenerLost() && x.gate.ClaimState() == nfsfront.ClaimCurrent {
			return true
		}
	}
	return false
}
