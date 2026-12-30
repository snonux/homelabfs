package smokeadapter

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

const (
	sshProgram     = "/usr/bin/ssh"
	connectSeconds = 10
	// killSeconds is what a remote command gets between SIGTERM and SIGKILL.
	killSeconds = 5
	// reserveSeconds is what the local deadline leaves for connecting, for ending
	// the remote command and for hearing of it, so that the remote limit ends first.
	reserveSeconds = connectSeconds + killSeconds + 3
	maxOutput      = 256 << 10
)

// Machine is one of the machines of a volume: the two below, or another replica (replicaOn).
type Machine string

// The machines, by their role in the plan.
const (
	Guest Machine = "guest" // Rocky
	Host  Machine = "host"  // the FreeBSD owner
)

// Result is what a remote command printed and, if its end is certified, returned.
type Result struct {
	Stdout, Stderr []byte
	Exit           int
}

// command is one thing the adapter can ask for. line goes to the login shell of the
// remote user, so it is a constant of this package with nothing filled in but numbers,
// hexadecimal digests and run and volume IDs that were checked for it. ends are the exit statuses that prove that the
// command and all it started have ended. ssh itself uses 255, timeout 124 and 137,
// and shells 126 to 165, so none of these can be among them.
type command struct {
	name    string
	line    string
	ends    []int
	effects bool
	// proof, if set, looks for more than the status before the end is recorded.
	proof func(Result) error
	// busy, if set, reads from a proven end that the command found something in use
	// and changed nothing, so that a new attempt, with its own number, may follow.
	busy func(Result) bool
	// daemon is true if the command starts a program that is to outlive it. FreeBSD's
	// timeout(1) otherwise waits for every descendant, a detached one too, and ends all of
	// them at the limit; with --foreground it knows only the command itself.
	daemon bool
	// output is how much it may print, if not maxOutput.
	output int
}

// Transport sends commands to the machines of one step's volume. It is used by one
// goroutine and closed at the end.
type Transport struct {
	ssh      string
	agent    string
	dir      string // private, holds known_hosts
	machines map[Machine]labrunner.SmokeSSH
	ledger   ledger
	req      labrunner.SmokeRequest
	probe    []byte
	checked  map[Machine]bool // CheckSystem passed
	// candidate are the machines whose installed daemon was looked at and is the approved one.
	candidate map[Machine]bool
}

// Open prepares the transport for a request that ReadSmokeRequest accepted. It
// contacts nothing.
func Open(req labrunner.SmokeRequest) (*Transport, error) {
	return openVolume(sshProgram, req, req.Volume)
}

// openVolume is Open for one volume of a request that may be about all of them.
func openVolume(ssh string, req labrunner.SmokeRequest, volume string) (*Transport, error) {
	i := slices.IndexFunc(req.Plan.Live.Volumes, func(v labrunner.SmokeVolume) bool { return v.ID == volume })
	if i < 0 {
		return nil, refused("step %s is not about one volume", req.Step.ID)
	}
	v := req.Plan.Live.Volumes[i]
	known, err := req.Plan.ReadArtifact(req.Plan.Live.KnownHosts, 64<<10)
	if err != nil {
		return nil, refused("%w", err)
	}
	probe, err := req.Plan.ReadArtifact(req.Plan.Live.Probe, 1<<20)
	if err != nil {
		return nil, refused("%w", err)
	}
	if err := checkKnownHosts(known, aliases(req.Plan)...); err != nil {
		return nil, refused("%w", err)
	}
	machines := map[Machine]labrunner.SmokeSSH{Guest: v.GuestSSH, Host: v.HostSSH}
	for name, e := range otherReplicas(v) {
		machines[replicaOn(name)] = e
	}
	req.Volume = volume
	return open(ssh, os.Getenv("SSH_AUTH_SOCK"), known, probe, machines, req)
}

// aliases names every machine of the plan, so that no two can share a key either.
func aliases(p labrunner.Plan) []string {
	var all []string
	for _, v := range p.Live.Volumes {
		for _, e := range slices.Concat([]labrunner.SmokeSSH{v.GuestSSH, v.HostSSH}, v.ReplicaSSH) {
			if !slices.Contains(all, e.HostKeyAlias) {
				all = append(all, e.HostKeyAlias)
			}
		}
	}
	return all
}

// plainPath is a path that ssh takes literally in an option: no space, no token.
var plainPath = regexp.MustCompile(`^/[A-Za-z0-9/._-]+$`)

// open takes checked machines and known hosts; the loopback test has its own.
func open(ssh, agent string, known, probe []byte, machines map[Machine]labrunner.SmokeSSH, req labrunner.SmokeRequest) (*Transport, error) {
	if info, err := os.Stat(agent); err != nil || info.Mode().Type() != os.ModeSocket || !filepath.IsAbs(agent) {
		return nil, refused("no SSH agent: SSH_AUTH_SOCK must name its socket, no other login key is used")
	}
	dir, err := os.MkdirTemp("", "hfs-smoke-ssh-")
	if err != nil {
		return nil, refused("%w", err)
	}
	t := &Transport{ssh: ssh, agent: agent, dir: dir, machines: machines, req: req, probe: probe, checked: map[Machine]bool{},
		ledger: ledgerOf(req)}
	if !plainPath.MatchString(dir) {
		err = fmt.Errorf("temporary directory %q cannot be named in an ssh option", dir)
	}
	// ssh reads the bytes that were hashed, not the artifact's file again.
	if err = errors.Join(err, os.WriteFile(t.knownHosts(), known, 0o600)); err != nil {
		return nil, errors.Join(refused("%w", err), t.Close())
	}
	return t, nil
}

func (t *Transport) knownHosts() string { return filepath.Join(t.dir, "known_hosts") }

// Close removes the transport's own copy of known_hosts.
func (t *Transport) Close() error { return os.RemoveAll(t.dir) }

// argv is the whole ssh command line. -F none keeps the operator's and the system's
// configuration out, and every default that could take a key, a host key or a way to
// the host from elsewhere is set.
func (t *Transport) argv(e labrunner.SmokeSSH, line string) []string {
	args := []string{"-F", "none", "-T", "-x", "-a"}
	for _, o := range []string{
		"BatchMode=yes", "LogLevel=ERROR", "RequestTTY=no", "EscapeChar=none",
		"StrictHostKeyChecking=yes", "UserKnownHostsFile=" + t.knownHosts(), "GlobalKnownHostsFile=none",
		"HostKeyAlias=" + e.HostKeyAlias, "CheckHostIP=no", "UpdateHostKeys=no", "VerifyHostKeyDNS=no", "KnownHostsCommand=none",
		"CanonicalizeHostname=no", "ProxyCommand=none", "ProxyJump=none",
		"IdentityFile=none", "IdentitiesOnly=no", "PKCS11Provider=none", "AddKeysToAgent=no",
		"PreferredAuthentications=publickey", "PasswordAuthentication=no", "KbdInteractiveAuthentication=no",
		"HostbasedAuthentication=no", "GSSAPIAuthentication=no",
		"ClearAllForwardings=yes", "ForwardAgent=no", "ForwardX11=no", "Tunnel=no", "PermitLocalCommand=no",
		"ControlMaster=no", "ControlPath=none", "ControlPersist=no",
		"ConnectTimeout=" + strconv.Itoa(connectSeconds), "ConnectionAttempts=1", "ServerAliveInterval=5", "ServerAliveCountMax=3",
	} {
		args = append(args, "-o", o)
	}
	return append(args, "-p", strconv.Itoa(e.Port), "-l", e.User, "--", e.Address, line)
}

// remoteSeconds is the time that a command may run remotely, from ctx's deadline.
func remoteSeconds(ctx context.Context) (int, error) {
	deadline, ok := ctx.Deadline()
	if !ok || ctx.Err() != nil {
		return 0, refused("a remote command needs a deadline that has not passed")
	}
	seconds := int(time.Until(deadline)/time.Second) - reserveSeconds
	if seconds < 1 {
		return 0, refused("the deadline leaves no time for a remote command: it needs more than %d s", reserveSeconds)
	}
	return seconds, nil
}

// run sends c once. A nil error means that c ended with one of its own statuses. An
// uncertain error means that it may have run, may still run, or may never have
// arrived: ssh gives one status for all of that, also for a refused host key. So a
// command with effects is sent only to a machine that passed CheckSystem.
func (t *Transport) run(ctx context.Context, m Machine, c command, stdin []byte) (Result, error) {
	seconds, err := remoteSeconds(ctx)
	if err != nil {
		return Result{}, err
	}
	var record *sending
	if c.effects {
		if !t.checked[m] {
			return Result{}, refused("%s: the %s has not passed the look at its system", c.name, m)
		}
		sum := sha256.Sum256(stdin)
		record, err = t.ledger.begin(sentRecord{Command: c.name, Machine: string(m), StdinSHA256: hex.EncodeToString(sum[:])})
		if err != nil {
			return Result{}, err
		}
		defer record.release()
	}
	limit := "timeout"
	if c.daemon {
		limit += " --foreground"
	}
	line := fmt.Sprintf("%s -k %d %d %s", limit, killSeconds, seconds, c.line)
	r, started, err := t.exec(ctx, t.argv(t.machines[m], line), stdin, cmp.Or(c.output, maxOutput))
	switch {
	case !started:
		err = refused("ssh did not start: %w", err)
	case err != nil:
		return r, uncertain("%s on the %s: %w", c.name, m, err)
	case !slices.Contains(c.ends, r.Exit):
		return r, uncertain("%s on the %s: status %d does not prove that it ended: %q", c.name, m, r.Exit, r.Stderr[max(0, len(r.Stderr)-500):])
	case c.proof != nil:
		if perr := c.proof(r); perr != nil {
			return r, uncertain("%s on the %s: %w", c.name, m, perr)
		}
	}
	if record != nil {
		if lerr := record.end(endedRecord{Sent: started, Exit: r.Exit, Busy: started && c.busy != nil && c.busy(r)}); lerr != nil {
			return r, uncertain("%s on the %s: its end is not on record: %w", c.name, m, lerr)
		}
	}
	return r, err
}

// exec runs ssh and reports whether it started. The error is nil if ssh ended by
// itself, whatever its status, and all it printed was kept.
func (t *Transport) exec(ctx context.Context, args []string, stdin []byte, most int) (Result, bool, error) {
	running, stop := context.WithCancel(ctx)
	defer stop()
	out := &capped{left: most, stop: stop}
	cmd := exec.CommandContext(running, t.ssh, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "SSH_AUTH_SOCK=" + t.agent}
	cmd.Dir = t.dir
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.Stdout, cmd.Stderr = capWriter{out, &out.stdout}, capWriter{out, &out.stderr}
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	started := cmd.Process != nil
	r, over := out.result()
	var exit *exec.ExitError
	switch {
	case over:
		return r, started, fmt.Errorf("more than %d bytes of output", most)
	case ctx.Err() != nil && err != nil:
		return r, started, errors.Join(ctx.Err(), err)
	case errors.As(err, &exit) && exit.Exited():
		r.Exit = exit.ExitCode()
		return r, started, nil
	}
	return r, started, err
}

// capped keeps stdout and stderr up to one common limit and calls stop beyond it.
type capped struct {
	stop           func()
	mu             sync.Mutex
	left           int
	over           bool
	stdout, stderr bytes.Buffer
}

type capWriter struct {
	c  *capped
	to *bytes.Buffer
}

// Write fails at the limit.
func (w capWriter) Write(p []byte) (int, error) {
	w.c.mu.Lock()
	defer w.c.mu.Unlock()
	n := min(len(p), w.c.left)
	w.to.Write(p[:n])
	w.c.left -= n
	if n < len(p) {
		w.c.over = true
		w.c.stop()
		return n, errors.New("output limit")
	}
	return n, nil
}

func (c *capped) result() (Result, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Result{Stdout: bytes.Clone(c.stdout.Bytes()), Stderr: bytes.Clone(c.stderr.Bytes())}, c.over
}
