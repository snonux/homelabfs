package snapshot

import (
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
)

var barrierKinds = []uint16{BarrierKind}

// EncodeBarrier validates v and returns its kind 24 payload bytes.
func EncodeBarrier(v Barrier) ([]byte, error) { return record.EncodeSnapshotPayload(v) }

// EncodeHoldAck validates v and returns its kind 25 payload bytes.
func EncodeHoldAck(v HoldAck) ([]byte, error) { return record.EncodeSnapshotPayload(v) }

// EncodeRelease validates v and returns its kind 26 payload bytes.
func EncodeRelease(v BackupRelease) ([]byte, error) { return record.EncodeSnapshotPayload(v) }

// DecodeBarrier decodes and validates exact kind 24 payload bytes.
func DecodeBarrier(b []byte) (Barrier, error) {
	v, err := decode[Barrier](BarrierKind, b)
	v.Cuts, v.Floors, v.Acks = absent(v.Cuts), absent(v.Floors), absent(v.Acks)
	return v, err
}

// DecodeHoldAck decodes and validates exact kind 25 payload bytes.
func DecodeHoldAck(b []byte) (HoldAck, error) {
	v, err := decode[HoldAck](HoldAckKind, b)
	v.Children = absent(v.Children)
	return v, err
}

// DecodeRelease decodes and validates exact kind 26 payload bytes.
func DecodeRelease(b []byte) (BackupRelease, error) {
	v, err := decode[BackupRelease](ReleaseKind, b)
	v.Released, v.Installed = absent(v.Released), absent(v.Installed)
	return v, err
}

func decode[T any](kind uint16, b []byte) (T, error) {
	v, err := record.DecodeSnapshotPayload(kind, b)
	if err != nil {
		var zero T
		return zero, err
	}
	return v.(T), nil
}

// absent is nil for an empty array: a decoded record equals the one encoded.
func absent[T any](s []T) []T {
	if len(s) == 0 {
		return nil
	}
	return s
}

// checkDataset applies the allowlist dataset name rule: 1..255 bytes, no
// '@', '#' or NUL.
func checkDataset(s string) error {
	if len(s) == 0 || len(s) > 255 || strings.ContainsAny(s, "@#\x00") {
		return bad("dataset name %q", s)
	}
	return nil
}

func checkBounded(n int) func(string) error {
	return func(s string) error {
		if len(s) == 0 || len(s) > n || strings.ContainsRune(s, 0) {
			return bad("string length/NUL")
		}
		return nil
	}
}

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
