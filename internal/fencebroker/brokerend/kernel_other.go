//go:build !linux && !(freebsd && (amd64 || arm64))

package brokerend

import (
	"errors"
	"time"
)

func clockState() (int, time.Duration, error) {
	return 0, 0, errors.New("nobody can ask this kernel about its clock")
}
