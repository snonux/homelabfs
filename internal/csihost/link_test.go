//go:build linux

package csihost_test

import (
	"os/exec"
	"path"
	"slices"
	"strings"
	"testing"
)

// TestWhichCommandsLinkTheHostSide: each command that links a package of the host's
// side of CSI publication is named here, with what it links (sa5 review 2, M2). The
// four share internal/daemoncli. That only the key nfs_csi uses the packages there is not
// shown here, but by TestCSIKeyAbsentChangesNothing in that package. A further command
// needs a line here, and a reason in its review.
func TestWhichCommandsLinkTheHostSide(t *testing.T) {
	all := []string{"csihost", "csihostapi", "csirecord"}
	want := map[string][]string{
		"homelabfs":               all,
		"hfs-controlled-runtime":  all,
		"hfs-retained9p-operator": all,
		"hfs-runtime-prep":        all,
	}
	// The FreeBSD daemon is built with cgo, so files behind that build tag count too.
	for _, build := range [][2]string{{"linux", "0"}, {"linux", "1"}, {"freebsd", "0"}, {"freebsd", "1"}} {
		system := build[0] + " cgo " + build[1]
		cmd := exec.Command("go", "list", "-f", `{{.ImportPath}} {{join .Deps " "}}`, "../../cmd/...")
		cmd.Env = append(cmd.Environ(), "GOOS="+build[0], "CGO_ENABLED="+build[1])
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: go list: %v", system, err)
		}
		seen := 0
		for line := range strings.Lines(string(out)) {
			fields := strings.Fields(line)
			name := path.Base(fields[0])
			if _, ok := want[name]; ok {
				seen++
			}
			var linked []string
			for _, d := range fields[1:] {
				if p, ok := strings.CutPrefix(d, "git.buetow.org/homelabfs/internal/"); ok && slices.Contains(all, p) {
					linked = append(linked, p)
				}
			}
			slices.Sort(linked)
			if !slices.Equal(linked, want[name]) {
				t.Errorf("%s: %s links %v, want %v", system, name, linked, want[name])
			}
		}
		if seen != len(want) {
			t.Errorf("%s: %d of the %d named commands exist", system, seen, len(want))
		}
	}
}
