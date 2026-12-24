package smokeadapter

// Attacks of the review of slice A2, second look: the authorization of cleanup and the
// probe's report.

import (
	"errors"
	"fmt"
	"os"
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

// D4: a report must say that the probe proved its one check, and with the inode number that
// it was given.
func TestReportWithoutItsCheckIsRefused(t *testing.T) {
	good := probeReport(t)
	inode := fmt.Sprintf(`"root_file_id":%d`, acceptedMount(t).RootFileID)
	for name, report := range map[string]string{
		"no check":             strings.Replace(good, `["nfs-mount-options"]`, `[]`, 1),
		"another check":        strings.Replace(good, `["nfs-mount-options"]`, `["bounded-mix"]`, 1),
		"one check more":       strings.Replace(good, `["nfs-mount-options"]`, `["nfs-mount-options","x"]`, 1),
		"no list of checks":    strings.Replace(good, `"checks":["nfs-mount-options"],`, ``, 1),
		"another inode number": strings.Replace(good, inode, `"root_file_id":7`, 1),
	} {
		l := newLab(t, "L01")
		if report == good {
			t.Fatalf("%s: nothing was changed", name)
		}
		l.answers[labProbe] = answer{out: report}
		if r, err := l.run(t); err != nil || slices.Contains(r.Checks, "live-mount-chain") || !strings.Contains(r.Message, "the probe compared with") {
			t.Errorf("%s: %q, %v", name, r.Message, err)
		}
	}
}

// D2: the daemon knows its digest only a moment after its start. L01 asks again, and takes
// the whole answer again, but not for ever and not at the cost of the probe.
func TestInventoryAsksAgainForTheBinary(t *testing.T) {
	const ask = "host " + daemonBinary + " nfs-status --config " + labConfig
	asked := func(l *lab) (n int) {
		for _, c := range l.calls(t) {
			if c == ask+"\n" {
				n++
			}
		}
		return n
	}
	l := newLab(t, "L01")
	whole := l.answers[ask].out
	without := strings.Replace(whole, `,"binary_sha256":"`+digest("the binary")+`"`, "", 1)
	if without == whole {
		t.Fatal("nothing was changed")
	}
	l.answers[ask] = answer{out: without}
	r, err := l.run(t)
	if err != nil || slices.Contains(r.Checks, "versions") || !slices.Contains(r.Checks, "owner-ready") || !strings.Contains(r.Message, "not proven yet") || asked(l) != 1+maxAsks {
		t.Errorf("%q, %q, %v, asked %d times", r.Checks, r.Message, err, asked(l))
	}
	// Known at the third time: the fake counts its own calls.
	l = newLab(t, "L01")
	l.answers[ask] = answer{out: without}
	l.write(t)
	raw, err := os.ReadFile(l.adapter.ssh)
	if err != nil {
		t.Fatal(err)
	}
	late := fmt.Sprintf("if [ \"$asked\" = '%s' ] && [ $(grep -c nfs-status '%s') -ge 3 ]; then echo '%s'; exit 0; fi\nif ", ask, l.log, strings.TrimSpace(whole))
	if err := writeProgram(l.adapter.ssh, strings.Replace(string(raw), "if ", late, 1)); err != nil {
		t.Fatal(err)
	}
	r, err = l.adapter.handle(within(t, time.Minute), l.req)
	if err != nil || !slices.Contains(r.Checks, "versions") || asked(l) != 3 {
		t.Errorf("%q, %q, %v, asked %d times", r.Checks, r.Message, err, asked(l))
	}
	if pauseFor(within(t, keepSeconds*time.Second), 0) || !pauseFor(within(t, (keepSeconds+5)*time.Second), 0) {
		t.Error("a pause takes the time of the rest, or there is none")
	}
}
