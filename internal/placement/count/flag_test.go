package count

import "testing"

func TestFlagMakesTheBucketsWindowsIncomplete(t *testing.T) {
	c := newCounter(t, launchB, 10, Config{})
	chargeOne(t, c, domainB, 1, 12, volA)
	if err := c.Flag(closureX, 12, FlagClock); err != nil {
		t.Fatal(err)
	}
	_, s := summarize(t, c, launchB, 14)
	if b := bucketByID(t, s, 12); b.Flags != FlagClock || b.Identities != 1 || s.Continuity != Incomplete {
		t.Fatalf("flagged bucket %+v, continuity %d", b, s.Continuity)
	}
	if _, s := summarize(t, c, launchB, 17); s.Continuity != Complete {
		t.Fatalf("window past the flagged bucket: continuity %d", s.Continuity)
	}
	for name, err := range map[string]error{
		"unknown closure": c.Flag(uid(0x99), 17, FlagClock), "no flag": c.Flag(closureX, 17, 0), "unknown flag": c.Flag(closureX, 17, 128),
		"bucket 0": c.Flag(closureX, 0, FlagClock), "bucket no longer live": c.Flag(closureX, 10, FlagClock),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
