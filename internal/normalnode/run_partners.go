package normalnode

import (
	"fmt"
	"io"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/memory"
)

// KeptPartners has B's order and both of its memory roles for each authority of this
// process (r15 slice 4d-4; docs/spec/Transactions/06-one-order-joining.md, item 5), as A
// keeps errSpent: they hold in RAM what no disk of B has. A second install of the same
// authority gets the same ones. None is ever dropped, for the next recovery seals them, and
// one that is made again is lost. The zero value is ready. No daemon has one.
type KeptPartners struct {
	mu   sync.Mutex
	made origintxn.Partners
	kept map[record.Hash]keptPartner
}

type keptPartner struct {
	*origintxn.Partner
	baseline record.Hash
}

// For returns the partner of cfg's authority, and builds it the first time
// (origintxn.Partners.New). Later the arguments but the authority and the baseline are not
// used: the roles go on with the streams that they have, and tell must reach the carrier
// of the present install.
func (k *KeptPartners) For(streams *origintxn.Streams, cfg memory.Config, random io.Reader, tell func(origintxn.OrderKnown)) (*origintxn.Partner, error) {
	hash, err := record.NormalAuthorityHash(cfg.Authority)
	if err != nil {
		return nil, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if p, ok := k.kept[hash]; ok {
		if p.baseline != cfg.Baseline {
			return nil, fmt.Errorf("normalnode: B's roles for this authority began with another baseline: %w", origintxn.ErrRole)
		}
		return p.Partner, nil
	}
	p, err := k.made.New(streams, cfg, random, tell)
	if err != nil {
		return nil, err
	}
	if k.kept == nil {
		k.kept = map[record.Hash]keptPartner{}
	}
	k.kept[hash] = keptPartner{p, cfg.Baseline}
	return p, nil
}
