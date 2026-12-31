package record

import "unicode"

// What C3 of a takeover has to find at two nodes, whichever of them has the controller (docs/spec/Takeover/11-broker-process.md,
// "The join record at the nodes"; task ad5, T12): the join record of each launch, and the floor of each guest. Only a takeover
// session carries it. No attempt is named: a launch joins before there is one, and what comes proves itself or is about the
// launch that brings it.

// MaxFenceBytes is the most of FenceAsk.Bytes and FenceSaid.Bytes.
const MaxFenceBytes = 512 << 10

// What a FenceAsk wants. The first two and the last are about the authority of the header.
const (
	FenceJoin      uint8 = iota + 1 // keep this join record of the launch that asks
	FenceJoins                      // the join records that the node has
	FenceFloor                      // the floor of the guest VM
	FenceKeepFloor                  // keep what the broker signed about the guest VM
	FenceEnded                      // the join records of the launches of the node that ended before the one that answers, in the same launch of its guest
)

// FenceAsk is kind 56, node to node. Ask is as in StepAsk.
type FenceAsk struct {
	Ask   UUID
	What  uint8 `wire:"enum=1:5"`
	VM    *UUID
	Bytes []byte `wire:"max=524288"`
}

// Gives reports whether the ask brings bytes to the node.
func (a FenceAsk) Gives() bool { return a.What == FenceJoin || a.What == FenceKeepFloor }

// FenceSaid is kind 57, the answer. By is the launch that answers.
type FenceSaid struct {
	Ask    UUID
	State  uint8 `wire:"enum=1:6"`
	By     Launch
	Bytes  []byte `wire:"max=524288"`
	Detail string `wire:"max=128"`
}

// The states of a FenceSaid.
const (
	FenceTold     uint8 = iota + 1 // Bytes is what was asked for, or what came is synced
	FenceRefused                   // the asker is no node of the authority here: that is all it is told
	FenceNotSaid                   // the node cannot say it or do it, for the reason in Detail
	FenceLost                      // the node had a floor of this guest, and cannot read it (participant.ErrFloorLost)
	FenceNever                     // the node never had one, which is a lost floor too unless a person says that the guest is new
	FenceConflict                  // what came contradicts what the node has
)

func validateFenceAsk(v FenceAsk) error {
	switch floor := v.What == FenceFloor || v.What == FenceKeepFloor; {
	case floor != (v.VM != nil) || floor && *v.VM == UUID{}:
		return failure("FenceAsk.VM: not of what is asked")
	case v.Gives() != (len(v.Bytes) > 0):
		return failure("FenceAsk.Bytes: not of what is asked")
	}
	return nil
}

func validateFenceSaid(v FenceSaid) error {
	for _, r := range v.Detail {
		if unicode.IsControl(r) || r > unicode.MaxASCII {
			return failure("FenceSaid.Detail: not plain text")
		}
	}
	switch {
	case v.State != FenceTold && len(v.Bytes) > 0:
		return failure("FenceSaid.Bytes: of a node that told nothing")
	case v.Detail != "" && (v.State == FenceTold || v.State == FenceRefused):
		return failure("FenceSaid.Detail: not of this state")
	}
	return nil
}

// CheckFence checks an answer against the exact ask that it answers: on the same session, in the other direction, under the same
// header, and of the launch that sends it.
func CheckFence(ask, answer NormalControl) (FenceSaid, error) {
	q, ok := ask.Payload.(FenceAsk)
	a, also := answer.Payload.(FenceSaid)
	h, r := ask.Header, answer.Header
	bad := func(what string) (FenceSaid, error) { return FenceSaid{}, failure("takeover fence: " + what) }
	switch {
	case !ok || !also:
		return bad("not an ask and its answer")
	case r != ControlHeader{Authority: h.Authority, Closure: h.Closure, Session: h.Session, Sender: h.Receiver, Receiver: h.Sender}:
		return bad("ControlHeader differs")
	case a.Ask != q.Ask:
		return bad("FenceSaid.Ask differs")
	case a.By != r.Sender:
		return bad("FenceSaid.By is not the launch that answers")
	case q.Gives() && len(a.Bytes) > 0:
		return bad("FenceSaid.Bytes: nothing was asked for")
	}
	return a, nil
}
