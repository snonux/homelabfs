package ctxlock

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestLockEndsWithItsContext(t *testing.T) {
	var mu sync.Mutex
	over, end := context.WithCancel(t.Context())
	end()
	if err := Lock(over, &mu); err != nil {
		t.Fatalf("a free lock: %v", err)
	}
	if err := Lock(over, &mu); !errors.Is(err, context.Canceled) {
		t.Fatalf("a lock that is held: %v", err)
	}
	short, end := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer end()
	if err := Lock(short, &mu); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() { got <- Lock(t.Context(), &mu) }()
	mu.Unlock()
	if err := <-got; err != nil || mu.TryLock() {
		t.Fatalf("the one that waited does not have it: %v", err)
	}
	mu.Unlock()
}
