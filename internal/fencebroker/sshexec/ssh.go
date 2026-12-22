package sshexec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	sshPath    = "/usr/bin/ssh"
	hostAlias  = "f3"
	hostKeyAlg = "ssh-ed25519"
	maxReply   = 16 << 10
	waitDelay  = 100 * time.Millisecond
)

// Runner sends one helper command line and returns its complete standard
// output. Any error means no answer.
type Runner interface {
	Run(ctx context.Context, command string) ([]byte, error)
}

// SSH is the Runner over the pinned management SSH path to f3. It uses no
// user or system ssh configuration, agent, multiplexing or forwarding. The
// key file is only named to ssh, never read here.
type SSH struct {
	Address      string `json:"address"`
	User         string `json:"user"`
	IdentityFile string `json:"identity_file"`
	KnownHosts   string `json:"known_hosts"`
	path         string // tests only; empty means sshPath
}

var (
	addressPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.]{0,252}$`)
	userPattern    = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,31}$`)
	filePattern    = regexp.MustCompile(`^/[A-Za-z0-9._/-]{1,1000}$`)
)

func (s SSH) validate() error {
	if !addressPattern.MatchString(s.Address) || !userPattern.MatchString(s.User) {
		return fmt.Errorf("%w: ssh address or user", ErrConfig)
	}
	for _, f := range []string{s.IdentityFile, s.KnownHosts} {
		if !filePattern.MatchString(f) || filepath.Clean(f) != f {
			return fmt.Errorf("%w: %q is not a plain absolute path", ErrConfig, f)
		}
	}
	return nil
}

// HostKeySHA256 is the SHA-256 of the pinned host key blob. The known-hosts
// file must hold exactly one line, an ed25519 key for the alias f3.
func (s SSH) HostKeySHA256() (string, error) {
	raw, err := os.ReadFile(s.KnownHosts)
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	f := strings.Fields(lines[0])
	if len(lines) != 1 || len(f) != 3 || f[1] != hostKeyAlg || !strings.HasPrefix(f[0]+",", hostAlias+",") {
		return "", fmt.Errorf("%w: known hosts must be one %s key for %s", ErrConfig, hostKeyAlg, hostAlias)
	}
	blob, err := base64.StdEncoding.DecodeString(f[2])
	if err != nil {
		return "", fmt.Errorf("%w: known hosts key: %w", ErrConfig, err)
	}
	sum := sha256.Sum256(blob)
	return hex.EncodeToString(sum[:]), nil
}

func (s SSH) args(command string) []string {
	args := []string{"-F", "none", "-T", "-i", s.IdentityFile}
	for _, o := range []string{
		"BatchMode=yes", "StrictHostKeyChecking=yes", "UserKnownHostsFile=" + s.KnownHosts,
		"GlobalKnownHostsFile=none", "HostKeyAlias=" + hostAlias, "HostKeyAlgorithms=" + hostKeyAlg,
		"UpdateHostKeys=no", "IdentitiesOnly=yes", "IdentityAgent=none", "PreferredAuthentications=publickey",
		"ControlMaster=no", "ControlPath=none", "ClearAllForwardings=yes", "ForwardAgent=no",
		"ConnectionAttempts=1", "ConnectTimeout=5", "ServerAliveInterval=2", "ServerAliveCountMax=2",
	} {
		args = append(args, "-o", o)
	}
	return append(args, "-l", s.User, "--", s.Address, command)
}

// Run implements Runner. The context's deadline kills ssh; an exit status
// other than 0 or an oversized reply is an error, and no output is returned
// with it.
func (s SSH) Run(ctx context.Context, command string) ([]byte, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	path := s.path
	if path == "" {
		path = sshPath
	}
	cmd := exec.CommandContext(ctx, path, s.args(command)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	cmd.WaitDelay = waitDelay
	var out, diag capped
	cmd.Stdout, cmd.Stderr = &out, &diag
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ssh: %w: %s", errors.Join(err, ctx.Err()), firstLine(diag.b.String()))
	}
	if out.over {
		return nil, errors.New("ssh: oversized reply")
	}
	return out.b.Bytes(), nil
}

// capped keeps at most maxReply bytes and remembers that more came.
type capped struct {
	b    bytes.Buffer
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	keep := min(len(p), maxReply-c.b.Len())
	c.b.Write(p[:keep])
	c.over = c.over || keep < len(p)
	return len(p), nil
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return s[:min(len(s), 160)]
}
