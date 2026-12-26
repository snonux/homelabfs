package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// An origin intent has no field for CREATE times. Both times together, and
// AtimeNow, must be refused rather than planned as a file without a verifier.
func TestReviewAstraIntentRefusesCreateTimes(t *testing.T) {
	at, mt := fsapi.Timestamp{Seconds: 9}, fsapi.Timestamp{Seconds: 8}
	c := intentCommands()["create"]
	c.Attributes = fsapi.Attributes{Atime: &at, Mtime: &mt}
	if _, err := intentOf(c, fsapi.ObjectID{}, nil); err == nil {
		t.Fatal("both times accepted")
	}
	c = intentCommands()["create"]
	c.Attributes.AtimeNow = true
	if _, err := intentOf(c, fsapi.ObjectID{}, nil); err == nil {
		t.Fatal("atime now accepted")
	}
	plain, err := intentOf(intentCommands()["create"], fsapi.ObjectID{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	back, _, err := commandOf(plain, intentCommands()["create"].Mount)
	if err != nil || back.Attributes != (fsapi.Attributes{}) {
		t.Fatal("commandOf invented times", back.Attributes, err)
	}
}
