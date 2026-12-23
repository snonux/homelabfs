//go:build !(freebsd && amd64)

package vmproc

func newSystem() (system, error) { return nil, ErrUnsupported }
