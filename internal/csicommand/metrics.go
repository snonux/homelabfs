//go:build linux

package csicommand

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"git.buetow.org/homelabfs/internal/csidriver"
	"git.buetow.org/homelabfs/internal/metrics"
)

const (
	metricsTemp  = ".homelabfs-csi.prom.new"
	metricsEvery = 30 * time.Second
)

// writeMetrics keeps DIR/homelabfs-csi-WORKER.prom for node_exporter's textfile
// collector, as docs/spec/Observability.md decided: no listener. It writes also
// without news, so that the file's age shows whether the driver runs, and once
// more when ctx ends. A file that cannot be written is logged, once per reason,
// and never stops the service.
func writeMetrics(ctx context.Context, dir *os.File, worker string, waits *csidriver.WaitMetrics, every time.Duration, log *slog.Logger) {
	last := ""
	write := func() {
		text, err := metrics.Encode(waits.Families())
		if err == nil {
			err = place(dir, metricsTemp, 0o644, bytes.NewReader(text), func() string { return "homelabfs-csi-" + worker + ".prom" })
		}
		if now := fmt.Sprint(err); err != nil && now != last {
			log.Error("metrics are not written", "error", now)
			last = now
		} else if err == nil {
			last = ""
		}
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		write()
		select {
		case <-ctx.Done():
			write()
			return
		case <-tick.C:
		}
	}
}
