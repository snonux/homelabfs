package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Second review of the cures (ad5). M4 and I4 ask the same question, so the view that I4 looks at is the one of M4 and is not built
// again. It is right only because the disk is read again each time: a frame more in A's copy stops the node, kept or not.
func TestReviewRC2TheViewOfI4IsThatOfM4(t *testing.T) {
	x := aWorld(t, 964)
	made := counted(x)
	if err := x.toM4(); err != nil {
		t.Fatal(err)
	}
	n := *made
	first, err := x.says(record.ReportView, 0)
	if err != nil || *made != n {
		t.Fatalf("%v; the view was built %d times more", err, *made-n)
	}
	if second, err := x.says(record.ReportView, 0); err != nil || *second.At != *first.At {
		t.Fatalf("%+v, before %+v: %v", second.At, first.At, err)
	}
	x.at(0).promise.Epoch++ // a promise that is not the one of what is kept
	if says, err := x.says(record.ReportView, 0); err == nil && says.Ends == "" {
		t.Fatalf("answered under another promise: %+v", says)
	}
}
