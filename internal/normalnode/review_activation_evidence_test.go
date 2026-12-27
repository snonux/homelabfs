package normalnode

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Each check must read the predecessor records again, even if the
// installation plan itself is still correct and the lengths match.
func TestReviewActivationEvidenceChain(t *testing.T) {
	for _, step := range []string{"excluding", "proof", "reconciling", "install-plan"} {
		t.Run(step, func(t *testing.T) {
			p, _, path := savedReplicaPlan(t)
			match, err := filepath.Glob(filepath.Join(filepath.Dir(path), "restart-"+step+"-v1-*"))
			if err != nil || len(match) != 1 {
				t.Fatal(match, err)
			}
			name := match[0]
			raw, err := os.ReadFile(name)
			if err != nil || len(raw) == 0 {
				t.Fatal("missing record", err)
			}
			raw[len(raw)/2] ^= 1
			if err := p.Intent(t.Context(), p.closure, recovery.Installing); err != nil {
				t.Fatal(err)
			}
			calls := 0
			p.activate = func(_ context.Context, _ record.Launch, verify func() error) error {
				calls++
				if err := verify(); err != nil {
					t.Fatal("original evidence refused", err)
				}
				if err := os.WriteFile(name, raw, 0600); err != nil {
					t.Fatal(err)
				}
				return verify()
			}
			if err := p.Register(t.Context(), p.successor); err == nil || calls != 1 {
				t.Fatalf("changed record after first check, calls %d, error %v", calls, err)
			}
			if err := p.Register(t.Context(), p.successor); !errors.Is(err, ErrNotReady) || calls != 1 {
				t.Fatalf("repeated activation, calls %d, error %v", calls, err)
			}
			if got, err := os.ReadFile(name); err != nil || !bytes.Equal(got, raw) {
				t.Fatal("changed evidence was not preserved", err)
			}
		})
	}
}

func TestReviewActivationEvidenceConsumption(t *testing.T) {
	for _, mode := range []string{"wrong launch", "failed new plan", "lost reply", "success"} {
		t.Run(mode, func(t *testing.T) {
			p, plan, _ := savedReplicaPlan(t)
			ctx := t.Context()
			calls := 0
			p.activate = func(_ context.Context, _ record.Launch, verify func() error) error {
				calls++
				if err := verify(); err != nil {
					t.Fatal(err)
				}
				if mode == "lost reply" {
					return context.DeadlineExceeded
				}
				return nil
			}
			if err := p.Register(ctx, p.successor); !errors.Is(err, ErrNotReady) || calls != 0 {
				t.Fatal("registered before installation intent")
			}
			if err := p.Intent(ctx, p.closure, recovery.Installing); err != nil {
				t.Fatal(err)
			}
			next, count, want := p.successor, 0, ErrNotReady
			switch mode {
			case "wrong launch":
				next = p.prior
			case "failed new plan":
				plan.SealDigest[0] ^= 1
				if err := p.save(ctx, plan); err == nil {
					t.Fatal("changed plan admitted")
				}
			case "lost reply":
				count, want = 1, context.DeadlineExceeded
			case "success":
				count, want = 1, nil
			}
			if err := p.Register(ctx, next); !errors.Is(err, want) || calls != count {
				t.Fatalf("first use, calls %d, error %v", calls, err)
			}
			if err := p.Register(ctx, p.successor); !errors.Is(err, ErrNotReady) || calls != count {
				t.Fatalf("second use, calls %d, error %v", calls, err)
			}
		})
	}
}
