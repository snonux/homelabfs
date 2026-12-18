package storage

import (
	"context"
	"math"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// FutureWrite reserves one possible write receipt and complete sparse payload
// growth to End. It describes sizing obligations, never a selected operation.
type FutureWrite struct {
	Object fsapi.ObjectID
	End    int64
}

// ProjectedSourceBytes checks the exact known primitive projection plus bounded
// outstanding future writes/pins without allocating or copying payload bytes.
// The returned bound includes the source snapshot's eight-byte catalog/payload
// length prefixes. Future scalar widths/receipts/pins are conservative maxima;
// none of these sizing values is a journal record, claim or source proof.
//
// reserveReleases also keeps room for the release of every pin that is active
// after ops, and of the extra pins (task mv4). The catalog never shrinks, and
// a pin's HandleRelease grows it by exactly one receipt and one byte (Active
// turning from true to false; installCatalog changes nothing else for it), so
// the number of active pins times that is all that cleanup can still need.
// Charging it to whatever takes the pin means a release always fits later:
// it turns its own share of the reserve into its real, never wider receipt,
// and no other operation is ever granted those bytes. Callers leave it off
// only for the releases themselves (so that they may use what was kept for
// them even on a catalog that was filled before the reserve existed) and for
// exact sizing of a known projection.
func ProjectedSourceBytes(ctx context.Context, image Image, ops []Operation, future []FutureWrite, extraPins int, reserveReleases bool, limits Limits, maxBytes int64) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if extraPins < 0 || extraPins > 1 || len(future) > 64 {
		return 0, fsapi.Invalid
	}
	if err := projectionBounds(Snapshot{Image: image}, ops, limits, maxBytes); err != nil {
		return 0, err
	}
	if _, err := framedImageBytes(image, limits, maxBytes); err != nil {
		return 0, err
	}
	catalog, err := projectionCatalog(image, limits)
	if err != nil {
		return 0, err
	}
	for _, op := range ops {
		if err = projectOperation(catalog, nil, op, maxBytes); err != nil {
			return 0, err
		}
	}
	projected, err := projectionImage(catalog)
	if err != nil {
		return 0, err
	}
	if err = growFutureWrites(&projected, catalog, future, maxBytes); err != nil {
		return 0, err
	}
	releases := 0
	if reserveReleases {
		releases = releaseActivePins(projected.Pins) + extraPins
	}
	if err = appendFutureEffects(&projected, catalog.config.Limits, len(future)+extraPins+releases, extraPins); err != nil {
		return 0, err
	}
	return framedImageBytes(projected, limits, maxBytes)
}

// releaseActivePins sizes every active pin of a projected image as released
// (the longer encoding) and returns how many there were: each still owes the
// catalog one HandleRelease receipt. pins is the projection's own slice.
func releaseActivePins(pins []Pin) int {
	active := 0
	for i := range pins {
		if pins[i].Active {
			pins[i].Active = false
			active++
		}
	}
	return active
}

// growFutureWrites sizes each object a future write names at its largest
// reserved end with the widest scalars a write can leave behind.
func growFutureWrites(projected *Image, catalog *Store, future []FutureWrite, maxBytes int64) error {
	projected.Objects = slices.Clone(projected.Objects)
	growth := map[fsapi.ObjectID]int64{}
	for _, write := range future {
		if write.End < 0 || write.End > maxBytes {
			return fsapi.NoSpace
		}
		object, ok := catalog.object(write.Object)
		if !ok || object.Attr.Kind != fsapi.Regular {
			return fsapi.Stale
		}
		growth[write.Object] = max(growth[write.Object], write.End)
	}
	for i := range projected.Objects {
		object := &projected.Objects[i]
		end, ok := growth[object.Attr.Object]
		if !ok {
			continue
		}
		object.Attr.Size = max(object.Attr.Size, end)
		object.Attr.Revision = math.MaxUint64
		object.Attr.UID = math.MaxUint32
		object.Attr.GID = math.MaxUint32
		object.Attr.Nlink = math.MaxUint64
		object.LedgerRevision = math.MaxUint64
		object.Attr.Atime = fsapi.Timestamp{Seconds: math.MinInt64, Nanoseconds: 999999999}
		object.Attr.Mtime = object.Attr.Atime
		object.Attr.Ctime = object.Attr.Atime
	}
	for i := range projected.Payloads {
		if end, ok := growth[projected.Payloads[i].Object]; ok {
			projected.Payloads[i].Size = max(projected.Payloads[i].Size, end)
		}
	}
	return nil
}

// appendFutureEffects adds the widest receipt for each of effects operations
// that are still to come (future writes, extra pins and reserved releases)
// and the extra pins themselves, sized as already released. The receipts
// count against Limits.Operations like applied ones, so a reserved release
// cannot fail on that limit either.
func appendFutureEffects(projected *Image, limits Limits, effects, extraPins int) error {
	if effects > limits.Operations-len(projected.Receipts) || extraPins > limits.Pins-len(projected.Pins) {
		return fsapi.NoSpace
	}
	// Fixed-width identities/digests here are representation sizing only. Unknown
	// future bytes are never materialized, and no ordinary Claim is constructed.
	var maximum fsapi.UUID
	for i := range maximum {
		maximum[i] = 255
	}
	for range effects {
		projected.Receipts = append(projected.Receipts, Receipt{Sequence: math.MaxUint64, ID: maximum})
	}
	for range extraPins {
		projected.Pins = append(projected.Pins, Pin{ID: maximum, Object: projected.Root, Generation: maximum, Incarnation: maximum, Active: false})
	}
	if effects > 0 {
		projected.Position.Sequence = math.MaxUint64
	}
	return nil
}

func framedImageBytes(image Image, limits Limits, maxBytes int64) (int64, error) {
	catalog, err := imageBytes(image, limits, maxBytes)
	if err != nil {
		return 0, err
	}
	total := catalog + 8
	if total > maxBytes {
		return 0, fsapi.NoSpace
	}
	for _, payload := range image.Payloads {
		if payload.Size < 0 || total > maxBytes-8 || payload.Size > maxBytes-total-8 {
			return 0, fsapi.NoSpace
		}
		total += 8 + payload.Size
	}
	return total, nil
}
