package fsapi

import "testing"

func astraTimes() (Timestamp, Timestamp) {
	return Timestamp{Seconds: 0x01020304}, Timestamp{Seconds: 0xa0b0c0d0}
}

func astraExclusive(at, mt *Timestamp) Command {
	return Command{Operation: Create, Name: "x", Mode: 0o600, Flags: OpenFlags{Access: ReadOnly, Create: true, Exclusive: true}, Attributes: Attributes{Atime: at, Mtime: mt}}
}

// Independent of the author's table: ValidateCreation is the gate that keeps
// a CREATE from dropping times, and from taking times it cannot store.
func TestReviewAstraValidateCreation(t *testing.T) {
	at, mt := astraTimes()
	ok := astraExclusive(&at, &mt)
	if err := ok.ValidateCreation(); err != nil {
		t.Fatal("exclusive create with times", err)
	}
	if err := astraExclusive(nil, nil).ValidateCreation(); err != nil {
		t.Fatal("exclusive create without times", err)
	}
	if err := astraExclusive(&at, nil).ValidateCreation(); err != nil {
		t.Fatal("exclusive create with only atime", err)
	}
	bad := Timestamp{Nanoseconds: 1_000_000_000}
	mode := uint16(0o600)
	cases := []Command{
		astraExclusive(&bad, &mt),
		{Operation: Create, Flags: OpenFlags{Create: true}, Attributes: Attributes{Atime: &at, Mtime: &mt}},
		{Operation: Mkdir, Attributes: Attributes{Atime: &at}},
		{Operation: SymlinkOp, Attributes: Attributes{Mtime: &mt}},
		{Operation: Create, Flags: OpenFlags{Create: true, Exclusive: true}, Attributes: Attributes{Atime: &at, Mode: &mode}},
		{Operation: Create, Flags: OpenFlags{Create: true, Exclusive: true}, Attributes: Attributes{AtimeNow: true}},
		{Operation: Create, Flags: OpenFlags{Create: true, Exclusive: true}, Attributes: Attributes{MtimeNow: true}},
	}
	for i, c := range cases {
		if err := c.ValidateCreation(); err != Invalid {
			t.Errorf("case %d: %v", i, err)
		}
	}
	if err := (Command{Operation: Setattr, Attributes: Attributes{Atime: &at, Mtime: &mt}}).ValidateCreation(); err != nil {
		t.Fatal("setattr is not a creation", err)
	}
}
