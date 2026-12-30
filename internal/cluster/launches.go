package cluster

import (
	"context"
	"fmt"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// maxLaunches bounds the starts of one control directory, as recordOrder does.
const maxLaunches = 4096

// Launches lists the incarnation of every start that disk, a node's control directory, has recorded, in no order
// of time. Every start adds one before it does anything else and nothing removes any, so no launch of the node
// that ever acted is missing. One that failed in its start is there too. It only reads; a name that no start
// makes is an error.
func Launches(ctx context.Context, disk vfs.Discovery) ([]fsapi.UUID, error) {
	entries, err := listBounded(ctx, disk, incarnationsDir, maxLaunches)
	if err != nil {
		return nil, fmt.Errorf("the starts of this node: %w", err)
	}
	var out []fsapi.UUID
	for _, e := range entries {
		text, ok := strings.CutSuffix(e.Name, ".json")
		id, err := fsapi.ParseUUID(text)
		if !ok || err != nil || !id.Valid() || id.String() != text {
			return nil, fmt.Errorf("the starts of this node: %s/%s is none", incarnationsDir, e.Name)
		}
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("the starts of this node: %s is empty", incarnationsDir)
	}
	return out, nil
}
