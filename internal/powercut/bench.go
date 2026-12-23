package powercut

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// Workloads of the record size measurement. The bytes that reach the disk are
// counted outside, from the pool's device.
const (
	// BenchPayload rewrites 64 KiB blocks at random places of a 32 MiB file.
	BenchPayload = "payload"
	// BenchIndex creates, renames and unlinks small files.
	BenchIndex = "index"
)

const (
	benchBlock = 64 << 10
	benchFile  = 32 << 20
)

// BenchResult is one measurement.
type BenchResult struct {
	Kind     string `json:"kind"`
	Commands int    `json:"commands"`
	// Bytes is the logical payload of the measured commands.
	Bytes int64 `json:"bytes"`
	MS    int64 `json:"ms"`
	P50US int64 `json:"p50_us"`
	P99US int64 `json:"p99_us"`
	MaxUS int64 `json:"max_us"`
}

// BenchInit makes the new volume of a measurement.
func BenchInit(ctx context.Context, dir string) error { return nfsdev.Init(ctx, dir, 0o700) }

// Bench runs n commands of a workload on the volume in dir, with the switches
// that the gate is about (Reuse on, default sizes), and times each one.
func Bench(ctx context.Context, dir, kind string, n int) (BenchResult, error) {
	r := BenchResult{Kind: kind}
	if n < 1 || kind != BenchPayload && kind != BenchIndex {
		return r, fmt.Errorf("powercut: workload %q with %d commands", kind, n)
	}
	c, err := openVolume(ctx, Job{Dir: dir, Reuse: true}, nfsdev.GateOptions{})
	if err != nil {
		return r, err
	}
	next := indexOps()
	if kind == BenchPayload {
		if next, err = c.payloadOps(); err != nil {
			return r, errors.Join(err, c.v.Close())
		}
	}
	times := make([]int64, 0, n)
	begin := time.Now()
	for range n {
		o := next()
		at := time.Now()
		if err := c.run(o); err != nil {
			return r, errors.Join(err, c.v.Close())
		}
		times = append(times, max(1, time.Since(at).Microseconds()))
		r.Bytes += int64(len(o.Data))
	}
	// The stop belongs to the measurement: it writes the last interval.
	err = c.v.Close()
	r.MS, r.Commands = max(1, time.Since(begin).Milliseconds()), n
	slices.Sort(times)
	r.P50US, r.P99US, r.MaxUS = times[n/2], times[n*99/100], times[n-1]
	return r, err
}

// payloadOps fills the file, which is not measured, and returns the rewrites.
func (c *client) payloadOps() (func() Op, error) {
	rng := rand.New(rand.NewPCG(1, 1))
	block := func(at int64) Op {
		o := Op{Kind: "write", Name: "payload", Off: at * benchBlock, Data: make([]byte, benchBlock)}
		fill(rng, o.Data)
		return o
	}
	if _, err := c.must(fsapi.Command{Operation: fsapi.Lookup, Parent: c.v.Info.Root, Name: "payload"}); err != nil {
		if err := c.run(Op{Kind: "create", Name: "payload"}); err != nil {
			return nil, err
		}
	}
	for i := range int64(benchFile / benchBlock) {
		if err := c.run(block(i)); err != nil {
			return nil, err
		}
	}
	return func() Op { return block(rng.Int64N(benchFile / benchBlock)) }, nil
}

// indexOps creates a file, writes 100 bytes, renames it, and unlinks the one
// from 64 files before.
func indexOps() func() Op {
	var queue []Op
	n := 0
	return func() Op {
		if len(queue) == 0 {
			n++
			a, b := fmt.Sprintf("a%06d", n), fmt.Sprintf("b%06d", n)
			queue = []Op{{Kind: "create", Name: a}, {Kind: "write", Name: a, Data: make([]byte, 100)}, {Kind: "rename", Name: a, To: b}}
			if n > 64 {
				queue = append(queue, Op{Kind: "unlink", Name: fmt.Sprintf("b%06d", n-64)})
			}
		}
		o := queue[0]
		queue = queue[1:]
		return o
	}
}
