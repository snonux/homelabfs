package storage

import "testing"

// What a file that was cut takes on ZFS (OpenZFS 2.2.2, the larger of sectors of 512 bytes and of 4 KiB),
// after a sync, and what the reserve counts for it.
func TestPayloadKept(t *testing.T) {
	const k = 1 << 10
	for _, tc := range []struct{ size, most, off, on int64 }{
		{128 * k, 128 * k, 131584, 131584},
		{64 * k, 128 * k, 131584, 70144},
		{1, 128 * k, 131584, 4608},
		{0, 128 * k, 512, 512},
		{100000, 1024 * k, 139776, 111104},
		{1, 1024 * k, 139776, 12800},
		{5000, 20000, 20992, 8704},
	} {
		kept := PayloadKept(tc.size, tc.most)
		if kept < tc.off || kept < tc.on || kept > max(tc.off, tc.on)+16*k {
			t.Errorf("%d bytes of a file that had %d: %d, and it takes %d or %d", tc.size, tc.most, kept, tc.off, tc.on)
		}
	}
	for size := int64(0); size < 600*k; size += 777 {
		if PayloadKept(size, size) != PayloadDisk(size) {
			t.Fatalf("%d bytes of a file that was never cut: %d, not %d", size, PayloadKept(size, size), PayloadDisk(size))
		}
	}
}
