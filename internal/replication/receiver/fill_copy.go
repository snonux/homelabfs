package receiver

import (
	"context"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// OpenCopyToFill opens the copy of foreign stream s for disk-fill, and makes one that is not there. It takes frames as the origin's own journal
// does, in their order. The caller excludes a receiver on b.
func OpenCopyToFill(ctx context.Context, b segment.Backend, s record.OriginStream, limits segment.OriginLimits) (*segment.OriginSource, error) {
	if err := mkdirAll(ctx, b, replicaDirectory(s)); err != nil {
		return nil, err
	}
	return segment.OpenRollingOriginSource(ctx, replicaBackend{b}, s, limits)
}
