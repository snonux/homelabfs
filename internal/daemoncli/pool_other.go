//go:build !freebsd

package daemoncli

import (
	"context"
	"fmt"
)

// poolFailmode is known only on FreeBSD, where the export runs. Elsewhere there is no restart.
func poolFailmode(_ context.Context, dir string) (pool, mode string, err error) {
	return "", "", fmt.Errorf("%s: the ZFS pool is only known on FreeBSD", dir)
}
