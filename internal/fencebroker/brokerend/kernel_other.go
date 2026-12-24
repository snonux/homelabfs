//go:build !linux && !freebsd

package brokerend

import "errors"

func clockState() (int, error) { return 0, errors.New("nobody can ask this kernel about its clock") }
