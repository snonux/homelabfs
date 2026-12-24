package storage

import (
	"encoding/json"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Images with a receipt floor (task 9d5, slice 6c6; docs/design/Core-client-receipts.md).
// An image has a receipt for each mutation since the volume began, and in a logical view
// they count in the bytes of the volume. A view with a permanent ledger of operation IDs
// leaves out those that a checkpoint made needless.
//
// Whoever projects on such an image must hold a new operation to that ledger first: the
// image no longer knows the IDs of the receipts that went. No local store can, so none
// writes or reads one: its version is 1.1, and only the functions in this file know it.

// errReceiptFloor is the refusal of a local store, and of catalog version 1.0.
var errReceiptFloor = fmt.Errorf("%w: an image with a receipt floor is only for a view with a permanent ledger", fsapi.Unsupported)

// flooredWire is catalog version 1.1.
type flooredWire struct {
	imageWire
	ReceiptFloor uint64 `json:"receipt_floor"`
}

// withFloor is what is written for w: w itself without a floor, so that the bytes are those
// of version 1.0.
func withFloor(w imageWire, floor uint64) any {
	if floor == 0 {
		return w
	}
	w.Minor = 1
	return flooredWire{w, floor}
}

// RaiseReceiptFloor returns image without its receipts up to floor. A lower floor than it
// has changes nothing. The result shares everything with image.
func RaiseReceiptFloor(image Image, floor uint64) (Image, error) {
	if floor > image.Position.Sequence {
		return image, fmt.Errorf("%w: a receipt floor of %d in an image at %d", fsapi.Stale, floor, image.Position.Sequence)
	}
	if floor > image.ReceiptFloor {
		image.Receipts = slices.DeleteFunc(slices.Clone(image.Receipts), func(r Receipt) bool { return r.Sequence <= floor })
		image.ReceiptFloor = floor
	}
	return image, nil
}

// EncodeFloored is EncodeImage for images that may have a receipt floor: version 1.1 with
// one, and otherwise the same bytes.
func EncodeFloored(image Image, limits Limits) ([]byte, error) { return encodeImage(image, limits) }

// DecodeFloored is DecodeImage for what EncodeFloored writes.
func DecodeFloored(raw []byte, limits Limits) (Image, error) {
	var version struct {
		Minor uint16 `json:"minor"`
	}
	if json.Unmarshal(raw, &version) != nil || version.Minor != 1 {
		return DecodeImage(raw, limits) // it also names what is wrong
	}
	maxBytes := limits.FileBytes
	if maxBytes == 0 {
		maxBytes = 16 << 20
	}
	if int64(len(raw)) > maxBytes {
		return Image{}, fsapi.NoSpace
	}
	var w flooredWire
	if err := strictJSON(raw, &w); err != nil {
		return Image{}, err
	}
	if w.Minor != 1 || w.ReceiptFloor == 0 {
		return Image{}, fsapi.Invalid
	}
	return fromWire(w.imageWire, w.ReceiptFloor, limits)
}
