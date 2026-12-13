package evidence

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

func id(n byte) record.UUID { return record.UUID{0: 0x10, 15: n} }

func launch(n byte) record.Launch { return record.Launch{Node: id(n), Incarnation: id(n + 100)} }

func stream(n byte) record.OriginStream {
	return record.OriginStream{Cluster: id(1), Volume: id(2), Generation: id(3), Configuration: id(4), Epoch: 1, Origin: id(n), Journal: id(n + 50)}
}

func ref(n byte, seq uint64) record.NormalRef {
	return record.NormalRef{Stream: stream(n), Sequence: seq, Creator: launch(n), Kind: 7, SHA256: record.Hash{n, byte(seq)}}
}

func authority() record.NormalAuthority {
	return record.NormalAuthority{Cluster: id(1), Registry: id(6), RegistryRevision: 4, RecoveryGeneration: id(7), Closure: id(9), ManifestVersion: 1,
		Admitted:  []record.UUID{id(11), id(12), id(13), id(14)},
		Volumes:   []record.NormalVolume{{Volume: id(2), Generation: id(3), Configuration: id(4), Epoch: 1, Replicas: []record.UUID{id(11), id(12), id(13)}}},
		Sequencer: launch(11), OwnerPartner: launch(12), FenceLineage: []record.Hash{{1}}}
}

func yes() *bool { b := true; return &b }

// blockedW is R09 step 8: W (launch 14) never returned within the bound.
func blockedW() Input {
	in := Input{Cluster: id(1), Closure: id(9), Observer: launch(21), ObservedAt: time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC),
		Blocked: true, Reasons: []WaitReason{MissingReport}, Authorities: []record.NormalAuthority{authority()},
		Issued: []Issued{{Sequencer: launch(11)}}, Selected: []Selected{{Volume: id(2)}}, UnknownFrontier: true}
	for n := byte(11); n <= 14; n++ {
		o := Origin{Launch: launch(n), InReplicas: n != 14, Report: Complete, LostRAM: yes()}
		if n == 14 {
			o.Report, o.LostRAM = Missing, nil
		}
		in.Origins = append(in.Origins, o)
		h := record.Hash{n}
		in.Exclusions = append(in.Exclusions, Exclusion{Launch: launch(n), Route: HostBootSuccession, Attestation: &h, CacheDomainsCovered: yes()})
	}
	r := ref(13, 3)
	in.Sources = []Source{{Coverage: record.SourceCoverage{Stream: stream(13), Holder: launch(13), Through: 3, Last: r}, Verified: true}}
	return in
}

func decode(t *testing.T, in Input) (admin.RecoveryEvidence, []byte) {
	t.Helper()
	b, _, err := Encode(in)
	if err != nil {
		t.Fatal(err)
	}
	v, err := admin.DecodeRecoveryEvidence(b)
	if err != nil {
		t.Fatalf("report does not decode under %s: %v", admin.EvidenceSchema, err)
	}
	return v, b
}

func TestReportCarriesEveryRC04Field(t *testing.T) {
	_, b := decode(t, blockedW())
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		t.Fatal(err)
	}
	want := []string{"authorities", "choices", "closure", "cluster", "contradictions", "dependencies", "exclusions", "issued", "observed_at",
		"observer", "origins", "pins", "promise", "schema", "selected", "slots", "sources", "state", "unknown_outcomes", "usable", "wait_reason"}
	var got []string
	for k := range top {
		got = append(got, k)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("top-level fields %v, want RC04's %v", got, want)
	}
	if string(top["promise"]) != "null" {
		t.Fatalf("unknown promise is %s, want null", top["promise"])
	}
}

func TestMissingOriginIsReportedAndOffered(t *testing.T) {
	v, _ := decode(t, blockedW())
	if v.State != admin.EvidenceBlocked || v.WaitReason != "missing-report" || !v.UnknownOutcomes {
		t.Fatalf("state %s reason %s unknown %v", v.State, v.WaitReason, v.UnknownOutcomes)
	}
	w := v.Origins[slices.IndexFunc(v.Origins, func(o admin.EvidenceOrigin) bool { return o.Launch.Node == id(14).String() })]
	if w.Report != "MISSING" || w.InReplicas || w.Ref != nil || w.LostRAM != nil {
		t.Fatalf("W entry %+v", w)
	}
	var actions []string
	for _, c := range v.Choices {
		actions = append(actions, c.Action)
	}
	if !slices.Equal(actions, []string{"WAIT", "RECOVER_SOURCE"}) || v.Choices[1].Launch.Node != id(14).String() {
		t.Fatalf("choices %+v", v.Choices)
	}
	if v.Issued[0].IssuedThrough != nil || v.Selected[0].Serial != nil {
		t.Fatal("unknown cuts must be null")
	}
}

func TestWaitReasonPriority(t *testing.T) {
	cases := []struct {
		in   []WaitReason
		want WaitReason
	}{
		{[]WaitReason{MissingReport, ExclusionUnproven}, ExclusionUnproven},
		{[]WaitReason{UncertainResult, MissingSource, MissingDependency}, MissingSource},
		{[]WaitReason{MissingReport, Contradiction, RegistryRollback}, Contradiction},
		{[]WaitReason{UncertainResult}, UncertainResult},
	}
	for _, c := range cases {
		if got, ok := Primary(c.in); !ok || got != c.want {
			t.Fatalf("Primary(%v) = %s, want %s", c.in, got, c.want)
		}
	}
	if _, ok := Primary(nil); ok {
		t.Fatal("no reason has no primary")
	}
	in := blockedW()
	in.Reasons = nil
	if _, err := Build(in); err == nil {
		t.Fatal("a report without a wait reason was built")
	}
}

func lossOffer() *AcceptLoss {
	return &AcceptLoss{Cuts: []Cut{{Volume: id(2), Serial: 2}}, Suffixes: []Suffix{{Stream: stream(14), After: 0}}, ExcludedSlots: 1}
}

func TestAcceptLossOnlyWhenEveryPreconditionHolds(t *testing.T) {
	in := blockedW()
	in.AcceptLoss = lossOffer()
	v, _ := decode(t, in)
	if last := v.Choices[len(v.Choices)-1]; last.Action != "ACCEPT_LOSS" || last.AcceptLoss.Cuts[0].Serial != "2" || !last.AcceptLoss.UnknownOutcomes {
		t.Fatalf("offer %+v", v.Choices)
	}
	negatives := map[string]func(*Input){
		"recovering": func(in *Input) { in.Blocked = false },
		"exclusion none": func(in *Input) {
			in.Exclusions[3].Route = RouteNone
			in.Reasons = append(in.Reasons, ExclusionUnproven)
		},
		"exclusion absent": func(in *Input) { in.Exclusions = in.Exclusions[:3] },
		"contradiction":    func(in *Input) { in.Reasons = append(in.Reasons, Contradiction) },
	}
	for name, mutate := range negatives {
		t.Run(name, func(t *testing.T) {
			in := blockedW()
			in.AcceptLoss = lossOffer()
			mutate(&in)
			v, _ := decode(t, in)
			for _, c := range v.Choices {
				if c.Action == "ACCEPT_LOSS" {
					t.Fatal("ACCEPT_LOSS offered without its preconditions")
				}
			}
		})
	}
}

func TestSlotsAndRefsConvert(t *testing.T) {
	in := blockedW()
	g, req := ref(11, 5), id(40)
	commit := false
	in.Slots = []Slot{{Serial: 5, Grant: &g, Class: recovery.ClassStaged, Commit: &commit, Result: Pending, Request: &req}, {Serial: 6, Result: Indeterminate}}
	in.Contradictions = [][2]record.NormalRef{{ref(12, 1), ref(12, 2)}}
	in.Dependencies = []Dependency{{Kind: "anchor", Ref: ref(13, 1)}}
	in.Pins = []Pin{{Category: "snapshot", Stream: stream(13), ID: "s1"}}
	in.Usable = []Usable{{Kind: "source", Holder: launch(13), Ref: ref(13, 3)}}
	in.Promise = &record.TransitionPromise{Transition: id(30), RegistryRevision: 4, Epoch: 2, Term: 1}
	v, _ := decode(t, in)
	s := v.Slots[0]
	if s.Serial != "5" || s.Class != "staged" || *s.Choice != "DECLINE" || s.Result != "PENDING" || *s.Request != req.String() || s.Grant.Sequence != "5" {
		t.Fatalf("slot %+v", s)
	}
	if v.Slots[1].Class != "unknown" || v.Slots[1].Grant != nil || v.Slots[1].Choice != nil {
		t.Fatalf("unknown slot %+v", v.Slots[1])
	}
	if v.Promise.Epoch != "2" || v.Authorities[0].Volumes[0].Replicas[2] != id(13).String() || v.Authorities[0].Sequencer.Node != id(11).String() {
		t.Fatalf("promise %+v authorities %+v", v.Promise, v.Authorities)
	}
	h, err := record.NormalAuthorityHash(authority())
	if err != nil || v.Authorities[0].Hash != hexOf(h) {
		t.Fatalf("authority hash %s: %v", v.Authorities[0].Hash, err)
	}
}

func TestUnknownIssuedFrontierAloneIsUnknownOutcome(t *testing.T) {
	in := blockedW()
	in.Origins[3].Report, in.UnknownFrontier = Complete, false
	if v, _ := decode(t, in); !v.UnknownOutcomes {
		t.Fatal("an unknown issued frontier did not set unknown_outcomes")
	}
	through := uint64(4)
	in.Issued[0].IssuedThrough = &through
	if v, _ := decode(t, in); v.UnknownOutcomes {
		t.Fatal("unknown_outcomes set with everything known")
	}
}

func TestExclusionUnprovenReasonSuppressesLossOffer(t *testing.T) {
	in := blockedW()
	in.AcceptLoss = lossOffer()
	in.Reasons = append(in.Reasons, ExclusionUnproven)
	v, _ := decode(t, in)
	for _, c := range v.Choices {
		if c.Action == "ACCEPT_LOSS" {
			t.Fatal("ACCEPT_LOSS offered under exclusion-unproven")
		}
	}
}

func TestZeroLastRefIsNull(t *testing.T) {
	in := blockedW()
	in.Sources[0].Coverage.Last = record.NormalRef{}
	if v, _ := decode(t, in); v.Sources[0].Last != nil {
		t.Fatalf("zero ref encoded as %+v", v.Sources[0].Last)
	}
}
