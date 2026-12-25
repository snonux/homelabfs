package normalnode

import (
	"context"
	"fmt"
	"io"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/memory"
)

// KeptPartners has B's order and both of its memory roles for each authority of this
// process (r15 slice 4d-4; docs/spec/Transactions/06-one-order-joining.md, item 5), as A
// keeps errSpent: they hold in RAM what no disk of B has. A second install of the same
// authority gets the same ones. None is ever dropped, for the next recovery seals them, and
// one that is made again is lost. The zero value is ready.
type KeptPartners struct {
	mu   sync.Mutex
	made origintxn.Partners
	kept map[record.Hash]*KeptPartner
}

// KeptPartner is B of one authority. Nothing in it belongs to an install, which ends before
// it does: the lock and the positions of its acceptances are its own, and what tells A is
// that of the newest install.
type KeptPartner struct {
	*origintxn.Partner
	authority record.Hash
	baseline  record.Hash
	lock      sync.Mutex    // the one lock of B's roles
	writes    partnerWrites // under lock

	mu   sync.Mutex // a leaf lock
	tell func()
}

// Locked runs step under the one lock of B's roles (orderwire.Config.Locked).
func (p *KeptPartner) Locked(_ context.Context, step func() error) error {
	p.lock.Lock()
	defer p.lock.Unlock()
	return step()
}

func (p *KeptPartner) tells(tell func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tell = tell
}

func (p *KeptPartner) lost(origintxn.OrderKnown) {
	p.mu.Lock()
	tell := p.tell
	p.mu.Unlock()
	tell()
}

// For returns the partner of cfg's authority, and builds it the first time
// (origintxn.Partners.New); then the authority and the baseline alone are looked at. Each
// call replaces tell, which has A told as soon as the word is taken back. It is called under
// the lock of the roles and must not wait (SessionCarrier.TellOrder).
//
// cfg brings no stream and no verifier, for they would end with the install that gave them:
// a fenced journal refuses, and a role of B that cannot answer leaves A's slot open.
func (k *KeptPartners) For(cfg memory.Config, random io.Reader, tell func()) (*KeptPartner, error) {
	if tell == nil || cfg.Stream != nil || cfg.Coverage != nil || cfg.Transfer != nil {
		return nil, fmt.Errorf("normalnode: B's roles outlive what an install gives them: %w", fsapi.Invalid)
	}
	hash, err := record.NormalAuthorityHash(cfg.Authority)
	if err != nil {
		return nil, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if p := k.kept[hash]; p != nil {
		if p.baseline != cfg.Baseline {
			return nil, fmt.Errorf("normalnode: B's roles for this authority began with another baseline: %w", origintxn.ErrRole)
		}
		p.tells(tell)
		return p, nil
	}
	p := &KeptPartner{authority: hash, baseline: cfg.Baseline, tell: tell}
	cfg.Stream = &acceptances{self: cfg.Self, journal: authorityID(hash, "write acceptances of B"), last: map[record.OriginStream]uint64{}}
	phases := authorityID(hash, "phase acceptances of B")
	streams := origintxn.NewStreams(cfg.Self, func(node, volume record.UUID) record.OriginStream {
		for _, v := range cfg.Authority.Volumes {
			if v.Volume == volume {
				return record.OriginStream{Cluster: cfg.Authority.Cluster, Volume: volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: node, Journal: phases}
			}
		}
		return record.OriginStream{} // no frame has it
	})
	if p.Partner, err = k.made.New(streams, cfg, random, p.lost); err != nil {
		return nil, err
	}
	if k.kept == nil {
		k.kept = map[record.Hash]*KeptPartner{}
	}
	k.kept[hash] = p
	return p, nil
}

// of is the partner of the authority with hash, or nil if this process has none.
func (k *KeptPartners) of(hash record.Hash) *KeptPartner {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.kept[hash]
}

// Seal ends B's roles under the authority with hash, for a recovery, and returns what the
// phase role kept of A's own work (origintxn.Partner.Seal). The ordinary role takes no new
// slot behind it (S1 of the review of 4d-4g part 1). ErrLost: this process has no such role, or
// lost what it held, and its launch counts as ended (RecoverInput.Gone).
func (k *KeptPartners) Seal(hash record.Hash) ([][]byte, error) {
	k.mu.Lock()
	p := k.kept[hash]
	k.mu.Unlock()
	if p == nil {
		return nil, origintxn.ErrLost
	}
	p.lock.Lock()
	defer p.lock.Unlock()
	return p.Seal()
}

// acceptances places those of B's ordinary memory role. They are in RAM, as all that B has
// as M, so their stream is no journal of B, whose origin writes that one.
type acceptances struct {
	self    record.Launch
	journal record.UUID
	last    map[record.OriginStream]uint64
}

func (a *acceptances) Next(history record.OriginStream, creator record.Launch) (record.OriginStream, uint64, error) {
	if creator != a.self {
		return record.OriginStream{}, 0, fmt.Errorf("normalnode: acceptance for a foreign creator: %w", fsapi.Invalid)
	}
	history.Origin, history.Journal = a.self.Node, a.journal
	a.last[history]++
	return history, a.last[history], nil
}
