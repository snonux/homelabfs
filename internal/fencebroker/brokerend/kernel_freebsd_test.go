//go:build amd64 || arm64

package brokerend

import (
	"os/exec"
	"regexp"
	"strconv"
	"testing"
	"time"
	"unsafe"
)

// The system's own ntptime(8) shows the same state and the same maximum error, so both are read from the right place.
func TestTheKernelsWordIsThatOfNtptime(t *testing.T) {
	if at := unsafe.Offsetof(timex{}.maxError); at != 24 {
		t.Fatalf("maxerror at %d", at)
	}
	out, _ := exec.CommandContext(t.Context(), "ntptime").CombinedOutput() // it fails if the clock is not synchronized
	state, maxError, err := clockState()
	if err != nil {
		t.Fatal(err)
	}
	code := regexp.MustCompile(`ntp_adjtime\(\) returns code (\d+)`).FindSubmatch(out)
	shown := regexp.MustCompile(`(?s)ntp_adjtime\(\).*maximum error (\d+) us`).FindSubmatch(out)
	if code == nil || shown == nil {
		t.Fatalf("not understood:\n%s", out)
	}
	us, err := strconv.ParseInt(string(shown[1]), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	later := maxError - time.Duration(us)*time.Microsecond
	if string(code[1]) != strconv.Itoa(state) || later < 0 || later > 5*time.Millisecond { // it grows by 0.5 ms a second
		t.Errorf("state %d, %v\n%s", state, maxError, out)
	}
}
