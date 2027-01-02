package daemoncli

// The rows on guests that stand already (tasks br3 and 205): the lab's three, or VMs in their place. tools/lab/native-suite-window.sh runs these
// tests there, each as a part of its window. It has started the guests and made a pool of the row's own in each, and it alone
// stops and clears them. Only rows that stop no guest can run so: whatever would stop, pause or cut one fails.

import (
	"cmp"
	"fmt"
	"net/url"
	"os"
	"time"
)

const (
	guestsWay   = "HFS_ROWS_WAY"   // the program in the place of tools/cloud/vm.sh, with its "ssh" and "address", and with "tunnel NAME PORT..."
	guestsBuilt = "HFS_ROWS_BUILT" // the folder with homelabfs and daemon-with-client for the guests
	guestsLogs  = "HFS_ROWS_LOGS"  // the folder for the daemons' logs in each guest, not on the row's pool

	// guestSlow is how long each read and write takes on a slow disk there. The layer under the pool delays each one and does not count them,
	// as the throttle of a VM does, and ZFS has several at once, so it is more than 1/rowSlowDisk of a second.
	guestSlow = time.Second
	// guestSlowPair is the same at A and at B, where each write of all nodes waits several times: with a second one takes a quarter of a minute.
	guestSlowPair = 300 * time.Millisecond
)

func standing() bool { return os.Getenv(guestsWay) != "" }

func vmScript() string { return cmp.Or(os.Getenv(guestsWay), "../../tools/cloud/vm.sh") }

// rowPool is the pool that the tests use in each VM, and rowDisk the disk under it.
func rowPool() string {
	if standing() {
		return "hfsrow"
	}
	return "hfsdata0"
}

func rowDisk() string {
	if standing() {
		return "md77"
	}
	return "vtbd1"
}

// etcdFromVM is where a VM finds the etcd of this process. The lab's guests have no way out, so a tunnel ends on their loopback.
func etcdFromVM() string {
	if standing() {
		return "127.0.0.1"
	}
	return hostFromVM
}

// brings lets the guests that need a tunnel reach etcd, at the ports that it has here.
func (v *labVMs) brings(e *etcdMembers) {
	v.t.Helper()
	if !standing() {
		return
	}
	var ports []string
	for _, endpoint := range e.endpoints {
		u, err := url.Parse(endpoint)
		if err != nil {
			v.t.Fatal(err)
		}
		ports = append(ports, u.Port())
	}
	for m := range v.configs {
		v.on(m, nil, "mkdir -p -m 700 "+v.logsIn)
		c := v.vm(v.t.Context(), append([]string{"tunnel", v.names[m]}, ports...)...)
		said := &syncBuffer{}
		c.Stdout, c.Stderr = said, said
		if err := c.Start(); err != nil {
			v.t.Fatal(err)
		}
		v.t.Cleanup(func() {
			_ = c.Process.Kill()
			_ = c.Wait()
			if text := said.String(); text != "" {
				v.t.Logf("the tunnel of %s: %s", v.names[m], text)
			}
		})
		v.on(m, nil, "for i in $(jot 60); do nc -z -w 2 127.0.0.1 "+ports[0]+" && exit 0; sleep 1; done; exit 1")
	}
}

// slows lets the disk of the pool of m do only so many reads and writes in a second; 0 is no limit. On a guest that stands already each takes
// that delay instead.
func (x *takeoverVMs) slows(m, each int, delay time.Duration) {
	x.t.Helper()
	if !standing() {
		if err := x.fences.SlowDisk(x.t.Context(), x.names[m], each); err != nil {
			x.t.Fatal(err)
		}
		return
	}
	if each == 0 {
		x.on(m, nil, "gnop configure -q 0 -x 0 "+rowNop)
		return
	}
	x.on(m, nil, fmt.Sprintf("gnop configure -d %d -q 100 -x 100 %s", delay.Milliseconds(), rowNop))
}
