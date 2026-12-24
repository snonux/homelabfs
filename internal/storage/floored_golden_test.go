package storage

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// goldenImage is a small image with every kind of record, by hand.
func goldenImage() Image {
	root, file, link := objectID(2), objectID(3), objectID(4)
	descriptor := func(id fsapi.ObjectID, kind fsapi.Kind, creation uint64) Descriptor {
		return Descriptor{Object: id, Kind: kind, Creation: uuid(creation)}
	}
	object := func(d Descriptor, size int64) Object {
		return Object{Descriptor: d, Attr: fsapi.Attr{Object: d.Object, Kind: d.Kind, Mode: 0o700, UID: 7, Nlink: 1, Size: size, Revision: 2, Mtime: fsapi.Timestamp{Seconds: 5, Nanoseconds: 6}}, LedgerRevision: 1}
	}
	top := object(descriptor(root, fsapi.Directory, 12), 0)
	top.Attr.Nlink, top.Parent = 2, &Parent{Object: root, Revision: 1}
	regular := object(descriptor(file, fsapi.Regular, 13), 4)
	regular.References = []Reference{{Parent: root, Name: "a\xff", Revision: 1}}
	symlink := object(descriptor(link, fsapi.Symlink, 14), 2)
	symlink.Text, symlink.References = []byte("to"), []Reference{{Parent: root, Name: "l", Revision: 3}}
	image := Image{Version: 1, Volume: uuid(1), Root: root, Position: fsapi.Position{Volume: uuid(1), Generation: uuid(8), Configuration: uuid(9), Epoch: 1, Sequence: 3},
		Objects:  []Object{top, regular, symlink},
		Entries:  []Entry{{Parent: root, Name: "a\xff", Revision: 1, Target: &file}, {Parent: root, Name: "gone", Revision: 2}, {Parent: root, Name: "l", Revision: 3, Target: &link}},
		Pins:     []Pin{{ID: uuid(30), Object: file, Generation: uuid(31), Incarnation: uuid(32), Active: true}},
		Retired:  []Descriptor{descriptor(objectID(5), fsapi.Regular, 15)},
		Payloads: []Payload{{Object: file, Size: 4, SHA256: PayloadDigest([]byte("data"))}}}
	for n := range uint64(3) {
		image.Receipts = append(image.Receipts, Receipt{Sequence: n + 1, ID: uuid(20 + n), SHA256: sha256.Sum256([]byte{byte(n)})})
	}
	return image
}

// An image without a receipt floor has the bytes that it had before there was one, and both
// pairs of functions agree about them (task 9d5, slice 6c6). The hash was taken from the
// software before the slice.
func TestReceiptFloorZeroKeepsTheBytes(t *testing.T) {
	raw, err := EncodeImage(goldenImage(), Limits{})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if got := hex.EncodeToString(sum[:]); len(raw) != goldenBytes || got != goldenHash {
		t.Fatalf("%d bytes with hash %s:\n%s", len(raw), got, raw)
	}
	if other, err := EncodeFloored(goldenImage(), Limits{}); err != nil || !bytes.Equal(other, raw) {
		t.Fatalf("EncodeFloored writes something else: %v", err)
	}
	for _, decode := range []func([]byte, Limits) (Image, error){DecodeImage, DecodeFloored} {
		if got, err := decode(raw, Limits{}); err != nil || !reflect.DeepEqual(got, goldenImage()) {
			t.Fatalf("read as %+v: %v", got, err)
		}
	}
}

const (
	goldenBytes = 4726
	goldenHash  = "c2da281cfa47898f4c9033f51cbca75e04c8d393d750abc3b5b1d7ec740c1b78"
)
