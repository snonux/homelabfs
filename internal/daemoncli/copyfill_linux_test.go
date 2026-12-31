//go:build linux

package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

// noDelivery is a file beside a config. Once it is there the helper sends no more copies to the
// node whose ID is its last argument. With noWrite its client rests: a node that is killed with
// a slot of its own open keeps everybody out until a takeover (Core-client-io.md).
const noDelivery, noWrite = "no-delivery", "no-write"

// TestUndeliveredHelper is node B in a process of its own, whose client writes all the time.
func TestUndeliveredHelper(t *testing.T) {
	config := os.Getenv(liveDaemon)
	if config == "" {
		t.Skip("only a helper")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	c, err := loadConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	opts := undeliveredOptions()
	cut := &bulkCut{to: os.Args[len(os.Args)-1]}
	opts.bulk = cut.dial
	go func() {
		for ; !present(filepath.Join(filepath.Dir(config), noDelivery)) && ctx.Err() == nil; time.Sleep(proofPause) {
		}
		cut.set(true)
		fmt.Println("cut off")
	}()
	serve, err := startReplicationServe(ctx, c, slog.New(slog.NewJSONHandler(os.Stderr, nil)), opts)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("launch", serve.node.Identity().Incarnation)
	go victimClient(ctx, serve, restsAt(config))
	if err := serve.run(ctx); err != nil {
		t.Fatal(err)
	}
}

// restsAt holds a victimClient once noWrite is there, and says so. It is asked between two writes, so none is open then.
func restsAt(config string) func(int) bool {
	told := false
	return func(int) bool {
		if !present(filepath.Join(filepath.Dir(config), noWrite)) {
			return false
		}
		if !told {
			fmt.Println("rests now")
			told = true
		}
		return true
	}
}

// rests waits for the word of restsAt. A pause without a write would not do: on a busy machine one write takes that long.
func (p *proof) rests(v *victimProcess) {
	p.t.Helper()
	p.await("a client that rests", func() bool { return len(v.said("rests")) == 1 })
}

func undeliveredOptions() serveOptions {
	opts := proofOptions()
	opts.checkpoints = everyFourSlots().checkpoints
	return opts
}

// B ends while its client writes, by kill -9 or in order, and its last frames never reached
// A's disk. The writes of C go on, far beyond the claims that A's view has room for.
func TestWritesGoOnWithoutTheLastFramesOfB(t *testing.T) {
	for _, how := range []string{"killed", "stopped"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			p := newProof(t, startEtcdMembers(t, 1), "", func(c *catchUpCluster) { c.retirement(true) })
			p.often = true
			p.serveBeside(1, exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestUndeliveredHelper$", p.configs[0].NodeID))
			b := p.victim()
			puts := func(name string) {
				if err := os.WriteFile(filepath.Join(filepath.Dir(configName(p.configs[1])), name), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			puts(noDelivery)
			p.await("the end of the delivery", func() bool { return len(b.said("cut")) == 1 })
			time.Sleep(1500 * time.Millisecond) // B writes on, and its own receiver checkpoints between
			if how == "killed" {
				puts(noWrite)
				p.rests(b)
			}
			if how == "killed" {
				b.kill9(t, p.configs[1])
			} else {
				b.ends(t)
			}
			p.goesOnFar(2, 150)
		})
	}
}

// goesOnFar waits for n more writes at node m, and for a pass of A that is fine behind them.
func (p *proof) goesOnFar(m, n int) {
	p.t.Helper()
	from := p.acknowledged(m)
	retired := func() (admin.Retirement, error) {
		lag, err := p.serves[0].catchUp.AdminReplicationLag(p.t.Context())
		if err == nil && lag.Retirement == nil {
			err = errors.New("no retirement")
		}
		if err != nil {
			return admin.Retirement{}, err
		}
		return *lag.Retirement, nil
	}
	defer func() {
		if p.t.Failed() {
			r, err := retired()
			p.t.Logf("%d of %d writes; retirement of A: %+v %v", p.acknowledged(m)-from, n, r, err)
		}
	}()
	eventually(p.t, "more writes at daemon "+itoa(m), func() error {
		if got := p.acknowledged(m) - from; got < n {
			return fmt.Errorf("%d of %d", got, n)
		}
		return nil
	})
	eventually(p.t, "a pass of A that is fine", func() error {
		if r, err := retired(); err != nil || r.State != "OK" || r.LastPass != "" {
			return fmt.Errorf("%+v %w", r, err)
		}
		return nil
	})
}
