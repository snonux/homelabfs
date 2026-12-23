//go:build linux

package csicommand

import (
	"context"
	"crypto/x509"
	"log/slog"
	"maps"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/metrics"
)

const (
	day = 24 * time.Hour
	// expiryWarning is how long before the end of the credentials the log warns.
	expiryWarning = 14 * day
)

// firstEnd is the time from which one of the certificates is no longer valid.
func firstEnd(certificates ...*x509.Certificate) (end time.Time) {
	for _, c := range certificates {
		if end.IsZero() || c.NotAfter.Before(end) {
			end = c.NotAfter
		}
	}
	return end
}

// firstOf is the end that comes first.
func firstOf(ends map[string]time.Time) time.Time {
	return slices.MinFunc(slices.Collect(maps.Values(ends)), time.Time.Compare)
}

// watchExpiry logs when the credentials end: once at the start, and daily from
// expiryWarning before. After the end the host refuses every call, and a umount
// has to ask the host first, so that one is an error. It changes nothing: the files
// are read once, and only a new driver reads them again.
func watchExpiry(ctx context.Context, ends time.Time, log *slog.Logger) {
	until := ends.UTC().Format(time.RFC3339)
	log.Info("credentials", "valid_until", until)
	for {
		left := time.Until(ends)
		next := min(left, day)
		switch {
		case left <= 0:
			log.Error("the credentials have expired: nothing can be mounted or unmounted until they are replaced and the driver restarts", "valid_until", until)
			next = day
		case left <= expiryWarning:
			log.Warn("the credentials expire soon: replace them and restart the driver", "valid_until", until)
		default:
			next = min(left-expiryWarning, day) // not longer: the clock can be set
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

func expiryMetric(ends time.Time) metrics.Family {
	return metrics.Family{Name: "homelabfs_csi_credentials_expiry_timestamp_seconds", Type: metrics.Gauge,
		Help: "Unix time from which the node's certificate or its host's CA is no longer valid.", Samples: []metrics.Sample{{Value: float64(ends.Unix())}}}
}
