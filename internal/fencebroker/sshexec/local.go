package sshexec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/launchguard"
)

const (
	installedHelper = launchguard.InstalledStore + "/bin/hfs-fence-host"
	// hostKeyFile is the public half of the key that the SSH path pins.
	hostKeyFile = "/etc/ssh/ssh_host_ed25519_key.pub"
	maxHelper   = 1 << 20
)

// NewLocal is New for the broker on f3 itself: it calls the installed helper
// there without ssh, whose command line would name the guest and count as the
// guest. The client, the pinned digest, the helper's lock and all its refusals
// are those of the SSH path. The caller must be root, and this host's own public
// key must be the enrolled one. That finds a mix-up of hosts, not an attacker: ssh
// makes the host prove that it has the private key, while here a copy of the public
// file or of the whole disk passes. The helper still compares the boot. No
// command uses it yet.
//
// The caller's own command line must not name a guest either: the helper would
// count it, and no exit could be proven.
func NewLocal(clock fencebroker.Clock, e Enrolment) (*Executor, error) {
	return newLocal(localHelper{path: installedHelper, digest: HelperSHA256()}, os.Geteuid(), hostKeyFile, clock, e)
}

func newLocal(l localHelper, uid int, keyFile string, clock fencebroker.Clock, e Enrolment) (*Executor, error) {
	if uid != 0 {
		return nil, fmt.Errorf("%w: the local helper needs root", ErrConfig)
	}
	key, err := ownHostKeySHA256(keyFile)
	if err != nil {
		return nil, err
	}
	if key != e.HostKeySHA256 {
		return nil, fmt.Errorf("%w: enrolled host key is not this host's", ErrConfig)
	}
	return newExecutor(&Client{run: l, helper: l.digest}, clock, e)
}

// ownHostKeySHA256 is SSH.HostKeySHA256 of this host's public key file.
func ownHostKeySHA256(file string) (string, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("%w: host key: %w", ErrConfig, err)
	}
	line, more, _ := strings.Cut(string(raw), "\n")
	f := strings.Fields(line)
	if more != "" || len(f) < 2 || f[0] != hostKeyAlg {
		return "", fmt.Errorf("%w: %s is not one %s key", ErrConfig, file, hostKeyAlg)
	}
	blob, err := base64.StdEncoding.DecodeString(f[1])
	if err != nil {
		return "", fmt.Errorf("%w: host key: %w", ErrConfig, err)
	}
	sum := sha256.Sum256(blob)
	return hex.EncodeToString(sum[:]), nil
}

// localHelper is the Runner of the broker's own host. It calls the helper as the
// SSH forced command does, with the command line as the one argument, so the
// helper checks it and takes its lock itself.
type localHelper struct {
	path   string
	digest string
	env    []string // tests only
}

// Run implements Runner. At the context's end it returns without an answer and
// leaves the helper alone, as a lost ssh session does. Killing it would free its
// lock, which lockf holds, in the middle of an arm or a stop that goes on.
func (l localHelper) Run(ctx context.Context, command string) ([]byte, error) {
	if err := l.verify(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// As sshd does: else a descriptor, and a lock on it, that the broker got from its
	// parent would go to the supervisor and live as long as the guest.
	if err := keepDescriptors(); err != nil {
		return nil, fmt.Errorf("local helper: inherited descriptors: %w", err)
	}
	cmd := exec.Command("/bin/sh", l.path, command) //nolint:gosec // the pinned helper
	cmd.Dir = "/"
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", "LC_ALL=C"}, l.env...)
	cmd.WaitDelay = waitDelay
	// An own session: a signal to the broker's terminal or group passes it by.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var out, diag capped // read only after Wait
	cmd.Stdout, cmd.Stderr = &out, &diag
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("local helper: %w", err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("local helper: %w", ctx.Err())
	case err := <-ended:
		if err = errors.Join(err, ctx.Err()); err != nil {
			return nil, fmt.Errorf("local helper: %w: %s", err, firstLine(diag.b.String()))
		}
	}
	if out.over {
		return nil, errors.New("local helper: oversized reply")
	}
	return out.b.Bytes(), nil
}

// verify refuses before the start a helper that is not the pinned one: here it
// would run as root by the broker's own hand. The reply's digest still counts,
// as over SSH, and the helper checks owners and modes itself.
func (l localHelper) verify() (err error) {
	f, err := os.OpenFile(l.path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("local helper: %w", err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return errors.Join(errors.New("local helper: not a regular file"), err)
	}
	var b bytes.Buffer
	if _, err := io.Copy(&b, io.LimitReader(f, maxHelper)); err != nil {
		return fmt.Errorf("local helper: %w", err)
	}
	if sum := sha256.Sum256(b.Bytes()); hex.EncodeToString(sum[:]) != l.digest {
		return errors.New("local helper: not the pinned helper")
	}
	return nil
}

// closeRangeCloexec is CLOSE_RANGE_CLOEXEC, the same number in Linux and FreeBSD
// (sys/unistd.h of releng/15.1); x/sys names it only for Linux.
const closeRangeCloexec = 1 << 2

// keepDescriptors marks every descriptor above 2 close-on-exec, so that no child
// inherits one that this process got from its own parent. Go opens its own that
// way already. They stay open here.
func keepDescriptors() error {
	if _, _, errno := unix.Syscall(unix.SYS_CLOSE_RANGE, 3, uintptr(^uint32(0)), closeRangeCloexec); errno != 0 {
		return fmt.Errorf("close_range: %w", errno)
	}
	return nil
}
