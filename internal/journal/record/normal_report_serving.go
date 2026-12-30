package record

// What the two nodes of a takeover do for I5 and V1 (docs/spec/Takeover/19-the-successor.md, "I5 and V1"; task ad5, T12). As with
// ReportInstall neither record is stored, but for the activation in the first one, and that in a form of its own.

// ReportActive is what the controller brings with ReportActivated and ReportServe. Both nodes get the same.
type ReportActive struct {
	Install ReportInstall // as at I3. It asks for no write of what is in it
	// Activation is as etcd has it, so its lineage has the predecessor alone.
	Activation SeenActivation
	View       Hash   // of the view of both nodes at M4
	Through    uint64 // the last slot in it
}

// ReportServing is what one node says to a ReportActive: the SeenActivationHash of what it keeps and, to ReportServe, what it serves. Or it
// has nothing but an end, as in ReportChosen.
type ReportServing struct {
	Kept      Hash
	Authority Hash // zero: nothing is served
	Last      uint64
	View      Hash
	Ends      string `wire:"max=128"`
	Damaged   bool
	Why       string `wire:"max=512"`
}

// EncodeReportActive gives the canonical bytes of q.
func EncodeReportActive(q ReportActive) ([]byte, error) {
	if err := q.check(); err != nil {
		return nil, err
	}
	return marshal(q)
}

// DecodeReportActive takes exactly one.
func DecodeReportActive(data []byte) (q ReportActive, err error) {
	if err = unmarshal(data, &q, false); err == nil {
		err = q.check()
	}
	if err != nil {
		return ReportActive{}, err
	}
	return q, nil
}

// check: the activation is about the manifest, by what the two say.
func (q ReportActive) check() error {
	if err := q.Install.check(); err != nil {
		return err
	}
	if err := q.Activation.check(); err != nil {
		return err
	}
	m, x := q.Install.Manifest, q.Activation
	hash, err := ManifestHash(m)
	switch {
	case err != nil:
		return err
	case q.Install.Writes || q.View == (Hash{}):
		return failure("ReportActive: an install, or no view")
	case x.Attempt != m.Transition || x.Authority != m.Successor || x.Manifest != hash || x.Sequencer != m.Sequencer || x.Partner != m.Partner:
		return failure("ReportActive: the activation is of another manifest")
	case len(x.Lineage) != 1 || x.Lineage[0] != m.Promise.PredecessorAuthority:
		return failure("ReportActive: the activation is in place of another authority")
	}
	return nil
}

// EncodeReportServing gives the canonical bytes of r.
func EncodeReportServing(r ReportServing) ([]byte, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	return marshal(r)
}

// DecodeReportServing takes exactly one.
func DecodeReportServing(data []byte) (r ReportServing, err error) {
	if err = unmarshal(data, &r, false); err == nil {
		err = r.check()
	}
	if err != nil {
		return ReportServing{}, err
	}
	return r, nil
}

func (r ReportServing) check() error {
	serves := r.Authority != (Hash{})
	switch {
	case r.Ends != "" && (r.Kept != (Hash{}) || serves || r.Last != 0 || r.View != Hash{}):
		return failure("ReportServing: an end beside a receipt")
	case r.Ends == "" && (r.Kept == (Hash{}) || r.Damaged || r.Why != ""):
		return failure("ReportServing: neither a receipt nor an end")
	case serves != (r.View != Hash{}) || !serves && r.Last != 0:
		return failure("ReportServing: half of what is served")
	}
	return plainEnd("ReportServing", r.Ends+r.Why)
}
