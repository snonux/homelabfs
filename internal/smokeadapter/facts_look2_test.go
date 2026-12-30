package smokeadapter

import (
	"errors"
	"math"
	"math/rand/v2"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// comparedAt is what two answers say, to whole seconds, that the daemon gave at the uptimes
// created and asked, when its looks had begun at the uptimes first and second.
func comparedAt(created, first, asked, second float64, was, is uint64, floor int64) hostCompared {
	host := func(at, look float64, free uint64) *admin.Host {
		total, age := uint64(math.MaxUint64), uint64(at-look)
		return &admin.Host{BootID: strings.Repeat("0a", 16), UptimeSeconds: uint64(at), FSTotalBytes: &total, FSFreeBytes: &free, FSAgeSeconds: &age}
	}
	return hostCompared{Before: &hostBefore{Generation: "g", Host: host(created, first, was)}, After: hostBefore{Generation: "g", Host: host(asked, second, is)}, MaxLessBytes: 1 << 30, MinFreeBytes: floor}
}

// The margin of two seconds: the look of create never passes for a new one, whatever the
// fractions of a second were, and one that began three seconds after the answer always does.
func TestMarginOfTheNewLook(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(1, 2))
	for range 200000 {
		created := 100 + 50*r.Float64()
		first := created - 11*r.Float64()
		asked := created + 58*r.Float64()
		if asked-first >= maxFSAge {
			continue
		}
		if err := comparedAt(created, first, asked, first, 5<<30, 5<<30, 1).space(); !errors.Is(err, errSameLook) {
			t.Fatalf("created %f, looked %f, asked %f: %v", created, first, asked, err)
		}
		later := created + 3 + 10*r.Float64()
		if err := comparedAt(created, first, later+20*r.Float64(), later, 5<<30, 5<<30, 1).space(); err != nil {
			t.Fatalf("created %f, looked again %f: %v", created, later, err)
		}
	}
}

// The floor at its ends: the numbers are signed in the plan and unsigned in the answer.
func TestEndsOfTheFloor(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		was, is uint64
		floor   int64
		want    string
	}{
		"left out":               {5 << 30, 5 << 30, 0, "does not set live.min_free_bytes"},
		"below nothing":          {5 << 30, 5 << 30, -1, "does not set live.min_free_bytes"},
		"the least":              {1 << 30, 1, 1, ""},
		"nothing left":           {1 << 30, 0, 1, "0 bytes free"},
		"the most":               {5 << 30, 5 << 30, math.MaxInt64, "the plan wants"},
		"a file system above it": {math.MaxUint64, math.MaxUint64, math.MaxInt64, ""},
		"a loss from the top":    {math.MaxUint64, 1 << 62, 1, "less free than after create"},
	} {
		err := comparedAt(100, 95, 400, 390, tc.was, tc.is, tc.floor).space()
		if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A clean L10 that the records refuse leaves daemon and mount. The preservation after it
// finds all of it, and proves all that it can.
func TestPreservationAfterARefusedCleanL10(t *testing.T) {
	t.Parallel()
	for name, floor := range map[string]int64{"with a floor": 1 << 29, "without a floor": 0, "a floor that nothing has": math.MaxInt64} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := writing(t, failingL03).asks(t)
			m.req.Plan.Live.MinFreeBytes = floor
			m.record(t, func(r *made) { r.Before = beforeOf(t, plainFacts) })
			m.file(t, "facts", laterFacts().String())
			if r, err := m.step(t, "L03"); err != nil || r.Success {
				t.Fatalf("L03: %q, %v", r.Message, err)
			}
			calls := len(m.calls(t))
			r, err := m.step(t, "L10")
			if err != nil || r.Success || r.ClientsStopped || !strings.Contains(r.Message, "failure as its recorded end") || len(m.calls(t)) != calls {
				t.Fatalf("the clean one: %q, %v", r.Message, err)
			}
			m.preserves(t)
			if floor == 1<<29 {
				m.keptWith(t, 5000)
				return
			}
			r, err = m.step(t, "L10")
			if err != nil || r.Success || !r.ClientsStopped || !r.PreservedFailedData || len(r.RetainedVolumes) != 1 || m.exists("serving") || !m.exists(volumeAt+"/volume/volume.json") || !strings.HasPrefix(r.Message, "not proven: health-unchanged") {
				t.Errorf("%q, %+v, %v", r.Message, r, err)
			}
		})
	}
}

// A person calls a probe's failure "busy" or "not sent": that alone does not make it a clean run.
func TestExceptionsOfTheRecords(t *testing.T) {
	t.Parallel()
	busy := endIs(`"busy": false`, `"busy": true`)
	for name, tc := range map[string]struct{ key, end string }{
		"a busy probe":          {"L03-0.probe", busy},
		"a killed, busy probe":  {"L03-0.probe", strings.Replace(busy, `"exit": 0`, `"exit": 137`, 1)},
		"a probe not sent":      {"L03-0.probe", itDidNot},
		"a command of create":   {"create-9.volume-init", busy},
		"half a record":         {"L03-0.probe", `{"sent": true}`},
		"a stop that ran long":  {"L10-9.stop", endIs(`"exit": 0`, `"exit": 10`)},
		"a removal cut":         {"L10-9.remove", endIs(`"exit": 0`, `"exit": 137`)},
		"a command without end": {"L10-9.unmount", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			m.mustCreate(t)
			m.recordOf(t, "hfs-smoke-run-f0", tc.key, tc.end)
			calls := len(m.calls(t))
			if r, err := m.step(t, "L10"); r.Success || r.VolumeDeleted || len(m.calls(t)) != calls || !m.exists("serving") {
				t.Errorf("%q, %v", r.Message, err)
			}
		})
	}
}
