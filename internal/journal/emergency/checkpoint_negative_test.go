package emergency

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// negCase mutates a fixture and expects Validate for the minor to fail;
// want, when set, is the sentinel the error must wrap.
type negCase struct {
	name  string
	minor uint16
	check func() error
	want  error
}

func runNeg(t *testing.T, cases []negCase) {
	t.Helper()
	for _, c := range cases {
		err := c.check()
		if err == nil {
			t.Errorf("%s: accepted", c.name)
			continue
		}
		if c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, err, c.want)
		}
	}
}

func TestCheckpointNegatives(t *testing.T) {
	ck := func(minor uint16, f func(*Checkpoint)) func() error {
		return func() error {
			c := ckCheckpoint(nil)
			f(&c)
			return c.Validate(minor)
		}
	}
	runNeg(t, []negCase{
		{"2.1 tag-3 authority", Minor21, ck(Minor21, func(c *Checkpoint) {
			c.Authorities = []AuthorityRef{ctlFencePred3().Authority}
		}), ErrUnsupportedTag},
		{"missing authority", Minor20, ck(Minor20, func(c *Checkpoint) { c.Authorities = nil }), ErrValue},
		{"applied of another volume", Minor20, ck(Minor20, func(c *Checkpoint) {
			c.Applied = []Position{ctlPos(0x12, 0x23, 0x34, 8, 5)}
		}), ErrValue},
		{"catalog of another checkpoint", Minor20, ck(Minor20, func(c *Checkpoint) { c.Catalogs[0].ID = fill(0xc2) }), ErrValue},
		{"no catalog", Minor20, ck(Minor20, func(c *Checkpoint) { c.Catalogs = nil }), ErrValue},
		{"payload outside closure", Minor20, ck(Minor20, func(c *Checkpoint) { c.Payloads[0].Home = fill(0x12) }), ErrValue},
		{"root outside closure", Minor20, ck(Minor20, func(c *Checkpoint) { c.Roots[0].Home = fill(0x12) }), ErrValue},
		{"visibility of another closure", Minor20, ck(Minor20, func(c *Checkpoint) { c.Visibility.Affinity.Closure = fill(0x98) }), ErrValue},
		{"visibility generation 0", Minor20, ck(Minor20, func(c *Checkpoint) { c.Visibility.Generation = 0 }), ErrValue},
		{"replacement of kind 10", Minor20, ck(Minor20, func(c *Checkpoint) { c.Replacements[0].Kind = KindCheckpoint }), ErrKindMismatch},
		{"deny_v1 2", Minor20, ck(Minor20, func(c *Checkpoint) { c.DenyV1 = 2 }), ErrValue},
		{"namespace serial 0", Minor20, ck(Minor20, func(c *Checkpoint) { c.Namespaces[0].Serial = 0 }), ErrValue},
		{"2.0 encoding-3 suffix", Minor20, ck(Minor20, func(c *Checkpoint) { c.RequiredSuffix = []RecordRef{ckRecordRef3()} }), ErrUnsupportedTag},
	})
}

func TestAcceptanceShapeNegatives(t *testing.T) {
	acc := func(minor uint16, f func(*CheckpointAcceptance)) func() error {
		return func() error {
			a := ckAcceptance()
			f(&a)
			return a.Validate(minor)
		}
	}
	runNeg(t, []negCase{
		{"2.1 tag 1", Minor21, acc(Minor21, func(a *CheckpointAcceptance) {
			a.Tag, a.Acceptance.Protection, a.Protection = AcceptanceNormal, ProtectionNormal, RecordRef{}
		}), ErrUnsupportedTag},
		{"tag 3", Minor20, acc(Minor20, func(a *CheckpointAcceptance) { a.Tag = 3 }), ErrUnsupportedTag},
		{"tag 1 over a v1 frame", Minor20, acc(Minor20, func(a *CheckpointAcceptance) {
			a.Tag, a.Acceptance, a.Protection = AcceptanceNormal, ctlHistory().Suffix[0], RecordRef{}
		}), ErrModeConfusion},
		{"tag 2 with a NORMAL protection ref", Minor20, acc(Minor20, func(a *CheckpointAcceptance) {
			a.Protection.Protection = ProtectionNormal
		}), ErrModeConfusion},
		{"manifest of kind 14", Minor20, acc(Minor20, func(a *CheckpointAcceptance) { a.Manifest.Kind = KindRetention }), ErrKindMismatch},
	})
	// The missing-proof window of the spec fixture: a tag-2 sum cut before
	// its E_PROTECT does not decode.
	b := golden(t, "emergency_checkpoint_acceptance")
	if _, err := DecodeCheckpointAcceptance(b[:len(b)-101], Minor20); !errors.Is(err, ErrTruncated) {
		t.Fatalf("truncated tag-2 sum: %v", err)
	}
	if _, err := DecodeCheckpointAcceptance(append(append([]byte(nil), b...), 0), Minor20); !errors.Is(err, ErrTrailing) {
		t.Fatalf("trailing byte: %v", err)
	}
}

func TestCoverageObligationNegatives(t *testing.T) {
	ob := func(minor uint16, f func(*Obligation)) func() error {
		return func() error {
			o := ckObligation()
			if minor == Minor21 {
				o = ckObligation21()
			}
			f(&o)
			return o.Validate(minor)
		}
	}
	runNeg(t, []negCase{
		{"memory receipt method 4", Minor20, ob(Minor20, func(o *Obligation) { o.Coverage[0].Method = 4 }), ErrValue},
		{"method 0", Minor20, ob(Minor20, func(o *Obligation) { o.Coverage[0].Method = 0 }), ErrValue},
		{"method 2 over a checkpoint", Minor20, ob(Minor20, func(o *Obligation) { o.Coverage[0].Method = CoverageArchive }), ErrKindMismatch},
		{"method 3 over an archive", Minor20, ob(Minor20, func(o *Obligation) {
			o.Coverage[0].Method, o.Coverage[0].Source.Kind = CoverageSnapshot, KindArchive
		}), ErrKindMismatch},
		{"literal over a checkpoint", Minor20, ob(Minor20, func(o *Obligation) { o.Literal = 1 }), ErrValue},
		{"literal over a snapshot", Minor20, ob(Minor20, func(o *Obligation) {
			o.Literal, o.Coverage[0].Method, o.Coverage[0].Source.Kind = 1, CoverageSnapshot, KindSnapshot
		}), ErrValue},
		{"literal 2", Minor20, ob(Minor20, func(o *Obligation) { o.Literal = 2 }), ErrValue},
		{"coverage of another replica", Minor20, ob(Minor20, func(o *Obligation) { o.Coverage[0].Replica = fill(0x66) }), ErrValue},
		{"coverage outside histories", Minor20, ob(Minor20, func(o *Obligation) {
			o.Coverage[0].Through = []Position{ctlPos(0x12, 0x23, 0x34, 8, 5)}
		}), ErrValue},
		{"2.1 obligation with a 2.0 history", Minor21, ob(Minor21, func(o *Obligation) { o.Histories = []History{ctlHistory()} }), ErrValue},
		{"duplicate coverage", Minor20, ob(Minor20, func(o *Obligation) { o.Coverage = append(o.Coverage, o.Coverage[0]) }), ErrDuplicate},
	})
	literal := ckObligation()
	literal.Literal = 1
	literal.Coverage[0].Method, literal.Coverage[0].Source.Kind = CoverageArchive, KindArchive
	if err := literal.Validate(Minor20); err != nil {
		t.Fatalf("literal archive coverage: %v", err)
	}
	two := []Obligation{ckObligation(), ckObligation()}
	if err := checkObligationSet(two, Minor20); !errors.Is(err, ErrUnsorted) {
		t.Fatalf("two obligations of one replica: %v", err)
	}
}

func TestLiteralSource(t *testing.T) {
	exact, err := EncodeArchiveObject(ckArchive(), Minor20)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := RefOf(exact)
	if err != nil {
		t.Fatal(err)
	}
	c := Coverage2{Replica: fill(0x55), Method: CoverageArchive, Source: ref}
	if err := CheckLiteralSource(c, exact, Minor20); err != nil {
		t.Fatalf("exact archive: %v", err)
	}
	semantic := ckArchive()
	cp := ckCheckpointRef()
	semantic.Checkpoint = &cp
	sb, err := EncodeArchiveObject(semantic, Minor20)
	if err != nil {
		t.Fatal(err)
	}
	sref, _ := RefOf(sb)
	if err := CheckLiteralSource(Coverage2{Method: CoverageArchive, Source: sref}, sb, Minor20); err == nil {
		t.Fatal("literal coverage by a checkpoint archive")
	}
	if err := CheckLiteralSource(c, sb, Minor20); !errors.Is(err, ErrRefMismatch) {
		t.Fatalf("source ref over other bytes: %v", err)
	}
}

func TestArchiveRetrievalSnapshotNegatives(t *testing.T) {
	ar := func(f func(*Archive)) func() error {
		return func() error { a := ckArchive(); f(&a); return a.Validate(Minor20) }
	}
	rt := func(f func(*Retrieval)) func() error {
		return func() error { v := ckRetrieval(); f(&v); return v.Validate(Minor20) }
	}
	sn := func(f func(*Snapshot)) func() error {
		return func() error { s := ckSnapshot(); f(&s); return s.Validate(Minor20) }
	}
	runNeg(t, []negCase{
		{"archive missing hold", Minor20, ar(func(a *Archive) { a.Holds = nil }), ErrValue},
		{"archive without checkpoint or exact frames", Minor20, ar(func(a *Archive) { a.ExactFrames = nil }), ErrValue},
		{"archive without checkpoint but with replacement", Minor20, ar(func(a *Archive) {
			a.Replacements = []ObjectRef{ctlRef(KindReplacement, 300, 0x18)}
		}), ErrValue},
		{"archive exact frame of role 2", Minor20, ar(func(a *Archive) { a.ExactFrames[0].Role = FilePayloadBase }), ErrValue},
		{"archive verified by kind 11", Minor20, ar(func(a *Archive) { a.Verified.Kind = KindArchive }), ErrKindMismatch},
		{"retrieval bytes mismatch", Minor20, rt(func(v *Retrieval) { v.RetrievedBytes = 4095 }), ErrValue},
		{"retrieval of no files", Minor20, rt(func(v *Retrieval) { v.Files, v.RetrievedBytes = nil, 0 }), ErrValue},
		{"retrieval missing hold", Minor20, rt(func(v *Retrieval) { v.Holds = nil }), ErrValue},
		{"snapshot dataset hold not held", Minor20, sn(func(s *Snapshot) { s.Datasets[0].Hold = fill(0x49) }), ErrValue},
		{"snapshot zero GUID", Minor20, sn(func(s *Snapshot) { s.Datasets[0].SnapshotGUID = 0 }), ErrValue},
		{"snapshot role 5", Minor20, sn(func(s *Snapshot) { s.Datasets[1].Role = 5 }), ErrValue},
		{"snapshot datasets unsorted", Minor20, sn(func(s *Snapshot) { s.Datasets[0], s.Datasets[1] = s.Datasets[1], s.Datasets[0] }), ErrUnsorted},
	})
}

func TestRetentionPublicationNegatives(t *testing.T) {
	rt := func(f func(*Retention)) func() error {
		return func() error { r := ckRetention(ckObligation()); f(&r); return r.Validate(Minor20) }
	}
	pb := func(minor uint16, f func(*Publication)) func() error {
		return func() error { p := ckPublication(); f(&p); return p.Validate(minor) }
	}
	runNeg(t, []negCase{
		{"orphan acceptance only", Minor20, rt(func(r *Retention) { r.Checkpoint = ctlRef(KindCheckpoint, 700, 0xcb) }), ErrValue},
		{"two primary acceptances of one volume", Minor20, rt(func(r *Retention) {
			b := ckAcceptance()
			b.Checkpoint = fill(0xc2)
			r.Acceptances = append(r.Acceptances, b)
		}), ErrValue},
		{"published of kind 10", Minor20, rt(func(r *Retention) { r.Published[0].Kind = KindCheckpoint }), ErrKindMismatch},
		{"acceptance relabelled NORMAL", Minor20, rt(func(r *Retention) { r.Acceptances[0].Tag = AcceptanceNormal }), ErrModeConfusion},
		{"publication volume outside closure", Minor20, pb(Minor20, func(p *Publication) {
			p.Volume, p.Acceptance.Volume, p.Applied.Volume = fill(0x12), fill(0x12), fill(0x12)
		}), ErrValue},
		{"publication acceptance of another volume", Minor20, pb(Minor20, func(p *Publication) { p.Acceptance.Volume = fill(0x12) }), ErrValue},
		{"publication manifest differs", Minor20, pb(Minor20, func(p *Publication) { p.Manifest = ctlRef(KindCheckpoint, 700, 0xcb) }), ErrValue},
		{"publication applied of another volume", Minor20, pb(Minor20, func(p *Publication) {
			p.Applied = ctlPos(0x12, 0x23, 0x34, 8, 5)
		}), ErrValue},
		{"publication equal roots", Minor20, pb(Minor20, func(p *Publication) { p.JournalRoot = p.DataRoot }), ErrValue},
		{"publication 2.1 tag 1", Minor21, pb(Minor21, func(p *Publication) {
			p.Acceptance = CheckpointAcceptance{Tag: AcceptanceNormal, Volume: fill(0x11), Checkpoint: fill(0xc1),
				Manifest: ckCheckpointRef(), Acceptance: ckERef(6, 0xab, ProtectionNormal)}
		}), ErrUnsupportedTag},
	})
}

// TestRetentionPublicationResolved binds both objects to the resolved
// kind-10 checkpoint.
func TestRetentionPublicationResolved(t *testing.T) {
	c := ckCheckpoint(nil)
	if err := CheckRetentionCheckpoint(ckRetention(ckObligation()), c, Minor20); err != nil {
		t.Fatalf("retention against its checkpoint: %v", err)
	}
	c.Closure.Volumes = []UUID{fill(0x11), fill(0x12)}
	c.Authorities = append(c.Authorities, AuthorityRef{Tag: AuthorityEmergency, VolumeID: fill(0x12), Emergency: ctlRef(KindEmergencyAuthority, 637, 0xe2)})
	c.Committed = append(c.Committed, ctlPos(0x12, 0x23, 0x34, 8, 5))
	c.Applied = append(c.Applied, ctlPos(0x12, 0x23, 0x34, 8, 5))
	c.Catalogs = append(c.Catalogs, ckFile(FileCatalog, 0x12, 0xc1, 2048, 0xd4))
	if err := CheckRetentionCheckpoint(ckRetention(ckObligation()), c, Minor20); err == nil {
		t.Fatal("retention missing a primary acceptance of a closure volume")
	}
	if err := CheckPublicationCheckpoint(ckPublication(), ckCheckpoint(nil), Minor20); err != nil {
		t.Fatalf("publication against its checkpoint: %v", err)
	}
	p := ckPublication()
	p.Applied = ckEPos(4)
	if err := CheckPublicationCheckpoint(p, ckCheckpoint(nil), Minor20); err == nil {
		t.Fatal("publication with another applied position")
	}
}

func TestFinalCutNegatives(t *testing.T) {
	fc := func(minor uint16, f func(*FinalCut)) func() error {
		return func() error { x := ckFinalCut(); f(&x); return x.Validate(minor) }
	}
	runNeg(t, []negCase{
		{"one final receipt", Minor20, fc(Minor20, func(x *FinalCut) { x.Receipts = x.Receipts[:1] }), ErrValue},
		{"receipts of one node", Minor20, fc(Minor20, func(x *FinalCut) { x.Receipts[1].Node = x.Receipts[0].Node }), ErrDuplicate},
		{"receipts naming different checkpoints", Minor20, fc(Minor20, func(x *FinalCut) {
			x.Receipts[1].Checkpoint = ctlRef(KindCheckpoint, 700, 0xcb)
		}), ErrValue},
		{"receipt of wrong kind", Minor20, fc(Minor20, func(x *FinalCut) { x.Receipts[0].Checkpoint.Kind = KindArchive }), ErrKindMismatch},
		{"receipts unsorted", Minor20, fc(Minor20, func(x *FinalCut) { x.Receipts[0], x.Receipts[1] = x.Receipts[1], x.Receipts[0] }), ErrUnsorted},
		{"three receipt nodes", Minor20, fc(Minor20, func(x *FinalCut) { x.Receipts = append(x.Receipts, ckReceipt(ctlLaunch(0x66, 0x68, 0x69))) }), ErrValue},
		{"cut missing a closure volume", Minor20, fc(Minor20, func(x *FinalCut) { x.Cut = nil }), ErrValue},
		{"final cut 2.1 tag-3 authority", Minor21, fc(Minor21, func(x *FinalCut) {
			x.Authorities = []AuthorityRef{ctlFencePred3().Authority}
			x.Obligations = []Obligation{ckObligation21()}
		}), ErrUnsupportedTag},
		{"no closures", Minor20, fc(Minor20, func(x *FinalCut) { x.Closures = nil }), ErrValue},
	})
}

func TestExitPrepareCommittedNegatives(t *testing.T) {
	ep := func(minor uint16, f func(*ExitPrepare)) func() error {
		return func() error {
			x := ckExitPrepare()
			if minor == Minor21 {
				x = ckExitPrepare21()
			}
			f(&x)
			return x.Validate(minor)
		}
	}
	ec := func(minor uint16, f func(*ExitCommitted)) func() error {
		return func() error {
			x := ckExitCommitted()
			if minor == Minor21 {
				x = ckExitCommitted21()
			}
			f(&x)
			return x.Validate(minor)
		}
	}
	runNeg(t, []negCase{
		{"2.0 emergency successor", Minor20, ep(Minor20, func(x *ExitPrepare) { x.Successors = []AuthorityRef{ckEAuthority()} }), ErrUnsupportedTag},
		{"2.1 emergency successor", Minor21, ep(Minor21, func(x *ExitPrepare) { x.Successors = []AuthorityRef{ckEAuthority()} }), ErrUnsupportedTag},
		{"2.0 barred set", Minor20, ep(Minor20, func(x *ExitPrepare) { x.Barred = []UUID{fill(0x66)} }), ErrValue},
		{"successor volume unavailable", Minor20, ep(Minor20, func(x *ExitPrepare) { x.Unavailable = []UUID{fill(0x11)} }), ErrDuplicate},
		{"no successors", Minor21, ep(Minor21, func(x *ExitPrepare) { x.Successors = nil }), ErrBound},
		{"2.0 successor owner = partner", Minor20, ep(Minor20, func(x *ExitPrepare) { x.Successors[0].NormalV1.Partner = fill(0x44) }), ErrValue},
		{"2.1 MODE_INSTALL in mode 1", Minor21, ec(Minor21, func(x *ExitCommitted) {
			x.NormalRequired = []RecordRef{ckERef(10, 0xa0, ProtectionNormal)}
		}), ErrNoV2Normal},
		{"2.0 MODE_INSTALL in mode E", Minor20, ec(Minor20, func(x *ExitCommitted) {
			x.NormalRequired = []RecordRef{ckERef(10, 0xa0, ProtectionEmergency)}
		}), ErrModeConfusion},
		{"empty NORMAL_REQUIRED", Minor20, ec(Minor20, func(x *ExitCommitted) { x.NormalRequired = nil }), ErrValue},
		{"two MODE_INSTALL of one volume", Minor20, ec(Minor20, func(x *ExitCommitted) {
			x.NormalRequired = append(x.NormalRequired, ckERef(11, 0xa1, ProtectionNormal))
		}), ErrDuplicate},
		{"2.1 normal protection by E2 frame", Minor21, ec(Minor21, func(x *ExitCommitted) {
			x.NormalProtection = []RecordRef{ckERef(3, 0xaa, ProtectionEmergency)}
		}), ErrModeConfusion},
		{"one exit receipt", Minor20, ec(Minor20, func(x *ExitCommitted) { x.Receipts = x.Receipts[:1] }), ErrValue},
		{"exit receipts naming different checkpoints", Minor21, ec(Minor21, func(x *ExitCommitted) {
			x.Receipts[0].Checkpoint = ctlRef(KindCheckpoint, 700, 0xcb)
		}), ErrValue},
	})
}

func TestReplacementMigrationNegatives(t *testing.T) {
	rp := func(f func(*Replacement)) func() error {
		return func() error { p := ckReplacement(); f(&p); return p.Validate(Minor20) }
	}
	mg := func(minor uint16, f func(*Migration)) func() error {
		return func() error {
			m := ckMigration(minor, nil)
			f(&m)
			return m.Validate(minor)
		}
	}
	runNeg(t, []negCase{
		{"replacement hash mismatch", Minor20, rp(func(p *Replacement) { p.Records[0][20] ^= 1 }), ErrRefMismatch},
		{"replacement of an object", Minor20, rp(func(p *Replacement) { copy(p.Records[0], ObjectMagic) }), ErrMagic},
		{"replacement record without ref", Minor20, rp(func(p *Replacement) { p.Records = append(p.Records, ckEmbedded()) }), ErrValue},
		{"empty replacement", Minor20, rp(func(p *Replacement) { p.Records, p.Source = nil, nil }), ErrValue},
		{"replacement frame outside closure", Minor20, rp(func(p *Replacement) { p.Closure.Volumes = []UUID{fill(0x12)} }), ErrValue},
		{"2.1 migration with features 1", Minor21, mg(Minor21, func(m *Migration) { m.RequiredFeatures = 1 }), ErrVersion},
		{"2.0 migration with features 3", Minor20, mg(Minor20, func(m *Migration) { m.RequiredFeatures = 3 }), ErrVersion},
		{"2.1 migration targeting 2.0", Minor21, mg(Minor21, func(m *Migration) { m.TargetMinor = 0 }), ErrVersion},
		{"migration major 3", Minor20, mg(Minor20, func(m *Migration) { m.TargetMajor = 3 }), ErrVersion},
		{"partial migration", Minor20, mg(Minor20, func(m *Migration) { m.Complete = 0 }), ErrValue},
		{"v1 reader in a 2.1 unit", Minor21, mg(Minor21, func(m *Migration) { m.Readers[0].Minor, m.Readers[0].Features = 0, 1 }), ErrVersion},
		{"reader component 11", Minor20, mg(Minor20, func(m *Migration) { m.Readers[1].Component = 11 }), ErrValue},
		{"readers unsorted", Minor20, mg(Minor20, func(m *Migration) { m.Readers[0], m.Readers[1] = m.Readers[1], m.Readers[0] }), ErrUnsorted},
		{"no readers", Minor20, mg(Minor20, func(m *Migration) { m.Readers = nil }), ErrBound},
		{"no preserved predecessor", Minor20, mg(Minor20, func(m *Migration) { m.Predecessor = nil }), ErrValue},
		{"empty scope", Minor20, mg(Minor20, func(m *Migration) { m.Scope = Scope{} }), ErrValue},
	})
	m := ckMigration(Minor20, nil)
	if err := CheckMigrationReaders(m, []Reader{{Component: ReaderStore, Identity: fill(0x44)}}); err != nil {
		t.Fatal(err)
	}
	if err := CheckMigrationReaders(m, []Reader{{Component: ReaderArchive, Identity: fill(0x44)}}); err == nil {
		t.Fatal("unattested archive reader admitted")
	}
}

func TestFormatMarkerNegatives(t *testing.T) {
	good := string(golden(t, "checkpoint/data_marker"))
	cases := map[string]string{
		"major 1":          strings.Replace(good, `"major":2`, `"major":1`, 1),
		"minor 2":          strings.Replace(good, `"minor":0`, `"minor":2`, 1),
		"whitespace":       strings.Replace(good, `,"role"`, `, "role"`, 1),
		"no final LF":      strings.TrimSuffix(good, "\n"),
		"two LF":           good + "\n",
		"uppercase uuid":   strings.Replace(good, `"volume_uuid":"11111111-1111-1111-1111-111111111111"`, `"volume_uuid":"11111111-1111-1111-1111-11111111111A"`, 1),
		"unhyphenated":     strings.Replace(good, `11111111-1111-1111-1111-111111111111","root`, `11111111111111111111111111111111","root`, 1),
		"reordered fields": strings.Replace(good, `"major":2,"minor":0`, `"minor":0,"major":2`, 1),
		"duplicate field":  strings.Replace(good, `"major":2,`, `"major":2,"major":2,`, 1),
		"unknown field":    strings.Replace(good, `"major":2,`, `"major":2,"x":1,`, 1),
		"role x":           strings.Replace(good, `"data"`, `"x"`, 1),
		"magic":            strings.Replace(good, "HOMELABFS-STORE", "HOMELABFS-STORX", 1),
		"zero volume":      strings.Replace(good, `"volume_uuid":"11111111-1111-1111-1111-111111111111"`, `"volume_uuid":"00000000-0000-0000-0000-000000000000"`, 1),
		"float major":      strings.Replace(good, `"major":2`, `"major":2.0`, 1),
	}
	for name, s := range cases {
		if s == good {
			t.Fatalf("%s: mutation did not apply", name)
		}
		if _, err := DecodeFormatMarker([]byte(s)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := DecodeFormatMarker([]byte(strings.Replace(good, `"major":2`, `"major":1`, 1))); !errors.Is(err, ErrVersion) {
		t.Errorf("v1 marker: %v", err)
	}
}

// TestCheckpointObjectEnvelopeNegatives: a trailing payload byte, a
// nonzero reserved field and a changed kind are rejected for every golden.
func TestCheckpointObjectEnvelopeNegatives(t *testing.T) {
	for _, c := range checkpointCases() {
		want := golden(t, "checkpoint/"+c.name)
		trailing := append(append([]byte(nil), want[:len(want)-4]...), 0)
		trailing, err := encodeObjectMinor(Kind(want[13]), c.minor, trailing[objectPrefixLen:])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.decode(trailing, c.minor); err == nil {
			t.Errorf("%s: trailing payload byte accepted", c.name)
		}
		reserved := bytes.Clone(want)
		reserved[15] = 1
		if _, err := c.decode(reserved, c.minor); err == nil {
			t.Errorf("%s: nonzero reserved accepted", c.name)
		}
	}
}
