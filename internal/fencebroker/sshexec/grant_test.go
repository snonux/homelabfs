package sshexec

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
)

// The command behind a stop by broker-run, with the approval that it prints itself: the launch guard takes the launch of the printed line, and no other.
func TestGrantCommand(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	allow, err := codec.DecodeAllowlist(f.list)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.c.down(t.Context(), allow.Targets[0]); err == nil || !strings.Contains(err.Error(), "is not down") {
		t.Error("a guest that runs: ", err)
	}
	f.does(f.args...)
	f.out.Reset()
	args := []string{"grant", "-store", filepath.Join(f.dir, "store"), "-copy", filepath.Join(f.dir, "copy")}
	f.does(args...)
	paper := regexp.MustCompile(`\{"version".*\}`).FindString(f.out.String())
	at := f.put("grant.json", []byte(strings.Replace(paper, `"by":""`, `"by":"tester"`, 1)))
	for say, more := range map[string][]string{"usage": {"-approval", at}, "hfs-fence grant": {"-apply"}, "names hfs-test0": {"-approval", "/x/hfs-test0", "-apply"}} {
		if err := f.c.run(t.Context(), append(args[:5:5], more...)); err == nil || !strings.Contains(err.Error(), say) {
			t.Errorf("%s: %v", say, err)
		}
	}
	f.out.Reset()
	f.does(append(args[:5:5], "-approval", at, "-apply")...)
	line := regexp.MustCompile(`hfs-fence launch -store (\S+) -copy (\S+) -name hfs-test0 -launch (\S+) -incarnation (\S+)\n`).FindStringSubmatch(f.out.String())
	if line == nil || line[1] != args[2] || line[2] != args[4] {
		t.Fatal(f.out)
	}
	s, err := f.c.read(args[2], args[4])
	if err != nil {
		t.Fatal(err)
	}
	l := codec.NodeLaunch{Node: parsed(t, nodeUUID), Incarnation: parsed(t, line[4]), Launch: parsed(t, line[3])}
	old := codec.NodeLaunch{Node: l.Node, Incarnation: parsed(t, incarnation), Launch: parsed(t, launchUUID)}
	if err := fencebroker.PermitLaunch(s, parsed(t, vmUUID), l); err != nil || fencebroker.PermitLaunch(s, parsed(t, vmUUID), old) == nil {
		t.Error("not this launch alone may start: ", err)
	}
	if got := f.h.get("calls"); got != "vm stop hfs-test0\n" {
		t.Errorf("a grant did something at the host: %q", got)
	}
}
