package record

import (
	"bytes"
	"errors"
	"slices"
)

// What the two nodes of a takeover choose behind the survey (L1 to M4; docs/spec/Takeover/19-the-successor.md, "The choice at
// both nodes"; task ad5, T11). Neither record is stored, and neither proves anything: each node finds everything on
// its own disk.

// ReportChoice is what the controller brings with ReportSelect, ReportRecover and ReportView. Both nodes get the same.
type ReportChoice struct {
	Look      UUID   // new for each time, so that no node answers with what its disk made earlier
	Survey    Hash   // the digest in the evidence of S5
	Base      uint64 // the last slot that the view does not repeat
	Successor NormalAuthority
	// Agreed is what both nodes said to ReportSelect. That ask has none, and the two others need one.
	Agreed *ReportChosen
}

// ReportChosen is what one node makes of a ReportChoice. Either it names no end and has every digest, or it has nothing but the
// end and why.
type ReportChosen struct {
	Through  uint64 // the last slot that was granted
	Cut      Hash   // of every slot, how it was decided
	Recovery Hash   // SHA-256 of the payload of the NormalRecovery
	History  Hash   // of the view: the files and answers
	Ledger   Hash   // and every ID and object
	// At is where this node has the recovery. The answer to ReportSelect and a ReportChoice have none.
	At *NormalRef
	// Ends is by what name the attempt ends, as the operator sees it. Damaged: two disks contradict each other, and nobody may
	// go on.
	Ends    string `wire:"max=128"`
	Damaged bool
	Why     string `wire:"max=512"`
}

// EncodeReportChoice gives the canonical bytes of c.
func EncodeReportChoice(c ReportChoice) ([]byte, error) {
	if err := c.check(); err != nil {
		return nil, err
	}
	return marshal(c)
}

// DecodeReportChoice takes exactly one.
func DecodeReportChoice(data []byte) (c ReportChoice, err error) {
	if err = unmarshal(data, &c, false); err == nil {
		err = c.check()
	}
	if err != nil {
		return ReportChoice{}, err
	}
	return c, nil
}

func (c ReportChoice) check() error {
	switch {
	case c.Look == UUID{} || c.Survey == Hash{}:
		return failure("ReportChoice: without the survey that it is of")
	case c.Agreed != nil && (c.Agreed.Ends != "" || c.Agreed.At != nil):
		return failure("ReportChoice.Agreed: not what two nodes can agree on")
	case c.Agreed != nil:
		return c.Agreed.check()
	}
	return nil
}

// EncodeReportChosen gives the canonical bytes of c.
func EncodeReportChosen(c ReportChosen) ([]byte, error) {
	if err := c.check(); err != nil {
		return nil, err
	}
	return marshal(c)
}

// DecodeReportChosen takes exactly one.
func DecodeReportChosen(data []byte) (c ReportChosen, err error) {
	if err = unmarshal(data, &c, false); err == nil {
		err = c.check()
	}
	if err != nil {
		return ReportChosen{}, err
	}
	return c, nil
}

func (c ReportChosen) check() error {
	whole := c.Cut != Hash{} && c.Recovery != Hash{} && c.History != Hash{} && c.Ledger != Hash{}
	switch none := (ReportChosen{Ends: c.Ends, Damaged: c.Damaged, Why: c.Why}); {
	case c.Ends != "" && c != none:
		return failure("ReportChosen: an end beside a choice")
	case c.Ends == "" && (!whole || c.Damaged || c.Why != ""):
		return failure("ReportChosen: neither a whole choice nor an end")
	case c.At != nil && c.At.Kind != NormalRecoveryKind:
		return failure("ReportChosen.At: no recovery")
	}
	for _, r := range c.Ends + c.Why {
		if r < ' ' || r > '~' {
			return failure("ReportChosen: not plain text")
		}
	}
	return nil
}

// EncodeNormalRecovery puts the lists of r in their one order, and gives its canonical payload, whose SHA-256 is
// ReportChosen.Recovery. The frame around it differs at each node.
func EncodeNormalRecovery(r *NormalRecovery) ([]byte, error) {
	err := errors.Join(sortSet(r.Sources), sortSet(r.Graph), sortSet(r.Unresolved), sortSet(r.Results), sortSet(r.Equivalents))
	for _, e := range r.Equivalents {
		err = errors.Join(err, sortSet(e.FrontierProof), sortSet(e.Sources))
	}
	if err != nil {
		return nil, err
	}
	return marshal(*r)
}

// sortSet sorts a list of a record as its codec wants it.
func sortSet[T any](all []T) (err error) {
	keys := func(v T) []byte {
		k, e := sortKey(v)
		err = errors.Join(err, e)
		return k
	}
	slices.SortFunc(all, func(x, y T) int { return bytes.Compare(keys(x), keys(y)) })
	return err
}
