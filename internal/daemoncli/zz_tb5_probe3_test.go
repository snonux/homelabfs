package daemoncli

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"testing"
	"time"
)

// Probe of review tb5, round 3. For the review branch only, not to be merged.

// TestZZTb5Daemon is the daemon of TestZZTb5ExitStatus: main's own signal
// context and exit status, on loopback.
func TestZZTb5Daemon(t *testing.T) {
	file := os.Getenv("ZZ_TB5_CONFIG")
	if file == "" {
		t.Skip("only as the child of TestZZTb5ExitStatus")
	}
	testNFSLoopback, testNFSUnreservedPorts = true, true
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM) // as main does
	defer stop()
	if err := Run(ctx, []string{"nfs-serve", "--config", file, "--disposable-validation"}, os.Stdout, os.Stderr); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestZZTb5ExitStatus(t *testing.T) {
	withTestLoopback(t)
	term, fail, hold := syscall.SIGTERM, syscall.SIGUSR1, syscall.SIGUSR2
	for _, tc := range []struct {
		name string
		sigs []syscall.Signal
		gap  time.Duration
	}{
		{"SIGTERM", []syscall.Signal{term}, 0},
		{"SIGTERM twice at once", []syscall.Signal{term, term}, 0},
		{"SIGTERM twice, 2 ms apart", []syscall.Signal{term, term}, 2 * time.Millisecond},
		{"SIGUSR1, SIGTERM", []syscall.Signal{fail, term}, 200 * time.Millisecond},
		{"SIGUSR1, SIGTERM at once", []syscall.Signal{fail, term}, 0},
		{"SIGUSR1, SIGTERM twice", []syscall.Signal{fail, term, term}, 0},
		{"SIGUSR2, SIGTERM", []syscall.Signal{hold, term}, 200 * time.Millisecond},
		{"SIGUSR2, SIGUSR1, SIGTERM", []syscall.Signal{hold, fail, term}, 50 * time.Millisecond},
	} {
		got := map[int]int{}
		for range 5 {
			c, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
			cmd := exec.Command(os.Args[0], "-test.run=^TestZZTb5Daemon$")
			cmd.Env = append(os.Environ(), "ZZ_TB5_CONFIG="+file)
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			if line, err := bufio.NewReader(out).ReadString('\n'); err != nil {
				t.Fatal("no ready line:", line, err)
			}
			dialRPC(t, c.NFSListen).mountRoot(t) // a client is connected
			for i, s := range tc.sigs {
				if i > 0 {
					time.Sleep(tc.gap)
				}
				_ = cmd.Process.Signal(s)
			}
			_ = cmd.Wait()
			got[cmd.ProcessState.ExitCode()]++ // -1: ended by the signal
		}
		t.Logf("%s: exit status -> count %v", tc.name, got)
	}
}
