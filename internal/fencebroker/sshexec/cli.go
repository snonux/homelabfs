package sshexec

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerend"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerrun"
	"git.buetow.org/homelabfs/internal/fencebroker/brokershow"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/collateral"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	"git.buetow.org/homelabfs/internal/fencebroker/launchguard"
)

const usage = `usage:
  hfs-fence helper-sha256
  hfs-fence preflight -config FILE -out FILE [-allowlist FILE -attestation-key HEX]
  hfs-fence exercise -config FILE -enrolment FILE -target NAME -run ID [-evidence DIR -apply]
  hfs-fence store-check -store DIR -copy DIR
  hfs-fence broker-show -store DIR -copy DIR
  hfs-fence broker-end -store DIR -copy DIR -plans FILE -apply
  hfs-fence broker-run -store DIR -copy DIR -plans FILE -enrolment FILE -inventory FILE -cluster FILE -calls DIR [-approvals DIR] [-end-unproven OPERATION] -apply
  hfs-fence inventory -run UUID -allowlist FILE -cluster FILE -statement FILE [-statement FILE]... -out FILE
  hfs-fence plan -run UUID -attempt UUID -allowlist FILE -inventory FILE -cluster FILE -out FILE
  hfs-fence grant -store DIR -copy DIR [-approval FILE -apply]
  hfs-fence launch -store DIR -copy DIR -name NAME [-launch UUID -incarnation UUID]`

var runPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

// ErrUnknownOutcome: the exercise ended without positive completion.
var ErrUnknownOutcome = errors.New("sshexec: outcome UNKNOWN; preserve the guest, the host records and the evidence")

// CLI runs the hfs-fence command.
func CLI(ctx context.Context, args []string, out io.Writer) error {
	return cli{out: out, clock: SystemClock{}, client: func(s SSH) *Client { return NewClient(s) }, host: filestore.SystemHost(), read: filestore.Read, open: openStore, file: filestore.ReadFile, synced: brokerend.Synchronized, kernel: launchguard.ReadKernel, launch: launchAsRoot,
		folder: filestore.CheckFolder, found: collateral.New, local: func(c fencebroker.Clock, e Enrolment) (brokerrun.Host, error) { return NewLocal(c, e) }, down: downHere}.run(ctx, args)
}

type cli struct {
	out    io.Writer
	clock  fencebroker.Clock
	client func(SSH) *Client
	host   filestore.Host
	read   func(dir, copyDir string) (fencebroker.Reader, error)
	open   func(dir, copyDir string) (brokerend.Store, error)
	file   func(name string) ([]byte, error)
	synced func() error
	kernel func() (fencebroker.Kernel, error)
	launch func(context.Context, launchguard.Guard, string, launchguard.Identity) (launchguard.Started, error)
	folder func(name string) error
	found  func(inventory, clusterFile string) collateral.Source
	local  func(fencebroker.Clock, Enrolment) (brokerrun.Host, error)
	down   func(context.Context, codec.EnrolledTarget) error
}

func (c cli) run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "helper-sha256":
		_, err := fmt.Fprintln(c.out, HelperSHA256())
		return err
	case "preflight":
		return c.preflight(ctx, args[1:])
	case "store-check":
		return c.storeCheck(ctx, args[1:])
	case "broker-show":
		return c.brokerShow(args[1:])
	case "broker-end":
		return c.brokerEnd(ctx, args[1:])
	case "broker-run":
		return c.brokerRun(ctx, args[1:])
	case "plan":
		return c.plan(ctx, args[1:])
	case "grant":
		return c.grant(ctx, args[1:])
	case "exercise":
		return c.exercise(ctx, args[1:])
	case "inventory":
		return c.inventory(args[1:])
	case "launch":
		return c.launchGuest(ctx, args[1:])
	}
	return errors.New(usage)
}

func parse(name string, args []string, define func(*flag.FlagSet)) error {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	define(f)
	if err := f.Parse(args); err != nil {
		return fmt.Errorf("%w\n%s", err, usage)
	}
	if f.NArg() != 0 {
		return errors.New(usage)
	}
	return nil
}

func loadConfig(path string) (Config, string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, "", err
	}
	cfg, err := DecodeConfig(raw)
	if err != nil {
		return Config{}, "", err
	}
	key, err := cfg.SSH.HostKeySHA256()
	return cfg, key, err
}

func (c cli) preflight(ctx context.Context, args []string) error {
	var config, out, allow, attest string
	if err := parse("preflight", args, func(f *flag.FlagSet) {
		f.StringVar(&config, "config", "", "")
		f.StringVar(&out, "out", "", "")
		f.StringVar(&allow, "allowlist", "", "")
		f.StringVar(&attest, "attestation-key", "", "")
	}); err != nil {
		return err
	}
	if out == "" || (allow == "") != (attest == "") {
		return errors.New(usage)
	}
	cfg, key, err := loadConfig(config)
	if err != nil {
		return err
	}
	e, err := Preflight(ctx, c.client(cfg.SSH), cfg, key)
	if err != nil {
		return err
	}
	if allow != "" {
		public, err := parseHash(attest)
		if err != nil {
			return err
		}
		raw, err := e.Allowlist(public)
		if err != nil {
			return err
		}
		if err := writeNew(allow, raw); err != nil {
			return err
		}
	}
	raw, err := e.Encode()
	if err != nil {
		return err
	}
	if err := writeNew(out, raw); err != nil {
		return err
	}
	_, err = fmt.Fprintf(c.out, "enrolled %d guest(s); launch guard: %s\n", len(e.Guests), e.Guests[0].LaunchGuard)
	return err
}

// brokerShow shows what a run of the broker process would find and do. It changes nothing.
func (c cli) brokerShow(args []string) error {
	var store, copied string
	if err := parse("broker-show", args, func(f *flag.FlagSet) {
		f.StringVar(&store, "store", "", "")
		f.StringVar(&copied, "copy", "", "")
	}); err != nil {
		return err
	}
	if store == "" || copied == "" {
		return errors.New(usage)
	}
	return brokershow.Show(c.out, func() (fencebroker.Reader, error) { return c.read(store, copied) }, c.clock.Now, c.kernel)
}

func openStore(dir, copyDir string) (brokerend.Store, error) { return filestore.Open(dir, copyDir) }

// brokerEnd ends what is open in the store, and only with -apply. It has no way to a guest.
func (c cli) brokerEnd(ctx context.Context, args []string) error {
	var store, copied, plans string
	var apply bool
	if err := parse("broker-end", args, func(f *flag.FlagSet) {
		f.StringVar(&store, "store", "", "")
		f.StringVar(&copied, "copy", "", "")
		f.StringVar(&plans, "plans", "", "")
		f.BoolVar(&apply, "apply", false, "")
	}); err != nil {
		return err
	}
	if store == "" || copied == "" || plans == "" {
		return errors.New(usage)
	}
	if !apply {
		return errors.New("broker-end does nothing without -apply; broker-show shows what it would do")
	}
	if err := namesNone(args); err != nil {
		return err
	}
	approved, err := c.approved(plans)
	if err != nil {
		return err
	}
	return brokerend.Run{Out: c.out, Clock: c.clock, Synchronized: c.synced, Plans: approved,
		Read: func() (fencebroker.Reader, error) { return c.read(store, copied) },
		Open: func() (brokerend.Store, error) { return c.open(store, copied) },
		Key:  func() (ed25519.PrivateKey, error) { return c.key(store) },
	}.End(ctx)
}

func (c cli) approved(plans string) ([]fencebroker.Plan, error) {
	raw, err := c.file(plans)
	if err != nil {
		return nil, err
	}
	return brokerend.DecodePlans(raw)
}

func (c cli) key(store string) (ed25519.PrivateKey, error) {
	raw, err := c.file(filepath.Join(store, "key", "attest.ed25519"))
	if err != nil {
		return nil, err
	}
	return brokerend.DecodeKey(raw)
}

// namesNone refuses a command line that names a guest.
func namesNone(args []string) error {
	if name, ok := namesGuest(append([]string{os.Args[0]}, args...)); ok {
		return fmt.Errorf("the command line names %s: the helper would take this process for that guest; use other paths", name)
	}
	return nil
}

func namesGuest(args []string) (string, bool) {
	for _, name := range codec.EnrolledNames {
		if slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, name) }) {
			return name, true
		}
	}
	return "", false
}

// storeCheck reports on the installed broker store of this host, read-only.
func (c cli) storeCheck(ctx context.Context, args []string) error {
	var store, copied string
	if err := parse("store-check", args, func(f *flag.FlagSet) {
		f.StringVar(&store, "store", "", "")
		f.StringVar(&copied, "copy", "", "")
	}); err != nil {
		return err
	}
	if store == "" || copied == "" {
		return errors.New(usage)
	}
	failed := 0
	for _, f := range filestore.CheckInstallation(ctx, store, copied, c.host) {
		line := "ok    " + f.What
		if f.Err != nil {
			failed++
			line = fmt.Sprintf("FAIL  %s: %v", f.What, f.Err)
		}
		if _, err := fmt.Fprintln(c.out, line); err != nil {
			return err
		}
	}
	differs, err := c.programs(store)
	if err != nil {
		return err
	}
	if differs {
		failed++
	}
	if failed > 0 {
		return fmt.Errorf("%w: %d failed; nothing was changed", filestore.ErrInstall, failed)
	}
	return nil
}

// programs prints the digests of the two installed programs, which neither GUARD
// nor an enrolment shows for hfs-fence, and reports whether the helper is another
// than this program's. The programs come later than the store, so a missing one is
// said but is no failure.
func (c cli) programs(store string) (differs bool, err error) {
	for _, name := range []string{"hfs-fence-host", "hfs-fence"} {
		what := "program bin/" + name
		b, err := os.ReadFile(filepath.Join(store, "bin", name)) //nolint:gosec // the operator's store
		sum := sha256.Sum256(b)
		digest := hex.EncodeToString(sum[:])
		line := "ok    " + what + ": SHA-256 " + digest
		switch {
		case errors.Is(err, os.ErrNotExist):
			line = "none  " + what + ": not installed"
		case err != nil:
			differs, line = true, fmt.Sprintf("FAIL  %s: %v", what, err)
		case name == "hfs-fence-host" && digest != HelperSHA256():
			differs, line = true, fmt.Sprintf("FAIL  %s: SHA-256 %s, this program's helper is %s", what, digest, HelperSHA256())
		}
		if _, err := fmt.Fprintln(c.out, line); err != nil {
			return differs, err
		}
	}
	return differs, nil
}

func (c cli) exercise(ctx context.Context, args []string) error {
	var config, enrolment, target, run, evidence string
	var apply bool
	if err := parse("exercise", args, func(f *flag.FlagSet) {
		f.StringVar(&config, "config", "", "")
		f.StringVar(&enrolment, "enrolment", "", "")
		f.StringVar(&target, "target", "", "")
		f.StringVar(&run, "run", "", "")
		f.StringVar(&evidence, "evidence", "", "")
		f.BoolVar(&apply, "apply", false, "")
	}); err != nil {
		return err
	}
	if !runPattern.MatchString(run) || apply != (evidence != "") {
		return errors.New(usage)
	}
	cfg, key, err := loadConfig(config)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(enrolment)
	if err != nil {
		return err
	}
	e, err := DecodeEnrolment(raw)
	if err != nil {
		return err
	}
	if key != e.HostKeySHA256 {
		return fmt.Errorf("%w: enrolled host key differs from the pinned one", ErrConfig)
	}
	client := c.client(cfg.SSH)
	if !apply {
		return c.dryRun(ctx, client, e, target, run)
	}
	return c.apply(ctx, client, e, target, run, evidence, raw)
}

// dryRun only rechecks the enrolled guest, read-only.
func (c cli) dryRun(ctx context.Context, client *Client, e Enrolment, target, run string) error {
	x, err := newExercise(client, c.clock, e, target, run, nil)
	if err != nil {
		return err
	}
	if err := client.recheck(ctx, x.guest); err != nil {
		return err
	}
	_, err = fmt.Fprintf(c.out, "dry run %s: %s (pid %s) matches its enrolment; -apply would arm its supervisor and send at most %d graceful ACPI stops within %s. Nothing was changed.\n",
		run, target, x.guest.PID, fencebroker.Attempts, fencebroker.TotalBudget)
	return err
}

func (c cli) apply(ctx context.Context, client *Client, e Enrolment, target, run, evidence string, raw []byte) (retErr error) {
	// A used evidence directory refuses: a run is never repeated over it.
	if err := os.Mkdir(evidence, 0o700); err != nil {
		return err
	}
	if err := writeNew(filepath.Join(evidence, "enrolment.json"), raw); err != nil {
		return err
	}
	journal, err := os.OpenFile(filepath.Join(evidence, "journal.jsonl"), os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, journal.Close()) }()
	if err := syncDir(evidence); err != nil {
		return err
	}
	res, err := Exercise(ctx, client, c.clock, e, target, run, func(ev Event) error {
		if err := json.NewEncoder(journal).Encode(ev); err != nil {
			return err
		}
		return journal.Sync()
	})
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if err := writeNew(filepath.Join(evidence, "result.json"), b); err != nil {
		return err
	}
	if _, err := c.out.Write(b); err != nil {
		return err
	}
	if res.Outcome != OutcomeStopped {
		return ErrUnknownOutcome
	}
	return nil
}

// writeNew creates path durably and never replaces a file.
func writeNew(path string, data []byte) (retErr error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
