package brokerend

import (
	"errors"
	"fmt"
	"time"
)

// timeError is TIME_ERROR of ntp_adjtime(2) on FreeBSD and adjtimex(2) on Linux: the kernel says that the clock is not
// synchronized.
const timeError = 5

// maxClockError is the largest error of the clock that the kernel may think possible, and the only place that sets this limit.
// FreeBSD's kernel goes on calling a clock synchronized after its source is gone, but adds 500 µs a second to this
// error, and only a new sample takes it back. So a lost source is noticed after half an hour. Measured: 12 ms in a VM once ntpd
// had settled, 131 ms on f3.
//
// Provisional: ntpd may poll as rarely as every 1024 s, which is 0.51 s of growth, and skips a sample that is no better
// than an older one. So a healthy ntpd can pass 1 s for a while. That is safe, for the run then refuses, but a guest stays
// down longer. A day of readings on f3 decides whether the limit is raised. 16 s, as on Linux, is the upper end.
const maxClockError = time.Second

var errUnsynchronized = errors.New("the kernel does not call it synchronized")

// Synchronized asks the kernel whether the clock is synchronized and how wrong it may be, and changes nothing. It cannot see
// that somebody set the clock by hand: state and error stay as they are then. The comparison with the newest
// time in the records is the guard for that. A system that this package does not know refuses.
func Synchronized() error {
	state, maxError, err := clockState()
	return stateError(state, maxError, err)
}

func stateError(state int, maxError time.Duration, err error) error {
	switch {
	case err != nil:
		return err
	case state < 0 || state >= timeError:
		return errUnsynchronized
	case maxError < 0 || maxError > maxClockError:
		return fmt.Errorf("the kernel says that it may be wrong by %v, more than %v: its source is gone or not settled yet, or has given nothing new for a while", maxError, maxClockError)
	}
	return nil
}
