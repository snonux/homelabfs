package brokerend

import "errors"

// timeError is TIME_ERROR of ntp_adjtime(2) on FreeBSD and adjtimex(2) on Linux: the kernel says that the clock is not
// synchronized.
const timeError = 5

var errUnsynchronized = errors.New("the kernel does not call it synchronized")

// Synchronized asks the kernel whether the clock is synchronized, and changes nothing. That FreeBSD's kernel says it
// reliably is to be shown on f3. A system that this package does not know refuses.
func Synchronized() error {
	state, err := clockState()
	return stateError(state, err)
}

func stateError(state int, err error) error {
	switch {
	case err != nil:
		return err
	case state < 0 || state >= timeError:
		return errUnsynchronized
	}
	return nil
}
