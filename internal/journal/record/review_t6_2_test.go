package record

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

// The refusal tables of part 12, typed off from the text and not from the code: for each
// verdict and reason the fields that may be set (fullRefusal has the two that must be). Everything else must be zero.
func TestReviewT62TablesOfPart12(t *testing.T) {
	type row struct {
		verdict uint8
		reason  uint16
	}
	table := map[row]string{{1, 0}: "wd", {5, 0}: ""}
	for reason := uint16(1); reason <= 4; reason++ {
		table[row{2, reason}] = "wd"
	}
	for reason := uint16(1); reason <= 10; reason++ {
		table[row{3, reason}] = "p"
	}
	table[row{3, 1}], table[row{3, 2}] = "petk", "pet"
	for reason := uint16(1); reason <= 12; reason++ {
		table[row{4, reason}] = "d"
	}
	table[row{4, 10}] = "do"
	table[row{4, 13}], table[row{4, 14}], table[row{2, 5}] = "d", "", "" // since slices 6b and 6c
	table[row{4, 15}] = "d"                                              // since slice 6h
	_, back := stepHeader()
	takes := func(r StepRefusal) bool { _, err := EncodeControl(NormalControl{back, r}); return err == nil }
	for verdict := uint8(0); verdict < 6; verdict++ {
		for reason := uint16(0); reason < 16; reason++ {
			fields, known := table[row{verdict, reason}]
			later := verdict >= 2 && verdict <= 4 && reason > 0 && !known
			if got := takes(fullRefusal(verdict, reason)); got != (known || later) {
				t.Errorf("verdict %d, reason %d: taken %v", verdict, reason, got)
			}
			if !known {
				continue
			}
			for _, field := range "petkowd" {
				r := fullRefusal(verdict, reason)
				switch field {
				case 'p':
					r.Predecessor = stepHash(0xa1)
				case 'e':
					r.Epoch = 1
				case 't':
					r.Term = 1
				case 'k':
					r.Kept = 1
				case 'o':
					r.Own = 1
				case 'w':
					r.Waiting = 1
				case 'd':
					r.Detail = "d"
				}
				if want := slices.Contains([]rune(fields), field); takes(r) != want {
					t.Errorf("verdict %d, reason %d, field %c: want %v", verdict, reason, field, want)
				}
			}
		}
	}
}

// Finding 19, cured. A verdict of a later version is read as PERSON, and its reason as unknown: the
// numbers are per verdict. The fields still have what came, for showing.
func TestReviewT62AForeignReasonIsNotOnesOwn(t *testing.T) {
	_, back := stepHeader()
	b, err := EncodeControl(NormalControl{back, stepRefusal(6, 10)}) // whatever 10 means under verdict 6
	if err != nil {
		t.Fatal(err)
	}
	c, err := DecodeControl(b)
	if err != nil {
		t.Fatal(err)
	}
	r := c.Payload.(StepRefusal)
	if verdict, reason, known := r.Read(); verdict != StepPerson || reason != 0 || known || r.Reason != 10 {
		t.Fatal(verdict, reason, known, r)
	}
}

// Finding 20, cured. The launch that was asked cannot say that it is another launch; another one can.
func TestReviewT62TheAskedLaunchCannotDenyItself(t *testing.T) {
	there, back := stepHeader()
	q := stepAsk(19, StepClose{Predecessor: there.Authority})
	q.To = there.Receiver
	r := stepRefusal(StepOtherLaunch, 0)
	r.Step = 19
	if err := CheckStepReply(NormalControl{there, q}, NormalControl{back, r}); err == nil {
		t.Fatal("a launch denied itself")
	}
	q.To.Incarnation = fixtureUUID(0xee)
	if err := CheckStepReply(NormalControl{there, q}, NormalControl{back, r}); err != nil {
		t.Fatal("the later launch:", err)
	}
}

// Finding 21, cured. NEVER(registry-revision) without the kept revision, and revision-ahead without the
// node's own, are refused at both ends. Zero is no value of either.
func TestReviewT62ARefusalNeedsItsNumber(t *testing.T) {
	_, back := stepHeader()
	kept, own := stepRefusal(StepNever, StepNeverRevision), stepRefusal(StepPerson, StepPersonRevisionAhead)
	kept.Kept, own.Own = 9, 9
	for _, r := range []StepRefusal{kept, own} {
		b, err := EncodeControl(NormalControl{back, r})
		if err != nil {
			t.Fatal(err)
		}
		b[bytes.LastIndexByte(b[:len(b)-4], 9)] = 0 // the only 9 of the body
		fixCRC(b)
		if _, err := DecodeControl(b); err == nil || !strings.Contains(err.Error(), ": missing") {
			t.Fatalf("decoded without its number: %v", err)
		}
		r.Kept, r.Own = 0, 0
		if _, err := EncodeControl(NormalControl{back, r}); err == nil || !strings.Contains(err.Error(), ": missing") {
			t.Fatalf("encoded without its number: %v", err)
		}
	}
}
