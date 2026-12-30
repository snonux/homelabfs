package smokeadapter

import (
	"os/exec"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// What preflight asks a storage host, on FreeBSD itself.
func TestHealthQueriesOnFreeBSD(t *testing.T) {
	ask := func(line string) string {
		t.Helper()
		out, err := exec.Command("sh", "-c", "timeout -k 5 40 "+line).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", line, err, out)
		}
		return string(out)
	}
	if id := strings.Join(strings.Fields(ask(bootQuery)), ""); !bootText.MatchString(id) {
		t.Errorf("boot ID %q", id)
	}
	fields := strings.Fields(ask(placeQuery + labrunner.SmokeFormedRoot))
	if len(fields) < 7 || fields[len(fields)-6] == "" {
		t.Fatalf("place: %q", fields)
	}
	if kind := fields[len(fields)-6]; kind != "zfs" {
		t.Skipf("NOT TESTED: /var/db is on %s", kind)
	}
	pool, _, _ := strings.Cut(fields[len(fields)-7], "/")
	if got, want := ask(poolQuery+pool), pool+"\tONLINE\npool '"+pool+"' is healthy\n"; got != want {
		t.Errorf("pool: %q, want %q", got, want)
	}
}
