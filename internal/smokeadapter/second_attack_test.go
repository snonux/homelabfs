package smokeadapter

// Attacks of the review of slice A2, second look: the authorization of cleanup and the
// probe's report. A name that ends in Today holds a finding as it is now.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// Only the phase cleanup outlives the plan, and only the plan's time: it still needs the
// candidate, the record and a plan that has begun.
func TestCleanupAfterThePlanExpired(t *testing.T) {
	hour := time.Hour
	for name, tc := range map[string]struct {
		phase       string
		begun, ends time.Duration
		change      func(*lab)
		good        bool
	}{
		"cleanup, expired":               {"cleanup", -3 * hour, -hour, nil, true},
		"test, expired":                  {"test", -3 * hour, -hour, nil, false},
		"setup, expired":                 {"setup", -3 * hour, -hour, nil, false},
		"collect, expired":               {"collect", -3 * hour, -hour, nil, false},
		"no phase, expired":              {"", -3 * hour, -hour, nil, false},
		"odd spelling, expired":          {"Cleanup", -3 * hour, -hour, nil, false},
		"cleanup, not begun":             {"cleanup", hour, 2 * hour, nil, false},
		"cleanup, expired, no record":    {"cleanup", -3 * hour, -hour, func(l *lab) { l.pin(t, "deployment", "{}") }, false},
		"cleanup, expired, other key":    {"cleanup", -3 * hour, -hour, func(l *lab) { l.pin(t, "keys", "r0 "+hostKey(0)+"\nf0 "+hostKey(9)+"\n") }, false},
		"cleanup, expired, no candidate": {"cleanup", -3 * hour, -hour, func(l *lab) { l.adapter.stage1 = func(labrunner.Plan) error { return errors.New("no") } }, false},
	} {
		l := newLab(t, "L01") // L10 is not built; the rule goes by the phase
		now := time.Now()
		l.req.Step.Phase, l.req.Plan.Created, l.req.Plan.Expires = tc.phase, now.Add(tc.begun), now.Add(tc.ends)
		if tc.change != nil {
			tc.change(l)
		}
		r, err := l.run(t)
		if err != nil || (len(l.calls(t)) != 0) != tc.good {
			t.Errorf("%s: %q, %v, %q", name, r.Message, err, l.calls(t))
		}
	}
}

// The probe's report is held to the plan, the daemon and the table in every field that
// says where the mount leads.
func TestReportsOfAnotherMount(t *testing.T) {
	good := probeReport(t)
	swap := func(from, to string) string {
		if !strings.Contains(good, from) {
			t.Fatalf("%q is not in %q", from, good)
		}
		return strings.Replace(good, from, to, 1)
	}
	m := acceptedMount(t)
	for name, report := range map[string]string{
		"root on another device":   swap(fmt.Sprintf(`"root_device":%q`, m.RootDevice), `"root_device":"8:1"`),
		"no root device":           swap(fmt.Sprintf(`"root_device":%q`, m.RootDevice), `"root_device":""`),
		"parent on the same":       swap(fmt.Sprintf(`"parent_device":%q`, m.ParentDevice), fmt.Sprintf(`"parent_device":%q`, m.Device)),
		"no parent":                swap(fmt.Sprintf(`"parent_device":%q`, m.ParentDevice), `"parent_device":null`),
		"inode as a float":         swap(fmt.Sprintf(`"root_inode":%d`, m.RootInode), fmt.Sprintf(`"root_inode":%d.0`, m.RootInode)),
		"inode as text":            swap(fmt.Sprintf(`"root_inode":%d`, m.RootInode), fmt.Sprintf(`"root_inode":"%d"`, m.RootInode)),
		"inode in 53 bits":         swap(fmt.Sprintf(`"root_inode":%d`, m.RootInode), fmt.Sprintf(`"root_inode":%d`, uint64(float64(m.RootInode)))),
		"inode twice":              swap(`"root_inode"`, fmt.Sprintf(`"Root_Inode":7,"root_inode":%d,"root_inode"`, m.RootInode)),
		"another server's address": swap("addr=172.31.254.1\"", "addr=172.31.254.9\""),
		"another source":           swap(`"172.31.254.1:/"`, `"172.31.254.9:/"`),
		"a directory of it":        swap(`"root":"/"`, `"root":"/x"`),
		"another type":             swap(`"type":"nfs"`, `"type":"nfs4"`),
		"null mount":               `{"probe":"` + labrunner.SmokeProbe + `","uncertain_children":[],"nfs":null}` + "\n",
		"error of another form":    swap(`{"checks"`, `{"error":{"a":1},"checks"`),
		"error in capitals":        swap(`{"checks"`, `{"ERROR":"x","checks"`),
	} {
		l := newLab(t, "L01")
		l.answers[labProbe] = answer{out: report}
		r, err := l.run(t)
		if err == nil && slices.Contains(r.Checks, "live-mount-chain") || err != nil && !isUncertain(err) {
			t.Errorf("%s: %q, %q, %v", name, r.Checks, r.Message, err)
		}
	}
}

// D4: what the probe itself says that it proved, and which inode number it compared with,
// is not looked at. The pinned probe never prints such a report.
func TestReportWithoutItsCheckPassesToday(t *testing.T) {
	good := probeReport(t)
	inode := fmt.Sprintf(`"root_file_id":%d`, acceptedMount(t).RootFileID)
	for name, report := range map[string]string{
		"no check":             strings.Replace(good, `["nfs-mount-options"]`, `[]`, 1),
		"another inode number": strings.Replace(good, inode, `"root_file_id":7`, 1),
	} {
		l := newLab(t, "L01")
		if report == good {
			t.Fatalf("%s: nothing was changed", name)
		}
		l.answers[labProbe] = answer{out: report}
		if r, err := l.run(t); err != nil || !slices.Contains(r.Checks, "live-mount-chain") {
			t.Errorf("fixed: %s: %q, %v; turn this test round", name, r.Message, err)
		}
	}
}
