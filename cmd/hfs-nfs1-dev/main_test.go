package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/nfsbudget"
)

// cancelOnWrite stops serve once it has printed its ready line.
type cancelOnWrite struct {
	bytes.Buffer
	cancel context.CancelFunc
}

func (w *cancelOnWrite) Write(p []byte) (int, error) { defer w.cancel(); return w.Buffer.Write(p) }

func TestServeLogicalBytesBudget(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vol")
	if err := run(t.Context(), []string{"init", "--dir", dir}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	serve := []string{"serve", "--dir", dir, "--listen", addr, "--disposable-validation"}
	// Above the reviewed bound, below it, not whole MiB: refused before the
	// volume is opened.
	for _, n := range []string{"1073741824", "268435456", "1048576", "67108865", "-1"} {
		if err := run(t.Context(), append(serve, "--logical-bytes", n), io.Discard, io.Discard); !errors.Is(err, nfsbudget.ErrBudget) {
			t.Errorf("--logical-bytes %s: %v", n, err)
		}
	}
	for _, extra := range [][]string{nil, {"--logical-bytes", "67108864"}} {
		ctx, cancel := context.WithCancel(t.Context())
		out := &cancelOnWrite{cancel: cancel}
		err := run(ctx, append(append([]string{}, serve...), extra...), out, io.Discard)
		cancel()
		if err != nil || !strings.Contains(out.String(), `"listen"`) {
			t.Fatalf("serve %v: %v %q", extra, err, out.String())
		}
	}
}
