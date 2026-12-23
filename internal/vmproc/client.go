package vmproc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ErrNotClient means that nothing proves that the VM is the export's NFS client.
var ErrNotClient = errors.New("vmproc: the VM is not proved to be the NFS client")

func unproved(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrNotClient}, args...)...)
}

// The two commands. Each prints only what the kernel has: "-n" keeps ifconfig from
// loading a driver and arp from asking the DNS.
const (
	arpCommand      = "/usr/sbin/arp"
	ifconfigCommand = "/sbin/ifconfig"
)

// maxSilence is how long ago, in seconds, the bridge may have seen the client's last
// frame. The caller answers a request that came from the client's address just now, so a
// longer silence means that this table does not show where that request came from.
const maxSilence = 10

// proofTime bounds the whole proof. On f3 one took 36 ms.
const proofTime = 5 * time.Second

// path is how the host reaches the client's address.
type path struct {
	mac, on        string // the ARP entry: address and interface
	bridge, member string
	pid            int // the process that opened the member
}

// Client proves that the client's address leads to this launch: ARP entry, MAC, bridge
// member, tap, and the PID that opened the tap. The process is looked at before and after
// the chain, and the chain is followed twice, so that no part of it is of another moment.
//
// It proves which VM answers for the address now, not that this VM is the one that mounts:
// a VM that has the address too, or stands in front of the client, is proved as well.
func (o *Observer) Client(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, proofTime)
	defer cancel()
	l, err := parseLaunch(name)
	if err != nil {
		return unproved("%w", err)
	}
	var first path
	for i := range 2 {
		if err := o.still(ctx, name); err != nil {
			return err
		}
		p, err := o.follow(ctx)
		if err != nil {
			return err
		}
		if p.pid != l.pid {
			return unproved("%s is behind %s, which PID %d opened; %s is PID %d", o.client, p.member, p.pid, o.vm, l.pid)
		}
		if i > 0 && p != first {
			return unproved("the way to %s changed meanwhile: %+v, then %+v", o.client, first, p)
		}
		first = p
	}
	return o.still(ctx, name)
}

// still checks that the launch is the one that runs now.
func (o *Observer) still(ctx context.Context, name string) error {
	now, err := o.Current(ctx)
	if err != nil {
		return unproved("%w", err)
	}
	if now != name {
		return unproved("%q runs now, not %q", now, name)
	}
	return nil
}

// follow asks for the chain once.
func (o *Observer) follow(ctx context.Context) (p path, err error) {
	ask := func(command string, args ...string) (out string) {
		if err == nil {
			if out, err = o.run(ctx, command, args...); err != nil {
				err = unproved("%s %s: %w", command, strings.Join(args, " "), err)
			}
		}
		return out
	}
	neighbours, interfaces := ask(arpCommand, "-n", "-a"), ask(ifconfigCommand, "-n", "-a")
	if err != nil {
		return p, err
	}
	if p.mac, p.on, err = neighbour(neighbours, o.client.String()); err != nil {
		return p, err
	}
	links, err := parseLinks(interfaces)
	if err != nil {
		return p, err
	}
	if err = o.genuine(ctx, links); err != nil {
		return p, err
	}
	if p.bridge, err = links.bridgeOf(p.on); err != nil {
		return p, err
	}
	addresses := ask(ifconfigCommand, "-n", p.bridge, "addr")
	if err != nil {
		return p, err
	}
	if p.member, err = learned(addresses, p.mac, links[p.bridge].timeout); err != nil {
		return p, err
	}
	p.pid, err = links.opener(p.bridge, p.member)
	return p, err
}

const (
	macForm  = `[0-9a-f]{2}(?::[0-9a-f]{2}){5}`
	linkForm = `[A-Za-z0-9][A-Za-z0-9._-]{0,14}`
)

var (
	// A permanent, published, expired or incomplete entry does not match.
	arpLine     = regexp.MustCompile(`^\S+ \(([0-9.]+)\) at (` + macForm + `) on (` + linkForm + `) expires in ([1-9][0-9]*) seconds \[[a-z]+\]\s*$`)
	addressLine = regexp.MustCompile(`^\s*(` + macForm + `) Vlan([0-9]+) (` + linkForm + `) ([0-9]+) flags=([0-9a-f]+)<[A-Z,]*>\s*$`)
	linkLine    = regexp.MustCompile(`^(` + linkForm + `): flags=`)
	memberLine  = regexp.MustCompile(`^\tmember: (` + linkForm + `) flags=`)
	timeoutLine = regexp.MustCompile(`^\tmaxage .* maxaddr [0-9]+ timeout ([1-9][0-9]*)\s*$`)
	openedLine  = regexp.MustCompile(`^\tOpened by PID ([1-9][0-9]*)\s*$`)
)

// neighbour is the one ARP entry for ip that the kernel learned itself.
func neighbour(out, ip string) (mac, on string, err error) {
	var found []string
	for line := range strings.Lines(out) {
		if strings.Contains(line, "("+ip+")") {
			found = append(found, line)
		}
	}
	if len(found) != 1 {
		return "", "", unproved("%d ARP entries for %s", len(found), ip)
	}
	m := arpLine.FindStringSubmatch(found[0])
	if m == nil {
		return "", "", unproved("the ARP entry %q is not a complete, learned one", steady(found[0]))
	}
	return m[2], m[3], nil
}

var count = regexp.MustCompile(`\s[0-9]+\s`)

// steady is a line of a table without its count of seconds, which changes at every look:
// the same refusal has the same text, and is logged once.
func steady(line string) string { return count.ReplaceAllString(strings.TrimSpace(line), " N ") }

// link is one interface. A bridge has a timeout.
type link struct {
	members []string
	timeout int // seconds after which a bridge forgets an address
	pid     int // who opened a tap, or 0
}

type linkSet map[string]*link

// parseLinks reads the interfaces. What it does not need it does not check, but a line
// that belongs to no interface makes the whole answer useless.
func parseLinks(out string) (linkSet, error) {
	links := linkSet{}
	var now *link
	for line := range strings.Lines(out) {
		if m := linkLine.FindStringSubmatch(line); m != nil {
			if links[m[1]] != nil {
				return nil, unproved("interface %s twice", m[1])
			}
			now = &link{}
			links[m[1]] = now
			continue
		}
		if now == nil || line[0] != '\t' {
			return nil, unproved("ifconfig says %q", line)
		}
		if m := memberLine.FindStringSubmatch(line); m != nil {
			now.members = append(now.members, m[1])
		}
		for _, field := range []struct {
			form *regexp.Regexp
			to   *int
		}{{timeoutLine, &now.timeout}, {openedLine, &now.pid}} {
			if m := field.form.FindStringSubmatch(line); m != nil {
				n, err := strconv.Atoi(m[1])
				if err != nil || *field.to != 0 {
					return nil, unproved("ifconfig says %q", line)
				}
				*field.to = n
			}
		}
	}
	return links, nil
}

// genuine compares the interfaces with the kernel's own list. ifconfig prints a
// description as it is, and one with line breaks can look like more lines: a PID, and the
// start of another interface that takes the real PID. Without that start there are two
// PIDs, and the start of an interface that exists is there twice: parseLinks refuses both.
func (o *Observer) genuine(ctx context.Context, links linkSet) error {
	names, err := o.interfaces(ctx)
	if err != nil {
		return unproved("the kernel's interfaces: %w", err)
	}
	for _, name := range names {
		if links[name] == nil {
			return unproved("ifconfig does not list the interface %q", name)
		}
	}
	if len(links) != len(names) {
		return unproved("ifconfig lists %d interfaces, the kernel has %d: does a description have line breaks?", len(links), len(names))
	}
	return nil
}

// interfaceNames asks the kernel, not ifconfig.
func interfaceNames(ctx context.Context) ([]string, error) {
	return patient(ctx, func() (names []string, err error) {
		all, err := net.Interfaces()
		for _, i := range all {
			names = append(names, i.Name)
		}
		return names, err
	})
}

// bridgeOf is the one bridge that has the ARP entry's interface: the host's address is on
// the bridge itself, or on a member of it.
func (s linkSet) bridgeOf(on string) (string, error) {
	var found []string
	for name, l := range s {
		if l.timeout > 0 && (name == on || slices.Contains(l.members, on)) {
			found = append(found, name)
		}
	}
	if len(found) != 1 {
		return "", unproved("%d bridges have the interface %s", len(found), on)
	}
	return found[0], nil
}

// learned is the member through which the client's last frame came. The table's number
// is the time that is left until the bridge forgets the address (measured on 15.1); each
// frame sets it to the bridge's timeout again. So the frame is timeout minus that number
// seconds old.
func learned(out, mac string, timeout int) (member string, err error) {
	var found []string
	for line := range strings.Lines(out) {
		m := addressLine.FindStringSubmatch(line)
		if m == nil {
			return "", unproved("the bridge's address table says %q", steady(line))
		}
		if m[1] == mac {
			found = m
			if member != "" {
				return "", unproved("the bridge has %s twice", mac)
			}
			member = m[3]
		}
	}
	if found == nil {
		return "", unproved("the bridge does not know %s", mac)
	}
	// An untagged frame is of VLAN 0, or 1 before FreeBSD 15. A flag means that somebody
	// set the entry.
	if found[2] != "0" && found[2] != "1" || found[5] != "0" {
		return "", unproved("the bridge's entry %q is tagged or not learned", steady(found[0]))
	}
	left, err := strconv.Atoi(found[4])
	if err != nil || left > timeout {
		return "", unproved("the bridge's entry %q has more time left than the bridge's %d s", steady(found[0]), timeout)
	}
	if timeout-left > maxSilence {
		return "", unproved("the last frame of %s, from %s, is more than %d s old", mac, member, maxSilence)
	}
	return member, nil
}

// opener is the process that opened the bridge's member. Only a tap has one.
func (s linkSet) opener(bridge, member string) (int, error) {
	for name, l := range s {
		if slices.Contains(l.members, member) != (name == bridge) {
			return 0, unproved("%s is not a member of %s alone", member, bridge)
		}
	}
	if l := s[member]; l != nil && l.pid > 1 {
		return l.pid, nil
	}
	return 0, unproved("no process opened %s", member)
}

// runner runs a command and returns what it printed.
type runner func(ctx context.Context, path string, args ...string) (string, error)

const (
	commandTime   = 3 * time.Second
	commandOutput = 1 << 20
	killTime      = 500 * time.Millisecond // for a command to end after its kill
	maxHanging    = 4
)

// hanging has a place for each look at the kernel that patient waits for or gave up. With
// all of them taken no new one starts, until one ends after all.
var hanging = make(chan struct{}, maxHanging)

// patient runs f and gives it up soon after ctx ends. A process that hangs in the kernel
// does not die by its kill, and exec would wait for it without end.
func patient[T any](ctx context.Context, f func() (T, error)) (T, error) {
	type answer struct {
		v   T
		err error
	}
	var none T
	if err := ctx.Err(); err != nil {
		return none, err
	}
	select {
	case hanging <- struct{}{}:
	default:
		return none, fmt.Errorf("%d earlier looks still hang in the kernel", maxHanging)
	}
	done := make(chan answer, 1)
	go func() {
		v, err := f()
		<-hanging
		done <- answer{v, err}
	}()
	select {
	case a := <-done:
		return a.v, a.err
	case <-ctx.Done():
	}
	late := time.NewTimer(killTime)
	defer late.Stop()
	select {
	case a := <-done:
		return a.v, a.err
	case <-late.C:
		return none, fmt.Errorf("it hangs in the kernel and was given up: %w", ctx.Err())
	}
}

// command is the runner. A command that fails, complains, prints too much or does not end
// in time has no answer. It gets nothing of the daemon's environment, which could change
// the form of its output.
func command(ctx context.Context, path string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTime)
	defer cancel()
	return patient(ctx, func() (string, error) {
		var out, complaint bounded
		c := exec.CommandContext(ctx, path, args...)
		c.Env, c.Dir, c.Stdout, c.Stderr, c.WaitDelay = []string{"LC_ALL=C"}, "/", &out, &complaint, time.Second
		err := c.Run()
		if err != nil || complaint.text.Len() > 0 {
			return "", errors.Join(err, fmt.Errorf("stderr %.200q", complaint.text.String()))
		}
		return out.text.String(), nil
	})
}

// bounded does not embed the buffer: io.Copy would use its ReadFrom, past the bound.
type bounded struct{ text bytes.Buffer }

func (b *bounded) Write(p []byte) (int, error) {
	if b.text.Len()+len(p) > commandOutput {
		return 0, errors.New("too much output")
	}
	return b.text.Write(p)
}
