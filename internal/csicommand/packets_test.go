//go:build linux

package csicommand

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"golang.org/x/sys/unix"
)

// The addresses of the packet test. The host-only network is 10.9.0.0/24. The
// guest is also the gateway of the pod's network. A Service translates to the
// host as kube-proxy does it in its iptables and nftables modes.
const (
	packetHost    = "10.9.0.1"
	packetGuest   = "10.9.0.2"
	packetGateway = "10.1.0.1" // another address of the guest's own
	packetPod     = "10.1.0.2"
	packetService = "10.96.0.1"
	packetPort    = 7443

	packetNAT = `table ip nat {
	chain pre { type nat hook prerouting priority -100; ip daddr 10.96.0.1 dnat to 10.9.0.1; }
	chain out { type nat hook output priority -100; ip daddr 10.96.0.1 dnat to 10.9.0.1; }
	chain post { type nat hook postrouting priority 100; oifname "hostonly0" masquerade; }
}`
	// packetLoss drops the first packet of each connection that arrives. On a busy
	// machine one is lost now and then, and that must not look like a filter.
	packetLoss = `table inet lossy {
	set seen { type inet_service; flags dynamic; size 64; }
	chain in {
		type filter hook input priority 0;
		tcp flags & (syn | ack) == syn tcp sport @seen accept
		tcp flags & (syn | ack) == syn add @seen { tcp sport } drop
	}
}`
)

// netns is a network namespace of its own. Nothing is mounted for it: it ends
// with the last thread and file that use it.
type netns struct{ fd int }

// do runs f on a thread in the namespace. The thread is never used again, so f may
// also change its user.
func (n netns) do(t *testing.T, f func() error) {
	t.Helper()
	must(t, n.try(f))
}

func (n netns) try(f func() error) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // and never unlock: the thread ends with this goroutine
		if err := unix.Setns(n.fd, unix.CLONE_NEWNET); err != nil {
			done <- err
			return
		}
		done <- f()
	}()
	return <-done
}

func newNetns(t *testing.T) netns {
	t.Helper()
	type result struct {
		fd  int
		err error
	}
	made := make(chan result, 1)
	go func() {
		runtime.LockOSThread()
		if err := unix.Unshare(unix.CLONE_NEWNET); err != nil {
			made <- result{0, err}
			return
		}
		fd, err := unix.Open("/proc/thread-self/ns/net", unix.O_RDONLY|unix.O_CLOEXEC, 0)
		made <- result{fd, err}
	}()
	r := <-made
	must(t, r.err)
	t.Cleanup(func() { _ = unix.Close(r.fd) })
	return netns{r.fd}
}

// attribute is one rtnetlink attribute.
func attribute(kind uint16, parts ...[]byte) []byte {
	data := slices.Concat(parts...)
	out := binary.NativeEndian.AppendUint16(nil, uint16(4+len(data)))
	out = append(binary.NativeEndian.AppendUint16(out, kind), data...)
	return append(out, make([]byte, (4-len(out)%4)%4)...)
}

// route sends one rtnetlink request in this thread's namespace.
func route(kind uint16, parts ...[]byte) error {
	s, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(s) }()
	body := slices.Concat(parts...)
	m := binary.NativeEndian.AppendUint32(nil, uint32(unix.SizeofNlMsghdr+len(body)))
	m = binary.NativeEndian.AppendUint16(m, kind)
	m = binary.NativeEndian.AppendUint16(m, unix.NLM_F_REQUEST|unix.NLM_F_ACK|unix.NLM_F_CREATE)
	m = append(m, make([]byte, 8)...)
	if err := unix.Sendto(s, append(m, body...), 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	answer := make([]byte, 4096)
	n, _, err := unix.Recvfrom(s, answer, 0)
	if err != nil {
		return err
	}
	if n < unix.SizeofNlMsghdr+4 || binary.NativeEndian.Uint16(answer[4:]) != unix.NLMSG_ERROR {
		return errors.New("rtnetlink: no acknowledgement")
	}
	if e := int32(binary.NativeEndian.Uint32(answer[unix.SizeofNlMsghdr:])); e != 0 {
		return fmt.Errorf("rtnetlink %d: %w", kind, unix.Errno(-e))
	}
	return nil
}

// veth joins this thread's namespace with another one.
func veth(name, peer string, other netns) error {
	info := make([]byte, unix.SizeofIfInfomsg)
	fd := binary.NativeEndian.AppendUint32(nil, uint32(other.fd))
	return route(unix.RTM_NEWLINK, info, attribute(unix.IFLA_IFNAME, []byte(name+"\x00")),
		attribute(unix.IFLA_LINKINFO, attribute(unix.IFLA_INFO_KIND, []byte("veth")),
			attribute(unix.IFLA_INFO_DATA, attribute(1, info, attribute(unix.IFLA_IFNAME, []byte(peer+"\x00")), attribute(unix.IFLA_NET_NS_FD, fd)))))
}

// up gives an interface its address, in a /24, and turns it on.
func up(name, address string) error {
	i, err := net.InterfaceByName(name)
	if err != nil {
		return err
	}
	index := binary.NativeEndian.AppendUint32(nil, uint32(i.Index))
	a := netip.MustParseAddr(address).As4()
	if err := route(unix.RTM_NEWADDR, []byte{unix.AF_INET, 24, 0, 0}, index, attribute(unix.IFA_LOCAL, a[:]), attribute(unix.IFA_ADDRESS, a[:])); err != nil {
		return err
	}
	on := binary.NativeEndian.AppendUint32(nil, unix.IFF_UP)
	return route(unix.RTM_NEWLINK, make([]byte, 4), index, on, on)
}

// via adds the default route.
func via(gateway string) error {
	a := netip.MustParseAddr(gateway).As4()
	return route(unix.RTM_NEWROUTE, []byte{unix.AF_INET, 0, 0, 0, unix.RT_TABLE_MAIN, unix.RTPROT_BOOT, unix.RT_SCOPE_UNIVERSE, unix.RTN_UNICAST, 0, 0, 0, 0},
		attribute(unix.RTA_GATEWAY, a[:]))
}

func loadRules(rules string) error {
	cmd := exec.Command(nftBinary, "-f", "-")
	cmd.Stdin = strings.NewReader(rules)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("nft: %w: %s", err, out)
	}
	return nil
}

// caller is one attempt to reach the host.
type caller struct {
	uid    int
	source string // empty: the kernel chooses
	port   int
	to     string
}

// reach connects from this thread, which then belongs to the caller's user, and
// returns whom the host saw.
func (c caller) reach() (string, error) {
	if c.uid != 0 { // for this thread alone, unlike unix.Setresuid
		if _, _, e := unix.RawSyscall(unix.SYS_SETRESUID, uintptr(c.uid), uintptr(c.uid), uintptr(c.uid)); e != 0 {
			return "", e
		}
	}
	s, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = unix.Close(s) }()
	from := &unix.SockaddrInet4{Port: c.port}
	if c.source != "" {
		from.Addr = netip.MustParseAddr(c.source).As4()
	}
	if err := unix.Bind(s, from); err != nil {
		return "", fmt.Errorf("bind: %w", err)
	}
	wait := unix.Timeval{Sec: 4} // the kernel sends a lost first packet again after 1 s and 3 s
	if err := errors.Join(unix.SetsockoptTimeval(s, unix.SOL_SOCKET, unix.SO_SNDTIMEO, &wait), unix.SetsockoptTimeval(s, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &wait)); err != nil {
		return "", err
	}
	if err := uninterrupted(func() error {
		return unix.Connect(s, &unix.SockaddrInet4{Port: packetPort, Addr: netip.MustParseAddr(c.to).As4()})
	}); err != nil {
		return "", fmt.Errorf("connect: %w", err)
	}
	answer, n := make([]byte, 64), 0
	if err := uninterrupted(func() (err error) { n, err = unix.Read(s, answer); return err }); err != nil {
		return "", fmt.Errorf("read: %w", err)
	}
	return string(answer[:n]), nil
}

var errBlocked = errors.New("blocked")

// uninterrupted repeats a call that a signal ended, because the Go runtime sends some
// and the kernel restarts no socket call that has a time limit. Only the end of the
// time is errBlocked: that is what a dropped packet looks like.
func uninterrupted(call func() error) error {
	err := call()
	for errors.Is(err, unix.EINTR) {
		err = call()
	}
	if errors.Is(err, unix.EINPROGRESS) || errors.Is(err, unix.EALREADY) || errors.Is(err, unix.EAGAIN) {
		return errBlocked
	}
	return err
}

// arrived reads the ports in packetLoss's set: a first packet from each was there.
func arrived(t *testing.T, host netns) (ports []int) {
	t.Helper()
	var out []byte
	host.do(t, func() (err error) {
		out, err = exec.Command(nftBinary, "-n", "list", "set", "inet", "lossy", "seen").CombinedOutput()
		return err
	})
	_, list, _ := strings.Cut(string(out), "elements = {")
	list, _, ok := strings.Cut(list, "}")
	if !ok {
		t.Fatalf("no ports in %s", out)
	}
	for _, x := range strings.Split(list, ",") {
		port, err := strconv.Atoi(strings.TrimSpace(x))
		must(t, err)
		ports = append(ports, port)
	}
	slices.Sort(ports)
	return ports
}

// Only the end of the time is a dropped packet. A signal is not, and no other error.
func TestUninterrupted(t *testing.T) {
	for _, x := range []struct{ err, want error }{{nil, nil}, {unix.EAGAIN, errBlocked}, {unix.EINPROGRESS, errBlocked}, {unix.EALREADY, errBlocked},
		{unix.ECONNREFUSED, unix.ECONNREFUSED}, {unix.EHOSTUNREACH, unix.EHOSTUNREACH}} {
		calls := 0
		err := uninterrupted(func() error {
			if calls++; calls < 3 {
				return unix.EINTR
			}
			return x.err
		})
		if !errors.Is(err, x.want) || calls != 3 {
			t.Errorf("%v: %v after %d calls, want %v", x.err, err, calls, x.want)
		}
	}
}

// TestGuestFilterPackets sends real packets past the specification's rules, in
// three network namespaces of its own. It needs root and nft and changes nothing
// outside these namespaces.
func TestGuestFilterPackets(t *testing.T) {
	if _, err := os.Stat(nftBinary); err != nil || os.Geteuid() != 0 {
		t.Skipf("THE FILTER RULES WERE NOT TESTED WITH PACKETS: it needs root (uid %d) and %s (%v)", os.Geteuid(), nftBinary, err)
	}
	rules := specifiedRules(t, "hostonly0", packetGuest)
	guest, host, pod := newNetns(t), newNetns(t), newNetns(t)
	guest.do(t, func() error {
		return errors.Join(veth("hostonly0", "guest0", host), veth("pod0", "eth0", pod), up("hostonly0", packetGuest), up("pod0", packetGateway),
			via(packetPod), os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0o600), loadRules(packetNAT))
	})
	pod.do(t, func() error { return errors.Join(up("eth0", packetPod), via(packetGateway)) })
	var l net.Listener
	host.do(t, func() (err error) {
		if err := errors.Join(up("guest0", packetHost), via(packetGuest), loadRules(packetLoss)); err != nil {
			return err
		}
		l, err = net.Listen("tcp4", netip.AddrPortFrom(netip.MustParseAddr(packetHost), packetPort).String())
		return err
	})
	defer func() { _ = l.Close() }()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte(c.RemoteAddr().String()))
			_ = c.Close()
		}
	}()

	cases := []struct {
		name string
		from netns
		caller
		allowed bool
	}{
		{"guest, user, high port, directly", guest, caller{65534, "", 46001, packetHost}, false},
		{"guest, user, high port, through the Service", guest, caller{65534, "", 46002, packetService}, false},
		{"guest, root, reserved port, directly: the driver", guest, caller{0, "", 701, packetHost}, true},
		{"guest, root, reserved port, through the Service", guest, caller{0, "", 702, packetService}, false},
		{"guest, root, reserved port, from another address of its own", guest, caller{0, packetGateway, 703, packetHost}, false},
		{"pod, root, reserved port, directly", pod, caller{0, "", 704, packetHost}, false},
		{"pod, root, reserved port, through the Service", pod, caller{0, "", 705, packetService}, false},
	}
	run := func(filtered bool) {
		var probes sync.WaitGroup // side by side: each that is blocked takes its whole time
		for _, c := range cases {
			c.port += 100 * map[bool]int{true: 1}[filtered] // no port is used twice
			probes.Go(func() {
				var seen string
				err := c.from.try(func() (err error) { seen, err = c.reach(); return err })
				if err != nil && !errors.Is(err, errBlocked) {
					t.Errorf("%s: %v", c.name, err)
					return
				}
				t.Logf("filter %v: %s: host saw %q, %v", filtered, c.name, seen, err)
				if want := !filtered || c.allowed; (err == nil) != want {
					t.Errorf("filter %v: %s: reached %v, want %v", filtered, c.name, err == nil, want)
				}
			})
		}
		probes.Wait()
	}
	run(false) // otherwise a mistake in this test would look like a good filter
	guest.do(t, func() error { return loadRules(rules) })
	run(true)
	// A probe also ends as blocked if only the answers are dropped. The host's own list
	// says whose packets arrived: without the filter all, with it only the allowed.
	var want []int
	for _, c := range cases {
		want = append(want, c.port)
		if c.allowed {
			want = append(want, c.port+100)
		}
	}
	slices.Sort(want)
	if got := arrived(t, host); !slices.Equal(got, want) {
		t.Errorf("packets from the ports %v reached the host, want %v", got, want)
	}

	// The check itself, with the namespace's own rules, interfaces and numbers.
	check := guestFilter(netip.MustParseAddr(packetHost))
	guest.do(t, func() error { return check(t.Context()) })
	// An administrator can open the reserved ports to every user. The rules do not
	// help then, so the check has to refuse.
	guest.do(t, func() error {
		return os.WriteFile("/proc/sys/net/ipv4/ip_unprivileged_port_start", []byte("0"), 0o600)
	})
	guest.do(t, func() error { _, err := caller{65534, "", 899, packetHost}.reach(); return err })
	err := guest.try(func() error { return check(t.Context()) })
	wantError(t, err, "ip_unprivileged_port_start")
}
