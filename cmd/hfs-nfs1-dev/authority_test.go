package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/nfsfront"
)

func TestAuthorityLoopRevokesAndGrants(t *testing.T) {
	a := nfsfront.NewAuthority()
	if err := a.Grant(1); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sigs := make(chan os.Signal)
	pr, pw := io.Pipe()
	done := make(chan struct{})
	go func() { defer close(done); authorityLoop(ctx, a, sigs, pw) }()
	lines := bufio.NewScanner(pr)
	next := func(sig os.Signal) map[string]any {
		t.Helper()
		select {
		case sigs <- sig:
		case <-time.After(10 * time.Second):
			t.Fatal("loop not receiving")
		}
		if !lines.Scan() {
			t.Fatal("no line", lines.Err())
		}
		var m map[string]any
		if err := json.Unmarshal(lines.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	if m := next(syscall.SIGUSR1); m["authority"] != "revoked" || m["closed"] != true || m["serving"] != false || m["epoch"] != 1.0 {
		t.Fatal("revoke line", m)
	}
	if m := next(syscall.SIGUSR2); m["authority"] != "serving" || m["serving"] != true || m["epoch"] != 2.0 {
		t.Fatal("grant line", m)
	}
	// A grant while serving is refused and reported, never silently applied.
	if m := next(syscall.SIGUSR2); m["authority"] != "refused" || m["epoch"] != 2.0 || m["error"] == nil {
		t.Fatal("second grant line", m)
	}
	cancel()
	_ = pr.Close()
	<-done
}
