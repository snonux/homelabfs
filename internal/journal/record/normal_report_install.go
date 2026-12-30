package record

import "crypto/sha256"

// What the two nodes of a takeover do for I2 and I3 (docs/spec/Takeover/19-the-successor.md, "The authority, its manifest and the
// activation"; task ad5, T12). As with ReportChoice neither record is stored, and neither proves anything: a node takes the
// authority from the recovery on its own disk and never from the message.

// ReportInstall is what the controller brings with ReportManifest and ReportStored. Both nodes get the same.
type ReportInstall struct {
	Look     UUID // new for each time, as in ReportChoice
	Survey   Hash // the digest in the evidence of S5
	Recovery Hash // SHA-256 of the payload of the NormalRecovery of both nodes
	Manifest TransitionManifest
	// Writes is false for a look: the node says whether it is there, and what is missing stays so.
	Writes bool
}

// ReportInstalled is what one node says to a ReportInstall: where it has the manifest and, to ReportStored, the hash of the
// authority in the file. Or it has nothing but an end, as in ReportChosen.
type ReportInstalled struct {
	At      *NormalRef
	Stored  Hash
	Ends    string `wire:"max=128"`
	Damaged bool
	Why     string `wire:"max=512"`
}

// ManifestHash is the SHA-256 of the canonical payload of m, which etcd's activation names. The frame around it differs at each node.
func ManifestHash(m TransitionManifest) (none Hash, err error) {
	if err := validateTransitionManifest(m); err != nil {
		return none, err
	}
	raw, err := marshal(m)
	return sha256.Sum256(raw), err
}

// EncodeReportInstall gives the canonical bytes of q.
func EncodeReportInstall(q ReportInstall) ([]byte, error) {
	if err := q.check(); err != nil {
		return nil, err
	}
	return marshal(q)
}

// DecodeReportInstall takes exactly one.
func DecodeReportInstall(data []byte) (q ReportInstall, err error) {
	if err = unmarshal(data, &q, false); err == nil {
		err = q.check()
	}
	if err != nil {
		return ReportInstall{}, err
	}
	return q, nil
}

func (q ReportInstall) check() error {
	if q.Look == (UUID{}) || q.Survey == (Hash{}) || q.Recovery == (Hash{}) {
		return failure("ReportInstall: without the survey and the recovery that it is of")
	}
	return validateTransitionManifest(q.Manifest)
}

// EncodeReportInstalled gives the canonical bytes of r.
func EncodeReportInstalled(r ReportInstalled) ([]byte, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	return marshal(r)
}

// DecodeReportInstalled takes exactly one.
func DecodeReportInstalled(data []byte) (r ReportInstalled, err error) {
	if err = unmarshal(data, &r, false); err == nil {
		err = r.check()
	}
	if err != nil {
		return ReportInstalled{}, err
	}
	return r, nil
}

func (r ReportInstalled) check() error {
	switch {
	case r.Ends != "" && (r.At != nil || r.Stored != Hash{}):
		return failure("ReportInstalled: an end beside a manifest")
	case r.Ends == "" && (r.At == nil || r.Damaged || r.Why != ""):
		return failure("ReportInstalled: neither a manifest nor an end")
	case r.At != nil && r.At.Kind != NormalTransitionManifestKind:
		return failure("ReportInstalled.At: no manifest")
	}
	return plainEnd("ReportInstalled", r.Ends+r.Why)
}

func plainEnd(what, text string) error {
	for _, r := range text {
		if r < ' ' || r > '~' {
			return failure(what + ": not plain text")
		}
	}
	return nil
}
