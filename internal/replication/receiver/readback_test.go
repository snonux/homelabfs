package receiver

import (
	"testing"
	"time"
)

// A readback counts for its own directory, from its begin on and for less than the limit. An
// error of another reader takes it away, also from one that runs meanwhile.
func TestInstalledReadbackCountsOnlyAWholeOne(t *testing.T) {
	now := time.Unix(1000, 0)
	b := &InstalledReadback{Now: func() time.Time { return now }}
	if b.within("", time.Hour) || b.within("d", time.Hour) {
		t.Fatal("counts before the first readback")
	}
	whole := b.begin("d")
	now = now.Add(time.Minute)
	if b.within("d", time.Hour) {
		t.Fatal("counts before its end")
	}
	whole()
	if !b.within("d", 2*time.Minute) || b.within("d", time.Minute) || b.within("d", 0) || b.within("e", time.Hour) {
		t.Fatal("wants its directory, and the time since its begin below the limit")
	}
	now = now.Add(-time.Hour)
	if b.within("d", 2*time.Minute) {
		t.Fatal("counts though the clock went back")
	}
	now = now.Add(time.Hour)
	whole = b.begin("d")
	b.forget()
	whole()
	if b.within("d", time.Hour) {
		t.Fatal("counts though another reader found an error meanwhile")
	}
	var none *InstalledReadback
	none.begin("d")()
	none.forget()
	if none.within("d", time.Hour) {
		t.Fatal("a nil one remembers")
	}
}
