package nativesuite

import (
	"regexp"
	"strings"
)

// The parts of a window that are tests of internal/daemoncli (tasks br3 and 205): failure rows with clients that write, on the
// guests of the window. The test itself reads and judges what the clients and the disks have; the judge only takes its word.

// rowPart begins the name of each.
const rowPart = "row-"

// Tests are these parts. The driver runs one only if it is named, and judges it by name.
var Tests = []Part{
	{"row-etcd-and-links", []string{"F03", "F04"}, tested("TestLabRowEtcdAndLinksThreeVMs")},
	{"row-slow-replica", []string{"D05"}, tested("TestLabRowSlowReplicaThreeVMs")},
	{"row-full-disk", []string{"D01"}, tested("TestLabRowFullDiskThreeVMs")},
	{"row-broken-disk", []string{"D01"}, tested("TestLabRowBrokenDiskThreeVMs")},
	{"row-slow-pair", []string{"D05"}, tested("TestLabRowSlowPairThreeVMs")},
}

// tested holds if the log of go test says once that this test passed, and ends well.
func tested(name string) func(*Check) {
	line := regexp.MustCompile(`(?m)^--- (PASS|FAIL|SKIP): (\S+) \((\S+)\)$`)
	return func(c *Check) {
		if c.Test == nil {
			c.unproven("%s left no log", name)
			return
		}
		all := line.FindAllStringSubmatch(*c.Test, -1)
		switch {
		case len(all) != 1 || all[0][2] != name:
			c.unproven("the log does not say once how %s ended", name)
		case all[0][1] == "FAIL":
			c.fail("%s failed", name)
		case all[0][1] == "SKIP":
			c.unproven("%s was skipped", name)
		case !strings.HasSuffix(strings.TrimSpace(*c.Test), "PASS"):
			c.unproven("the log goes on behind the end of %s", name)
		default:
			c.note("%s passed in %s", name, all[0][3])
		}
	}
}
