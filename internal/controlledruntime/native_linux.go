//go:build linux

package controlledruntime

import (
	"context"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fuseadapter"
)

func mountNative(context.Context, string, *fuseadapter.Shell) (*nativeMount, error) {
	return nil, fsapi.Unsupported
}
func openNativeTuple(context.Context, *nativeMount) error { return fsapi.Unsupported }
