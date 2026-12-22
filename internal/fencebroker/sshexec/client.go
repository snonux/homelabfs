package sshexec

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
)

var (
	// ErrConfig: the configuration, bindings or enrolment are unusable.
	ErrConfig = errors.New("sshexec: invalid configuration")
	// ErrTarget: the target is not exactly one enrolled disposable guest.
	ErrTarget = errors.New("sshexec: target refused")
	// ErrPreflight: the inspected host state does not permit enrolment.
	ErrPreflight = errors.New("sshexec: enrolment refused")
	// ErrNoAnswer: a call gave no complete, valid reply. It says nothing
	// about the VM.
	ErrNoAnswer = errors.New("sshexec: no answer")
	// ErrUnguarded: the enrolment has no proven launch guard.
	ErrUnguarded = errors.New("sshexec: launch guard not proven")
)

//go:embed hfs-fence-host.sh
var hostHelper []byte

// HelperSHA256 is the digest of the only host helper the client accepts.
func HelperSHA256() string {
	sum := sha256.Sum256(hostHelper)
	return hex.EncodeToString(sum[:])
}

// replyMargin is kept back from every call budget, so that a killed ssh is
// reaped before the caller's deadline.
const replyMargin = 250 * time.Millisecond

// Client speaks the helper protocol over a Runner.
type Client struct {
	run    Runner
	helper string
}

// NewClient returns a Client that accepts only the embedded helper.
func NewClient(r Runner) *Client { return &Client{run: r, helper: HelperSHA256()} }

// reply is a validated answer: values in order per key.
type reply map[string][]string

var valuePattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

// call sends one verb with a fresh token and returns its reply. The budget is
// capped at the policy's RPC bound. The reply must open with the protocol
// version, the verb, this call's token and the pinned helper digest, and end
// with the token, so truncated, stale and foreign output is no answer.
func (c *Client) call(ctx context.Context, budget time.Duration, verb, name string, args ...string) (reply, error) {
	budget = min(budget, fencebroker.RPCBudget) - replyMargin
	if budget <= 0 {
		return nil, fmt.Errorf("%w: no time left", ErrNoAnswer)
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(nonce[:])
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	out, err := c.run.Run(ctx, strings.Join(append([]string{verb, token, name}, args...), " "))
	if err = errors.Join(err, ctx.Err()); err != nil {
		return nil, fmt.Errorf("%w: %s %s: %w", ErrNoAnswer, verb, name, err)
	}
	r, err := parseReply(string(out), fmt.Sprintf("hfs-fence/1 %s %s %s", verb, token, c.helper), "end "+token)
	if err != nil {
		return nil, fmt.Errorf("%w: %s %s: %w", ErrNoAnswer, verb, name, err)
	}
	if got, err := r.one("name"); err != nil || got != name {
		return nil, fmt.Errorf("%w: %s answered for %q", ErrNoAnswer, name, got)
	}
	return r, nil
}

func parseReply(out, head, tail string) (reply, error) {
	body, ok := strings.CutPrefix(out, head+"\n")
	if !ok {
		return nil, errors.New("wrong protocol, token or helper digest")
	}
	if body, ok = strings.CutSuffix(body, "\n"+tail+"\n"); !ok {
		return nil, errors.New("incomplete reply")
	}
	r := reply{}
	for _, line := range strings.Split(body, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok || !valuePattern.MatchString(v) {
			return nil, errors.New("malformed reply line")
		}
		r[k] = append(r[k], v)
	}
	return r, nil
}

// one returns the value of a key that must appear exactly once.
func (r reply) one(key string) (string, error) {
	if len(r[key]) != 1 {
		return "", fmt.Errorf("%q reported %d times", key, len(r[key]))
	}
	return r[key][0], nil
}

// flag returns a yes/no value; anything else is an error.
func (r reply) flag(key string) (bool, error) {
	v, err := r.one(key)
	if err != nil {
		return false, err
	}
	if v != "yes" && v != "no" {
		return false, fmt.Errorf("%q is neither yes nor no", key)
	}
	return v == "yes", nil
}

// confirmed requires key=yes.
func (r reply) confirmed(key string) error {
	ok, err := r.flag(key)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNoAnswer, err)
	}
	if !ok {
		return fmt.Errorf("%w: %s refused", ErrNoAnswer, key)
	}
	return nil
}

// arm starts (or confirms) supervision of the exact live launch.
func (c *Client) arm(ctx context.Context, budget time.Duration, g Guest) error {
	r, err := c.call(ctx, budget, "arm", g.Name, g.identity()...)
	if err != nil {
		return err
	}
	return r.confirmed("armed")
}

// stop runs one graceful "vm stop" for the exact supervised launch.
func (c *Client) stop(ctx context.Context, budget time.Duration, g Guest, request [32]byte, attempt int) error {
	if request == [32]byte{} || attempt < 1 || attempt > fencebroker.Attempts {
		return fmt.Errorf("%w: request or attempt %d", ErrTarget, attempt)
	}
	r, err := c.call(ctx, budget, "stop", g.Name, append(g.identity(), hex.EncodeToString(request[:]), strconv.Itoa(attempt))...)
	if err != nil {
		return err
	}
	return r.confirmed("signalled")
}

// poweredOff is bhyve's exit status for a guest that powered itself off. 0
// is a reboot, which vm-bhyve restarts; all others are not a graceful stop.
const poweredOff = "1"

// observation is what the host showed about one launch at one moment.
type observation struct {
	Exited        bool      `json:"exited"`
	Continuous    bool      `json:"continuous"`
	NoDomain      bool      `json:"no_domain"`
	NoReplacement bool      `json:"no_replacement"`
	Stopped       time.Time `json:"stopped"`
}

// positive reports whether every exclusion fact holds.
func (o observation) positive() bool {
	return o.Exited && o.Continuous && o.NoDomain && o.NoReplacement
}

func (c *Client) observe(ctx context.Context, budget time.Duration, g Guest) (observation, error) {
	fail := func(err error) (observation, error) { return observation{}, fmt.Errorf("%w: %w", ErrNoAnswer, err) }
	r, err := c.call(ctx, budget, "observe", g.Name, g.identity()...)
	if err != nil {
		return observation{}, err
	}
	if boot, err := r.one("boot"); err != nil || boot != g.Boot {
		return fail(fmt.Errorf("host boot %q, enrolled %q", boot, g.Boot))
	}
	var o observation
	for _, f := range []struct {
		key  string
		into *bool
	}{{"exited", &o.Exited}, {"continuous", &o.Continuous}, {"no_domain", &o.NoDomain}, {"no_replacement", &o.NoReplacement}} {
		if *f.into, err = r.flag(f.key); err != nil {
			return fail(err)
		}
	}
	if !o.Exited {
		return o, nil
	}
	if status, err := r.one("status"); err != nil || status != poweredOff {
		return fail(fmt.Errorf("bhyve exit status %q is not a guest power-off", status))
	}
	stopped, err := r.one("stopped")
	if err != nil {
		return fail(err)
	}
	seconds, err := strconv.ParseInt(stopped, 10, 64)
	if err != nil || seconds <= 0 {
		return fail(fmt.Errorf("stop time %q", stopped))
	}
	o.Stopped = time.Unix(seconds, 0).UTC()
	return o, nil
}
