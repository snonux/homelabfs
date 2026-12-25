package record

import (
	"slices"
	"testing"
)

// The refusal tables of part 12, typed off from the text and not from the code: for each
// verdict and reason the fields that may be set. Everything else must be zero.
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
	_, back := stepHeader()
	takes := func(r StepRefusal) bool { _, err := EncodeControl(NormalControl{back, r}); return err == nil }
	for verdict := uint8(0); verdict < 6; verdict++ {
		for reason := uint16(0); reason < 14; reason++ {
			fields, known := table[row{verdict, reason}]
			later := verdict >= 2 && verdict <= 4 && reason > 0 && !known
			if got := takes(stepRefusal(verdict, reason)); got != (known || later) {
				t.Errorf("verdict %d, reason %d: taken %v", verdict, reason, got)
			}
			if !known {
				continue
			}
			for _, field := range "petkowd" {
				r := stepRefusal(verdict, reason)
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

// Finding 19. A verdict of a later version is read as PERSON, but its reason keeps its number.
// The numbers are per verdict, so an old build takes it for a reason of its own.
func TestReviewT62ShowsAForeignReasonReadAsOnesOwn(t *testing.T) {
	_, back := stepHeader()
	later := stepRefusal(6, 10) // whatever 10 means under verdict 6
	b, err := EncodeControl(NormalControl{back, later})
	if err != nil {
		t.Fatal(err)
	}
	c, err := DecodeControl(b)
	if err != nil {
		t.Fatal(err)
	}
	r := c.Payload.(StepRefusal)
	if r.ReadVerdict() != StepPerson || r.Reason != StepPersonRevisionAhead {
		t.Fatal("cured: the pair no longer reads as PERSON(revision-ahead)")
	}
}

// Finding 20. The launch that was asked says that it is another launch. CheckStepReply takes it,
// and the asker then leaves a living launch to C3, which stops its guest.
func TestReviewT62ShowsTheAskedLaunchDenyingItself(t *testing.T) {
	there, back := stepHeader()
	q := stepAsk(19, StepClose{Predecessor: there.Authority})
	q.To = there.Receiver
	r := stepRefusal(StepOtherLaunch, 0)
	r.Step = 19
	if err := CheckStepReply(NormalControl{there, q}, NormalControl{back, r}); err != nil {
		t.Fatal("cured:", err)
	}
}

// Finding 21. A field that the table names may be missing: NEVER(registry-revision) without the
// kept revision, and revision-ahead without the node's own. Zero is no value of either.
func TestReviewT62ShowsARefusalWithoutItsNumber(t *testing.T) {
	_, back := stepHeader()
	for _, r := range []StepRefusal{stepRefusal(StepNever, StepNeverRevision), stepRefusal(StepPerson, StepPersonRevisionAhead)} {
		if _, err := EncodeControl(NormalControl{back, r}); err != nil {
			t.Fatal("cured:", err)
		}
	}
}
