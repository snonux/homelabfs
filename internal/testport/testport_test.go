package testport

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
)

const (
	helperEnv = "HFS_TESTPORT_HELPER"
	processes = 4
	perHelper = 100
)

// TestReserveHelper is one of the processes of TestReserveAcrossProcesses: it
// reserves its ports, prints them and holds them until its input ends.
func TestReserveHelper(t *testing.T) {
	if os.Getenv(helperEnv) == "" {
		t.Skip("subprocess fixture only")
	}
	ports := make([]int, perHelper)
	for i := range ports {
		ports[i] = Reserve(t)
	}
	if err := json.NewEncoder(os.Stdout).Encode(ports); err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// No port is given out twice while its reservation lasts, in any process.
// With 400 of 5000 ports drawn at random, about 16 pairs would be equal
// without the guard.
func TestReserveAcrossProcesses(t *testing.T) {
	seen := map[int]int{}
	for p := range processes {
		cmd := exec.Command(os.Args[0], "-test.run=^TestReserveHelper$")
		cmd.Env = append(os.Environ(), helperEnv+"=1")
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = in.Close()
			_, _ = io.Copy(io.Discard, out)
			if err := cmd.Wait(); err != nil {
				t.Error(err)
			}
		})
		var ports []int
		if err := json.NewDecoder(out).Decode(&ports); err != nil || len(ports) != perHelper {
			t.Fatalf("process %d: %d ports, %v", p, len(ports), err)
		}
		for _, port := range ports {
			if port < firstPort || port >= firstPort+portCount {
				t.Fatalf("port %d is out of range", port)
			}
			if first, ok := seen[port]; ok {
				t.Fatalf("port %d reserved by processes %d and %d", port, first, p)
			}
			seen[port] = p
		}
	}
}

// The reservation does not stand in the server's way, also when it binds the
// port again, and it ends with the test.
func TestReservedPortServes(t *testing.T) {
	var port int
	t.Run("reserved", func(t *testing.T) {
		port = Reserve(t, "127.0.0.1")
		for range 2 {
			l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(port)))
			if err != nil {
				t.Fatal(err)
			}
			if err := l.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if guard, _, err := reserve(port, 1, nil); err == nil {
			_ = guard.Close()
			t.Fatal("reserved twice")
		}
	})
	// Another process may have reserved the port meanwhile, but not each time.
	for range 20 {
		guard, _, err := reserve(port, 1, nil)
		if err == nil {
			_ = guard.Close()
			return
		}
		t.Run("again", func(t *testing.T) { port = Reserve(t) })
	}
	t.Fatal("the reservation outlived its test")
}

// A port that a program outside this package listens on is not given out, and
// a bind fault other than a used port is reported, not passed over.
func TestReserveChecksHosts(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	if guard, _, err := reserve(l.Addr().(*net.TCPAddr).Port, 1, nil); err == nil {
		_ = guard.Close()
		t.Fatal("reserved a port in use")
	} else if !strings.Contains(err.Error(), "no free port") {
		t.Fatal(err)
	}
	if guard, _, err := reserve(firstPort, portCount, []string{"192.0.2.1"}); err == nil {
		_ = guard.Close()
		t.Fatal("reserved a port on a foreign address")
	} else if !errors.Is(err, syscall.EADDRNOTAVAIL) {
		t.Fatal(err)
	}
}
