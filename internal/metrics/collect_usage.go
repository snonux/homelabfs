package metrics

import "git.buetow.org/homelabfs/internal/admin"

// collectUsage says what the volume uses, in the words of nfs-status. What is not known is
// absent, not 0.
func collectUsage(b *builder, u admin.Usage) {
	for _, f := range []struct {
		family string
		value  *uint64
	}{{famUsedBytes, u.UsedBytes}, {famDiskBytes, u.DiskBytes}, {famHistoryDiskBytes, u.HistoryDiskBytes}, {famDiskAge, u.DiskAgeSeconds}} {
		if f.value != nil {
			b.add(f.family, opMax, float64(*f.value))
		}
	}
}
