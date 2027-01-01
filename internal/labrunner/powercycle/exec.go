package powercycle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	maxOutput = 1 << 20
	maxSaid   = 4 << 10
)

// Commands runs the commands of the manifest on this machine, without a shell.
type Commands struct{ Manifest Manifest }

var _ Executor = Commands{}

// ErrTarget is a target or an operation that the manifest does not have.
var ErrTarget = errors.New("not in the manifest")

// Run takes the command from the manifest, and not from t: nobody can hand in another one.
func (c Commands) Run(ctx context.Context, t Target, op string) ([]byte, error) {
	var argv []string
	for _, own := range c.Manifest.Targets {
		if own.Name == t.Name && own.Kind == t.Kind {
			argv = own.Commands[op]
		}
	}
	if len(argv) == 0 {
		return nil, fmt.Errorf("%w: %s of %s %q", ErrTarget, op, t.Kind, t.Name)
	}
	for _, f := range c.Manifest.Files {
		if slices.Contains(argv, f.Path) {
			if err := f.Check(); err != nil {
				return nil, err
			}
		}
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // a person reviewed the manifest, and its hash is given with the call
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin:/usr/local/bin:/usr/local/sbin", "HOME=" + os.Getenv("HOME")}
	if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
		cmd.Env = append(cmd.Env, "SSH_AUTH_SOCK="+sock)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // an ssh that a script began ends with it
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	out, said := &limited{left: maxOutput}, &limited{left: maxSaid}
	cmd.Stdout, cmd.Stderr = out, said
	err := cmd.Run()
	if ctx.Err() != nil {
		err = errors.Join(ctx.Err(), err)
	}
	if err == nil && out.cut {
		err = errors.New("the answer is too long")
	}
	if text := strings.TrimSpace(said.String()); err != nil && text != "" {
		err = fmt.Errorf("%w: %s", err, text)
	}
	return out.Bytes(), err
}

// ErrChanged is a file that is another one than a person reviewed.
var ErrChanged = errors.New("the file is not the reviewed one")

// Check compares the file with its SHA-256.
func (f File) Check() error {
	r, err := os.Open(f.Path)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != strings.ToLower(f.SHA256) {
		return fmt.Errorf("%w: %s", ErrChanged, f.Path)
	}
	return nil
}

// limited keeps the first bytes, and takes the rest without an error: a program that says much still ends.
type limited struct {
	bytes.Buffer
	left int
	cut  bool
}

func (l *limited) Write(b []byte) (int, error) {
	n := min(len(b), l.left)
	l.left -= n
	l.cut = l.cut || n < len(b)
	_, _ = l.Buffer.Write(b[:n])
	return len(b), nil
}

// Wall is the clock of a real run.
type Wall struct{}

var _ Clock = Wall{}

// Now is the time with its monotonic part.
func (Wall) Now() time.Time { return time.Now() }

// Sleep ends with ctx.
func (Wall) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
