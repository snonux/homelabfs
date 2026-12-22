package metrics

import (
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/recovery"
)

func adminInput(state string, age time.Duration) VolumeInput {
	return VolumeInput{Volume: volume, SnapshotAge: &age, OperationAge: new(time.Duration), Admin: &admin.Status{Volumes: []admin.VolumeStatus{{VolumeID: volume.String(), State: state}}}}
}

// Without a recovery status the volume's own admin state is reported, and a
// state outside the vocabulary or a missing row reports nothing.
func TestAdminStateWithoutRecoveryStatus(t *testing.T) {
	text := mustExpose(t, adminInput("BLOCKED", 0), &Drops{}, Config{})
	got := series(text, "homelabfs_admin_state{")
	if len(got) != 3 || !strings.HasPrefix(got[0], `homelabfs_admin_state{admin_state="BLOCKED"`) || !strings.HasSuffix(got[0], " 1") {
		t.Fatalf("admin state: %v", got)
	}
	other := adminInput("BLOCKED", 0)
	other.Admin.Volumes[0].VolumeID = nodeA.String()
	for name, in := range map[string]VolumeInput{"undefined state": adminInput("", 0), "another volume": other} {
		if got := series(mustExpose(t, in, &Drops{}, Config{}), "homelabfs_admin_state"); len(got) != 0 {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// A status outside the defined phases and holds is not ready, and claims no
// phase, hold or operator state.
func TestUndefinedStatusClaimsNoPhaseOrHold(t *testing.T) {
	text := mustExpose(t, VolumeInput{Volume: volume, Recovery: &recovery.Status{}}, &Drops{}, Config{})
	if got := series(text, `homelabfs_readiness{condition="serving_ready"`); len(got) != 1 || !strings.HasSuffix(got[0], " 0") {
		t.Fatalf("serving_ready: %v", got)
	}
	for _, p := range []string{"homelabfs_restart_phase", "homelabfs_restart_hold", "homelabfs_operator_needed"} {
		if got := series(text, p); len(got) != 0 {
			t.Errorf("%s claimed: %v", p, got)
		}
	}
}

// Ready needs positive, fresh evidence; live needs only an answer.
func TestProbe(t *testing.T) {
	serving := adminInput("SERVING", SnapshotMaxAge)
	closure := adminInput("SERVING", 0)
	closure.Recovery = &recovery.Status{Phase: recovery.Installing}
	served := adminInput("BLOCKED", 0)
	served.Recovery, served.ServingAdmitted = &recovery.Status{Phase: recovery.Serving}, true
	served.OperationAge = nil // replication-serve has no volume worker
	notAdmitted := served
	notAdmitted.ServingAdmitted = false
	noAge := adminInput("SERVING", 0)
	noAge.SnapshotAge = nil
	working := func(age time.Duration) VolumeInput {
		in := adminInput("SERVING", 0)
		in.OperationAge = &age
		return in
	}
	noWorker := adminInput("SERVING", 0)
	noWorker.OperationAge = nil
	fronted := func(serving bool) VolumeInput {
		in := adminInput("SERVING", 0)
		in.FrontendServing = &serving
		return in
	}
	for name, c := range map[string]struct {
		in     VolumeInput
		ready  bool
		reason string
	}{
		"serving volume":               {serving, true, ""},
		"serving closure":              {served, true, ""},
		"closure overrides the volume": {closure, false, "RECOVERING"},
		"recovering":                   {adminInput("RECOVERING", 0), false, "RECOVERING"},
		"blocked":                      {adminInput("BLOCKED", 0), false, "BLOCKED"},
		"stale snapshot":               {adminInput("SERVING", SnapshotMaxAge+time.Second), false, "stale"},
		"unknown snapshot age":         {noAge, false, "stale"},
		"busy worker":                  {working(SnapshotMaxAge), true, ""},
		"hung worker":                  {working(SnapshotMaxAge + time.Second), false, "one operation for 16 s"},
		"unknown operation age":        {noWorker, false, "unknown operation age"},
		"closure not admitted":         {notAdmitted, false, "not admitted"},
		"front end serving":            {fronted(true), true, ""},
		"front end held":               {fronted(false), false, "front end"},
		"no source":                    {VolumeInput{Volume: volume, SnapshotAge: new(time.Duration)}, false, "unknown"},
	} {
		h, err := Probe(mustExpose(t, c.in, &Drops{}, Config{}), volume)
		if err != nil || !h.Live || h.Ready != c.ready || !strings.Contains(h.Reason, c.reason) || (h.Reason == "") != c.ready {
			t.Errorf("%s: %+v %v", name, h, err)
		}
	}
	// Closure readiness decides alone, also against an admin state that
	// disagrees with it.
	text := strings.Replace(string(mustExpose(t, served, &Drops{}, Config{})), `{condition="serving_ready",volume="`+volume.String()+`"} 1`, `{condition="serving_ready",volume="`+volume.String()+`"} 0`, 1)
	if h, err := Probe([]byte(text), volume); err != nil || h.Ready || !strings.Contains(text, `admin_state="SERVING",volume="`+volume.String()+`"} 1`) {
		t.Errorf("serving_ready 0 with admin state SERVING: %+v %v", h, err)
	}
	reply := mustExpose(t, serving, &Drops{}, Config{})
	if h, err := Probe(reply, nodeA); err == nil || h.Live || h.Ready {
		t.Errorf("another volume's reply answered: %+v", h)
	}
	if h, err := Probe([]byte("garbage"), volume); err == nil || h.Live || h.Ready {
		t.Errorf("garbage answered: %+v", h)
	}
}
