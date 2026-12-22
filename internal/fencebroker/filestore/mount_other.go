//go:build !freebsd

package filestore

import "fmt"

// The fence host runs FreeBSD. Elsewhere the check cannot pass.
func mountOf(path string) (Mount, error) {
	return Mount{}, fmt.Errorf("%w: %s: datasets are only known on FreeBSD", ErrInstall, path)
}
