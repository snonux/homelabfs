package fencehost

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerend"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerrun"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/grantrun"
)

// Run is one run of "hfs-fence broker-run" on this host, with the files that a person gives it: plans is the plans file, calls the folder of the asks
// and the answers, and approvals that of the approvals. Beside it no broker of Plan may run. What differs from the command: the way to the guests is
// this host's own, the key is in memory, and whether the clock is synchronized is not asked.
func (h *Host) Run(ctx context.Context, out io.Writer, plans, calls, approvals string) error {
	if h.cfg.Standing {
		return errStanding
	}
	if h.cfg.Read == nil {
		return errors.New("fencehost: nothing reads the store")
	}
	raw, err := os.ReadFile(plans) //nolint:gosec // of who runs the test
	if err != nil {
		return err
	}
	approved, err := brokerend.DecodePlans(raw)
	if err != nil {
		return err
	}
	h.mu.Lock()
	if h.broker != nil {
		h.mu.Unlock()
		return errors.New("fencehost: another broker holds the store")
	}
	h.mu.Unlock()
	store, second := filepath.Join(h.cfg.Dir, "store"), filepath.Join(h.cfg.Dir, "copy")
	return brokerrun.Run{Out: out, Clock: h.cfg.Clock, Synchronized: func() error { return nil }, Plans: approved, Host: executor{h}, Inventory: h.inventory(), Calls: calls,
		Kernel:   func() (fencebroker.Kernel, error) { return *h.kernel.Load(), nil },
		Read:     func() (fencebroker.Reader, error) { return h.cfg.Read(store, second) },
		Open:     func() (brokerend.Store, error) { return h.open() },
		Key:      func() (ed25519.PrivateKey, error) { return h.key, nil },
		Approval: func(name string) ([]byte, error) { return os.ReadFile(filepath.Join(approvals, name)) }, //nolint:gosec // of who runs the test
	}.Do(ctx)
}

// Grant is one run of "hfs-fence grant" on this host, with the bytes of an approval. Beside it no broker of Plan may run. The next Start of that guest
// takes the launch that was granted.
func (h *Host) Grant(ctx context.Context, out io.Writer, approval []byte) error {
	if h.cfg.Standing {
		return errStanding
	}
	store, second := filepath.Join(h.cfg.Dir, "store"), filepath.Join(h.cfg.Dir, "copy")
	return grantrun.Run{Out: out, Clock: h.cfg.Clock, Synchronized: func() error { return nil }, Approval: approval, Start: "hfs-fence launch -store STORE -copy COPY", Down: h.down,
		Read: func() (fencebroker.Reader, error) { return h.cfg.Read(store, second) },
		Open: func() (brokerend.Store, error) { return h.open() },
		Key:  func() (ed25519.PrivateKey, error) { return h.key, nil },
	}.Do(ctx)
}

func (h *Host) down(_ context.Context, t codec.EnrolledTarget) error {
	g, err := h.guest(func(g *guest) bool { return g.id == t.VM })
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if running, err := g.processes(); err != nil || len(running) != 0 {
		return errors.Join(fmt.Errorf("fencehost: %s runs: %v", g.name, running), err)
	}
	return nil
}

// Fenced says whether a guest needs a grant for its next start, and which launch of it an approval has to call over.
func (h *Host) Fenced(name string) (codec.Target, bool, error) {
	g, err := h.guest(func(g *guest) bool { return g.name == name })
	if err != nil {
		return codec.Target{}, false, err
	}
	s, err := h.cfg.Read(filepath.Join(h.cfg.Dir, "store"), filepath.Join(h.cfg.Dir, "copy"))
	if err != nil {
		return codec.Target{}, false, err
	}
	n, err := fencebroker.NextStartOf(s, g.id)
	if err != nil || n == nil {
		return codec.Target{}, false, err
	}
	return codec.Target{VM: g.id, Launch: n.Newest}, true, nil
}

// ArmLaunch implements brokerrun.Host. This host watches each VM from its start.
func (x executor) ArmLaunch(_ context.Context, c fencebroker.Call) error {
	g, err := x.hold(c)
	if err != nil {
		return err
	}
	defer g.mu.Unlock()
	if g.isOver() {
		return fmt.Errorf("fencehost: launch %v of %s has ended", c.Launch.Launch, g.name)
	}
	return nil
}
