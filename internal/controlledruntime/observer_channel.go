//go:build linux || freebsd

package controlledruntime

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
	"golang.org/x/sys/unix"
)

//go:embed probe/channel.py
var channelServer string

const (
	// observerChannelVersion is the server's hello line.
	observerChannelVersion = "homelabfs-observer-channel/1"
	// observerChannelLine bounds one reply line: the 256 KiB observation, JSON
	// escaped (at most 6 bytes per byte), plus the envelope.
	observerChannelLine = 6*(256<<10) + 4096
	// channelExitGrace is how long a session whose output ended may take to
	// exit on its own before it is killed.
	channelExitGrace = time.Second
)

// errChannelRefused is the latched refusal of an observer channel: a broken
// request/reply contract or a changed pin or identity. It wraps fsapi.Permission
// and is not a GuestProbeError, so phaseProbe never retries it and commit fences.
var errChannelRefused = fmt.Errorf("observer channel refused: %w", fsapi.Permission)

// observerChannel is the persistent authenticated observer channel of one guest
// (task r45, docs/lab/R45-observer-channel.md). It replaces the new SSH command
// per phase probe with one SSH session that runs the channel server; each
// request still executes the whole installed phase probe on the guest, bound
// to a fresh nonce. It is used only for phase probes, only when
// RuntimeConfig.ObserverChannel is set; the admission observation
// (ObserveAdmission) always uses a one-shot SSH command.
//
// Fail-closed rules:
//   - a reply must carry this request's nonce and sequence number; anything
//     else (another nonce, a replayed or unsolicited line, a malformed or
//     oversized line, both or neither of observation and error) latches the
//     channel refused for good;
//   - every observation must keep the identity (boot ID, kernel and modules,
//     manifest, provider nonce, domains) of the channel's first one; a change
//     (a reboot included) latches it refused;
//   - before every request the pinned ssh executable and known-hosts file are
//     hashed again and the identity file must hash as it did at first open; a
//     change latches it refused;
//   - a dead or silent session (EOF, ssh exit, timeout) ends that session and
//     fails the request with the same GuestProbeError classes as the one-shot
//     probe, so the single cy4 retry applies unchanged; the next request opens
//     a new session through the same pinned ssh, known-hosts and identity
//     (strict host-key checking, so a changed host key refuses there);
//   - a refused channel never reopens, and a fenced admission closes it.
type observerChannel struct {
	mu       sync.Mutex
	observer GuestObserver
	// probeSource is the probe the server executes per request: installedProbe
	// (private test seam).
	probeSource string
	session     *channelSession
	seq         uint64
	refused     error
	identity    []byte
	keyHash     [32]byte
	// Diagnostics for the lifecycle OBSERVE evidence (atomics, so evidence never
	// waits for a request in flight): sessions opened, their total opening time
	// (ssh start, key exchange, authentication, remote start, hello) and the
	// guest-reported probe work time of all replies.
	opens    atomic.Uint64
	openTime atomic.Int64
	workTime atomic.Int64
}

type channelSession struct {
	command *exec.Cmd
	stdin   io.WriteCloser
	lines   chan channelLine
	done    chan struct{}
	stderr  *probeStderrTail
	closed  bool
}

type channelLine struct {
	raw []byte
	err error
}

type channelReply struct {
	Nonce       string  `json:"nonce"`
	Seq         uint64  `json:"seq"`
	Observation *string `json:"observation"`
	Error       *string `json:"error"`
	WorkNanos   *int64  `json:"work_ns"`
}

func newObserverChannel(o GuestObserver) *observerChannel {
	return &observerChannel{observer: o, probeSource: installedProbe}
}

// observe takes one fresh phase observation through the channel, bounded by
// phaseProbeTimeout like the one-shot probe.
func (c *observerChannel) observe(ctx context.Context) (installedObservation, error) {
	var result installedObservation
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refused != nil {
		return result, c.refused
	}
	bounded, cancel := context.WithTimeout(ctx, phaseProbeTimeout)
	defer cancel()
	if err := c.checkPins(); err != nil {
		return result, c.refuse(err)
	}
	if c.session == nil {
		if err := c.open(bounded); err != nil {
			return result, err
		}
	}
	select {
	case line := <-c.session.lines:
		if line.err != nil {
			return result, c.transportFailure(false)
		}
		return result, c.refuse(errors.New("unsolicited reply"))
	default:
	}
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return result, c.refuse(err)
	}
	c.seq++
	request := fmt.Sprintf("{\"nonce\":\"%s\",\"seq\":%d}\n", hex.EncodeToString(nonce[:]), c.seq)
	if _, err := io.WriteString(c.session.stdin, request); err != nil {
		return result, c.transportFailure(false)
	}
	var line channelLine
	select {
	case line = <-c.session.lines:
	case <-bounded.Done():
		return result, c.transportFailure(true)
	}
	if line.err != nil {
		return result, c.transportFailure(bounded.Err() != nil)
	}
	reply, err := parseChannelReply(line.raw, hex.EncodeToString(nonce[:]), c.seq)
	if err != nil {
		return result, c.refuse(err)
	}
	c.workTime.Add(*reply.WorkNanos)
	if reply.Error != nil {
		c.closeSession(false)
		return result, channelProbeFailure(*reply.Error)
	}
	raw := []byte(*reply.Observation)
	if len(raw) > 256<<10 {
		return result, c.refuse(fsapi.NoSpace)
	}
	if err = strictJSON(raw, &result); err != nil {
		return result, c.refuse(err)
	}
	if result.ManifestHash != hex.EncodeToString(c.observer.ManifestHash[:]) {
		return result, c.refuse(fsapi.Permission)
	}
	identity := result
	identity.Admission.Observations = nil
	pinned, err := json.Marshal(identity)
	if err != nil {
		return result, c.refuse(err)
	}
	if c.identity == nil {
		c.identity = pinned
	} else if !bytes.Equal(pinned, c.identity) {
		return result, c.refuse(errors.New("guest identity changed"))
	}
	return result, nil
}

// parseChannelReply decodes one reply line strictly and binds it to the
// request's nonce and sequence number.
func parseChannelReply(raw []byte, nonce string, seq uint64) (channelReply, error) {
	var reply channelReply
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&reply); err != nil {
		return reply, err
	}
	if d.More() {
		return reply, errors.New("trailing reply data")
	}
	if reply.Nonce != nonce || reply.Seq != seq {
		return reply, errors.New("reply nonce or sequence mismatch")
	}
	if (reply.Observation == nil) == (reply.Error == nil) || reply.WorkNanos == nil || *reply.WorkNanos < 0 {
		return reply, errors.New("reply shape")
	}
	return reply, nil
}

// channelProbeFailure is the GuestProbeError of a probe that raised on the
// guest: the one-shot probe exits 1 with the same last stderr line.
func channelProbeFailure(text string) error {
	failure := &guestbridge.GuestProbeError{Status: 1, Stderr: probeStderrExcerpt([]byte(text)), Reason: guestbridge.GuestProbeRefused, Err: errors.New("guest probe raised")}
	if strings.HasSuffix(failure.Stderr, "unstable observation") {
		failure.Reason = guestbridge.GuestProbeUnstable
	}
	return failure
}

// checkPins repeats the one-shot probe's local pin checks: the destination and
// manifest pins, the pinned ssh and known-hosts hashes, and the identity file
// (owned, and unchanged since the first open).
func (c *observerChannel) checkPins() error {
	o := c.observer
	if !validSSHHost(o.Host) || o.ManifestHash == ([32]byte{}) || !filepath.IsAbs(o.Identity) {
		return fsapi.Invalid
	}
	for _, pin := range []struct {
		path    string
		hash    [32]byte
		maximum int64
		private bool
	}{{o.SSH, o.SSHHash, 64 << 20, false}, {o.KnownHosts, o.KnownHostsHash, 1 << 20, true}} {
		f, err := pinnedRead(pin.path, pin.hash, pin.maximum, pin.private)
		if err != nil {
			return err
		}
		_ = f.Close()
	}
	key, err := c.identityHash()
	if err != nil {
		return err
	}
	if c.keyHash == ([32]byte{}) {
		c.keyHash = key
	} else if key != c.keyHash {
		return errors.New("identity file changed")
	}
	return nil
}

func (c *observerChannel) identityHash() ([32]byte, error) {
	f, err := os.OpenFile(c.observer.Identity, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return [32]byte{}, err
	}
	defer func() { _ = f.Close() }()
	if err = checkOwned(f, false); err != nil {
		return [32]byte{}, err
	}
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err == nil && len(data) > 1<<20 {
		err = fsapi.NoSpace
	}
	return sha256.Sum256(data), err
}

// open starts one session: the pinned ssh runs the channel server on the guest
// and the session is usable once its hello line arrived (authentication is
// done), when the staged known-hosts and identity copies are removed.
func (c *observerChannel) open(ctx context.Context) error {
	if _, err := checkDescriptorExec(); err != nil {
		return err
	}
	began := time.Now()
	o := c.observer
	ssh, err := pinnedRead(o.SSH, o.SSHHash, 64<<20, false)
	if err != nil {
		return err
	}
	defer func() { _ = ssh.Close() }()
	stage, err := o.stagePinnedInputs()
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	source, err := json.Marshal(c.probeSource)
	if err != nil {
		return err
	}
	program := "PROBE = " + string(source) + "\n" + channelServer
	args := append(sshProbeOptions(stage), "--", "root@"+o.Host, "python3 -I -c '"+strings.ReplaceAll(program, "'", "'\\''")+"' serve")
	command := exec.Command("/dev/fd/3", args...)
	command.ExtraFiles = []*os.File{ssh}
	command.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	command.WaitDelay = time.Second
	s := &channelSession{command: command, lines: make(chan channelLine, 1), done: make(chan struct{}), stderr: &probeStderrTail{}}
	command.Stderr = s.stderr
	if s.stdin, err = command.StdinPipe(); err != nil {
		return err
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		return err
	}
	if err = command.Start(); err != nil {
		return probeFailure(err, false, nil)
	}
	c.session = s
	go s.read(stdout)
	var line channelLine
	select {
	case line = <-s.lines:
	case <-ctx.Done():
		return c.transportFailure(true)
	}
	if line.err != nil {
		return c.transportFailure(ctx.Err() != nil)
	}
	if string(line.raw) != `{"channel":"`+observerChannelVersion+`"}` {
		return c.refuse(errors.New("channel hello"))
	}
	c.seq = 0
	c.opens.Add(1)
	c.openTime.Add(int64(time.Since(began)))
	return nil
}

// read delivers the server's bounded lines until EOF, an error or close.
func (s *channelSession) read(stdout io.Reader) {
	reader := bufio.NewReaderSize(stdout, 64<<10)
	for {
		var line []byte
		var err error
		for {
			chunk, chunkErr := reader.ReadSlice('\n')
			line = append(line, chunk...)
			if len(line) > observerChannelLine {
				err = fsapi.NoSpace
				break
			}
			if chunkErr == bufio.ErrBufferFull {
				continue
			}
			err = chunkErr
			break
		}
		if err == nil {
			line = line[:len(line)-1]
		}
		select {
		case s.lines <- channelLine{raw: line, err: err}:
		case <-s.done:
			return
		}
		if err != nil {
			return
		}
	}
}

// transportFailure ends the session after EOF, an ssh exit or the bound, and
// returns the one-shot probe's GuestProbeError for that ending.
func (c *observerChannel) transportFailure(ended bool) error {
	s := c.session
	waitErr := c.closeSession(!ended)
	if waitErr == nil && !ended {
		return &guestbridge.GuestProbeError{Status: 0, Stderr: probeStderrExcerpt(s.stderr.Bytes()), Reason: guestbridge.GuestProbeExit, Err: io.ErrUnexpectedEOF}
	}
	if waitErr == nil {
		waitErr = context.DeadlineExceeded
	}
	return probeFailure(waitErr, ended, s.stderr.Bytes())
}

// refuse latches the channel refused and ends its session.
func (c *observerChannel) refuse(cause error) error {
	c.closeSession(false)
	c.refused = fmt.Errorf("%w: %v", errChannelRefused, cause)
	return c.refused
}

// closeSession ends the session, if any, and returns its wait error. With
// grace (the server already ended its output) ssh gets channelExitGrace to exit
// on its own, so its exit status classifies the failure as the one-shot probe's
// would; otherwise, or after the grace, it is killed. mu is held.
func (c *observerChannel) closeSession(grace bool) error {
	s := c.session
	c.session = nil
	if s == nil || s.closed {
		return nil
	}
	s.closed = true
	close(s.done)
	_ = s.stdin.Close()
	exited := make(chan error, 1)
	go func() { exited <- s.command.Wait() }()
	if grace {
		timer := time.NewTimer(channelExitGrace)
		defer timer.Stop()
		select {
		case err := <-exited:
			return err
		case <-timer.C:
		}
	}
	_ = s.command.Process.Kill()
	return <-exited
}

// close ends the channel for good (the admission was fenced).
func (c *observerChannel) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closeSession(false)
	if c.refused == nil {
		c.refused = fmt.Errorf("%w: admission fenced", errChannelRefused)
	}
}
