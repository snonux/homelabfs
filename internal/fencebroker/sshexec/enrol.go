package sshexec

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

const (
	// EnrolmentSchema names the enrolment document.
	EnrolmentSchema = "homelabfs.fence-enrolment/1"
	maxDocument     = 64 << 10
	noGuard         = "none"
	guestMemory     = "2G"
	// rockyVM is Rocky's vm-bhyve UUID: never a target under any name.
	rockyVM = "e10b6225-44d0-11f1-882a-e8ff1ed7f3d7"
)

// Binding is what only the run knows about one guest: the node identity and
// the current daemon incarnation and launch. Nothing here is invented when it
// is missing.
type Binding struct {
	Name        string `json:"name"`
	Node        string `json:"node"`
	Incarnation string `json:"incarnation"`
	Launch      string `json:"launch"`
}

// Config is the operator's input of one run.
type Config struct {
	SSH     SSH    `json:"ssh"`
	Cluster string `json:"cluster"`
	// ClientsEnclosed is the operator's statement that every client and
	// cache of the guests runs inside them. The host cannot show it.
	ClientsEnclosed bool      `json:"clients_enclosed"`
	Guests          []Binding `json:"guests"`
}

// Guest is one enrolled guest: its fixed identities and the exact live
// launch (host boot, bhyve pid and process start).
type Guest struct {
	Name         string   `json:"name"`
	VM           string   `json:"vm"`
	Node         string   `json:"node"`
	Cluster      string   `json:"cluster"`
	ConfigPath   string   `json:"config_path"`
	ConfigSHA256 string   `json:"config_sha256"`
	Datasets     []uint64 `json:"datasets"`
	Disks        []string `json:"disks"`
	Boot         string   `json:"boot"`
	PID          string   `json:"pid"`
	Start        string   `json:"start"`
	Incarnation  string   `json:"incarnation"`
	Launch       string   `json:"launch"`
	// LaunchGuard is the digest of the guard on every launch path of the
	// guest, or "none". The host refuses a call whose value is not its own.
	LaunchGuard string `json:"launch_guard"`
}

// identity is the argument list that pins the launch on the host.
func (g Guest) identity() []string {
	return []string{g.VM, g.ConfigSHA256, g.Boot, g.PID, g.Start, strings.ReplaceAll(g.Launch, "-", ""), g.LaunchGuard}
}

// Enrolment is the result of a preflight that passed.
type Enrolment struct {
	Schema        string  `json:"schema"`
	HostKeySHA256 string  `json:"host_key_sha256"`
	HelperSHA256  string  `json:"helper_sha256"`
	Guests        []Guest `json:"guests"`
}

var (
	pidPattern   = regexp.MustCompile(`^[1-9][0-9]{1,9}$`)
	startPattern = regexp.MustCompile(`^[A-Za-z0-9_:]{10,40}$`)
	bootPattern  = regexp.MustCompile(`^[0-9a-f]{32}$`)
	diskPattern  = regexp.MustCompile(`^(disk[0-9]\.img):([1-9][0-9]*)$`)
)

func parseUUID(s string) (u record.UUID, err error) {
	if err := admin.CheckUUID(s); err != nil {
		return u, fmt.Errorf("%w: UUID %q: %w", ErrConfig, s, err)
	}
	b, err := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
	copy(u[:], b)
	return u, err
}

func hexUUID(s string) (u record.UUID, err error) {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != len(u) || !bootPattern.MatchString(s) {
		return u, fmt.Errorf("%w: boot id %q", ErrConfig, s)
	}
	copy(u[:], b)
	return u, nil
}

func configPath(name string) string {
	return "/" + codec.DatastoreRoot + "/" + name + "/" + name + ".conf"
}

func (g Guest) validate() error {
	if !slices.Contains(codec.EnrolledNames, g.Name) || g.VM == rockyVM {
		return fmt.Errorf("%w: %q", ErrTarget, g.Name)
	}
	if g.ConfigPath != configPath(g.Name) || !pidPattern.MatchString(g.PID) || !startPattern.MatchString(g.Start) {
		return fmt.Errorf("%w: %s: config path, pid or start", ErrConfig, g.Name)
	}
	boot, err := hexUUID(g.Boot)
	if err != nil {
		return err
	}
	if boot == (record.UUID{}) {
		return fmt.Errorf("%w: zero boot id", ErrConfig)
	}
	if g.LaunchGuard != noGuard {
		_, err = parseHash(g.LaunchGuard)
	}
	return err
}

// Validate refuses anything that is not a complete enrolment of distinct
// disposable guests on one host boot, made with this build's helper.
func (e Enrolment) Validate() error {
	if e.Schema != EnrolmentSchema || e.HelperSHA256 != HelperSHA256() {
		return fmt.Errorf("%w: enrolment schema or helper digest", ErrConfig)
	}
	seen := map[string]bool{}
	for _, g := range e.Guests {
		if err := g.validate(); err != nil {
			return err
		}
		if g.Boot != e.Guests[0].Boot || seen[g.Launch] || seen[g.Incarnation] || seen[g.PID] {
			return fmt.Errorf("%w: guests share a launch or differ in host boot", ErrConfig)
		}
		seen[g.Launch], seen[g.Incarnation], seen[g.PID] = true, true, true
	}
	// The codec checks the rest: 1..3 sorted targets, one cluster, distinct
	// VMs and nodes, datasets and disks.
	_, err := e.Allowlist([32]byte{1})
	return err
}

// Allowlist returns the exact allowlist.bin bytes of the enrolled targets
// for the broker with the given attestation public key.
func (e Enrolment) Allowlist(key [32]byte) ([]byte, error) {
	host, err := parseHash(e.HostKeySHA256)
	if err != nil {
		return nil, err
	}
	a := codec.Allowlist{HostKeySHA256: host, Datastore: codec.Datastore, Root: codec.DatastoreRoot, AttestationKey: key}
	for _, g := range e.Guests {
		t, l, err := g.codec()
		if err != nil {
			return nil, err
		}
		if l.Incarnation == l.Launch {
			return nil, fmt.Errorf("%w: %s: incarnation equals launch", ErrConfig, g.Name)
		}
		a.Targets = append(a.Targets, t)
	}
	raw, err := codec.EncodeAllowlist(a)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConfig, err)
	}
	return raw, nil
}

// DecodeConfig reads a Config strictly.
func DecodeConfig(raw []byte) (Config, error) {
	var c Config
	if _, err := admin.StrictJSONKeys(raw, maxDocument, &c); err != nil {
		return Config{}, fmt.Errorf("%w: %w", ErrConfig, err)
	}
	return c, c.validate()
}

func (c Config) validate() error {
	if err := c.SSH.validate(); err != nil {
		return err
	}
	if !c.ClientsEnclosed {
		return fmt.Errorf("%w: clients_enclosed is not stated", ErrConfig)
	}
	if len(c.Guests) == 0 {
		return fmt.Errorf("%w: no guests", ErrConfig)
	}
	for _, b := range c.Guests {
		if !slices.Contains(codec.EnrolledNames, b.Name) {
			return fmt.Errorf("%w: %q", ErrTarget, b.Name)
		}
	}
	return nil
}

// DecodeEnrolment reads and validates an enrolment document.
func DecodeEnrolment(raw []byte) (Enrolment, error) {
	var e Enrolment
	if _, err := admin.StrictJSONKeys(raw, maxDocument, &e); err != nil {
		return Enrolment{}, fmt.Errorf("%w: %w", ErrConfig, err)
	}
	return e, e.Validate()
}

// Encode returns the enrolment document.
func (e Enrolment) Encode() ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetIndent("", "  ")
	err := enc.Encode(e)
	return b.Bytes(), err
}

// Preflight inspects every configured guest read-only and returns the
// enrolment of their exact live launches, or refuses. It arms, starts and
// stops nothing. hostKey is the digest of the pinned host key.
func Preflight(ctx context.Context, c *Client, cfg Config, hostKey string) (Enrolment, error) {
	if err := cfg.validate(); err != nil {
		return Enrolment{}, err
	}
	e := Enrolment{Schema: EnrolmentSchema, HostKeySHA256: hostKey, HelperSHA256: HelperSHA256()}
	for _, b := range cfg.Guests {
		g, err := c.inspect(ctx, b.Name)
		if err != nil {
			return Enrolment{}, err
		}
		g.Node, g.Cluster, g.Incarnation, g.Launch = b.Node, cfg.Cluster, b.Incarnation, b.Launch
		e.Guests = append(e.Guests, g)
	}
	if err := e.Validate(); err != nil {
		return Enrolment{}, err
	}
	return e, nil
}

// inspect reads one guest's host identities and live launch, and refuses
// every state that may not be enrolled.
func (c *Client) inspect(ctx context.Context, name string) (Guest, error) {
	r, err := c.call(ctx, fencebroker.RPCBudget, "inspect", name)
	if err != nil {
		return Guest{}, err
	}
	g, err := inspected(r, name)
	if err != nil {
		return Guest{}, err
	}
	if g.Start, err = r.one("start"); err != nil {
		return Guest{}, fmt.Errorf("%w: %s: %w", ErrPreflight, name, err)
	}
	if !pidPattern.MatchString(g.PID) {
		return Guest{}, fmt.Errorf("%w: %s: state %q is not a running bhyve", ErrPreflight, name, g.PID)
	}
	return g, nil
}

// inspected is the guest that an inspect reply shows, running or not: PID holds
// the reported state and Start is not set.
func inspected(r reply, name string) (Guest, error) {
	fail := func(err error) (Guest, error) {
		return Guest{}, fmt.Errorf("%w: %s: %w", ErrPreflight, name, err)
	}
	for _, w := range [][2]string{{"datastore", codec.Datastore}, {"autostart", "no"}, {"rocky", "Stopped"}, {"memory", guestMemory}} {
		if got, err := r.one(w[0]); err != nil || got != w[1] {
			return fail(fmt.Errorf("%s is %q, need %q", w[0], got, w[1]))
		}
	}
	g := Guest{Name: name, ConfigPath: configPath(name)}
	var err error
	for _, f := range []struct {
		key  string
		into *string
	}{{"boot", &g.Boot}, {"state", &g.PID}, {"vm", &g.VM}, {"config", &g.ConfigSHA256}, {"launch_guard", &g.LaunchGuard}} {
		if *f.into, err = r.one(f.key); err != nil {
			return fail(err)
		}
	}
	if g.Datasets, g.Disks, err = identities(r); err != nil {
		return fail(err)
	}
	return g, nil
}

// identities are the sorted dataset GUIDs and disk identities of a reply.
func identities(r reply) (datasets []uint64, disks []string, err error) {
	for _, s := range r["dataset"] {
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return nil, nil, err
		}
		datasets = append(datasets, n)
	}
	if len(datasets) == 0 || len(r["disk"]) == 0 {
		return nil, nil, errors.New("no dataset or disk identity")
	}
	for _, s := range r["disk"] {
		m := diskPattern.FindStringSubmatch(s)
		if m == nil {
			return nil, nil, fmt.Errorf("disk %q", s)
		}
		// The guest's own dataset is listed first by zfs list -r.
		disks = append(disks, diskIdentity(datasets[0], m[1], m[2]))
	}
	slices.SortFunc(datasets, cmp.Compare[uint64])
	slices.Sort(disks)
	return datasets, disks, nil
}

// diskIdentity names a disk image by where it is, not by its changing
// content: dataset GUID, file name and inode number.
func diskIdentity(dataset uint64, file, inode string) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "HFS native-vm-stop-v1 disk\x00%d\x00%s\x00%s", dataset, file, inode))
	return hex.EncodeToString(sum[:])
}

// recheck inspects one enrolled guest again and refuses any difference.
func (c *Client) recheck(ctx context.Context, g Guest) error {
	now, err := c.inspect(ctx, g.Name)
	if err != nil {
		return err
	}
	now.Node, now.Cluster, now.Incarnation, now.Launch = g.Node, g.Cluster, g.Incarnation, g.Launch
	if !reflect.DeepEqual(now, g) {
		return fmt.Errorf("%w: %s changed since enrolment", ErrPreflight, g.Name)
	}
	return nil
}
