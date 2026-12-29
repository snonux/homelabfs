package transport

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Attacks of the independent review of pr3 with a real kernel: two network namespaces, joined by
// the "tunnel" wg0 and by the "LAN" wire. What the peer reads after the tunnel broke came in clear.

const pr3Part = "HFS_TEST_PR3_PART"

func pr3Run(args ...string) error {
	if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %w: %s", args, err, out)
	}
	return nil
}

func pr3Self(part string) *exec.Cmd {
	cmd := exec.Command("unshare", "-n", "/proc/self/exe", "-test.run=^TestReviewPR3Part$", "-test.v")
	if exe, err := os.Executable(); err == nil {
		cmd.Args[2] = exe
	}
	cmd.Env = append(os.Environ(), pr3Part+"="+part)
	return cmd
}

// TestReviewPR3Part is one of the two machines.
func TestReviewPR3Part(t *testing.T) {
	part := os.Getenv(pr3Part)
	switch {
	case part == "":
		t.Skip("only as a helper")
	case part == "peer":
		pr3Peer(t)
	default:
		pr3Node(t, part)
	}
}

// pr3Peer reads its orders: when the node has made the links it listens, and it says all it reads.
func pr3Peer(t *testing.T) {
	in := bufio.NewReader(os.Stdin)
	fmt.Println("PEER here")
	_, _ = in.ReadString('\n')
	for _, c := range [][]string{{"ip", "addr", "add", "10.9.0.2/24", "dev", "wg0"}, {"ip", "link", "set", "wg0", "up"}, {"ip", "link", "set", "wire", "up"}} {
		if err := pr3Run(c...); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"all", "wg0", "wire"} {
		_ = os.WriteFile("/proc/sys/net/ipv4/conf/"+f+"/rp_filter", []byte("0"), 0o600)
	}
	l, err := net.Listen("tcp4", "10.9.0.2:7000")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				b := make([]byte, 64)
				for {
					n, err := c.Read(b)
					if err != nil {
						return
					}
					fmt.Printf("PEER read %s\n", b[:n])
					_, _ = c.Write([]byte("k"))
				}
			}()
		}
	}()
	fmt.Println("PEER listens")
	for {
		order, err := in.ReadString('\n')
		if err != nil {
			return
		}
		if err := pr3Run("ip", "link", "set", "wg0", strings.TrimSpace(order)); err != nil {
			t.Error(err)
		}
		fmt.Println("PEER did")
	}
}

func pr3Node(t *testing.T, part string) {
	peer := pr3Self("peer")
	in, err := peer.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := peer.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := peer.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close(); _ = peer.Wait() }()
	said := make(chan string, 64)
	go func() {
		defer close(said)
		for s := bufio.NewScanner(out); s.Scan(); {
			if _, line, ok := strings.Cut(s.Text(), "PEER "); ok {
				said <- line
			}
		}
	}()
	hear := func(want string, within time.Duration) bool {
		for end := time.After(within); ; {
			select {
			case line, ok := <-said:
				if !ok || line == want {
					return ok
				}
			case <-end:
				return false
			}
		}
	}
	tell := func(order, want string) {
		if _, err := io.WriteString(in, order+"\n"); err != nil || !hear(want, 10*time.Second) {
			t.Fatalf("%q: not %q, %v", order, want, err)
		}
	}
	if !hear("here", 10*time.Second) {
		t.Fatal("no peer")
	}
	pid := fmt.Sprint(peer.Process.Pid)
	for _, c := range []string{"ip link add wg0 type veth peer name wg0 netns " + pid, "ip link add wire type veth peer name wire netns " + pid,
		"ip addr add 10.9.0.1/24 dev wg0", "ip link set wg0 up", "ip link set wire up"} {
		if err := pr3Run(strings.Fields(c)...); err != nil {
			fmt.Println("CANNOT", err)
			return
		}
	}
	tell("", "listens")
	p := &Pinned{Interface: "wg0"}
	c, err := p.Dial(t.Context(), netip.MustParseAddrPort("10.9.0.1:0"), netip.MustParseAddrPort("10.9.0.2:7000"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(c, make([]byte, 1)); err != nil || !hear("read hello", 5*time.Second) {
		t.Fatal(err)
	}
	tell("down", "did") // the tunnel carries nothing any more; the route is still by it
	if _, err := c.Write([]byte("secret")); err != nil {
		t.Fatal(err)
	}
	if part == "closed" { // as the endpoint does at its timeout, a revocation or its end
		_ = c.Close()
		time.Sleep(3 * PinnedEvery)
	}
	if err := pr3Run("ip", "route", "add", "10.9.0.2/32", "dev", "wire"); err != nil {
		t.Fatal(err)
	}
	fmt.Println("NODE secret in clear:", hear("read secret", 12*time.Second))
}

func pr3Escapes(t *testing.T, part string) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("namespaces need root")
	}
	for _, x := range []string{"ip", "unshare"} {
		if _, err := exec.LookPath(x); err != nil {
			t.Skip(err)
		}
	}
	out, err := pr3Self(part).CombinedOutput()
	switch said := string(out); {
	case strings.Contains(said, "CANNOT"):
		t.Skip(said)
	case err != nil || !strings.Contains(said, "NODE secret in clear: false"):
		t.Fatalf("%v\n%s", err, said)
	}
}

// The way of an open connection moves to the LAN with something still to send: it is not sent.
func TestReviewPR3OpenConnectionSendsNothingInClear(t *testing.T) { pr3Escapes(t, "open") }
