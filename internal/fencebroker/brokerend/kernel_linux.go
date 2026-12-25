package brokerend

import (
	"time"

	"golang.org/x/sys/unix"
)

func clockState() (int, time.Duration, error) {
	var t unix.Timex // no mode: it only reads
	state, err := unix.Adjtimex(&t)
	return state, time.Duration(t.Maxerror) * time.Microsecond, err
}
