//go:build !linux && !(freebsd && (amd64 || arm64))

package launchguard

import "errors"

func readKernel() (firmware, system string, boot []byte, err error) {
	return "", "", nil, errors.New("nobody can ask this kernel for its boot")
}
