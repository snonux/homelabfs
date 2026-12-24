//go:build !linux

package smokeadapter

import "errors"

func withAddress([]string) error { return errors.New("only on Linux") }
