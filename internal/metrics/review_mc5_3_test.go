package metrics

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery"
)

// TestReviewSupervisorPrefixIsFree (third review of mc5): the bridge drops a whole reply for one
// family with this prefix, homelabfs_up included. So no family of the daemon may ever begin with it,
// the bridge's own ones neither.
func TestReviewSupervisorPrefixIsFree(t *testing.T) {
	for _, s := range catalog {
		if strings.HasPrefix(s.name, supervisorPrefix) {
			t.Errorf("%s: a daemon that has it loses all its metrics", s.name)
		}
	}
	if len(catalog) == 0 {
		t.Fatal("fixture: no catalog")
	}
}

// TestReviewUnknownFamiliesPass: a newer daemon's families that this bridge does not know still
// pass, also those whose name is near the supervisor's.
func TestReviewUnknownFamiliesPass(t *testing.T) {
	good := reply(t, volume, recovery.Status{Phase: recovery.Serving})
	for _, name := range []string{"homelabfs_supervised", "homelabfs_supervisors_total_new", "homelabfs_supervisor", "homelabfs_new"} {
		r := good
		r.Exposition = append([]byte(nil), good.Exposition...)
		r.Exposition = append(r.Exposition, "# HELP "+name+" x\n# TYPE "+name+" gauge\n"+name+`{volume="`+r.Volume.String()+"\"} 1\n"...)
		body, rejected, err := Merge(nodeA, []Reply{r}, bridgeNow)
		if err != nil || len(rejected) != 0 || !strings.Contains(string(body), "\n"+name+"{") {
			t.Errorf("%s: %v %v", name, rejected, err)
		}
	}
}
