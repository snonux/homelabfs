package record

import (
	"testing"
)

// The kind of the beginning is that of the frame, from the first length on that has it, and none before.
func TestReviewT15BegunShowsItsKind(t *testing.T) {
	r, _ := closeWithCuts(t)
	raw, err := EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	for n := range raw {
		want := ref.Kind
		if n < 14 {
			want = 0
		}
		if got := Begun(r.Stream, 7, raw[:n]); got.Kind != want || got.Stream != r.Stream || got.Sequence != 7 {
			t.Fatalf("%d bytes: %+v", n, got)
		}
	}
}

// Two builds do not understand each other's holdings, in neither direction, also if no copy has a beginning: the list is always there.
func TestReviewT15BegunBetweenTwoBuilds(t *testing.T) {
	raw, err := EncodeReportHoldings(ReportHoldings{Most: 9})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeReportHoldings(raw[:len(raw)-4]); err == nil { // as a build before this one sends it
		t.Fatal("the holdings of an older build are taken")
	}
	if h, err := DecodeReportHoldings(raw); err != nil || len(h.Began) != 0 {
		t.Fatal(h, err)
	}
}
