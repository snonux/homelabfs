package storage

import "testing"

// What was measured on ZFS (FreeBSD 15.1, recordsize 128K, compression off): 512 bytes for an
// empty file and 4608 for one of 4 KiB.
func TestPayloadDiskHoldsOnZFS(t *testing.T) {
	const record = 128 << 10
	for _, tc := range []struct{ size, used int64 }{
		{0, 512}, {4096, 4608}, {1, 4608}, {record, record + 512},
		// Worked out: whole records, and two copies of one or two levels of indirect blocks.
		{record + 1, 2*record + 512 + 2*4096},
		{4<<20 + 1, 33*record + 512 + 2*2*4096},
		// Measured there: 7 files, the last one cut off, 36,352 bytes besides the records.
		{4<<20 + 5000, 33*record + 5194},
		// Records of 8 KiB, pointers not compressed, one more level.
		{64 << 20, 64<<20 + 512 + 2*8192*128 + 2*4096},
	} {
		if got := PayloadDisk(tc.size); got < tc.used {
			t.Errorf("a file of %d bytes takes %d, the bound is %d", tc.size, tc.used, got)
		}
		if got, most := PayloadDisk(tc.size), MostPayloadDisk(1, tc.size); got > most {
			t.Errorf("a file of %d bytes counts %d, the most is said to be %d", tc.size, got, most)
		}
	}
	if PayloadDisk(1<<62) <= 0 || PayloadDisk(-1) != PayloadDisk(0) {
		t.Error("an absurd size")
	}
	for size := int64(0); size < 64<<20; size = size*5/4 + 1 {
		if PayloadDisk(size) > PayloadDisk(size+1) || PayloadDisk(size) > MostPayloadDisk(1, size) {
			t.Fatalf("size %d", size)
		}
	}
}
