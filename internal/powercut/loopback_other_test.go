//go:build !linux

package powercut

import "errors"

func addLoopback(_, _ string) error { return errors.New("only for the rehearsal on Linux") }
