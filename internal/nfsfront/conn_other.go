//go:build !linux && !freebsd

package nfsfront

import "errors"

// sendQueue cannot be read here, so a clean close always resets.
func sendQueue(int) (int, error) {
	return 0, errors.New("nfsfront: send queue unknown on this platform")
}
