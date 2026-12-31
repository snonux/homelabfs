package sshexec

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerend"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerrun"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

var operationPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

// brokerRun is one run of the broker on the host of the guests, and only with -apply. Without -approvals it stops no guest.
func (c cli) brokerRun(ctx context.Context, args []string) error {
	var store, copied, plans, enrolment, inventory, static, calls, approvals, unproven string
	var apply bool
	if err := parse("broker-run", args, func(f *flag.FlagSet) {
		f.StringVar(&store, "store", "", "")
		f.StringVar(&copied, "copy", "", "")
		f.StringVar(&plans, "plans", "", "")
		f.StringVar(&enrolment, "enrolment", "", "")
		f.StringVar(&inventory, "inventory", "", "")
		f.StringVar(&static, "cluster", "", "")
		f.StringVar(&calls, "calls", "", "")
		f.StringVar(&approvals, "approvals", "", "")
		f.StringVar(&unproven, "end-unproven", "", "")
		f.BoolVar(&apply, "apply", false, "")
	}); err != nil {
		return err
	}
	if store == "" || copied == "" || plans == "" || enrolment == "" || inventory == "" || static == "" || calls == "" ||
		unproven != "" && !operationPattern.MatchString(unproven) {
		return errors.New(usage)
	}
	if !apply {
		return errors.New("broker-run does nothing without -apply; broker-show shows what is open")
	}
	if err := namesNone(args); err != nil {
		return err
	}
	approved, err := c.approved(plans)
	if err != nil {
		return err
	}
	for _, p := range approved {
		if err := brokerend.CheckDigest(p); err != nil {
			return err
		}
	}
	host, err := c.way(enrolment, store, copied)
	if err != nil {
		return err
	}
	if err := c.folders(calls, approvals); err != nil {
		return err
	}
	r := brokerrun.Run{Out: c.out, Clock: c.clock, Synchronized: c.synced, Plans: approved, Host: host, Kernel: c.kernel,
		Inventory: c.found(inventory, static), Calls: calls, Unproven: unproven,
		Read: func() (fencebroker.Reader, error) { return c.read(store, copied) },
		Open: func() (brokerend.Store, error) { return c.open(store, copied) },
		Key:  func() (ed25519.PrivateKey, error) { return c.key(store) },
	}
	if approvals != "" {
		r.Approval = func(name string) ([]byte, error) { return c.file(filepath.Join(approvals, name)) }
	}
	return r.Do(ctx)
}

// way is that to the guests of an enrolment, which has to be the one that the allowlist of the store was made of.
func (c cli) way(enrolment, store, copied string) (brokerrun.Host, error) {
	raw, err := c.file(enrolment)
	if err != nil {
		return nil, err
	}
	e, err := DecodeEnrolment(raw)
	if err != nil {
		return nil, err
	}
	s, err := c.read(store, copied)
	if err != nil {
		return nil, err
	}
	list, err := s.Get(fencebroker.AllowlistPath)
	if err != nil {
		return nil, err
	}
	allow, err := codec.DecodeAllowlist(list)
	if err != nil {
		return nil, err
	}
	if own, err := e.Allowlist(allow.AttestationKey); err != nil || !bytes.Equal(own, list) {
		return nil, errors.Join(fmt.Errorf("%w: the enrolment is not of the guests in the allowlist of the store", ErrConfig), err)
	}
	return c.local(c.clock, e)
}

// folders refuses a place where somebody else could put an ask, an answer or an approval.
func (c cli) folders(calls, approvals string) error {
	if approvals != "" {
		if err := c.folder(approvals); err != nil {
			return err
		}
	}
	if err := c.folder(calls); err != nil {
		return err
	}
	for _, name := range []string{"ask", "answer"} {
		if err := c.folder(filepath.Join(calls, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// plan writes the plan of one run for one attempt from the inventory of that run, and shows it to the person who will approve.
func (c cli) plan(ctx context.Context, args []string) error {
	var run, attempt, allow, inventory, static, out string
	if err := parse("plan", args, func(f *flag.FlagSet) {
		f.StringVar(&run, "run", "", "")
		f.StringVar(&attempt, "attempt", "", "")
		f.StringVar(&allow, "allowlist", "", "")
		f.StringVar(&inventory, "inventory", "", "")
		f.StringVar(&static, "cluster", "", "")
		f.StringVar(&out, "out", "", "")
	}); err != nil {
		return err
	}
	if run == "" || attempt == "" || allow == "" || inventory == "" || static == "" || out == "" {
		return errors.New(usage)
	}
	if err := namesNone(args); err != nil {
		return err
	}
	ids := [2]record.UUID{}
	for i, s := range []string{run, attempt} {
		id, err := fsapi.ParseUUID(s)
		if err != nil {
			return fmt.Errorf("%q: %w", s, err)
		}
		ids[i] = record.UUID(id)
	}
	list, err := c.file(allow)
	if err != nil {
		return err
	}
	targets, err := c.found(inventory, static).Targets(ctx, list, ids[0])
	if err != nil {
		return err
	}
	raw, sum, err := brokerend.EncodePlan(ids[0], ids[1], targets)
	if err != nil {
		return err
	}
	var b strings.Builder
	allowed, err := codec.DecodeAllowlist(list)
	if err != nil {
		return err
	}
	for i, t := range targets {
		fmt.Fprintf(&b, "%s, VM %v: a stop of it ends\n", allowed.Targets[i].Name, t.VM)
		for _, r := range t.Collateral {
			fmt.Fprintf(&b, "  %s %v\n", brokerend.KindName(r.Kind), r.Subject)
		}
	}
	fmt.Fprintf(&b, "for the approval: \"run\":\"%s\",\"plan_sha256\":\"%x\"\nplans file: sha256 %x\n", run, sum, sha256.Sum256(raw))
	if err := writeNew(out, raw); err != nil {
		return err
	}
	_, err = fmt.Fprint(c.out, b.String())
	return err
}
