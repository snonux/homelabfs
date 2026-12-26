package record

// BarrierRequest asks the sequencer for an all-origin cut. Scope identifies
// file, data, directory or volume sync in that order. All cover the closure.
type BarrierRequest struct {
	Operation UUID
	Origin    OriginStream
	Scope     uint8 `wire:"enum=1:4"`
}

// BarrierCut is the exact body the origin must sync before sending DURABLE.
type BarrierCut struct {
	Operation UUID
	Body      NormalBarrier
}

// BarrierDone names the synced and retained frame. Only an empty cut or
// a refusal has no frame. A refusal always has a nonzero fsapi code.
type BarrierDone struct {
	Operation UUID
	Barrier   *NormalRef
	Code      uint16 `wire:"max=20"`
}

// MatchesClientBarrier checks the cut sent by A or echoed in live DATA by
// a distinct O. This path starts from an empty baseline with no prior epochs.
// Historical kind 8 records retain their original format rules.
func (b NormalBarrier) MatchesClientBarrier(hash Hash, origin, sequencer Launch) bool {
	a := b.Authority
	got, err := NormalAuthorityHash(a)
	if err != nil || got != hash || a.Sequencer != sequencer || b.Recipient != sequencer ||
		b.Origin.Origin != origin.Node || origin.Node == sequencer.Node || !a.barrierStream(b.Origin) {
		return false
	}
	if b.Result.Code != 0 || b.Result.AcceptedBytes != 0 || len(b.Result.Objects)+len(b.Result.Data) != 0 ||
		len(b.Cuts) == 0 || len(b.Cuts) != len(a.Volumes) || len(b.Sources) == 0 {
		return false
	}
	cut := b.Cuts[0].Selected
	if cut.Slot.Authority != hash || cut.Slot.Sequencer != sequencer || !a.barrierStream(cut.Certificate.Stream) {
		return false
	}
	for i, v := range a.Volumes {
		if b.Cuts[i].Volume != v.Volume || b.Cuts[i].Selected != cut {
			return false
		}
	}
	for _, s := range b.Sources {
		if !a.barrierStream(s.Stream) || s.Holder != s.Last.Creator {
			return false
		}
	}
	return true
}

func (a NormalAuthority) barrierStream(s OriginStream) bool {
	if a.Cluster != s.Cluster || !contains(a.Admitted, s.Origin) {
		return false
	}
	for _, v := range a.Volumes {
		if v.Volume == s.Volume {
			return s.Configuration == v.Configuration && s.Generation == v.Generation && s.Epoch == v.Epoch
		}
	}
	return false
}
