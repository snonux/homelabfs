package daemoncli

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/emergency/hostreg"
)

// An emergency came and went since the start (hostreg.ErrChanged: only a new start judges that anew). That is neither an
// emergency nor a look that failed, for which a takeover would wait for ever (docs/reviews/REVIEW-ad5-t3.md, "T9c and T9d").
func TestReviewT9cAChangedRegistryIsAClassOfItsOwn(t *testing.T) {
	for _, c := range []struct {
		err            error
		there, changed bool
	}{
		{fmt.Errorf("%w: revision 3", hostreg.ErrChanged), false, true},
		{fmt.Errorf("x: %w", hostreg.ErrEmergency), true, false},
		{errors.Join(hostreg.ErrSlowLook), false, false},
		{nil, false, false},
	} {
		if isEmergency(c.err) != c.there || emergencyChanged(c.err) != c.changed {
			t.Errorf("%v: %v, %v", c.err, isEmergency(c.err), emergencyChanged(c.err))
		}
	}
	o := serveReplication(Config{AllOriginTakeover: true}, nil, nil).Takeover
	if o.EmergencyChanged == nil || !o.EmergencyChanged(hostreg.ErrChanged) || o.IsEmergency(hostreg.ErrChanged) {
		t.Fatal("the daemon does not tell its node")
	}
}
