package canary

import (
	"bytes"
	"context"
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
	maxOutput = 1 << 20   // that a check sees
	maxKept   = 512 << 20 // of one file, such as the archives of a node
	maxError  = 4 << 10
)

// errNoAnswer is a command without an exit code of its script: the way to the machine failed, or the time was over. It is no result.
var errNoAnswer = errors.New("no answer")

// Commands gives the scripts to the logins of a site.
type Commands struct{ Site Site }

var _ Executor = Commands{}

// Run hands script to sh on the machine, by its login.
func (c Commands) Run(ctx context.Context, machine, script string, in io.Reader, out io.Writer) error {
	login := c.Site.machines()[machine]
	if len(login) == 0 {
		return fmt.Errorf("no machine %q in the site", machine)
	}
	for _, f := range c.Site.Files {
		if slices.ContainsFunc(login, func(arg string) bool { return strings.HasSuffix(arg, f.Path) }) {
			if err := f.Check(); err != nil {
				return err
			}
		}
	}
	argv := append(slices.Clone(login), "exec sh -c "+quoted(script))
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // a person read the site and the plan, and the hash of the plan is given with the call
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin:/usr/local/bin:/usr/local/sbin", "HOME=" + os.Getenv("HOME")}
	if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
		cmd.Env = append(cmd.Env, "SSH_AUTH_SOCK="+sock)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	var said bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, &limited{w: &said, left: maxError}
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && (ctx.Err() != nil || !errors.As(err, &exit) || exit.ExitCode() == 255 || exit.ExitCode() < 0) { // 255 is that of ssh itself
		err = fmt.Errorf("%w: %w", errNoAnswer, errors.Join(err, ctx.Err()))
	}
	if text := tail(said.Bytes()); err != nil && text != "" {
		err = fmt.Errorf("%w: %s", err, text)
	}
	return err
}

func quoted(text string) string { return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'" }

// limited passes on the first bytes. A strict one ends the command behind them, and another one takes the rest without a word.
type limited struct {
	w      io.Writer
	left   int
	strict bool
}

func (l *limited) Write(b []byte) (int, error) {
	n := min(len(b), l.left)
	l.left -= n
	if _, err := l.w.Write(b[:n]); err != nil {
		return 0, err
	}
	if l.strict && n < len(b) {
		return n, errors.New("the answer is too long")
	}
	return len(b), nil
}
