package simtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	takeover "git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// The steps D3, D4, C1 and C2 of a close round (slice T5), run by the code that
// a daemon will run. Harness glue: requests reach the node by a call, and the
// node's own stream is ownFrames, because the fence world appends no frames.

// ownFrames stands for the node's own stream: nothing pending, one last frame.
type ownFrames struct{ last record.NormalRef }

func (o ownFrames) MaxPending() int { return 0 }

func (o ownFrames) Preserve(context.Context) ([]record.NormalRef, takeover.RAM, error) {
	return nil, takeover.RAMEmpty, nil
}

func (o ownFrames) Last(context.Context) (*record.NormalRef, takeover.LastState, error) {
	return &o.last, takeover.HasLast, nil
}

// closeRights asks node n for the four steps, each twice: before and after a
// power cut of its control root, with a new start of the node before every
// question. Both answers must be the same bytes. The rights that C2 closed go
// to the Closer; without an answer they are UNKNOWN.
func (fw *FenceWorld) closeRights(n Node) {
	preds := []record.NormalAuthority{fw.Authority}
	if fw.joined && !fw.halfJoin {
		preds = append(preds, fw.authB)
	}
	slices.SortFunc(preds, func(a, b record.NormalAuthority) int {
		x, y := fw.hashOf(a), fw.hashOf(b)
		return bytes.Compare(x[:], y[:])
	})
	for _, step := range []uint16{takeover.StepGate, takeover.StepPreserve, takeover.StepPromise, takeover.StepRights} {
		r := takeover.Request{Cluster: fw.Authority.Cluster, To: fw.Launch(n), Trigger: transition.TriggerSequencer,
			Key: transition.Key{Attempt: fw.P2.Transition, Code: step, Instance: fw.machines[n].id}}
		for _, a := range preds {
			c := takeover.Close{Predecessor: fw.hashOf(a)}
			if step == takeover.StepPromise || step == takeover.StepRights {
				_, p := fw.resolve(c.Predecessor)
				var err error
				if c.Promise, err = record.EncodeTransitionPromise(p); err != nil {
					fw.fatal("promise: %v", err)
				}
			}
			r.Closes = append(r.Closes, c)
		}
		first, err := fw.askNode(n, preds, r)
		if err != nil {
			fw.rightsUnknown(n, err)
			return
		}
		fw.roots[n].Crash()
		again, err := fw.askNode(n, preds, r)
		if err != nil || again.By != first.By || !bytes.Equal(first.Answer, again.Answer) {
			fw.fatal("%s, step %d: another answer after a power cut: %v", n, step, err)
		}
		a, handedOn, err := takeover.ReadResponse(r, again)
		if err != nil || handedOn {
			fw.fatal("%s, step %d: %v", n, step, err)
		}
		for _, res := range a.Results {
			if res.Outcome != takeover.Done {
				fw.fatal("%s, step %d refused: %+v", n, step, res)
			}
		}
		for _, reply := range a.Replies() {
			if fw.Closer.State(reply.Domain) == 0 {
				continue // a right that this trace leaves out of its inventory
			}
			if err := fw.Closer.Reply(fw.Ctx, reply); err != nil {
				fw.fatal("reply %s: %v", reply.Domain, err)
			}
		}
	}
}

func (fw *FenceWorld) rightsUnknown(n Node, cause error) {
	for _, d := range fw.domainsOf(n) {
		if d.Kind != fence.View {
			_ = fw.Closer.Unknown(d.Key, cause.Error())
		}
	}
}

// askNode starts n's side of the steps from its control root, asks it once and
// ends it.
func (fw *FenceWorld) askNode(n Node, preds []record.NormalAuthority, r takeover.Request) (takeover.Response, error) {
	self := fw.Launch(n)
	store, err := takeover.OpenStore(fw.Ctx, fw.roots[n], fw.Authority.Cluster, self.Node)
	if err != nil {
		fw.fatal("answers of %s: %v", n, err)
	}
	defer func() { _ = store.Close() }()
	last := record.NormalRef{Stream: fw.Stream(n), Sequence: 1, Creator: self, Kind: record.NormalCloseKind, SHA256: sha256.Sum256([]byte("simtest last frame"))}
	cfg := takeover.Config{Self: self, Store: store, Promises: fw.Stores[n], Revision: func() uint64 { return fw.Authority.RegistryRevision }}
	for _, a := range preds {
		kinds := []fence.Kind{fence.OriginChoice}
		if a.Sequencer == self {
			kinds = append(kinds, fence.SequencerGate)
		}
		if a.OwnerPartner == self {
			kinds = append(kinds, fence.PartnerMemory)
		}
		c := takeover.Closure{Authority: a, Ledger: ownFrames{last}}
		for _, k := range kinds {
			c.Rights = append(c.Rights, fw.participant(n, fence.Domain{Key: fence.Key{Kind: k, Launch: self, Predecessor: fw.hashOf(a)}}, a))
		}
		cfg.Closures = append(cfg.Closures, c)
	}
	door, err := takeover.NewDoor(func() error { return nil }) // this world has no emergency
	if err == nil {
		err = door.Open(cfg, func() error { return nil }) // nor an authority to install
	}
	if err != nil {
		fw.fatal("steps of %s: %v", n, err)
	}
	return door.Ask(fw.Ctx, r)
}
